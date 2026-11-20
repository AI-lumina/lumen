package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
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

// authedDo 带 Bearer 发任意方法请求，返回 (status, body, headers)。
func authedDo(t *testing.T, ts *httptest.Server, method, token, path string) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body, resp.Header
}

// authedGet 带 Bearer 发 GET，返回 (status, body)。
func authedGet(t *testing.T, ts *httptest.Server, token, path string) (int, string) {
	t.Helper()
	code, body, _ := authedDo(t, ts, http.MethodGet, token, path)
	return code, string(body)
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

// ---- Task 7：blob 服务 + 引用 ACL ----

// ingestBodyWithBlob 构造 multipart ingest 请求体；blobSHA 非空时随传 blob 文件
// （Content-Type 固定 image/png，供 media_type 断言）。
func ingestBodyWithBlob(t *testing.T, raw, blobSHA string, content []byte) (*bytes.Buffer, string) {
	return ingestBodyWithBlobType(t, raw, blobSHA, content, "image/png")
}

// ingestBodyWithBlobType 同上，但可指定 blob part 的 Content-Type。
func ingestBodyWithBlobType(t *testing.T, raw, blobSHA string, content []byte, contentType string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	sum := sha256.Sum256([]byte(raw))
	mw.WriteField("sha256", hex.EncodeToString(sum[:]))
	mw.WriteField("unifiedTranscript", raw)
	if blobSHA != "" {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="blob:%s"; filename="p.bin"`, blobSHA))
		h.Set("Content-Type", contentType)
		fw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestBlobServingAndRefACL(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", testUserPassword) // 第一个用户 = admin
	userA := mustCreateUser(t, s, "usera")
	userB := mustCreateUser(t, s, "userb")

	content := []byte("lumen blob payload X")
	blobSum := sha256.Sum256(content)
	blobSHA := hex.EncodeToString(blobSum[:])
	raw := fmt.Sprintf(`{"v":1,"id":"sess-blob","source":"codex","timestamp":"2026-11-19T10:00:00Z",
		"model":null,"cwd":null,"git":null,"blendedTokens":0,"costUsd":0,"messageCount":1,"toolCount":0,
		"userMessageCount":1,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
		"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
		"messages":[{"type":"user","images":[{"sha256":"%s","mediaType":"image/png"}]}]}`, blobSHA)

	// userA 上传引用 blob X 的 transcript 并随传 blob X → created
	tokA := loginAs(t, ts, userA)
	body, ctype := ingestBodyWithBlob(t, raw, blobSHA, content)
	resp := postIngest(t, ts.URL, tokA, body, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("userA ingest: %q", out.Status)
	}

	// userB（无 ACL）GET/HEAD → 403
	tokB := loginAs(t, ts, userB)
	code, got, _ := authedDo(t, ts, http.MethodGet, tokB, "/api/blobs/"+blobSHA)
	if code != 403 {
		t.Fatalf("userB GET blob want 403, got %d", code)
	}
	code, _, _ = authedDo(t, ts, http.MethodHead, tokB, "/api/blobs/"+blobSHA)
	if code != 403 {
		t.Fatalf("userB HEAD blob want 403, got %d", code)
	}

	// admin GET → 200 且逐字节一致、Content-Type 为存储的 media_type
	adminTok := login(t, ts, "admin", testUserPassword)
	code, got, hdr := authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+blobSHA)
	if code != 200 {
		t.Fatalf("admin GET blob want 200, got %d", code)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("admin blob content mismatch: %q", got)
	}
	if ct := hdr.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("admin blob content-type = %q, want image/png", ct)
	}
	// admin HEAD → 200 无 body
	code, got, _ = authedDo(t, ts, http.MethodHead, adminTok, "/api/blobs/"+blobSHA)
	if code != 200 || len(got) != 0 {
		t.Fatalf("admin HEAD blob: status=%d bodyLen=%d", code, len(got))
	}
	// owner userA GET → 200
	code, got, _ = authedDo(t, ts, http.MethodGet, tokA, "/api/blobs/"+blobSHA)
	if code != 200 || !bytes.Equal(got, content) {
		t.Fatalf("owner GET blob: status=%d match=%v", code, bytes.Equal(got, content))
	}

	// userB 二次 ingest 引用 X 不随传 → 403 blob_forbidden（checkBlobRefs ACL 化）
	body2, ctype2 := ingestBodyWithBlob(t, raw, "", nil)
	resp2 := postIngest(t, ts.URL, tokB, body2, ctype2)
	var errOut struct {
		Error string `json:"error"`
	}
	json.NewDecoder(resp2.Body).Decode(&errOut)
	resp2.Body.Close()
	if resp2.StatusCode != 403 || errOut.Error != "blob_forbidden" {
		t.Fatalf("userB ref-only ingest: status=%d err=%q", resp2.StatusCode, errOut.Error)
	}
	// 未落任何 blob 文件 / 未建行
	if err := s.DB.QueryRow(`SELECT 1 FROM transcripts WHERE user_id=?`, userB.ID).Scan(new(int)); err == nil {
		t.Fatal("forbidden ingest should not create transcript row")
	}

	// userB 随传 blob X → 允许（自含引用校验通过），且此后 userB 可见该 blob
	body3, ctype3 := ingestBodyWithBlob(t, raw, blobSHA, content)
	resp3 := postIngest(t, ts.URL, tokB, body3, ctype3)
	var out3 struct {
		Status string `json:"status"`
	}
	json.NewDecoder(resp3.Body).Decode(&out3)
	resp3.Body.Close()
	if resp3.StatusCode != 200 || out3.Status != "created" {
		t.Fatalf("userB ingest with blob: status=%d body=%+v", resp3.StatusCode, out3)
	}
	code, got, _ = authedDo(t, ts, http.MethodGet, tokB, "/api/blobs/"+blobSHA)
	if code != 200 || !bytes.Equal(got, content) {
		t.Fatalf("userB GET blob after attach: status=%d match=%v", code, bytes.Equal(got, content))
	}

	// 未知合法 sha → 404；非法 sha → 404
	code, _, _ = authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+strings.Repeat("ab", 32))
	if code != 404 {
		t.Fatalf("unknown sha want 404, got %d", code)
	}
	code, _, _ = authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/not-a-sha")
	if code != 404 {
		t.Fatalf("malformed sha want 404, got %d", code)
	}
}

// ---- 终审修复回归：unchanged 分支事务提交 + blob content-type 收敛 ----

// TestIngestUnchangedLinksNewBlobs 回归：unchanged 早退分支必须提交事务。
// 首传无 blob → 二传同 transcript（同 sha256）附 blob → unchanged 响应；
// 断言 transcript_blobs 有链接、blobs 表有行、文件在盘、本人可拉取。
// 修复前 linkTranscriptBlobs/blobs 行被 defer Rollback 回滚 → 文件孤儿 + 引用 blob_forbidden。
func TestIngestUnchangedLinksNewBlobs(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", testUserPassword)
	tok := login(t, ts, "alice", testUserPassword)

	content := []byte("unchanged-branch blob payload")
	blobSum := sha256.Sum256(content)
	blobSHA := hex.EncodeToString(blobSum[:])
	raw := `{"v":1,"id":"sess-unchanged","source":"codex","timestamp":"2026-11-19T10:00:00Z",
		"model":null,"cwd":null,"git":null,"blendedTokens":0,"costUsd":0,"messageCount":0,"toolCount":0,
		"userMessageCount":0,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
		"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
		"messages":[]}`

	// 首传：不附 blob → created
	body, ctype := ingestBodyWithBlob(t, raw, "", nil)
	resp := postIngest(t, ts.URL, tok, body, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" || out.ID == "" {
		t.Fatalf("first ingest: %+v", out)
	}

	// 二传：同 transcript 内容（同 sha256）→ unchanged，但附传 blob X
	body2, ctype2 := ingestBodyWithBlob(t, raw, blobSHA, content)
	resp2 := postIngest(t, ts.URL, tok, body2, ctype2)
	var out2 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp2.Body).Decode(&out2)
	resp2.Body.Close()
	if out2.Status != "unchanged" || out2.ID != out.ID {
		t.Fatalf("second ingest: %+v vs first %+v", out2, out)
	}

	// 补链必须已提交：transcript_blobs 有链接、blobs 表有行、文件在盘
	var links int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM transcript_blobs WHERE sha256=? AND transcript_id=?`,
		blobSHA, out.ID).Scan(&links); err != nil || links != 1 {
		t.Fatalf("transcript_blobs link missing: n=%d err=%v", links, err)
	}
	var size int
	if err := s.DB.QueryRow(`SELECT size FROM blobs WHERE sha256=?`, blobSHA).Scan(&size); err != nil {
		t.Fatalf("blobs row missing (tx not committed): %v", err)
	}
	if size != len(content) {
		t.Fatalf("blobs size=%d want %d", size, len(content))
	}
	if _, err := os.Stat(filepath.Join(s.BlobDir, "blobs", blobSHA)); err != nil {
		t.Fatalf("blob file missing: %v", err)
	}
	// 端到端：补链提交后本人可拉取
	code, got, _ := authedDo(t, ts, http.MethodGet, tok, "/api/blobs/"+blobSHA)
	if code != 200 || !bytes.Equal(got, content) {
		t.Fatalf("GET blob after unchanged: status=%d match=%v", code, bytes.Equal(got, content))
	}
}

// TestBlobMediaTypeHardening 回归：media_type 白名单收敛 + 安全响应头。
// text/html 等客户端可控 Content-Type 必须收敛为 application/octet-stream（下载语义），
// GET 响应带 nosniff 与 attachment，阻断 API 同源内联执行的存储型 XSS。
func TestBlobMediaTypeHardening(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", testUserPassword) // 第一个用户 = admin
	adminTok := login(t, ts, "admin", testUserPassword)

	raw := `{"v":1,"id":"sess-ct","source":"codex","timestamp":"2026-11-19T10:00:00Z",
		"model":null,"cwd":null,"git":null,"blendedTokens":0,"costUsd":0,"messageCount":0,"toolCount":0,
		"userMessageCount":0,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
		"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
		"messages":[]}`

	upload := func(contentType string, content []byte) string {
		t.Helper()
		sum := sha256.Sum256(content)
		sha := hex.EncodeToString(sum[:])
		body, ctype := ingestBodyWithBlobType(t, raw, sha, content, contentType)
		resp := postIngest(t, ts.URL, adminTok, body, ctype)
		var out struct {
			Status string `json:"status"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		// 同一 raw 的后续上传走 unchanged 分支（修复后补链同样持久化）
		if out.Status != "created" && out.Status != "unchanged" {
			t.Fatalf("upload %q: %q", contentType, out.Status)
		}
		return sha
	}
	storedType := func(sha string) string {
		t.Helper()
		var mt string
		if err := s.DB.QueryRow(`SELECT media_type FROM blobs WHERE sha256=?`, sha).Scan(&mt); err != nil {
			t.Fatal(err)
		}
		return mt
	}

	// ① 白名单收敛：text/html、application/pdf → application/octet-stream
	shaHTML := upload("text/html", []byte("<script>alert(1)</script>"))
	if got := storedType(shaHTML); got != "application/octet-stream" {
		t.Fatalf("text/html should converge to octet-stream, got %q", got)
	}
	shaPDF := upload("application/pdf", []byte("%PDF-1.4 fake"))
	if got := storedType(shaPDF); got != "application/octet-stream" {
		t.Fatalf("application/pdf should converge to octet-stream, got %q", got)
	}
	// 白名单内保留：image/png、text/plain（含参数形式剥参数后命中）
	shaPNG := upload("image/png", []byte("PNGDATA"))
	if got := storedType(shaPNG); got != "image/png" {
		t.Fatalf("image/png should be kept, got %q", got)
	}
	shaText := upload("text/plain", []byte("hello plain"))
	if got := storedType(shaText); got != "text/plain" {
		t.Fatalf("text/plain should be kept, got %q", got)
	}
	shaParam := upload("text/plain; charset=utf-8", []byte("hello param"))
	if got := storedType(shaParam); got != "text/plain" {
		t.Fatalf("text/plain with params should be kept, got %q", got)
	}

	// ②③ GET 响应头：全局 nosniff；text/html blob → octet-stream + attachment
	code, _, hdr := authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+shaHTML)
	if code != 200 {
		t.Fatalf("GET html-blob: status=%d", code)
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options nosniff: %v", hdr)
	}
	if ct := hdr.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("GET html-blob Content-Type = %q, want application/octet-stream", ct)
	}
	if cd := hdr.Get("Content-Disposition"); cd != "attachment" {
		t.Fatalf("GET html-blob Content-Disposition = %q, want attachment", cd)
	}
	code, _, hdr = authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+shaPDF)
	if code != 200 || hdr.Get("Content-Disposition") != "attachment" {
		t.Fatalf("GET pdf-blob: status=%d disposition=%q", code, hdr.Get("Content-Disposition"))
	}

	// 白名单内联类型不加 attachment
	code, _, hdr = authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+shaPNG)
	if code != 200 || hdr.Get("Content-Type") != "image/png" || hdr.Get("Content-Disposition") != "" {
		t.Fatalf("GET png-blob: status=%d ct=%q cd=%q", code, hdr.Get("Content-Type"), hdr.Get("Content-Disposition"))
	}
	code, _, hdr = authedDo(t, ts, http.MethodGet, adminTok, "/api/blobs/"+shaText)
	if code != 200 || hdr.Get("Content-Type") != "text/plain" || hdr.Get("Content-Disposition") != "" {
		t.Fatalf("GET text-blob: status=%d ct=%q cd=%q", code, hdr.Get("Content-Type"), hdr.Get("Content-Disposition"))
	}
}

// owner 的内部 userId 不应出现在任何 wire 响应里（M3 隐私收紧）。
func TestTranscriptRowHidesOwnerUserID(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户即 admin
	token := login(t, ts, "admin", testUserPassword)
	repo := mustCreateRepo(t, s, "github.com/o/hide")
	tid := mustCreateTranscript(t, s, repo, admin.ID)

	_, body := authedGet(t, ts, token, "/api/transcripts")
	if strings.Contains(body, "userId") {
		t.Fatal("list response leaks userId")
	}
	_, detail := authedGet(t, ts, token, "/api/transcripts/"+tid)
	if strings.Contains(detail, "\"userId\"") {
		t.Fatal("detail response leaks userId")
	}
}
