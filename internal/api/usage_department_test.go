package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"lumen/internal/db"
)

func TestUsageDepartmentScopeAndPermissionsAPI(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := New(d, "test-secret")
	ts := httptest.NewServer(s.Router())
	defer ts.Close()

	admin := mustCreateUser(t, s, "admin")
	mgr := mustCreateUser(t, s, "mgr")
	sub := mustCreateUser(t, s, "sub")
	other := mustCreateUser(t, s, "other")

	tech, _ := d.CreateDepartment(nil, "技术中心", 0)
	pay, _ := d.CreateDepartment(&tech.ID, "支付部", 0)
	settle, _ := d.CreateDepartment(&pay.ID, "结算组", 0)
	prod, _ := d.CreateDepartment(nil, "产品中心", 0)

	_ = d.SetUserDepartment(mgr.ID, &pay.ID)
	_ = d.SetUserDepartment(sub.ID, &settle.ID)
	_ = d.SetUserDepartment(other.ID, &prod.ID)
	_ = d.SetDepartmentManagers(pay.ID, []string{mgr.ID})

	now := time.Now().UnixMilli()
	for _, tc := range []struct {
		id  string
		uid string
	}{
		{"u-mgr", mgr.ID},
		{"u-sub", sub.ID},
		{"u-other", other.ID},
	} {
		if _, err := d.Exec(`INSERT INTO transcripts
			(id, user_id, transcript_id, source, sha256, message_count, user_msg_count, created_at, updated_at)
			VALUES (?, ?, ?, 'claude-code', 'sha', 10, 3, ?, ?)`,
			tc.id, tc.uid, "tid-"+tc.id, now, now); err != nil {
			t.Fatal(err)
		}
	}

	adminTok := loginAs(t, ts, admin)
	mgrTok := loginAs(t, ts, mgr)
	otherTok := loginAs(t, ts, other)

	// 1. 普通非负责人成员访问部门统计 → 403
	authedSend(t, ts, "GET", otherTok, "/api/stats/usage?scope=department&department="+pay.ID+"&days=30", "", 403)

	// 2. 部门负责人访问自己管辖的部门（pay）及子部门（settle）→ 200，访问非管辖部门（prod）→ 403
	authedSend(t, ts, "GET", mgrTok, "/api/stats/usage?scope=department&department="+prod.ID+"&days=30", "", 403)
	mgrBody := authedSend(t, ts, "GET", mgrTok, "/api/stats/usage?scope=department&department="+pay.ID+"&days=30", "", 200)
	var ov db.UsageOverview
	if err := json.Unmarshal([]byte(mgrBody), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Scope != "department" || ov.Team == nil || ov.Team.Total != 2 {
		t.Fatalf("mgr pay overview = %+v", ov)
	}
	// 确认成员表带上 departmentPath
	foundSub := false
	for _, r := range ov.Team.Rows {
		if r.User.ID == sub.ID {
			foundSub = true
			if r.DepartmentPath != "技术中心 / 支付部 / 结算组" || r.Sessions != 1 {
				t.Fatalf("sub member row = %+v", r)
			}
		}
	}
	if !foundSub {
		t.Fatal("sub user missing from department usage roster")
	}

	// 3. 部门负责人也可查看其子部门（settle）统计 → 只有 sub 1 人
	subBody := authedSend(t, ts, "GET", mgrTok, "/api/stats/usage?scope=department&department="+settle.ID+"&days=30", "", 200)
	var subOv db.UsageOverview
	if err := json.Unmarshal([]byte(subBody), &subOv); err != nil {
		t.Fatal(err)
	}
	if subOv.Team == nil || subOv.Team.Total != 1 {
		t.Fatalf("settle overview = %+v", subOv)
	}

	// 4. 站点管理员可查看任意部门统计
	authedSend(t, ts, "GET", adminTok, "/api/stats/usage?scope=department&department="+tech.ID+"&days=30", "", 200)
}
