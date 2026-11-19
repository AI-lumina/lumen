package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestCommitTrack(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")
	body, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	var ing struct {
		ID string `json:"id"`
	}
	json.NewDecoder(resp.Body).Decode(&ing)
	resp.Body.Close()
	if ing.ID == "" {
		t.Fatal("ingest did not return id")
	}

	// transcript_id 用上传者的 transcript_id（sess-1）
	cb, _ := json.Marshal(map[string]any{
		"transcript_id": "sess-1", "repo_path": "~/x", "timestamp": "2026-11-19T10:00:00Z",
		"commit_sha": "abc1234", "commit_title": "feat: x", "branch": "main"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/commit-track", bytes.NewReader(cb))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	cr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer cr.Body.Close()
	if cr.StatusCode != 200 {
		t.Fatalf("want 200 got %d", cr.StatusCode)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	json.NewDecoder(cr.Body).Decode(&out)
	if !out.OK {
		t.Fatal("expected ok:true")
	}
}

func TestCommitTrackUnknownTranscript(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")
	cb, _ := json.Marshal(map[string]any{
		"transcript_id": "nope", "repo_path": "~/x", "timestamp": "2026-11-19T10:00:00Z"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/commit-track", bytes.NewReader(cb))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	cr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer cr.Body.Close()
	if cr.StatusCode != 404 {
		t.Fatalf("want 404 got %d", cr.StatusCode)
	}
}
