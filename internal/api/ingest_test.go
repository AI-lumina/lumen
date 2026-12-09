package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleTranscript = `{"v":1,"id":"sess-1","source":"codex","timestamp":"2026-11-19T10:00:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x","blendedTokens":1,"costUsd":0,
	"messageCount":1,"toolCount":0,"userMessageCount":1,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
	"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
	"messages":[]}`

func ingestBody(t *testing.T, transcript string, sha string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if sha == "" {
		sum := sha256.Sum256([]byte(transcript))
		sha = hex.EncodeToString(sum[:])
	}
	mw.WriteField("sha256", sha)
	mw.WriteField("unifiedTranscript", transcript)
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func postIngest(t *testing.T, tsURL, token string, body io.Reader, ctype string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", tsURL+"/api/ingest", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestIngestCreatedThenUnchanged(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	body, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("first ingest: %q", out.Status)
	}
	if out.ID == "" {
		t.Fatal("first ingest: empty id")
	}

	body2, ctype2 := ingestBody(t, sampleTranscript, "")
	resp2 := postIngest(t, tsrv.URL, token, body2, ctype2)
	var out2 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp2.Body).Decode(&out2)
	resp2.Body.Close()
	if out2.Status != "unchanged" {
		t.Fatalf("second ingest: %q", out2.Status)
	}
	if out2.ID != out.ID {
		t.Fatalf("second ingest id %q != first %q", out2.ID, out.ID)
	}
}

func TestIngestUpdatedOnContentChange(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	changed := `{"v":1,"id":"sess-1","source":"codex","timestamp":"2026-11-19T11:00:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x","blendedTokens":2,"costUsd":0,
	"messageCount":2,"toolCount":0,"userMessageCount":1,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
	"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
	"messages":[]}`

	first, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, token, first, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("first ingest: %q", out.Status)
	}

	second, ctype2 := ingestBody(t, changed, "")
	resp2 := postIngest(t, tsrv.URL, token, second, ctype2)
	var out2 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp2.Body).Decode(&out2)
	resp2.Body.Close()
	if out2.Status != "updated" {
		t.Fatalf("changed ingest: %q", out2.Status)
	}
	if out2.ID != out.ID {
		t.Fatalf("changed ingest should keep row id: %q vs %q", out2.ID, out.ID)
	}
}

func TestIngestShaMismatch(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")
	body, ctype := ingestBody(t, sampleTranscript, "deadbeef")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestIngestRequiresAuth(t *testing.T) {
	_, tsrv := newTestServer(t)
	body, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, "", body, ctype)
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

func TestIngestBlobUpload(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	content := []byte("lumen blob payload")
	blobSum := sha256.Sum256(content)
	blobSHA := hex.EncodeToString(blobSum[:])
	trSum := sha256.Sum256([]byte(sampleTranscript))

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("sha256", hex.EncodeToString(trSum[:]))
	mw.WriteField("unifiedTranscript", sampleTranscript)
	fw, err := mw.CreateFormFile("blob:"+blobSHA, "payload.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	mw.Close()

	resp := postIngest(t, tsrv.URL, token, &buf, mw.FormDataContentType())
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("status: %q", out.Status)
	}

	// blob 文件落盘且内容一致
	got, err := os.ReadFile(filepath.Join(s.BlobDir, "blobs", blobSHA))
	if err != nil {
		t.Fatalf("blob file missing: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("blob content mismatch: %q", got)
	}
	// blobs 表有记录
	var size int
	if err := s.DB.QueryRow(`SELECT size FROM blobs WHERE sha256=?`, blobSHA).Scan(&size); err != nil {
		t.Fatalf("blobs row missing: %v", err)
	}
	if size != len(content) {
		t.Fatalf("blobs size = %d, want %d", size, len(content))
	}
}

func TestIngestBlobShaMismatch(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	trSum := sha256.Sum256([]byte(sampleTranscript))
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("sha256", hex.EncodeToString(trSum[:]))
	mw.WriteField("unifiedTranscript", sampleTranscript)
	fw, _ := mw.CreateFormFile("blob:deadbeef", "payload.bin")
	fw.Write([]byte("different content"))
	mw.Close()

	resp := postIngest(t, tsrv.URL, token, &buf, mw.FormDataContentType())
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
	// 未落任何文件
	if _, err := os.Stat(filepath.Join(s.BlobDir, "blobs", "deadbeef")); !os.IsNotExist(err) {
		t.Fatalf("blob deadbeef should not exist, err=%v", err)
	}
}

// source=zcode 的会话可入库；可见性走同一个 ACL 谓词：
// 上传者自己与 admin 可见，未被授权的其他成员不可见。
func TestIngestAcceptsZcodeSource(t *testing.T) {
	s, tsrv := newTestServer(t)
	admin := mustCreateUser(t, s, "bob") // 库里的首个用户自动成为 admin
	alice := mustCreateUser(t, s, "alice")
	carol := mustCreateUser(t, s, "carol")
	adminToken := loginAs(t, tsrv, admin)
	aliceToken := loginAs(t, tsrv, alice)
	carolToken := loginAs(t, tsrv, carol)

	tr := strings.Replace(sampleTranscript, `"source":"codex"`, `"source":"zcode"`, 1)
	body, ctype := ingestBody(t, tr, "")
	resp := postIngest(t, tsrv.URL, aliceToken, body, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("ingest zcode: status %q", out.Status)
	}

	status, body2, _ := authedDo(t, tsrv, "GET", aliceToken, "/api/transcripts")
	if status != 200 || !strings.Contains(string(body2), `"source":"zcode"`) {
		t.Fatalf("owner cannot see own zcode session: %d %s", status, body2)
	}
	status, body3, _ := authedDo(t, tsrv, "GET", carolToken, "/api/transcripts")
	if status != 200 || strings.Contains(string(body3), `"source":"zcode"`) {
		t.Fatalf("unauthorized member sees zcode session: %d %s", status, body3)
	}
	status, body4, _ := authedDo(t, tsrv, "GET", adminToken, "/api/transcripts")
	if status != 200 || !strings.Contains(string(body4), `"source":"zcode"`) {
		t.Fatalf("admin cannot see zcode session: %d %s", status, body4)
	}
}

func mustMillis(t *testing.T, s string) int64 {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts.UnixMilli()
}

// 会话的开始/最后活动必须来自内容时间，而不是入库时刻；重传同样的内容
// （unchanged）也要把历史行的时间修正过来。
func TestIngestUsesTranscriptTimes(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	raw := `{"v":1,"id":"sess-times","source":"codex","timestamp":"2026-11-19T10:30:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x",
	"tokenUsage":{},"messages":[
		{"type":"user","text":"hi","timestamp":"2026-11-19T10:00:00Z"},
		{"type":"agent","text":"ok","timestamp":"2026-11-19T10:20:00Z"}]}`

	body, ctype := ingestBody(t, raw, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	if resp.StatusCode != 200 {
		t.Fatalf("ingest status %d", resp.StatusCode)
	}
	resp.Body.Close()

	wantStart, wantLast := mustMillis(t, "2026-11-19T10:00:00Z"), mustMillis(t, "2026-11-19T10:30:00Z")
	var gotStart, gotLast int64
	if err := s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE transcript_id='sess-times'`).
		Scan(&gotStart, &gotLast); err != nil {
		t.Fatal(err)
	}
	if gotStart != wantStart || gotLast != wantLast {
		t.Fatalf("times = %d..%d, want %d..%d", gotStart, gotLast, wantStart, wantLast)
	}
	var repoActivity int64
	if err := s.DB.QueryRow(`SELECT last_activity FROM repos WHERE repo='github.com/o/r'`).
		Scan(&repoActivity); err != nil {
		t.Fatal(err)
	}
	if repoActivity != wantLast {
		t.Fatalf("repo last_activity = %d, want %d", repoActivity, wantLast)
	}

	// 模拟历史行：时间被写成入库时刻。unchanged 重传应把它收敛回内容时间。
	legacy := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`UPDATE transcripts SET created_at=?, updated_at=? WHERE transcript_id='sess-times'`,
		legacy, legacy); err != nil {
		t.Fatal(err)
	}
	body2, ctype2 := ingestBody(t, raw, "")
	resp2 := postIngest(t, tsrv.URL, token, body2, ctype2)
	var out struct {
		Status string `json:"status"`
	}
	json.NewDecoder(resp2.Body).Decode(&out)
	resp2.Body.Close()
	if out.Status != "unchanged" {
		t.Fatalf("second ingest: %q", out.Status)
	}
	if err := s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE transcript_id='sess-times'`).
		Scan(&gotStart, &gotLast); err != nil {
		t.Fatal(err)
	}
	if gotStart != wantStart || gotLast != wantLast {
		t.Fatalf("after unchanged: times = %d..%d, want %d..%d", gotStart, gotLast, wantStart, wantLast)
	}

	// 内容增长（updated）：开始保持最早消息，最后活动前移。
	rawUpdated := `{"v":1,"id":"sess-times","source":"codex","timestamp":"2026-11-19T10:40:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x",
	"tokenUsage":{},"messages":[
		{"type":"user","text":"hi","timestamp":"2026-11-19T10:00:00Z"},
		{"type":"agent","text":"ok","timestamp":"2026-11-19T10:20:00Z"},
		{"type":"agent","text":"more","timestamp":"2026-11-19T10:40:00Z"}]}`
	body3, ctype3 := ingestBody(t, rawUpdated, "")
	resp3 := postIngest(t, tsrv.URL, token, body3, ctype3)
	json.NewDecoder(resp3.Body).Decode(&out)
	resp3.Body.Close()
	if out.Status != "updated" {
		t.Fatalf("third ingest: %q", out.Status)
	}
	if err := s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE transcript_id='sess-times'`).
		Scan(&gotStart, &gotLast); err != nil {
		t.Fatal(err)
	}
	if gotStart != wantStart || gotLast != mustMillis(t, "2026-11-19T10:40:00Z") {
		t.Fatalf("after updated: times = %d..%d", gotStart, gotLast)
	}
}
