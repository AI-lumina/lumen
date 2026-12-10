package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

func TestFetchTranscript(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/transcripts/row-1" {
			t.Errorf("请求路径 = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"id":"row-1","source":"codex","sha256":"abc","username":"alice","cwd":"~\\work",` +
			`"transcript":{"v":1,"id":"orig","source":"codex","timestamp":"2026-12-10T03:00:00Z",` +
			`"messages":[{"type":"user","text":"你好"}]}}`))
	}))
	defer srv.Close()

	d, err := FetchTranscript(context.Background(), srv.URL, "tok-1", "row-1")
	if err != nil {
		t.Fatalf("FetchTranscript: %v", err)
	}
	if d.ID != "row-1" || d.Source != "codex" || d.Sha256 != "abc" || d.Username != "alice" {
		t.Fatalf("行字段 = %+v", d)
	}
	if d.Cwd == nil || *d.Cwd != `~\work` {
		t.Fatalf("Cwd = %v", d.Cwd)
	}
	if d.Transcript.Source != transcript.SourceCodex || len(d.Transcript.Messages) != 1 || d.Transcript.Messages[0].Text != "你好" {
		t.Fatalf("Transcript = %+v", d.Transcript)
	}
}

func TestFetchTranscriptErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/transcripts/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		case "/api/transcripts/garbage":
			_, _ = w.Write([]byte("<html>not json</html>"))
		}
	}))
	defer srv.Close()

	_, err := FetchTranscript(context.Background(), srv.URL, "tok", "missing")
	status, code, ok := APIErrorStatus(err)
	if !ok || status != http.StatusNotFound || code != "not_found" {
		t.Fatalf("404 应还原成服务端的状态码与错误码，得到 %v", err)
	}
	if _, err := FetchTranscript(context.Background(), srv.URL, "tok", "garbage"); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("非 JSON 应答应报解码错误，得到 %v", err)
	}
	if _, err := FetchTranscript(context.Background(), "http://127.0.0.1:1", "tok", "row-1"); err == nil {
		t.Fatal("连不上服务器应报错")
	}
}
