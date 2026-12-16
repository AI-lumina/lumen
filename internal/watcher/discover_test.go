package watcher

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)

// 造两家假目录验证 Codex 的线程模型与 mtime 倒序。
// <dir>/codex/sessions/2026/11/19/ 下有：线程 A 的两个 rollout 段（段一按
// session_meta 时间在前、mtime 却更晚——段的顺序不能看 mtime）、线程 B 的一个 .zst
// 归档（文件名里的 uuid 与 session_meta.id 无关）、三种写法的 subagent 线程（mtime
// 最新，若没被跳过会排在最前）；<dir>/claude/projects/P/s.jsonl 是 Claude 会话。
func TestDiscoverFindsFiles(t *testing.T) {
	resetCodexMetaCache(t)
	dir := t.TempDir()
	codexDir := filepath.Join(dir, "codex")
	claudeDir := filepath.Join(dir, "claude")

	sessDir := filepath.Join(codexDir, "sessions", "2026", "11", "19")
	projDir := filepath.Join(claudeDir, "projects", "P")
	for _, d := range []string{sessDir, projDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const (
		threadA  = "7f9d3a2b-1c2d-3e4f-5a6b-7c8d9e0f1a2b"
		threadB  = "8a9b0c1d-2e3f-4a5b-8c7d-9e0f1a2b3c4d" // testdata 归档里的 session_meta.id
		subJSONL = "0f1e2d3c-4b5a-4968-8777-66554433a2b1"
		subFlag  = "11111111-2222-3333-4444-555555555555"
	)
	metaA := func(ts string) string {
		return `{"timestamp":"` + ts + `","type":"session_meta","payload":{"id":"` + threadA + `","cwd":"C:/work/repo","source":"vscode"}}` + "\n"
	}

	seg1 := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T09-30-00-"+threadA+".jsonl"), metaA("2026-11-19T09:30:00Z"))
	seg2 := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T10-30-00-"+threadA+"_01a1aaaa-0000-7000-8000-000000000001.jsonl"), metaA("2026-11-19T10:30:00Z"))
	topZst := readFixture(t, "codex-top.jsonl.zst")
	archive := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T08-00-00-deadbeef-0000-0000-0000-000000000000.jsonl.zst"), string(topZst))

	// subagent 的三种写法：source 是对象、thread_source 标记、归档里的 subagent。
	sub1 := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T11-00-00-"+subJSONL+".jsonl"),
		`{"timestamp":"2026-11-19T11:00:00Z","type":"session_meta","payload":{"id":"`+subJSONL+`","session_id":"`+threadA+`","cwd":"C:/work/repo","source":{"subagent":{"thread_spawn":{"parent_thread_id":"`+threadA+`","depth":1}}}}}`+"\n")
	sub2 := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T11-10-00-"+subFlag+".jsonl"),
		`{"timestamp":"2026-11-19T11:10:00Z","type":"session_meta","payload":{"id":"`+subFlag+`","cwd":"C:/work/repo","source":"vscode","thread_source":"subagent"}}`+"\n")
	sub3 := writeTestFile(t, filepath.Join(sessDir, "rollout-2026-11-19T11-20-00-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl.zst"),
		string(readFixture(t, "codex-subagent.jsonl.zst")))

	claudeBody := `{"uuid":"a","type":"user","cwd":"C:/work/repo","message":{"role":"user","content":"hi"}}` + "\n"
	claudePath := writeTestFile(t, filepath.Join(projDir, "s.jsonl"), claudeBody)

	// 固定 mtime：claude 最新，其后 A（取两段的最大值）、B；subagent 比谁都新。
	base := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	setMtime(t, seg1, base.Add(100*time.Minute))
	setMtime(t, seg2, base.Add(90*time.Minute))
	setMtime(t, archive, base.Add(80*time.Minute))
	setMtime(t, claudePath, base.Add(2*time.Hour))
	setMtime(t, sub1, base.Add(3*time.Hour))
	setMtime(t, sub2, base.Add(3*time.Hour+10*time.Minute))
	setMtime(t, sub3, base.Add(3*time.Hour+20*time.Minute))

	files, err := Discover(DiscoverConfig{CodexDir: codexDir, ClaudeDir: claudeDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("found %d entries, want 3 (claude + 线程 A + 线程 B；subagent 不算): %+v", len(files), files)
	}

	// mtime 倒序：claude 最新在前
	first := files[0]
	if first.Source != transcript.SourceClaudeCode || first.Path != claudePath {
		t.Fatalf("first = %+v, want claude %s", first, claudePath)
	}
	if first.SessionID != "s" || first.Cwd != "C:/work/repo" {
		t.Fatalf("claude = %+v", first)
	}
	if first.State != nil || first.Segments != nil || first.Key() != claudePath {
		t.Fatalf("claude should stay a plain file entry: %+v", first)
	}

	// 线程 A：两段合成一个条目。段顺序按 session_meta 时间（Path 是较早的段一，
	// 尽管 mtime 是段二更早）；指纹状态覆盖两段。
	a := files[1]
	if a.Source != transcript.SourceCodex || a.SessionID != threadA || a.Cwd != "C:/work/repo" {
		t.Fatalf("thread A = %+v", a)
	}
	if a.Path != seg1 || len(a.Segments) != 2 || a.Segments[0] != seg1 || a.Segments[1] != seg2 {
		t.Fatalf("thread A segments = %+v, path = %q; want [%s %s]", a.Segments, a.Path, seg1, seg2)
	}
	wantState := FileState{
		MtimeMs: base.Add(100 * time.Minute).UnixMilli(),
		Size:    int64(len(metaA("2026-11-19T09:30:00Z")) + len(metaA("2026-11-19T10:30:00Z"))),
	}
	if a.State == nil || *a.State != wantState {
		t.Fatalf("thread A state = %+v, want %+v (各段 mtime 最大值 + 体积之和)", a.State, wantState)
	}
	if got := a.Key(); got != "codex:"+threadA {
		t.Errorf("thread A key = %q", got)
	}
	if got := a.Label(); got != filepath.Base(seg1)+" (+1 segments)" {
		t.Errorf("thread A label = %q", got)
	}

	// 线程 B：.zst 归档也能发现；id / cwd 取自解压后的 session_meta，不看文件名。
	b := files[2]
	if b.Source != transcript.SourceCodex || b.Path != archive || b.SessionID != threadB || b.Cwd != "C:/work/archive" {
		t.Fatalf("thread B = %+v", b)
	}
	if b.Segments != nil {
		t.Errorf("single-segment thread should not set Segments: %+v", b.Segments)
	}
	if b.State == nil || b.State.MtimeMs != base.Add(80*time.Minute).UnixMilli() || b.State.Size != int64(len(topZst)) {
		t.Errorf("thread B state = %+v", b.State)
	}
	if got := b.Key(); got != "codex:"+threadB {
		t.Errorf("thread B key = %q", got)
	}
	if got := b.Label(); got != filepath.Base(archive) {
		t.Errorf("thread B label = %q", got)
	}
}

// Limit 按「线程」而不是按 rollout 文件截断：3 个线程各 2 段，Limit 2 → 最近活动的
// 2 个线程（6 个文件里出 2 个条目）；All（backfill）不截断。
func TestDiscoverCodexLimitCountsThreads(t *testing.T) {
	resetCodexMetaCache(t)
	codexDir := filepath.Join(t.TempDir(), "codex")
	sessDir := filepath.Join(codexDir, "sessions", "2026", "12", "01")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("0000000%d-0000-7000-8000-000000000000", i)
		meta := `{"timestamp":"2026-12-01T00:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"C:/p"}}` + "\n"
		p1 := writeTestFile(t, filepath.Join(sessDir, fmt.Sprintf("rollout-2026-12-01T00-00-0%d-%s.jsonl", i, id)), meta)
		p2 := writeTestFile(t, filepath.Join(sessDir, fmt.Sprintf("rollout-2026-12-01T00-00-0%d-%s_00000001-0000-7000-8000-000000000000.jsonl", i, id)), meta)
		setMtime(t, p1, base.Add(time.Duration(i)*time.Minute))
		setMtime(t, p2, base.Add(time.Duration(10+i)*time.Minute))
	}

	files, err := Discover(DiscoverConfig{CodexDir: codexDir, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("limit 2: found %d entries, want 2 threads: %+v", len(files), files)
	}
	for i, want := range []string{"00000002-0000-7000-8000-000000000000", "00000001-0000-7000-8000-000000000000"} {
		if files[i].SessionID != want || len(files[i].Segments) != 2 {
			t.Errorf("files[%d] = %+v, want thread %s with 2 segments", i, files[i], want)
		}
	}

	all, err := Discover(DiscoverConfig{CodexDir: codexDir, Limit: 2, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("backfill: found %d entries, want 3", len(all))
	}
}

// Limit 按 mtime 倒序截断；All（backfill）忽略 Limit。
func TestDiscoverLimitAndAll(t *testing.T) {
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, "claude")
	projDir := filepath.Join(claudeDir, "projects", "P")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	for i, name := range []string{"old.jsonl", "mid.jsonl", "new.jsonl"} {
		p := filepath.Join(projDir, name)
		if err := os.WriteFile(p, []byte(`{"type":"user","cwd":"."}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		setMtime(t, p, base.Add(time.Duration(i)*time.Minute))
	}

	files, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("limit: found %d, want 2", len(files))
	}
	if files[0].SessionID != "new" || files[1].SessionID != "mid" {
		t.Fatalf("limit order = [%q %q], want [new mid]", files[0].SessionID, files[1].SessionID)
	}

	all, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, Limit: 2, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("backfill: found %d, want 3", len(all))
	}
}

// 配置取显式目录：目录不存在时返回空切片而非报错（干净机器上首次运行）。
func TestDiscoverMissingDirs(t *testing.T) {
	files, err := Discover(DiscoverConfig{
		CodexDir:  filepath.Join(t.TempDir(), "nope-codex"),
		ClaudeDir: filepath.Join(t.TempDir(), "nope-claude"),
		ZcodeDir:  filepath.Join(t.TempDir(), "nope-zcode"),
	})
	if err != nil {
		t.Fatalf("missing dirs must not be an error: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("missing dirs: got %d files, want 0", len(files))
	}
}

func setMtime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// zcode 来源：Path 指向库文件，SessionID / Cwd / 指纹来自会话行；
// 状态键与日志名用会话 id，不与文件来源的路径键冲突。
func TestDiscoverZcodeSource(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	const base = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s-new", "interactive", `C:\work\repo`, base, base+2000, false)
	zcodetest.InsertSession(t, dbPath, "s-old", "fork", `C:\work\other`, base, base+1000, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s-new", base+10, `{"role":"user"}`)
	zcodetest.InsertMessage(t, dbPath, "m2", "s-new", base+20, `{"role":"assistant"}`)
	zcodetest.InsertMessage(t, dbPath, "m3", "s-old", base+10, `{"role":"user"}`)

	files, err := Discover(DiscoverConfig{ZcodeDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	first := files[0]
	if first.Source != transcript.SourceZcode || first.SessionID != "s-new" ||
		first.Cwd != `C:\work\repo` || first.Path != zcode.DBPath(root) {
		t.Fatalf("first = %+v", first)
	}
	if first.State == nil || first.State.MtimeMs != base+2000 || first.State.Size != 2 {
		t.Fatalf("first.State = %+v; want {MtimeMs:%d Size:2}", first.State, base+2000)
	}
	if got := first.Key(); got != "zcode:s-new" {
		t.Errorf("Key = %q", got)
	}
	if got := first.Label(); got != "zcode:s-new" {
		t.Errorf("Label = %q", got)
	}
	if files[1].SessionID != "s-old" {
		t.Errorf("second = %q, want s-old", files[1].SessionID)
	}

	// 每轮上限沿用 Limit；backfill（All）对 zcode 同样不截断
	one, err := Discover(DiscoverConfig{ZcodeDir: root, Limit: 1})
	if err != nil || len(one) != 1 {
		t.Fatalf("limit 1: got %d, %v", len(one), err)
	}
	all, err := Discover(DiscoverConfig{ZcodeDir: root, Limit: 1, All: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("backfill: got %d, %v; want 2", len(all), err)
	}

	// 文件来源的键与日志名保持原样
	f := DiscoveredFile{Path: filepath.Join("a", "b.jsonl"), Source: transcript.SourceClaudeCode}
	if f.Key() != f.Path || f.Label() != "b.jsonl" {
		t.Errorf("file source: Key=%q Label=%q", f.Key(), f.Label())
	}
}

// zcode 来源出错（库不是 ZCode 的结构）时：其余来源照常返回，同时带回错误。
func TestDiscoverZcodeErrorKeepsOtherSources(t *testing.T) {
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, "claude")
	projDir := filepath.Join(claudeDir, "projects", "P")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "s.jsonl"), []byte(`{"type":"user","cwd":"."}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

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

	files, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, ZcodeDir: root})
	var se *zcode.ErrSchema
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *zcode.ErrSchema", err)
	}
	if len(files) != 1 || files[0].Source != transcript.SourceClaudeCode {
		t.Fatalf("files = %+v; want the claude file only", files)
	}
}

func TestDiscoverAntigravitySource(t *testing.T) {
	agyDir := t.TempDir()
	// 写摘要库：main-1 是主会话带工作目录，sub-1 是子代理
	db, err := sql.Open("sqlite", filepath.Join(agyDir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL DEFAULT '',
		nesting_depth INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES
		('main-1', '["file:///c%3A/work/lumen"]', '', 0),
		('sub-1', '["file:///c%3A/work/lumen"]', 'main-1', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	writeConv := func(id, content string) {
		t.Helper()
		p := filepath.Join(agyDir, "brain", id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeConv("main-1", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>hi</USER_REQUEST>"}`+"\n")
	writeConv("sub-1", `{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","content":"subagent"}`+"\n")
	writeConv("unindexed-sub", `{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","content":"no user"}`+"\n")

	files, err := Discover(DiscoverConfig{AntigravityDir: agyDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1: %+v", len(files), files)
	}
	if files[0].Source != transcript.SourceAntigravity || files[0].SessionID != "main-1" {
		t.Fatalf("unexpected file: %+v", files[0])
	}
	if files[0].Cwd == "" {
		t.Fatalf("expected Cwd populated from conversation_summaries.db")
	}
}
