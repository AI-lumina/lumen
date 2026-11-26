package watcher

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// zcode 会话走同一套去抖状态机：指纹来自会话行（经 DiscoveredFile.State 带入），
// 持久化键为 "zcode:<会话id>"；会话更新后重新上传。
// （取代 Task 10 的过渡守卫测试：守卫已移除，zcode 走完整上传管线。）
func TestProcessFileZcodeDebounceAndUpload(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	root, dbPath := zcodetest.NewDB(t)
	const created = int64(1_795_600_000_000)
	// Cwd 留空：不触碰 allow/deny 设置，也不依赖文件系统上的 git 仓库
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", "", created, created+100, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", created+50, `{"role":"user"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", created+50, `{"type":"text","text":"你好"}`)

	var uploads int
	var lastBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ingest" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		lastBody = r.FormValue("unifiedTranscript")
		uploads++
		_, _ = w.Write([]byte(`{"id":"z1","status":"created"}`))
	}))
	defer srv.Close()

	store := openTestStore(t)
	cfg := Config{ServerURL: srv.URL, Token: "tok", ZcodeDir: root, Quiet: true}
	states := map[string]FileState{}
	denied := map[string]bool{}
	ctx := context.Background()
	f := DiscoveredFile{Path: dbPath, Source: transcript.SourceZcode, SessionID: "s1",
		State: &FileState{MtimeMs: created + 100, Size: 1}}
	run := func() {
		t.Helper()
		if err := processFile(ctx, cfg, store, states, f, denied); err != nil {
			t.Fatal(err)
		}
	}

	run() // 第 1 轮 Record
	run() // 第 2 轮 Wait
	if uploads != 0 {
		t.Fatalf("uploaded during debounce: %d", uploads)
	}
	run() // 第 3 轮 Ready → 上传并记指纹
	if uploads != 1 {
		t.Fatalf("uploads = %d, want 1", uploads)
	}
	if !strings.Contains(lastBody, `"source":"zcode"`) || !strings.Contains(lastBody, `"text":"你好"`) {
		t.Errorf("uploaded body = %s", lastBody)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000100:1" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}
	run() // 未变化：SkipUploaded
	if uploads != 1 {
		t.Fatalf("unchanged session re-uploaded: %d", uploads)
	}

	// 会话有新内容（time_updated 变化）→ Reset → Wait → 重新上传
	f.State = &FileState{MtimeMs: created + 500, Size: 2}
	run()
	run()
	if uploads != 1 {
		t.Fatalf("uploaded before stable: %d", uploads)
	}
	run()
	if uploads != 2 {
		t.Fatalf("uploads = %d, want 2 after update", uploads)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000500:2" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}

	// 上传失败 → 不记指纹，下轮重试；恢复后成功。
	f.State = &FileState{MtimeMs: created + 900, Size: 3}
	run() // Reset
	run() // Wait
	failing := int64(0)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failing++
		if failing < 2 { // 仅第 1 次调用（下面的直调）返回 500；随后的恢复轮返回成功
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		uploads++
		_, _ = w.Write([]byte(`{"id":"z2","status":"updated"}`))
	})
	if err := processFile(ctx, cfg, store, states, f, denied); err == nil {
		t.Fatal("upload 500 must surface as an error (round stays failed, no fingerprint)")
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000500:2" {
		t.Fatalf("fingerprint after failed upload = %q, %v; want unchanged", fp, err)
	}
	run() // 服务恢复 → Ready → 上传成功
	if uploads != 3 {
		t.Fatalf("uploads = %d, want 3 after recovery", uploads)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000900:3" {
		t.Fatalf("fingerprint = %q, %v; want 1795600000900:3", fp, err)
	}
}
