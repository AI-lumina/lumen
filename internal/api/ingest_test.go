package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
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
