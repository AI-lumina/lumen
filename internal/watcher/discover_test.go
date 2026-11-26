package watcher

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)

// 造两家假目录：<dir>/codex/sessions/2026/11/19/rollout-*.jsonl（含一个 .zst 干扰项）
// 与 <dir>/claude/projects/P/s.jsonl，验证发现数量、来源、SessionID 提取与 mtime 倒序。
func TestDiscoverFindsFiles(t *testing.T) {
	dir := t.TempDir()
	codexDir := filepath.Join(dir, "codex")
	claudeDir := filepath.Join(dir, "claude")

	sessDir := filepath.Join(codexDir, "sessions", "2026", "11", "19")
	projDir := filepath.Join(claudeDir, "projects", "P")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	codexUUID := "7f9d3a2b-1c2d-3e4f-5a6b-7c8d9e0f1a2b"
	codexPath := filepath.Join(sessDir, "rollout-2026-11-19T10-30-00-"+codexUUID+".jsonl")
	codexBody := `{"timestamp":"2026-11-19T10:30:00Z","type":"session_meta","payload":{"id":"` + codexUUID + `","cwd":"C:/work/repo"}}` + "\n"
	if err := os.WriteFile(codexPath, []byte(codexBody), 0o644); err != nil {
		t.Fatal(err)
	}

	claudePath := filepath.Join(projDir, "s.jsonl")
	claudeBody := `{"uuid":"a","type":"user","cwd":"C:/work/repo","message":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// .zst 压缩归档应被排除（不是 *.jsonl）
	zstPath := filepath.Join(sessDir, "rollout-2026-11-19T09-00-00-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl.zst")
	if err := os.WriteFile(zstPath, []byte("compressed"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 固定 mtime 保证顺序确定：zst 最旧 < codex < claude 最新
	base := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	setMtime(t, codexPath, base.Add(90*time.Minute))
	setMtime(t, claudePath, base.Add(2*time.Hour))
	setMtime(t, zstPath, base)

	files, err := Discover(DiscoverConfig{CodexDir: codexDir, ClaudeDir: claudeDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("found %d files, want 2 (.zst excluded): %+v", len(files), files)
	}

	// mtime 倒序：claude 最新在前
	first, second := files[0], files[1]
	if first.Source != transcript.SourceClaudeCode {
		t.Fatalf("first source = %q, want claude-code", first.Source)
	}
	if first.Path != claudePath {
		t.Fatalf("first path = %q, want %q", first.Path, claudePath)
	}
	if first.SessionID != "s" {
		t.Fatalf("claude sessionID = %q, want %q (文件名去扩展名)", first.SessionID, "s")
	}
	if first.Cwd != "C:/work/repo" {
		t.Fatalf("claude cwd = %q, want %q", first.Cwd, "C:/work/repo")
	}

	if second.Source != transcript.SourceCodex {
		t.Fatalf("second source = %q, want codex", second.Source)
	}
	if second.SessionID != codexUUID {
		t.Fatalf("codex sessionID = %q, want %q (文件名 UUID 段)", second.SessionID, codexUUID)
	}
	if second.Cwd != "C:/work/repo" {
		t.Fatalf("codex cwd = %q, want %q (session_meta payload.cwd)", second.Cwd, "C:/work/repo")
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
