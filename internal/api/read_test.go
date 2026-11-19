package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/db"
)

// ---- api 局部造数 helper（镜像 db 包 acl_test.go 的最小 INSERT 模式）----

const testUserPassword = "pw123456"

// mustCreateUser 创建带测试密码的用户（loginAs 可直接登录）。
func mustCreateUser(t *testing.T, s *Server, username string) *db.User {
	t.Helper()
	h, err := hashPasswordForTest(testUserPassword)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.DB.CreateUser(db.CreateUserParams{
		Username: username, DisplayName: username, PasswordHash: &h,
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// mustCreateRepo 直接插入最小 repos 行。
func mustCreateRepo(t *testing.T, s *Server, repo string) string {
	t.Helper()
	id := db.NewID()
	if _, err := s.DB.Exec(`INSERT INTO repos (id, repo, created_at) VALUES (?,?,?)`,
		id, repo, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	return id
}

// mustCreateTranscript 直接插入最小 transcripts 行。
func mustCreateTranscript(t *testing.T, s *Server, repoID, userID string) string {
	t.Helper()
	id := db.NewID()
	now := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		id, repoID, userID, "tid-"+id, "claude-code", "sha256-"+id, now, now); err != nil {
		t.Fatal(err)
	}
	return id
}

// mustStoreTranscriptJSON 模拟 ingest 的 transcript JSON 落盘（BlobDir/transcripts/<owner>/<rowID>.json）。
func mustStoreTranscriptJSON(t *testing.T, s *Server, rowID, userID, raw string) {
	t.Helper()
	dir := filepath.Join(s.BlobDir, "transcripts", userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rowID+".json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

// loginAs 用测试密码登录并返回 Bearer token。
func loginAs(t *testing.T, ts *httptest.Server, u *db.User) string {
	t.Helper()
	token := login(t, ts, u.Username, testUserPassword)
	if token == "" {
		t.Fatalf("login %s failed", u.Username)
	}
	return token
}

// authedGet 带 Bearer 发 GET，返回 (status, body)。
func authedGet(t *testing.T, ts *httptest.Server, token, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return resp.StatusCode, string(buf)
}

type listTranscriptsResp struct {
	Transcripts []db.TranscriptRow `json:"transcripts"`
	NextCursor  string             `json:"nextCursor"`
}

func decodeListTranscripts(t *testing.T, body string) listTranscriptsResp {
	t.Helper()
	var out listTranscriptsResp
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("bad list json: %v\n%s", err, body)
	}
	return out
}

// ---- Task 6：读端点 ACL ----

func TestListTranscriptsACL(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", testUserPassword) // 第一个用户 = admin
	member := mustCreateUser(t, s, "member")
	other := mustCreateUser(t, s, "other")
	repoA := mustCreateRepo(t, s, "github.com/o/r")
	repoB := mustCreateRepo(t, s, "github.com/o/r2")
	t1 := mustCreateTranscript(t, s, repoA, other.ID)
	t2 := mustCreateTranscript(t, s, repoB, other.ID)
	mustStoreTranscriptJSON(t, s, t1, other.ID, `{"v":1,"messages":[]}`)

	memberTok := loginAs(t, ts, member)

	// member 未授权：列表 0（不泄露他人 transcript）
	code, body := authedGet(t, ts, memberTok, "/api/transcripts")
	if code != 200 {
		t.Fatalf("member list: status=%d body=%s", code, body)
	}
	if got := decodeListTranscripts(t, body); len(got.Transcripts) != 0 {
		t.Fatalf("acl leak: %+v", got.Transcripts)
	}

	// member 未授权：repo 过滤同样 0
	code, body = authedGet(t, ts, memberTok, "/api/transcripts?repo="+repoA)
	if code != 200 || len(decodeListTranscripts(t, body).Transcripts) != 0 {
		t.Fatalf("repo filter acl leak: status=%d body=%s", code, body)
	}

	// member 未授权：/api/repos 不泄露
	code, body = authedGet(t, ts, memberTok, "/api/repos")
	if code != 200 {
		t.Fatalf("repos: status=%d body=%s", code, body)
	}
	var repos struct {
		Repos []map[string]any `json:"repos"`
	}
	if err := json.Unmarshal([]byte(body), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos.Repos) != 0 {
		t.Fatalf("repos acl leak: %s", body)
	}

	// member 未授权：详情 404（不泄露存在性）
	code, _ = authedGet(t, ts, memberTok, "/api/transcripts/"+t1)
	if code != 404 {
		t.Fatalf("member detail want 404, got %d", code)
	}

	// admin 授权 member 可见 repoA 后立见
	if err := s.DB.GrantRepoAccess(member.ID, repoA); err != nil {
		t.Fatal(err)
	}
	code, body = authedGet(t, ts, memberTok, "/api/transcripts")
	if code != 200 || len(decodeListTranscripts(t, body).Transcripts) != 1 {
		t.Fatalf("grant not effective: status=%d body=%s", code, body)
	}
	// repo 过滤：A 可见 1，B 仍 0
	code, body = authedGet(t, ts, memberTok, "/api/transcripts?repo="+repoA)
	if code != 200 || len(decodeListTranscripts(t, body).Transcripts) != 1 {
		t.Fatalf("member repoA: status=%d body=%s", code, body)
	}
	code, body = authedGet(t, ts, memberTok, "/api/transcripts?repo="+repoB)
	if code != 200 || len(decodeListTranscripts(t, body).Transcripts) != 0 {
		t.Fatalf("member repoB should be 0: status=%d body=%s", code, body)
	}
	// /api/repos 出现 repoA
	code, body = authedGet(t, ts, memberTok, "/api/repos")
	if code != 200 {
		t.Fatalf("repos after grant: status=%d", code)
	}
	if err := json.Unmarshal([]byte(body), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos.Repos) != 1 {
		t.Fatalf("member repos after grant want 1: %s", body)
	}

	// owner other 始终可见自己（2 条），详情含落盘 JSON 原文
	otherTok := loginAs(t, ts, other)
	code, body = authedGet(t, ts, otherTok, "/api/transcripts")
	otherList := decodeListTranscripts(t, body)
	if code != 200 || len(otherList.Transcripts) != 2 {
		t.Fatalf("owner list want 2: status=%d body=%s", code, body)
	}
	for _, tr := range otherList.Transcripts {
		if tr.Username != "other" {
			t.Fatalf("list missing owner username: %+v", tr)
		}
	}
	code, body = authedGet(t, ts, otherTok, "/api/transcripts/"+t1)
	if code != 200 {
		t.Fatalf("owner detail: status=%d body=%s", code, body)
	}
	if !strings.Contains(body, `"messages"`) {
		t.Fatalf("detail missing stored json: %s", body)
	}
	var detail struct {
		ID         string           `json:"id"`
		Transcript json.RawMessage  `json:"transcript"`
		Commits    []map[string]any `json:"commits"`
	}
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != t1 || detail.Transcript == nil || detail.Commits == nil {
		t.Fatalf("detail shape wrong: %s", body)
	}

	// admin 全见（2 条：t1、t2）
	adminTok := login(t, ts, "admin", testUserPassword)
	code, body = authedGet(t, ts, adminTok, "/api/transcripts")
	adminList := decodeListTranscripts(t, body)
	if code != 200 || len(adminList.Transcripts) != 2 {
		t.Fatalf("admin list want 2: status=%d body=%s", code, body)
	}
	seen := map[string]bool{}
	for _, tr := range adminList.Transcripts {
		seen[tr.ID] = true
	}
	if !seen[t1] || !seen[t2] {
		t.Fatalf("admin list missing rows: have %v want t1=%s t2=%s", seen, t1, t2)
	}

	// repo 过滤 + keyset cursor：repoA 现在有 t3（other 的第二条），limit=1 走 3 页，末页为空
	t3 := mustCreateTranscript(t, s, repoA, other.ID)
	_ = t3
	code, body = authedGet(t, ts, otherTok, fmt.Sprintf("/api/transcripts?repo=%s&limit=1", repoA))
	page1 := decodeListTranscripts(t, body)
	if code != 200 || len(page1.Transcripts) != 1 || page1.NextCursor == "" {
		t.Fatalf("page1 want 1+cursor: status=%d body=%s", code, body)
	}
	code, body = authedGet(t, ts, otherTok,
		fmt.Sprintf("/api/transcripts?repo=%s&limit=1&cursor=%s", repoA, page1.NextCursor))
	page2 := decodeListTranscripts(t, body)
	if code != 200 || len(page2.Transcripts) != 1 {
		t.Fatalf("page2 want 1: status=%d body=%s", code, body)
	}
	// 第二页的 cursor 再请求 → 第三页为空
	code, body = authedGet(t, ts, otherTok,
		fmt.Sprintf("/api/transcripts?repo=%s&limit=1&cursor=%s", repoA, page2.NextCursor))
	page3 := decodeListTranscripts(t, body)
	if code != 200 || len(page3.Transcripts) != 0 {
		t.Fatalf("page3 want empty: status=%d body=%s", code, body)
	}

	// 非法 limit / 未知 id
	code, _ = authedGet(t, ts, otherTok, "/api/transcripts?limit=abc")
	if code != 400 {
		t.Fatalf("bad limit want 400, got %d", code)
	}
	code, _ = authedGet(t, ts, otherTok, "/api/transcripts/no-such-id")
	if code != 404 {
		t.Fatalf("unknown detail want 404, got %d", code)
	}
}
