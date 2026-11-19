package watcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lumen/internal/transcript"
)

// commit-track 的 transcript_id 必须与上传体（/api/ingest）里的会话 id 一致：
// 服务端按它回链 transcript 行。文件名推断的 f.SessionID 在 codex 无
// session_meta 时与 converter 兜底 id（codex-<ts>）不一致 → 永久 404 重试。
// 用 session_meta.id 与文件名 UUID 制造分歧，断言上报用的是 tr.ID。
func TestProcessReadyCommitTrackUsesTranscriptID(t *testing.T) {
	var gotCommitTrackID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ingest":
			_, _ = w.Write([]byte(`{"id":"db1","status":"created"}`))
		case "/api/commit-track":
			var in map[string]string
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Errorf("decode commit-track: %v", err)
			}
			gotCommitTrackID = in["transcript_id"]
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	file := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-meta-1","cwd":"C:/work/repo","git":{"branch":"main"}}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`,
		`{"timestamp":"2026-11-19T10:00:02Z","type":"response_item","payload":{"type":"function_call","call_id":"c1","arguments":"{\"cmd\":\"git commit -m 'feat: x'\"}"}}`,
		`{"timestamp":"2026-11-19T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"[main abc1234] feat: x\n 1 file changed"}}`,
	})

	store := openTestStore(t)
	cfg := Config{ServerURL: srv.URL, Token: "tok", Quiet: true}
	f := DiscoveredFile{
		Path:      file,
		Source:    transcript.SourceCodex,
		SessionID: "0199aaaa-bbbb-cccc-dddd-eeeeffff0000", // 文件名推断，与 session_meta.id 不同
		Cwd:       "C:/work/repo",
	}

	if err := processReady(context.Background(), cfg, store, f); err != nil {
		t.Fatal(err)
	}
	if gotCommitTrackID != "sess-meta-1" {
		t.Fatalf("commit-track transcript_id = %q, want %q (tr.ID, uploaded session id)", gotCommitTrackID, "sess-meta-1")
	}
}
