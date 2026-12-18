package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"lumen/internal/db"
)

func TestAdminDepartmentsLifecycleAPI(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := New(d, "test-secret")
	ts := httptest.NewServer(s.Router())
	defer ts.Close()

	admin := mustCreateUser(t, s, "admin")
	alice := mustCreateUser(t, s, "alice")
	adminTok := loginAs(t, ts, admin)
	aliceTok := loginAs(t, ts, alice)

	// 普通成员无权管理部门
	authedSend(t, ts, "POST", aliceTok, "/api/admin/departments", `{"name":"技术中心"}`, 403)

	// 管理员批量路径建树
	body := authedSend(t, ts, "POST", adminTok, "/api/admin/departments/batch-paths",
		`{"paths":["技术中心/支付部/结算组","技术中心/基础架构部"]}`, 200)
	var batchResp struct {
		Created     int                 `json:"created"`
		Departments []db.DepartmentNode `json:"departments"`
	}
	if err := json.Unmarshal([]byte(body), &batchResp); err != nil {
		t.Fatal(err)
	}
	if batchResp.Created != 4 || len(batchResp.Departments) != 4 {
		t.Fatalf("batchResp = %+v", batchResp)
	}

	var payID, settleID string
	for _, n := range batchResp.Departments {
		switch n.Name {
		case "支付部":
			payID = n.ID
		case "结算组":
			settleID = n.ID
		}
	}

	// 批量分配成员 + 设负责人
	authedSend(t, ts, "POST", adminTok, "/api/admin/users/batch-department",
		`{"userIds":["`+alice.ID+`"],"departmentId":"`+settleID+`"}`, 200)
	authedSend(t, ts, "PUT", adminTok, "/api/admin/departments/"+payID+"/managers",
		`{"userIds":["`+alice.ID+`"]}`, 200)

	// 普通成员读取 /api/departments 能看到完整树与自己管辖的子树
	deptBody := authedSend(t, ts, "GET", aliceTok, "/api/departments", "", 200)
	var deptResp struct {
		Departments          []db.DepartmentNode `json:"departments"`
		ManagedDepartmentIDs []string            `json:"managedDepartmentIds"`
	}
	if err := json.Unmarshal([]byte(deptBody), &deptResp); err != nil {
		t.Fatal(err)
	}
	if len(deptResp.Departments) != 4 || len(deptResp.ManagedDepartmentIDs) != 2 {
		t.Fatalf("deptResp = %+v", deptResp)
	}

	// 管理用户列表包含 departmentId 与 departmentPath
	usersBody := authedSend(t, ts, "GET", adminTok, "/api/admin/users", "", 200)
	var usersResp struct {
		Users []adminUserRow `json:"users"`
	}
	if err := json.Unmarshal([]byte(usersBody), &usersResp); err != nil {
		t.Fatal(err)
	}
	foundAlice := false
	for _, u := range usersResp.Users {
		if u.ID == alice.ID {
			foundAlice = true
			if u.DepartmentPath != "技术中心 / 支付部 / 结算组" {
				t.Fatalf("alice dept path = %q", u.DepartmentPath)
			}
		}
	}
	if !foundAlice {
		t.Fatal("alice not in /api/admin/users")
	}

	// 防环移动返回 400
	authedSend(t, ts, "PATCH", adminTok, "/api/admin/departments/"+payID,
		`{"parentId":"`+settleID+`"}`, 400)
}
