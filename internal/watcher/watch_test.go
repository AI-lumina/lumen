package watcher

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)

// freeSingletonPort 占一个空闲端口后立刻释放，返回端口号：测试用它换掉真实的
// 49731，绝不碰本机在跑的 watcher。
func freeSingletonPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return strconv.Itoa(port)
}

// newCapture 建一份空的采集状态：主循环之外的调用方（测试）直接用它。
func newCapture() *capture {
	return &capture{
		states:     map[string]FileState{},
		deniedSeen: map[string]bool{},
		failures:   failureMemory{},
	}
}

// 停止请求：watcher 跑起来后写状态目录里的 watch.stop，看门狗应在几百毫秒内让它
// 退出（不必等 10s 的主循环间隔），退出时文件被清掉。
func TestStopRequestExitsRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	for _, d := range []string{"codex", "claude", "zcode"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), Config{
			ServerURL: "http://127.0.0.1:1", // 不会真的联网：目录里没有会话文件
			Token:     "tok",
			CodexDir:  filepath.Join(dir, "codex"),
			ClaudeDir: filepath.Join(dir, "claude"),
			ZcodeDir:  filepath.Join(dir, "zcode"),
			Interval:  time.Hour,
			Quiet:     true,
		})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !Running() {
		if time.Now().After(deadline) {
			t.Fatal("watcher 没有在 5 秒内起来")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := RequestStop(); err != nil {
		t.Fatalf("RequestStop: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run 返回错误：%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("停止请求后 watcher 3 秒内没有退出")
	}
	if Running() {
		t.Fatal("watcher 退出后单例锁端口仍可连")
	}
	if _, err := os.Stat(filepath.Join(dir, stopFileName)); !os.IsNotExist(err) {
		t.Fatalf("停止请求文件应被清掉，stat = %v", err)
	}
}

// 没有 watcher 时 Stop 立即返回 nil（不写文件、不等待）。
func TestStopWithoutWatcher(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	start := time.Now()
	if err := Stop(time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("没有 watcher 时 Stop 不该等待，用了 %s", elapsed)
	}
}

// startIdleWatcher 起一个没有任何会话可采的 watcher（主循环间隔很长），等它的
// 单例锁端口开始应答后返回。stop 在测试结束时兜底取消。
func startIdleWatcher(t *testing.T, dir string, poll time.Duration) <-chan error {
	t.Helper()
	for _, d := range []string{"codex", "claude", "zcode"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			ServerURL: "http://127.0.0.1:1", // 不会真的联网：目录里没有会话文件
			Token:     "tok",
			CodexDir:  filepath.Join(dir, "codex"),
			ClaudeDir: filepath.Join(dir, "claude"),
			ZcodeDir:  filepath.Join(dir, "zcode"),
			Interval:  time.Hour,
			Quiet:     true,
			// 启动探测会连 1 号端口失败而进闸门：把探测间隔压到很小，不影响本测试
			// 关心的停止路径。
			probeBackoffBase: 10 * time.Millisecond,
			probeBackoffCap:  20 * time.Millisecond,
			stopFilePoll:     poll,
		})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !Running() {
		if time.Now().After(deadline) {
			t.Fatal("watcher 没有在 5 秒内起来")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return done
}

func waitExited(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s：Run 返回错误：%v", what, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s：watcher 3 秒内没有退出", what)
	}
}

// 停止口令：往单例锁端口写口令即可让 watcher 立刻退出；而「在不在跑」的探测
// 连接（连上就关）不会把它误停。
func TestStopMagicExitsRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	done := startIdleWatcher(t, dir, time.Hour) // 文件轮询压到不可能触发：只考口令这条路

	for i := 0; i < 5; i++ {
		if !Running() {
			t.Fatal("watcher 应当还在跑")
		}
	}
	select {
	case err := <-done:
		t.Fatalf("探测连接把 watcher 弄停了：%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	// 口令内容不对的连接同样不算。
	conn, err := net.Dial("tcp", SingletonProbeAddr())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"))
	_ = conn.Close()
	select {
	case err := <-done:
		t.Fatalf("一个 HTTP 请求把 watcher 弄停了：%v", err)
	case <-time.After(150 * time.Millisecond):
	}

	if !sendStopMagic() {
		t.Fatal("停止口令没送到")
	}
	waitExited(t, done, "口令停止")
	if Running() {
		t.Fatal("watcher 退出后单例锁端口仍可连")
	}
	if _, err := os.Stat(filepath.Join(dir, stopFileName)); !os.IsNotExist(err) {
		t.Fatalf("口令停止不该留下停止文件，stat = %v", err)
	}
}

// 兜底的停止文件：没有口令（比如调用方是不认端口的旧版本）时它仍然管用，退出
// 后文件被清掉。
func TestStopFileFallbackExitsRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	done := startIdleWatcher(t, dir, 20*time.Millisecond)

	if err := os.WriteFile(filepath.Join(dir, stopFileName), []byte("stop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitExited(t, done, "文件停止")
	if _, err := os.Stat(filepath.Join(dir, stopFileName)); !os.IsNotExist(err) {
		t.Fatalf("停止请求文件应被清掉，stat = %v", err)
	}
}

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
	c := newCapture()
	cfg := Config{
		CodexDir:  filepath.Join(dir, "no-codex"),
		ClaudeDir: filepath.Join(dir, "no-claude"),
		ZcodeDir:  root,
		Quiet:     true,
	}
	res := runPass(context.Background(), cfg, store, c)
	if res.failures != 0 {
		t.Fatalf("failures = %d, want 0 (a source error must not trigger backoff)", res.failures)
	}
	if c.srcErrSeen == "" {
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
	c := newCapture()
	// 可拨的时钟：失败之后文件会按退避等一段时间，测试里把时间往前拨而不是真等。
	now := time.UnixMilli(created + 1000)
	c.now = func() time.Time { return now }
	ctx := context.Background()
	f := DiscoveredFile{Path: dbPath, Source: transcript.SourceZcode, SessionID: "s1",
		State: &FileState{MtimeMs: created + 100, Size: 1}}
	run := func() error { return processFile(ctx, cfg, store, c, f) }
	mustRun := func() {
		t.Helper()
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}

	mustRun() // 第 1 轮 Record
	mustRun() // 第 2 轮 Wait
	if uploads != 0 {
		t.Fatalf("uploaded during debounce: %d", uploads)
	}
	mustRun() // 第 3 轮 Ready → 上传并记指纹
	if uploads != 1 {
		t.Fatalf("uploads = %d, want 1", uploads)
	}
	if !strings.Contains(lastBody, `"source":"zcode"`) || !strings.Contains(lastBody, `"text":"你好"`) {
		t.Errorf("uploaded body = %s", lastBody)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000100:1" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}
	mustRun() // 未变化：SkipUploaded
	if uploads != 1 {
		t.Fatalf("unchanged session re-uploaded: %d", uploads)
	}

	// 会话有新内容（time_updated 变化）→ Reset → Wait → 重新上传
	f.State = &FileState{MtimeMs: created + 500, Size: 2}
	mustRun()
	mustRun()
	if uploads != 1 {
		t.Fatalf("uploaded before stable: %d", uploads)
	}
	mustRun()
	if uploads != 2 {
		t.Fatalf("uploads = %d, want 2 after update", uploads)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000500:2" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}

	// 上传失败 → 不记指纹；同一个内容进入退避，不再每轮从头转换重传。
	f.State = &FileState{MtimeMs: created + 900, Size: 3}
	mustRun() // Reset
	mustRun() // Wait
	failFirst := true
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failFirst {
			failFirst = false // 仅直接调用的那轮失败（500）；恢复轮成功
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		uploads++
		_, _ = w.Write([]byte(`{"id":"z2","status":"updated"}`))
	})
	if err := run(); err == nil {
		t.Fatal("upload 500 must surface as an error (round stays failed, no fingerprint)")
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000500:2" {
		t.Fatalf("fingerprint after failed upload = %q, %v; want unchanged", fp, err)
	}
	mustRun() // 退避期内：跳过，服务已恢复也不立刻重试
	if uploads != 2 {
		t.Fatalf("uploaded while the file was backing off: %d", uploads)
	}
	now = now.Add(transientBackoffBase + time.Minute) // 退避到期
	mustRun()                                         // 服务恢复 → Ready → 上传成功
	if uploads != 3 {
		t.Fatalf("uploads = %d, want 3 after recovery", uploads)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000900:3" {
		t.Fatalf("fingerprint = %q, %v; want 1795600000900:3", fp, err)
	}
}

// 一次失败的成因分类：HTTP 状态、连接层失败、超时、退出中的取消，各归各位。
func TestClassifyFailure(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want failureKind
	}{
		{"nil", nil, transient},
		{"ingest 500", &statusError{label: "ingest", code: 500}, transient},
		{"ingest 503", &statusError{label: "ingest", code: 503}, transient},
		{"ingest 429", &statusError{label: "ingest", code: 429}, transient},
		{"ingest 401", &statusError{label: "ingest", code: 401}, transient},
		{"ingest 403", &statusError{label: "ingest", code: 403}, transient},
		{"ingest 413 too large", &statusError{label: "ingest", code: 413}, permanent},
		{"commit-track 404", &statusError{label: "commit-track abc", code: 404}, permanent},
		{"wrapped 400", fmt.Errorf("x: %w", &statusError{label: "ingest", code: 400}), permanent},
		{"canceled", fmt.Errorf("upload: %w", context.Canceled), transient},
		{"read error", errors.New("read: sharing violation"), transient},
	}
	for _, tc := range cases {
		if got := classifyFailure(tc.err); got != tc.want {
			t.Errorf("%s: kind = %d, want %d", tc.name, got, tc.want)
		}
	}

	// 连不上：拿一个刚释放的端口，连接被拒。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, derr := http.DefaultClient.Post("http://"+addr+"/api/ingest", "application/octet-stream", strings.NewReader("x"))
	if derr == nil {
		t.Fatal("expected a dial error")
	}
	if got := classifyFailure(derr); got != unreachable {
		t.Errorf("connection refused: kind = %d, want unreachable (%v)", got, derr)
	}

	// 连上了但没等到回应：只算单个文件的一时性失败。
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	tctx, tcancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer tcancel()
	req, _ := http.NewRequestWithContext(tctx, http.MethodGet, slow.URL, nil)
	_, terr := http.DefaultClient.Do(req)
	if terr == nil {
		t.Fatal("expected a timeout error")
	}
	if got := classifyFailure(terr); got != transient {
		t.Errorf("timeout: kind = %d, want transient (%v)", got, terr)
	}
}

// 服务端返回 4xx（内容性的必然失败）：同样的内容不再重试，文件变了才重新上传。
// 原先这种会话每一轮都会把整个会话重传一遍再被拒。
func TestProcessFilePermanentFailureHeldUntilFileChanges(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	root, dbPath := zcodetest.NewDB(t)
	const created = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", "", created, created+100, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", created+50, `{"role":"user"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", created+50, `{"type":"text","text":"你好"}`)

	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusRequestEntityTooLarge) // 413
	}))
	defer srv.Close()

	store := openTestStore(t)
	cfg := Config{ServerURL: srv.URL, Token: "tok", ZcodeDir: root, Quiet: true}
	c := newCapture()
	now := time.UnixMilli(created + 1000)
	c.now = func() time.Time { return now }
	f := DiscoveredFile{Path: dbPath, Source: transcript.SourceZcode, SessionID: "s1",
		State: &FileState{MtimeMs: created + 100, Size: 1}}

	for i := 0; i < 3; i++ { // Record → Wait → Ready（被拒）
		err := processFile(context.Background(), cfg, store, c, f)
		if (err != nil) != (i == 2) {
			t.Fatalf("round %d: err = %v", i+1, err)
		}
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}

	// 时间过去很久、跑了很多轮：内容没变，一次都不该再碰（静默跳过，不报错）。
	for i := 0; i < 5; i++ {
		now = now.Add(time.Hour)
		if err := processFile(context.Background(), cfg, store, c, f); err != nil {
			t.Fatalf("held round %d must be a silent skip, got %v", i+1, err)
		}
	}
	if attempts != 1 {
		t.Fatalf("unchanged content was retried: attempts = %d, want 1", attempts)
	}

	// 文件变了（会话有新内容）→ 立刻重新尝试（再次被拒是服务端的事）。
	f.State = &FileState{MtimeMs: created + 900, Size: 2}
	for i := 0; i < 3; i++ { // Reset → Wait → Ready
		err := processFile(context.Background(), cfg, store, c, f)
		if (err != nil) != (i == 2) {
			t.Fatalf("after change, round %d: err = %v", i+1, err)
		}
	}
	if attempts != 2 {
		t.Fatalf("attempts after the file changed = %d, want 2", attempts)
	}
}

// 服务端连不上：本轮在第一个失败处中止，后面的文件不再白转换一遍。
func TestRunPassAbortsWhenServerUnreachable(t *testing.T) {
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, "claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 一个能转换的会话（会走到上传并在连接那步失败）。
	writeClaudeSession(t, claudeDir, "aaa.jsonl", `{"uuid":"u1","type":"user","timestamp":"2026-11-19T10:00:00Z","message":{"role":"user","content":"hi"}}`)
	// 第二个会话的内容是坏的：被处理就一定报转换失败。
	writeClaudeSession(t, claudeDir, "bbb.jsonl", `not json at all`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // 端口随即释放：连上去只会被拒

	logs := captureLogs(t)
	store := openTestStore(t)
	cfg := Config{
		ServerURL: "http://" + addr, Token: "tok", Quiet: true,
		CodexDir: filepath.Join(dir, "no-codex"), ClaudeDir: claudeDir, ZcodeDir: filepath.Join(dir, "no-zcode"),
	}
	c := newCapture()
	for i := 0; i < 3; i++ { // Record → Wait → Ready
		res := runPass(context.Background(), cfg, store, c)
		if i < 2 && res.failures != 0 {
			t.Fatalf("round %d: unexpected failures %d", i+1, res.failures)
		}
		if i == 2 {
			if res.unreachable == nil {
				t.Fatal("round 3: want the round to abort as unreachable")
			}
			if res.failures != 1 {
				t.Fatalf("round 3: failures = %d, want 1 (only the first file attempted)", res.failures)
			}
		}
	}
	if out := logs(); strings.Contains(out, "bbb.jsonl") || strings.Contains(out, "convert") {
		t.Fatalf("the second file was processed after the server turned out unreachable:\n%s", out)
	}
}

// captureLogs 接管 log 包的输出，返回读取已捕获内容的函数（测试结束自动恢复）。
func captureLogs(t *testing.T) func() string {
	t.Helper()
	var buf bytes.Buffer
	out := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(out) })
	return buf.String
}

// writeClaudeSession 在 <dir>/projects/<proj>/ 下写一个 Claude Code 会话文件。
func writeClaudeSession(t *testing.T, claudeDir, name, body string) string {
	t.Helper()
	proj := filepath.Join(claudeDir, "projects", "p")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// 闸门的退避节奏：从起点翻倍，到封顶就不再变长（移位再多也不会溢出成负数）。
func TestServerGateBackoff(t *testing.T) {
	var g serverGate
	now := time.Unix(1_800_000_000, 0)
	if g.engaged() {
		t.Fatal("a fresh gate must be open")
	}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute, 2 * time.Minute}
	for i, w := range want {
		if got := g.failed(now, 0, 0); got != w {
			t.Fatalf("failure #%d: wait = %s, want %s", i+1, got, w)
		}
		if !g.engaged() {
			t.Fatalf("failure #%d: the gate must be closed until a probe succeeds", i+1)
		}
	}
	last := time.Duration(0)
	for i := 0; i < 100; i++ {
		last = g.failed(now, time.Second, time.Minute)
		if last <= 0 || last > time.Minute {
			t.Fatalf("deep streak #%d: wait = %s, want it capped at 1m", i+1, last)
		}
	}
	if last != time.Minute {
		t.Fatalf("deep streak: wait = %s, want the cap", last)
	}
	g.recovered()
	if g.engaged() || g.streak != 0 {
		t.Fatal("recovered() must open the gate")
	}
}

// 闸门关着时：服务端还连不上就继续等、不采集；连上了就清空停机期间的失败记录
// 并恢复采集。
func TestCaptureTurnGate(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // 服务端还没起

	cfg := Config{
		ServerURL: "http://" + addr, Token: "tok", Quiet: true,
		CodexDir: t.TempDir(), ClaudeDir: t.TempDir(), ZcodeDir: t.TempDir(),
	}
	store := openTestStore(t)
	c := newCapture()
	c.failures.record("codex:x", "1:1", transient, time.Now(), 0)
	var gate serverGate
	gate.failed(time.Now().Add(-time.Hour), 0, 0) // 上次的等待早已到期：该探测了
	logs := captureLogs(t)

	if wait := captureTurn(context.Background(), &cfg, store, c, &gate, 1); wait <= 0 {
		t.Fatalf("server still down: want another wait, got %s", wait)
	}
	if !gate.engaged() {
		t.Fatal("server still down: the gate must stay closed")
	}
	if _, held := c.failures["codex:x"]; !held {
		t.Fatal("failures must be kept while the server is still down")
	}

	// 服务端起来了：探测拿到回应（哪怕是 401）就算可达。
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("cannot rebind the port: %v", err)
	}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	if wait := captureTurn(context.Background(), &cfg, store, c, &gate, 2); wait != 0 {
		t.Fatalf("server back: want a normal round, got wait %s", wait)
	}
	if gate.engaged() {
		t.Fatal("server back: the gate must be open")
	}
	if _, held := c.failures["codex:x"]; held {
		t.Fatal("failures from the outage must be dropped once the server is back")
	}
	if out := logs(); !strings.Contains(out, "server reachable again") {
		t.Fatalf("missing the resume log line:\n%s", out)
	}
}

// 端到端：启动时服务端就不在 → 一个会话都不白转换；服务端起来之后在探测间隔内
// 续上采集并把会话传上去。
func TestRunWaitsForServerThenCaptures(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(dir, "state"))
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	claudeDir := filepath.Join(dir, "claude")
	writeClaudeSession(t, claudeDir, "aaa.jsonl",
		`{"uuid":"u1","type":"user","timestamp":"2026-11-19T10:00:00Z","message":{"role":"user","content":"hi"}}`)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // 服务端还没起：连上去只会被拒

	uploaded := make(chan struct{}, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ingest", func(w http.ResponseWriter, r *http.Request) {
		select {
		case uploaded <- struct{}{}:
		default:
		}
		_, _ = w.Write([]byte(`{"id":"a1","status":"created"}`))
	})
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized) // 探测只看有没有回应
	})

	logs := captureLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			ServerURL: "http://" + addr, Token: "tok", Quiet: true,
			CodexDir: filepath.Join(dir, "no-codex"), ClaudeDir: claudeDir, ZcodeDir: filepath.Join(dir, "no-zcode"),
			Interval: 30 * time.Millisecond,
			// 测试用的小步退避：20ms → 40ms → 80ms 封顶。
			probeBackoffBase: 20 * time.Millisecond,
			probeBackoffCap:  80 * time.Millisecond,
		})
	}()

	// 启动探测发现连不上：进了闸门（此后只探测，不碰会话文件）。
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs(), "is unreachable") {
		if time.Now().After(deadline) {
			t.Fatalf("watcher did not notice the server is down:\n%s", logs())
		}
		select {
		case <-uploaded:
			t.Fatal("a session was uploaded before the server existed")
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 服务端起来了：应当在几次探测之内续上，三轮去抖之后传上去。
	srv := &http.Server{Handler: mux}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("cannot rebind the port: %v", err)
	}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	select {
	case <-uploaded:
	case <-time.After(10 * time.Second):
		t.Fatalf("capture did not resume after the server came up:\n%s", logs())
	}
	if out := logs(); !strings.Contains(out, "server reachable again") {
		t.Fatalf("missing the resume log line:\n%s", out)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not exit on cancel")
	}
}
