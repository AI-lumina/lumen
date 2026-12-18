package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"lumen/internal/db"
)

func TestTranscriptScopesAndDepartmentFilteringAPI(t *testing.T) {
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
	cwd := `~\IdeaProjects\lumen`
	for _, tc := range []struct {
		id  string
		uid string
	}{
		{"t-mgr", mgr.ID},
		{"t-sub", sub.ID},
		{"t-other", other.ID},
	} {
		if _, err := d.Exec(`INSERT INTO transcripts
			(id, user_id, transcript_id, source, sha256, cwd, total_tokens, created_at, updated_at)
			VALUES (?, ?, ?, 'claude-code', 'sha', ?, 100, ?, ?)`,
			tc.id, tc.uid, "tid-"+tc.id, cwd, now, now); err != nil {
			t.Fatal(err)
		}
	}

	adminTok := loginAs(t, ts, admin)
	mgrTok := loginAs(t, ts, mgr)

	// 1. 部门负责人调用 /api/transcripts/scopes：只能看到自己和子部门（共 2 条），看不到 other
	mgrScopeBody := authedSend(t, ts, "GET", mgrTok, "/api/transcripts/scopes", "", 200)
	var mgrScopes db.TranscriptScopes
	if err := json.Unmarshal([]byte(mgrScopeBody), &mgrScopes); err != nil {
		t.Fatal(err)
	}
	if mgrScopes.TotalSessions != 2 || mgrScopes.MineSessions != 1 || mgrScopes.SharedSessions != 1 {
		t.Fatalf("mgrScopes = %+v", mgrScopes)
	}

	// 2. 管理员按部门过滤 /api/transcripts?department=pay 应只返回 mgr 和 sub 的 2 条
	listBody := authedSend(t, ts, "GET", adminTok, "/api/transcripts?department="+pay.ID, "", 200)
	var listResp struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if err := json.Unmarshal([]byte(listBody), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Transcripts) != 2 {
		t.Fatalf("dept=pay list len = %d, want 2", len(listResp.Transcripts))
	}

	// 3. 管理员按 ownerUser=sub 过滤 /api/transcripts/folders：同名 cwd 只聚合 sub 的 1 条
	folderBody := authedSend(t, ts, "GET", adminTok, "/api/transcripts/folders?ownerUser="+sub.ID, "", 200)
	var folderResp struct {
		Folders []db.FolderGroup `json:"folders"`
	}
	if err := json.Unmarshal([]byte(folderBody), &folderResp); err != nil {
		t.Fatal(err)
	}
	if len(folderResp.Folders) != 1 || folderResp.Folders[0].Sessions != 1 {
		t.Fatalf("ownerUser=sub folders = %+v", folderResp.Folders)
	}

	// 4. 概览统计 /api/stats/overview?department=pay 聚合 2 条会话、200 tokens
	statsBody := authedSend(t, ts, "GET", adminTok, "/api/stats/overview?days=7&department="+pay.ID, "", 200)
	var statsResp struct {
		Mine struct {
			Sessions    int64 `json:"sessions"`
			TotalTokens int64 `json:"totalTokens"`
		} `json:"mine"`
	}
	if err := json.Unmarshal([]byte(statsBody), &statsResp); err != nil {
		t.Fatal(err)
	}
	if statsResp.Mine.Sessions != 2 || statsResp.Mine.TotalTokens != 200 {
		t.Fatalf("dept stats = %+v", statsResp)
	}
}
