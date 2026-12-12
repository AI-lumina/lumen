package hookcap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func mkEvent(tool, session, kind string, at int64) Event {
	return Event{Version: 1, Tool: tool, Kind: kind, SessionID: session, At: at}
}

func TestSpoolAppendRead(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	if err := s.Append(mkEvent("cursor", "s1", KindSessionStart, 100)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(mkEvent("cursor", "s1", KindStop, 200)); err != nil {
		t.Fatal(err)
	}
	events, err := s.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != KindSessionStart || events[1].Kind != KindStop {
		t.Fatalf("events = %+v", events)
	}
}

func TestSpoolDedupOnRead(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	_ = s.Append(mkEvent("cursor", "s1", KindPromptSubmit, 100))
	_ = s.Append(mkEvent("cursor", "s1", KindPromptSubmit, 100)) // 宿主重放：同键
	events, _ := s.ReadAll()
	if len(events) != 1 {
		t.Fatalf("dedup by key failed: %+v", events)
	}
}

func TestSpoolDamagedLineSkipped(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	_ = s.Append(mkEvent("cursor", "s1", KindStop, 100))
	// 手工追加一条截断的残行（append 中断的产物）
	p := filepath.Join(s.Dir, spoolFile)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString(`{"v":1,"tool":"cur`) // 无换行、不完整
	f.Close()
	events, err := s.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != KindStop {
		t.Fatalf("damaged line must be skipped: %+v, %v", events, err)
	}
}

func TestSpoolPendingSideFilesFolded(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	// 模拟锁忙时的侧文件：手工造两个，主文件里造一个重复键（读侧去重）
	_ = os.WriteFile(filepath.Join(s.Dir, pendingPrefix+"111-222.jsonl"),
		[]byte(`{"v":1,"tool":"copilot","kind":"prompt_submit","sessionId":"s9","at":300}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(s.Dir, pendingPrefix+"333-444.jsonl"),
		[]byte(`{"v":1,"tool":"copilot","kind":"stop","sessionId":"s9","at":400}`+"\n"), 0o644)
	_ = s.Append(mkEvent("copilot", "s9", KindPromptSubmit, 300)) // 与侧文件同键
	events, err := s.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != KindPromptSubmit || events[1].Kind != KindStop {
		t.Fatalf("fold + dedup failed: %+v", events)
	}
	// Consume：消费全部 → 主文件清空、侧文件删除
	if err := s.Consume(func(Event) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if events, _ = s.ReadAll(); len(events) != 0 {
		t.Fatalf("consume must drain: %+v", events)
	}
	pend, _ := s.pendingPaths()
	if len(pend) != 0 {
		t.Fatalf("pending files must be removed: %v", pend)
	}
}

func TestSpoolConsumeKeepsUnconsumed(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	_ = s.Append(mkEvent("cursor", "a", KindStop, 1))
	_ = s.Append(mkEvent("copilot", "b", KindStop, 2))
	// keep = 消费后仍留在 spool 里的事件；drain 把已合成上传的删掉
	if err := s.Consume(func(e Event) bool { return e.Tool != "cursor" }); err != nil {
		t.Fatal(err)
	}
	events, _ := s.ReadAll()
	if len(events) != 1 || events[0].Tool != "copilot" {
		t.Fatalf("keep filter failed: %+v", events)
	}
}

func TestSpoolConcurrentWriters(t *testing.T) {
	s := Spool{Dir: t.TempDir()}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				// Append 的失败会丢事件：不许吞错误（Windows 锁竞态回归就靠这里先红）
				if err := s.Append(mkEvent("cursor", "shared", KindToolUse, int64(i*10+j))); err != nil {
					t.Errorf("append %d/%d: %v", i, j, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	events, err := s.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 40 {
		t.Fatalf("all 40 events must survive contention, got %d", len(events))
	}
	// 锁被释放（最后一个 Append 成功路径会清锁）
	if _, err := os.Stat(s.lockPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file must be released, stat err = %v", err)
	}
}

func TestNormalizeKind(t *testing.T) {
	cases := map[string]string{
		"SessionStart":       KindSessionStart,
		"sessionStart":       KindSessionStart, // cursor camelCase
		"session_start":      KindSessionStart,
		"UserPromptSubmit":   KindPromptSubmit,
		"beforeSubmitPrompt": KindPromptSubmit, // cursor
		"PreInvocation":      KindPromptSubmit, // agy
		"PostToolUse":        KindToolUse,
		"postToolUse":        KindToolUse,
		"afterToolUse":       KindToolUse, // agy
		"Stop":               KindStop,
		"AgentTurnComplete":  KindStop, // agy
		"SessionEnd":         KindSessionEnd,
		"process_exit":       KindSessionEnd,
		"PreToolUse":         "", // v1 不消费
		"SubagentStart":      "",
		"SubagentStop":       "",
		"totally-unknown":    "",
		"":                   "",
	}
	for in, want := range cases {
		if got, ok := NormalizeKind(in); (ok && got != want) || (!ok && want != "") {
			t.Errorf("NormalizeKind(%q) = %q,%v; want %q", in, got, ok, want)
		}
		if want == "" {
			if _, ok := NormalizeKind(in); ok {
				t.Errorf("NormalizeKind(%q) must be dropped", in)
			}
		}
	}
}

func TestDeriveSessionID(t *testing.T) {
	env := func(k string) string {
		if k == "LUMEN_SESSION" {
			return "env-sess"
		}
		return ""
	}
	cases := []struct {
		name    string
		payload map[string]any
		env     func(string) string
		ppid    int
		cwd     string
		want    string
	}{
		{"payload session_id wins", map[string]any{"session_id": "abc-123"}, env, 1, "", "abc-123"},
		{"sessionId alias", map[string]any{"sessionId": "xyz"}, func(string) string { return "" }, 1, "", "xyz"},
		{"conversation_id alias (agy)", map[string]any{"conversation_id": "c1"}, func(string) string { return "" }, 1, "", "c1"},
		{"env fallback", map[string]any{}, env, 1, "", "env-sess"},
		{"pid fallback", map[string]any{}, func(string) string { return "" }, 42, "", "pid-42"},
		{"illegal chars hashed", map[string]any{"session_id": "a/b\\c"}, func(string) string { return "" }, 1, "", ""},
		{"non-string field ignored", map[string]any{"session_id": 123}, func(string) string { return "" }, 7, "", "pid-7"},
	}
	for _, c := range cases {
		got := DeriveSessionID(c.payload, c.env, c.ppid, c.cwd)
		if c.want != "" && got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if !validSessionID.MatchString(got) {
			t.Errorf("%s: derived id %q must be path-safe", c.name, got)
		}
	}
	// cwd 兜底：pid 前缀 + 8 位 cwd 哈希（同 cwd 同进程家族得到稳定键）
	if got := DeriveSessionID(map[string]any{}, func(string) string { return "" }, 42, "/w"); !strings.HasPrefix(got, "pid-42-") || len(got) != len("pid-42-")+8 {
		t.Errorf("cwd fallback = %q", got)
	}
}

// 惰性形态：payload 或环境变量已经给出会话 id 时不该去取父进程号（Windows 上取它
// 要给全部进程拍快照，是 lumen hook 里最贵的一步）；确实落到兜底时才取。派生结果
// 与非惰性形态完全一样。
func TestDeriveSessionIDLazy(t *testing.T) {
	calls := 0
	ppid := func() int { calls++; return 42 }
	none := func(string) string { return "" }
	claudeEnv := func(k string) string {
		if k == "CLAUDE_SESSION_ID" {
			return "env-sess"
		}
		return ""
	}

	if got := DeriveSessionIDLazy(map[string]any{"session_id": "s-1"}, none, ppid, "/w"); got != "s-1" {
		t.Fatalf("payload id: got %q", got)
	}
	if got := DeriveSessionIDLazy(map[string]any{}, claudeEnv, ppid, "/w"); got != "env-sess" {
		t.Fatalf("env id: got %q", got)
	}
	if calls != 0 {
		t.Fatalf("ppid was fetched %d times although a session id was already known", calls)
	}

	if got := DeriveSessionIDLazy(map[string]any{}, none, ppid, "/w"); !strings.HasPrefix(got, "pid-42-") {
		t.Fatalf("cwd fallback = %q", got)
	}
	if calls != 1 {
		t.Fatalf("cwd fallback must fetch ppid exactly once, got %d", calls)
	}
	if got := DeriveSessionIDLazy(map[string]any{}, none, ppid, ""); got != "pid-42" {
		t.Fatalf("pid fallback = %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("你好世界", 2); got != "你好" {
		t.Errorf("rune truncate = %q", got)
	}
	if got := Truncate("hi", 10); got != "hi" {
		t.Errorf("no-op truncate = %q", got)
	}
}
