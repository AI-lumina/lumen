package watcher

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// 发现阶段基准：每轮（10s）都要对全部候选文件重新提取 cwd，而会话文件可以很大。
// BenchmarkDiscover 对 300 个约 1MB 的文件跑一轮（2026-12-05：读文件头之前 872ms / 606MB 分配）。
// go test ./internal/watcher -run XXX -bench Discover -benchmem

func seedDiscover(b *testing.B, perSource, size int) (codex, claude string) {
	b.Helper()
	root := b.TempDir()
	codex = filepath.Join(root, ".codex")
	claude = filepath.Join(root, ".claude")
	filler := strings.Repeat(`{"type":"assistant","message":{"content":[{"type":"text","text":"lorem ipsum dolor sit amet consectetur"}]}}`+"\n", 40)
	for i := 0; i < perSource; i++ {
		dir := filepath.Join(claude, "projects", fmt.Sprintf("C--proj-%d", i%7))
		os.MkdirAll(dir, 0o755)
		body := fmt.Sprintf(`{"type":"user","cwd":"C:/proj-%d","sessionId":"s%d"}`+"\n", i%7, i)
		for len(body) < size {
			body += filler
		}
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("sess-%d.jsonl", i)), []byte(body), 0o644)
	}
	dir := filepath.Join(codex, "sessions", "2026", "12", "01")
	os.MkdirAll(dir, 0o755)
	for i := 0; i < perSource/2; i++ {
		body := fmt.Sprintf(`{"timestamp":"2026-12-01T00:00:00Z","type":"session_meta","payload":{"id":"x%d","cwd":"C:/codex-%d"}}`+"\n", i, i%5)
		for len(body) < size/2 {
			body += `{"timestamp":"2026-12-01T00:00:00Z","type":"response_item","payload":{"type":"message","content":[{"type":"input_text","text":"hello world"}]}}` + "\n"
		}
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("rollout-2026-12-01T00-00-00-000000%04d-0000-0000-0000-00000000000%d.jsonl", i, i%10)), []byte(body), 0o644)
	}
	return codex, claude
}

func BenchmarkDiscover(b *testing.B) {
	codex, claude := seedDiscover(b, 200, 1<<20)
	runtime.GC()
	debug.FreeOSMemory()
	Discover(DiscoverConfig{CodexDir: codex, ClaudeDir: claude, Limit: 200}) // 预热
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		files, _ := Discover(DiscoverConfig{CodexDir: codex, ClaudeDir: claude, Limit: 200})
		if len(files) != 300 {
			b.Fatalf("files=%d", len(files))
		}
	}
}
