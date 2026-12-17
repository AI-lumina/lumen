package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"

	"lumen/internal/db"
	"lumen/internal/share"
	"lumen/internal/transcript"
)

// makeDeviceTranscript 构造带时间戳、仓库、目录与可选图片引用的测试会话 JSON。
func makeDeviceTranscript(tid, repo, cwd, model, blobSHA string, ts time.Time) string {
	tsStr := ts.UTC().Format(time.RFC3339)
	endStr := ts.Add(2 * time.Minute).UTC().Format(time.RFC3339)
	msg := fmt.Sprintf(`{"type":"user","text":"hello %s","timestamp":%q}`, tid, tsStr)
	if blobSHA != "" {
		msg = fmt.Sprintf(`{"type":"user","text":"hello %s","timestamp":%q,"images":[{"sha256":%q,"mediaType":"image/png"}]}`, tid, tsStr, blobSHA)
	}
	return fmt.Sprintf(`{"v":1,"id":%q,"source":"claude-code","timestamp":%q,"model":%q,"git":{"repo":%q,"branch":"main"},"cwd":%q,"blendedTokens":100,"costUsd":0.01,"messageCount":2,"toolCount":1,"userMessageCount":1,"filesChanged":1,"linesAdded":10,"linesRemoved":2,"tokenUsage":{"inputTokens":50,"cachedInputTokens":0,"outputTokens":50,"reasoningOutputTokens":0,"totalTokens":100},"messages":[%s,{"type":"agent","text":"done","timestamp":%q}]}`,
		tid, endStr, model, repo, cwd, msg, endStr)
}

// ingestWithOptionalBlob 发送 POST /api/ingest（可选附带一个 PNG blob）。
func ingestWithOptionalBlob(t *testing.T, tsURL, bearer, raw string, blobBytes []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	sum := sha256.Sum256([]byte(raw))
	_ = mw.WriteField("sha256", hex.EncodeToString(sum[:]))
	_ = mw.WriteField("unifiedTranscript", raw)
	if blobBytes != nil {
		bsum := sha256.Sum256(blobBytes)
		bsha := hex.EncodeToString(bsum[:])
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="blob:%s"; filename="%s.png"`, bsha, bsha))
		h.Set("Content-Type", "image/png")
		pw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write(blobBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	resp := postIngest(t, tsURL, bearer, &buf, mw.FormDataContentType())
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestDeviceCaptureUnboundEndToEnd(t *testing.T) {
	s, ts := newTestServer(t)

	// 1. 免登录 enroll
	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("a", 40), "Unbound-Mac")

	blobData := []byte("\x89PNG\r\n\x1a\nfake-png-device-e2e")
	blobSHA := sha256HexBytes(blobData)
	now := time.Now().UTC().Add(-5 * time.Minute)
	raw1 := makeDeviceTranscript("sess-unbound-1", "github.com/org/devrepo", "/work/devrepo", "claude-sonnet-4", blobSHA, now)

	// 2. 上传前 POST /api/blobs/exists 返回空
	code, body := doJSONReq(t, http.MethodPost, ts.URL+"/api/blobs/exists", devTok, nil, map[string]any{
		"shas": []string{blobSHA},
	})
	if code != 200 {
		t.Fatalf("blobs/exists before ingest: want 200, got %d %s", code, string(body))
	}
	var existsResp transcript.BlobExistsResponse
	if err := json.Unmarshal(body, &existsResp); err != nil || len(existsResp.Existing) != 0 {
		t.Fatalf("blobs/exists before ingest: got %+v err=%v", existsResp, err)
	}

	// 3. POST /api/ingest（带图片 blob）→ created，落盘至 _by_id
	code, body = ingestWithOptionalBlob(t, ts.URL, devTok, raw1, blobData)
	if code != 200 {
		t.Fatalf("unbound ingest: want 200, got %d %s", code, string(body))
	}
	var ing1 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &ing1); err != nil || ing1.Status != "created" || ing1.ID == "" {
		t.Fatalf("unbound ingest resp: %+v err=%v", ing1, err)
	}
	if _, err := os.Stat(s.transcriptByIDPath(ing1.ID)); err != nil {
		t.Fatalf("transcript should be stored under _by_id: %v", err)
	}

	// 幂等重传 → unchanged
	code, body = ingestWithOptionalBlob(t, ts.URL, devTok, raw1, nil)
	if code != 200 {
		t.Fatalf("unbound re-ingest: want 200, got %d %s", code, string(body))
	}
	var ing2 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &ing2); err != nil || ing2.Status != "unchanged" || ing2.ID != ing1.ID {
		t.Fatalf("unbound re-ingest resp: %+v err=%v", ing2, err)
	}

	// 内容变更（引用已有 blob，不重传 blob 文件）→ updated
	raw1Updated := makeDeviceTranscript("sess-unbound-1", "github.com/org/devrepo", "/work/devrepo", "claude-sonnet-4", blobSHA, now.Add(time.Minute))
	code, body = ingestWithOptionalBlob(t, ts.URL, devTok, raw1Updated, nil)
	if code != 200 {
		t.Fatalf("unbound update ingest: want 200, got %d %s", code, string(body))
	}
	var ing3 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &ing3); err != nil || ing3.Status != "updated" || ing3.ID != ing1.ID {
		t.Fatalf("unbound update ingest resp: %+v err=%v", ing3, err)
	}

	// 上传后 POST /api/blobs/exists 命中
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/blobs/exists", devTok, nil, map[string]any{
		"shas": []string{blobSHA},
	})
	if code != 200 {
		t.Fatalf("blobs/exists after ingest: want 200, got %d %s", code, string(body))
	}
	if err := json.Unmarshal(body, &existsResp); err != nil || len(existsResp.Existing) != 1 || existsResp.Existing[0] != blobSHA {
		t.Fatalf("blobs/exists after ingest: got %+v err=%v", existsResp, err)
	}

	// 4. POST /api/commit-track
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/commit-track", devTok, nil, map[string]any{
		"transcript_id": "sess-unbound-1",
		"repo_path":     "/work/devrepo",
		"timestamp":     now.Format(time.RFC3339),
		"commit_sha":    "abc1234",
		"commit_title":  "feat: unbound commit",
		"branch":        "main",
	})
	if code != 200 {
		t.Fatalf("commit-track unbound: want 200, got %d %s", code, string(body))
	}

	// 5. 只读业务接口：transcripts / folders / repos / detail / blobs
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/transcripts: want 200, got %d %s", code, string(body))
	}
	var listResp struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil || len(listResp.Transcripts) != 1 || listResp.Transcripts[0].ID != ing1.ID {
		t.Fatalf("GET /api/transcripts resp: %+v err=%v", listResp, err)
	}

	// 设备态带 project 参数 → 401 user_login_required
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts?project=proj-1", devTok, nil, nil)
	if code != 401 || decodeErrCode(t, body) != "user_login_required" {
		t.Fatalf("GET /api/transcripts?project=...: want 401 user_login_required, got %d %s", code, string(body))
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/folders", devTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), "/work/devrepo") {
		t.Fatalf("GET /api/transcripts/folders: want 200 with folder, got %d %s", code, string(body))
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/repos", devTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), "github.com/org/devrepo") {
		t.Fatalf("GET /api/repos: want 200 with repo, got %d %s", code, string(body))
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+ing1.ID, devTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), "sess-unbound-1") || !strings.Contains(string(body), "abc1234") {
		t.Fatalf("GET /api/transcripts/{id}: want 200 with body & commit, got %d %s", code, string(body))
	}

	// GET & HEAD /api/blobs/{sha}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/blobs/"+blobSHA, devTok, nil, nil)
	if code != 200 || !bytes.Equal(body, blobData) {
		t.Fatalf("GET /api/blobs/{sha}: want 200 matching bytes, got %d len=%d", code, len(body))
	}
	code, _ = doJSONReq(t, http.MethodHead, ts.URL+"/api/blobs/"+blobSHA, devTok, nil, nil)
	if code != 200 {
		t.Fatalf("HEAD /api/blobs/{sha}: want 200, got %d", code)
	}

	// 6. 统计接口：stats/overview（仅 mine，无 team）与 stats/usage
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/overview?days=7&folder=/work/devrepo", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/stats/overview: want 200, got %d %s", code, string(body))
	}
	var ov statsOverview
	if err := json.Unmarshal(body, &ov); err != nil || ov.Mine.Sessions != 1 || ov.Team != nil {
		t.Fatalf("GET /api/stats/overview resp: %+v err=%v", ov, err)
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/usage?scope=me&days=7", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/stats/usage?scope=me: want 200, got %d %s", code, string(body))
	}
	var uo db.UsageOverview
	if err := json.Unmarshal(body, &uo); err != nil || uo.Me == nil || uo.Me.Sessions != 1 || uo.Team != nil {
		t.Fatalf("GET /api/stats/usage?scope=me resp: %+v err=%v", uo, err)
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/usage/sessions?scope=me&days=7", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/stats/usage/sessions: want 200, got %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/usage/tasks?scope=me&days=7", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/stats/usage/tasks: want 200, got %d %s", code, string(body))
	}

	// 非 me scope → 401 user_login_required
	for _, p := range []string{"/api/stats/usage?scope=team", "/api/stats/usage?scope=project&project=p1"} {
		code, body = doJSONReq(t, http.MethodGet, ts.URL+p, devTok, nil, nil)
		if code != 401 || decodeErrCode(t, body) != "user_login_required" {
			t.Fatalf("device %s: want 401 user_login_required, got %d %s", p, code, string(body))
		}
	}

	// 7. 设备心跳/清单/安装端点
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/register", devTok, nil, map[string]any{
		"name":           "IgnoredName",
		"platform":       "darwin-arm64",
		"version":        "1.2.3",
		"agents":         []string{"claude", "codex"},
		"catalogEnabled": true,
	})
	if code != 200 || !strings.Contains(string(body), `"version":"1.2.3"`) || !strings.Contains(string(body), devID) {
		t.Fatalf("POST /api/device/register: want 200 updated version, got %d %s", code, string(body))
	}

	// 心跳 jobs（含 wait=1 长轮询）
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/jobs", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/device/jobs: want 200, got %d %s", code, string(body))
	}
	var jobsResp share.JobsResponse
	if err := json.Unmarshal(body, &jobsResp); err != nil || len(jobsResp.Jobs) != 0 {
		t.Fatalf("GET /api/device/jobs resp: %+v err=%v", jobsResp, err)
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/jobs?wait=1", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /api/device/jobs?wait=1: want 200, got %d %s", code, string(body))
	}

	// catalog 上报
	code, body = doJSONReq(t, http.MethodPut, ts.URL+"/api/device/catalog", devTok, nil, map[string]any{
		"skills": []map[string]any{
			{"key": "/skills/s1", "name": "s1", "contentSha": strings.Repeat("a", 64)},
		},
	})
	if code != 200 {
		t.Fatalf("PUT /api/device/catalog: want 200, got %d %s", code, string(body))
	}

	// installs 未绑定态直接 200 ok
	code, body = doJSONReq(t, http.MethodPut, ts.URL+"/api/device/installs", devTok, nil, []any{})
	if code != 200 {
		t.Fatalf("PUT /api/device/installs: want 200, got %d %s", code, string(body))
	}

	// 未绑定态调 job result / draft upload / archive → 401 user_login_required
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/jobs/j1/result", devTok, nil, map[string]any{"status": "ok"})
	if code != 401 || decodeErrCode(t, body) != "user_login_required" {
		t.Fatalf("POST /api/device/jobs/j1/result unbound: want 401 user_login_required, got %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/shares/drafts/d1", devTok, nil, nil)
	if code != 401 || decodeErrCode(t, body) != "user_login_required" {
		t.Fatalf("POST /api/shares/drafts/d1 unbound: want 401 user_login_required, got %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/shares/skill/s1/versions/1/archive", devTok, nil, nil)
	if code != 401 || decodeErrCode(t, body) != "user_login_required" {
		t.Fatalf("GET archive unbound: want 401 user_login_required, got %d %s", code, string(body))
	}
}

func TestDeviceCaptureMultiDeviceIsolation(t *testing.T) {
	_, ts := newTestServer(t)

	_, devATok := enrollTestDevice(t, ts.URL, strings.Repeat("1", 40), "DevA")
	_, devBTok := enrollTestDevice(t, ts.URL, strings.Repeat("2", 40), "DevB")

	blobA := []byte("\x89PNG\r\n\x1a\nsecret-blob-A")
	shaA := sha256HexBytes(blobA)
	now := time.Now().UTC().Add(-2 * time.Minute)
	rawA := makeDeviceTranscript("sess-A", "github.com/org/repo-a", "/work/a", "claude-sonnet-4", shaA, now)

	code, body := ingestWithOptionalBlob(t, ts.URL, devATok, rawA, blobA)
	if code != 200 {
		t.Fatalf("devA ingest failed: %d %s", code, string(body))
	}
	var ingA struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &ingA)

	// 设备 B 看不到设备 A 的列表、仓库、目录、详情、统计
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", devBTok, nil, nil)
	var listB struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if code != 200 || json.Unmarshal(body, &listB) != nil || len(listB.Transcripts) != 0 {
		t.Fatalf("devB should see 0 transcripts, got %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/repos", devBTok, nil, nil)
	if code != 200 || strings.Contains(string(body), "repo-a") {
		t.Fatalf("devB should not see devA repo: %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/folders", devBTok, nil, nil)
	if code != 200 || strings.Contains(string(body), "/work/a") {
		t.Fatalf("devB should not see devA folder: %d %s", code, string(body))
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+ingA.ID, devBTok, nil, nil)
	if code != 404 {
		t.Fatalf("devB GET devA transcript: want 404, got %d", code)
	}

	// 设备 B 看不到设备 A 的 blob（GET / HEAD / exists / ingest 引用）
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/blobs/"+shaA, devBTok, nil, nil)
	if code != 403 {
		t.Fatalf("devB GET devA blob: want 403, got %d", code)
	}
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/blobs/exists", devBTok, nil, map[string]any{
		"shas": []string{shaA},
	})
	var exB transcript.BlobExistsResponse
	if code != 200 || json.Unmarshal(body, &exB) != nil || len(exB.Existing) != 0 {
		t.Fatalf("devB blobs/exists should not include devA blob: %d %s", code, string(body))
	}
	rawBRefA := makeDeviceTranscript("sess-B-steal", "github.com/org/repo-b", "/work/b", "claude-sonnet-4", shaA, now)
	code, body = ingestWithOptionalBlob(t, ts.URL, devBTok, rawBRefA, nil)
	if code != 403 || decodeErrCode(t, body) != "blob_forbidden" {
		t.Fatalf("devB ingest referencing devA blob: want 403 blob_forbidden, got %d %s", code, string(body))
	}

	// 设备 B 统计为 0
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/overview?days=7", devBTok, nil, nil)
	var ovB statsOverview
	if code != 200 || json.Unmarshal(body, &ovB) != nil || ovB.Mine.Sessions != 0 {
		t.Fatalf("devB stats/overview: want 0 sessions, got %d %s", code, string(body))
	}
}

func TestDeviceCaptureFullLifecycleIsolation(t *testing.T) {
	s, ts := newTestServer(t)
	// 先建首个用户占 admin 角色，确保 alice 和 bob 均为普通成员以验证严格用户隔离。
	createPasswordUser(t, s, "root", "pw123456")
	createPasswordUser(t, s, "alice", "pw123456")
	createPasswordUser(t, s, "bob", "pw123456")
	aliceTok := login(t, ts, "alice", "pw123456")
	bobTok := login(t, ts, "bob", "pw123456")

	_, devATok := enrollTestDevice(t, ts.URL, strings.Repeat("3", 40), "SharedMachine")
	now := time.Now().UTC().Add(-10 * time.Minute)

	// Step 1: 设备 A 未绑定传 T1（含 blob B1）
	blob1 := []byte("\x89PNG\r\n\x1a\nblob-t1")
	sha1 := sha256HexBytes(blob1)
	rawT1 := makeDeviceTranscript("sess-T1", "github.com/org/lifecycle", "/work/lc", "claude-sonnet-4", sha1, now)
	code, body := ingestWithOptionalBlob(t, ts.URL, devATok, rawT1, blob1)
	if code != 200 {
		t.Fatalf("T1 ingest: %d %s", code, string(body))
	}
	var rT1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &rT1)

	// Step 2: Alice 登录并 bind（认领 T1）
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", aliceTok, nil, map[string]string{
		"deviceToken": devATok,
	})
	if code != 200 {
		t.Fatalf("alice bind: %d %s", code, string(body))
	}

	// 绑定后，设备态只读接口严格隔离（绝不通过 deviceToken 泄露 Alice 的 T1/B1）
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", devATok, nil, nil)
	var devList struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if code != 200 || json.Unmarshal(body, &devList) != nil || len(devList.Transcripts) != 0 {
		t.Fatalf("bound device GET /transcripts must be empty, got %d %s", code, string(body))
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+rT1.ID, devATok, nil, nil)
	if code != 404 {
		t.Fatalf("bound device GET T1 must be 404, got %d", code)
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/blobs/"+sha1, devATok, nil, nil)
	if code != 403 {
		t.Fatalf("bound device GET B1 must be 403, got %d", code)
	}
	// 但 POST /api/blobs/exists 在已绑定设备跑 watcher 上传去重时应按 dev.UserID 校验命中 B1
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/blobs/exists", devATok, nil, map[string]any{
		"shas": []string{sha1},
	})
	var exBound transcript.BlobExistsResponse
	if code != 200 || json.Unmarshal(body, &exBound) != nil || len(exBound.Existing) != 1 || exBound.Existing[0] != sha1 {
		t.Fatalf("bound device blobs/exists should see owner's B1, got %d %s", code, string(body))
	}

	// Step 3: 设备 A 绑定态传 T2（自动归属 Alice，且能引用 Alice 已有的 B1）+ commit-track T2
	rawT2 := makeDeviceTranscript("sess-T2", "github.com/org/lifecycle", "/work/lc", "claude-sonnet-4", sha1, now.Add(time.Minute))
	code, body = ingestWithOptionalBlob(t, ts.URL, devATok, rawT2, nil)
	if code != 200 {
		t.Fatalf("T2 bound ingest: %d %s", code, string(body))
	}
	var rT2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &rT2)

	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/commit-track", devATok, nil, map[string]any{
		"transcript_id": "sess-T2",
		"repo_path":     "/work/lc",
		"timestamp":     now.Add(2 * time.Minute).Format(time.RFC3339),
		"commit_sha":    "def5678",
		"commit_title":  "feat: bound commit",
		"branch":        "main",
	})
	if code != 200 {
		t.Fatalf("T2 commit-track bound: %d %s", code, string(body))
	}

	// Alice 能看到 T1 和 T2 以及 B1
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", aliceTok, nil, nil)
	var aliceList struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if code != 200 || json.Unmarshal(body, &aliceList) != nil || len(aliceList.Transcripts) != 2 {
		t.Fatalf("alice should see T1 & T2, got %d %s", code, string(body))
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/blobs/"+sha1, aliceTok, nil, nil)
	if code != 200 {
		t.Fatalf("alice GET B1: want 200, got %d", code)
	}

	// Step 4: Alice unbind
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", aliceTok, nil, map[string]string{
		"deviceToken": devATok,
	})
	if code != 200 {
		t.Fatalf("alice unbind: %d %s", code, string(body))
	}

	// 解绑后：设备 A 查 /transcripts 为空、查 T1/T2 均 404、查 B1 403
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", devATok, nil, nil)
	if code != 200 || json.Unmarshal(body, &devList) != nil || len(devList.Transcripts) != 0 {
		t.Fatalf("unbound device after unbind should see 0 transcripts, got %d %s", code, string(body))
	}
	for _, tid := range []string{rT1.ID, rT2.ID} {
		code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+tid, devATok, nil, nil)
		if code != 404 {
			t.Fatalf("device after unbind GET %s: want 404, got %d", tid, code)
		}
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/blobs/"+sha1, devATok, nil, nil)
	if code != 403 {
		t.Fatalf("device after unbind GET B1: want 403, got %d", code)
	}

	// Step 5: 设备 A 未绑定传 T3
	rawT3 := makeDeviceTranscript("sess-T3", "github.com/org/lifecycle-bob", "/work/bob", "claude-sonnet-4", "", now.Add(3*time.Minute))
	code, body = ingestWithOptionalBlob(t, ts.URL, devATok, rawT3, nil)
	if code != 200 {
		t.Fatalf("T3 unbound ingest: %d %s", code, string(body))
	}
	var rT3 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &rT3)

	// Step 6: Bob 登录并 bind（仅认领 T3）
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", bobTok, nil, map[string]string{
		"deviceToken": devATok,
	})
	if code != 200 {
		t.Fatalf("bob bind: %d %s", code, string(body))
	}

	// Bob 仅看到 T3，看不到 T1/T2
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", bobTok, nil, nil)
	var bobList struct {
		Transcripts []db.TranscriptRow `json:"transcripts"`
	}
	if code != 200 || json.Unmarshal(body, &bobList) != nil || len(bobList.Transcripts) != 1 || bobList.Transcripts[0].ID != rT3.ID {
		t.Fatalf("bob should only see T3, got %d %s", code, string(body))
	}
	for _, tid := range []string{rT1.ID, rT2.ID} {
		code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+tid, bobTok, nil, nil)
		if code != 404 {
			t.Fatalf("bob GET alice transcript %s: want 404, got %d", tid, code)
		}
	}

	// Alice 仍完整拥有 T1/T2 且看不到 T3
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", aliceTok, nil, nil)
	if code != 200 || json.Unmarshal(body, &aliceList) != nil || len(aliceList.Transcripts) != 2 {
		t.Fatalf("alice should still see T1 & T2, got %d %s", code, string(body))
	}
	for _, tid := range []string{rT1.ID, rT2.ID} {
		code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+tid, aliceTok, nil, nil)
		if code != 200 {
			t.Fatalf("alice GET own transcript %s: want 200, got %d", tid, code)
		}
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+rT3.ID, aliceTok, nil, nil)
	if code != 404 {
		t.Fatalf("alice GET bob transcript T3: want 404, got %d", code)
	}
}

func TestDeviceCaptureAdminVisibilityAndDiskCleanupAndRepair(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "AdminPass1")
	adminUser, err := s.DB.GetUserByLogin("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE users SET role='admin' WHERE id=?`, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	createPasswordUser(t, s, "member", "MemberPass1")
	adminTok := login(t, ts, "admin", "AdminPass1")
	memberTok := login(t, ts, "member", "MemberPass1")

	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("4", 40), "Unbound-AdminView")
	now := time.Now().UTC().Add(-5 * time.Minute)
	rawU := makeDeviceTranscript("sess-admin-vis", "github.com/org/unbound-vis", "/work/uv", "claude-sonnet-4", "", now)
	code, body := ingestWithOptionalBlob(t, ts.URL, devTok, rawU, nil)
	if code != 200 {
		t.Fatalf("unbound ingest: %d %s", code, string(body))
	}
	var ingU struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &ingU)

	// 1. Admin 查 /api/admin/devices 可见未绑定设备
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/admin/devices?days=7", adminTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), devID) || !strings.Contains(string(body), "Unbound-AdminView") {
		t.Fatalf("admin/devices should see unbound device: %d %s", code, string(body))
	}

	// 2. Admin 查 /api/transcripts 与 /api/transcripts/{id} 完整可见未绑定会话；普通成员不可见
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", adminTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), ingU.ID) {
		t.Fatalf("admin GET /transcripts should see unbound transcript: %d %s", code, string(body))
	}
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+ingU.ID, adminTok, nil, nil)
	if code != 200 || !strings.Contains(string(body), "sess-admin-vis") {
		t.Fatalf("admin GET unbound transcript detail: %d %s", code, string(body))
	}

	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts", memberTok, nil, nil)
	if code != 200 || strings.Contains(string(body), ingU.ID) {
		t.Fatalf("member GET /transcripts must NOT see unbound transcript: %d %s", code, string(body))
	}
	code, _ = doJSONReq(t, http.MethodGet, ts.URL+"/api/transcripts/"+ingU.ID, memberTok, nil, nil)
	if code != 404 {
		t.Fatalf("member GET unbound transcript detail: want 404, got %d", code)
	}

	// 3. Admin 查 /api/stats/usage?scope=team 包含未绑定会话统计
	code, body = doJSONReq(t, http.MethodGet, ts.URL+"/api/stats/usage?scope=team&days=7", adminTok, nil, nil)
	if code != 200 {
		t.Fatalf("admin usage team: %d %s", code, string(body))
	}
	var uo db.UsageOverview
	if err := json.Unmarshal(body, &uo); err != nil {
		t.Fatal(err)
	}
	var totalLenSessions int64
	for _, b := range uo.Lengths {
		totalLenSessions += b.Sessions
	}
	if totalLenSessions < 1 {
		t.Fatalf("admin usage team should include unbound session in distribution, got %+v", uo.Lengths)
	}

	// 4. Repair 函数在存在 user_id IS NULL 行时不报错且能正确读取 _by_id 正文
	if _, err := s.DB.Exec(`UPDATE transcripts SET created_at=?, updated_at=?, compaction_count=0, active_days='[]', agent_time='{}' WHERE id=?`,
		now.Add(time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli(), ingU.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RepairTranscriptTimes(); err != nil || n != 1 {
		t.Fatalf("RepairTranscriptTimes on unbound row = %d, %v; want 1, nil", n, err)
	}
	if n, err := s.RepairTranscriptDerived(); err != nil || n != 1 {
		t.Fatalf("RepairTranscriptDerived on unbound row = %d, %v; want 1, nil", n, err)
	}
	if n, err := s.RepairTranscriptAgentTime(); err != nil || n != 1 {
		t.Fatalf("RepairTranscriptAgentTime on unbound row = %d, %v; want 1, nil", n, err)
	}

	// 5. Admin 删除未绑定会话同步清理 _by_id/<id>.json
	code, body = doJSONReq(t, http.MethodDelete, ts.URL+"/api/admin/transcripts/"+ingU.ID, adminTok, nil, nil)
	if code != 200 {
		t.Fatalf("admin delete transcript: %d %s", code, string(body))
	}
	if _, err := os.Stat(s.transcriptByIDPath(ingU.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("admin delete should remove _by_id json, err=%v", err)
	}

	// 6. 用户 prune 同步清理 _by_id/<id>.json
	rawM := makeDeviceTranscript("sess-member-prune", "github.com/org/m", "/work/m", "claude-sonnet-4", "", now)
	code, body = ingestWithOptionalBlob(t, ts.URL, memberTok, rawM, nil)
	if code != 200 {
		t.Fatalf("member ingest: %d %s", code, string(body))
	}
	var ingM struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &ingM)
	if _, err := os.Stat(s.transcriptByIDPath(ingM.ID)); err != nil {
		t.Fatalf("member transcript should be stored in _by_id: %v", err)
	}
	code, body = doJSONReq(t, http.MethodPost, ts.URL+"/api/transcripts/prune", memberTok, nil, map[string]any{
		"transcriptIds": []string{"sess-member-prune"},
	})
	if code != 200 {
		t.Fatalf("member prune: %d %s", code, string(body))
	}
	if _, err := os.Stat(s.transcriptByIDPath(ingM.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prune should remove _by_id json, err=%v", err)
	}
}
