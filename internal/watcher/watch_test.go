package watcher

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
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

// codex 与 claude 都显式配置时，zcode 目录仍要补默认值（原实现在这种情况下提前返回）。
func TestFillHomeDirsFillsZcodeIndependently(t *testing.T) {
	cfg := Config{CodexDir: "c", ClaudeDir: "l"}
	if err := fillHomeDirs(&cfg); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if want := filepath.Join(home, ".zcode"); cfg.ZcodeDir != want {
		t.Fatalf("ZcodeDir = %q, want %q", cfg.ZcodeDir, want)
	}
}

// 来源级错误不计入失败数：ZCode 库不可用时 watcher 不能进入退避，
// 否则 codex / claude 的采集会跟着变慢。
func TestRunPassSourceErrorIsNotAFailure(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "zcode")
	if err := os.MkdirAll(filepath.Join(root, "cli", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", zcode.DBPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`CREATE TABLE something (x text)`); err != nil {
		t.Fatal(err)
	}
	other.Close()

	store := openTestStore(t)
	cfg := Config{
		CodexDir:  filepath.Join(dir, "no-codex"),
		ClaudeDir: filepath.Join(dir, "no-claude"),
		ZcodeDir:  root,
		Quiet:     true,
	}
	seen := ""
	failures := runPass(context.Background(), cfg, store, map[string]FileState{}, map[string]bool{}, &seen)
	if failures != 0 {
		t.Fatalf("failures = %d, want 0 (a source error must not trigger backoff)", failures)
	}
	if seen == "" {
		t.Fatal("source error was not recorded for dedup")
	}
}

// 过渡守卫（Task 11 移除）：zcode 条目到达 Ready 时直接记指纹跳过，
// 不进上传管线——convert 尚无 zcode 分支，条目级失败会把 watcher 拖进退避。
func TestProcessFileZcodeGuardSkipsWithoutFailing(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	const base = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, base, base+2000, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", base+10, `{"role":"user"}`)

	store := openTestStore(t)
	cfg := Config{ZcodeDir: root, Quiet: true} // 无 ServerURL：守卫在上传之前返回
	f := DiscoveredFile{
		Path:      zcode.DBPath(root),
		Source:    transcript.SourceZcode,
		SessionID: "s1",
		Cwd:       `C:\work\repo`,
		State:     &FileState{MtimeMs: base + 2000, Size: 1},
	}
	states := map[string]FileState{}

	// Record → Wait → Ready：三轮都不能报错（报错会计入 failStreak 触发退避）
	for round := 0; round < 3; round++ {
		if err := processFile(context.Background(), cfg, store, states, f, map[string]bool{}); err != nil {
			t.Fatalf("round %d: err = %v, want nil (guard must not fail the entry)", round+1, err)
		}
	}
	fp, err := store.GetFingerprint("zcode:s1")
	if err != nil {
		t.Fatal(err)
	}
	if want := Fingerprint(FileState{MtimeMs: base + 2000, Size: 1}); fp != want {
		t.Fatalf("fingerprint = %q, want %q", fp, want)
	}
}
