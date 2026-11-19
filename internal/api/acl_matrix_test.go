package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"lumen/internal/db"
)

// insertTranscriptRow 直接插入最小 transcripts 行（无 repo）。
func insertTranscriptRow(t *testing.T, s *Server, userID string) string {
	t.Helper()
	id := db.NewID()
	now := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		id, nil, userID, "tid-"+id, "claude-code", "sha256-"+id, now, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMemberCannotAccessAdminAPI(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "pw123456") // 第一个 = admin
	adminToken := login(t, ts, "admin", "pw123456")

	// 未认证 → 401（requireAuth 在 requireAdmin 之前）
	resp0, err := http.Get(ts.URL + "/api/admin/users")
	if err != nil {
		t.Fatal(err)
	}
	resp0.Body.Close()
	if resp0.StatusCode != 401 {
		t.Fatalf("unauthenticated want 401, got %d", resp0.StatusCode)
	}

	// admin 创建 bob
	body, _ := json.Marshal(map[string]string{"username": "bob", "password": "pw123456"})
	req, _ := http.NewRequest("POST", ts.URL+"/api/admin/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != 200 || created.Username != "bob" || created.Role != "member" {
		t.Fatalf("create user: status=%d body=%+v", resp.StatusCode, created)
	}

	// 重复用户名 → 409
	reqDup, _ := http.NewRequest("POST", ts.URL+"/api/admin/users", bytes.NewReader(body))
	reqDup.Header.Set("Authorization", "Bearer "+adminToken)
	reqDup.Header.Set("Content-Type", "application/json")
	respDup, err := http.DefaultClient.Do(reqDup)
	if err != nil {
		t.Fatal(err)
	}
	respDup.Body.Close()
	if respDup.StatusCode != 409 {
		t.Fatalf("duplicate username want 409, got %d", respDup.StatusCode)
	}

	// admin 列表可见（admin + bob）
	reqList, _ := http.NewRequest("GET", ts.URL+"/api/admin/users", nil)
	reqList.Header.Set("Authorization", "Bearer "+adminToken)
	respList, err := http.DefaultClient.Do(reqList)
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Users []map[string]any `json:"users"`
	}
	json.NewDecoder(respList.Body).Decode(&list)
	respList.Body.Close()
	if respList.StatusCode != 200 || len(list.Users) != 2 {
		t.Fatalf("admin list: status=%d users=%v", respList.StatusCode, list.Users)
	}

	// member bob 访问 admin API → 403
	bobToken := login(t, ts, "bob", "pw123456")
	if bobToken == "" {
		t.Fatal("bob login failed")
	}
	req2, _ := http.NewRequest("GET", ts.URL+"/api/admin/users", nil)
	req2.Header.Set("Authorization", "Bearer "+bobToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 403 {
		t.Fatalf("member want 403, got %d", resp2.StatusCode)
	}

	// member 也无权改角色
	reqRole, _ := http.NewRequest("PUT", ts.URL+"/api/admin/users/"+created.ID+"/role",
		bytes.NewReader([]byte(`{"role":"admin"}`)))
	reqRole.Header.Set("Authorization", "Bearer "+bobToken)
	reqRole.Header.Set("Content-Type", "application/json")
	respRole, err := http.DefaultClient.Do(reqRole)
	if err != nil {
		t.Fatal(err)
	}
	respRole.Body.Close()
	if respRole.StatusCode != 403 {
		t.Fatalf("member set role want 403, got %d", respRole.StatusCode)
	}

	// admin 提升 bob 后，既有 token 立即获得 admin 权限（ValidateSession 每次重读用户）
	reqPromote, _ := http.NewRequest("PUT", ts.URL+"/api/admin/users/"+created.ID+"/role",
		bytes.NewReader([]byte(`{"role":"admin"}`)))
	reqPromote.Header.Set("Authorization", "Bearer "+adminToken)
	reqPromote.Header.Set("Content-Type", "application/json")
	respPromote, err := http.DefaultClient.Do(reqPromote)
	if err != nil {
		t.Fatal(err)
	}
	respPromote.Body.Close()
	if respPromote.StatusCode != 200 {
		t.Fatalf("admin set role want 200, got %d", respPromote.StatusCode)
	}
	req3, _ := http.NewRequest("GET", ts.URL+"/api/admin/users", nil)
	req3.Header.Set("Authorization", "Bearer "+bobToken)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != 200 {
		t.Fatalf("promoted bob want 200, got %d", resp3.StatusCode)
	}
}

func TestAdminDeleteTranscript(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "pw123456")
	createPasswordUser(t, s, "bob", "pw123456")
	adminToken := login(t, ts, "admin", "pw123456")
	bobToken := login(t, ts, "bob", "pw123456")

	owner, err := s.DB.GetUserByLogin("admin")
	if err != nil {
		t.Fatal(err)
	}
	tid := insertTranscriptRow(t, s, owner.ID)

	doDelete := func(token, id string) *http.Response {
		req, _ := http.NewRequest("DELETE", ts.URL+"/api/admin/transcripts/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// member → 403
	resp := doDelete(bobToken, tid)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("member delete want 403, got %d", resp.StatusCode)
	}

	// admin → 200，行已删除（commits/transcript_blobs 由 FK 级联）
	resp2 := doDelete(adminToken, tid)
	resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("admin delete want 200, got %d", resp2.StatusCode)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM transcripts WHERE id=?`, tid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("transcript row should be gone")
	}

	// 再删 → 404
	resp3 := doDelete(adminToken, tid)
	resp3.Body.Close()
	if resp3.StatusCode != 404 {
		t.Fatalf("delete missing want 404, got %d", resp3.StatusCode)
	}
}
