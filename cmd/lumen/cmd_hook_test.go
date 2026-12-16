package main

import (
	"strings"
	"testing"

	"lumen/internal/hookcap"
)

func TestParseHookArgs(t *testing.T) {
	event, tool, err := parseHookArgs([]string{"PostToolUse", "--tool", "claude"})
	if err != nil || event != "PostToolUse" || tool != "claude" {
		t.Fatalf("got %q %q %v", event, tool, err)
	}
	event, tool, err = parseHookArgs([]string{"--tool", "cursor", "stop"})
	if err != nil || event != "stop" || tool != "cursor" {
		t.Fatalf("flag order free: got %q %q %v", event, tool, err)
	}
	if _, _, err := parseHookArgs([]string{"stop"}); err == nil {
		t.Error("missing --tool must fail")
	}
	if _, _, err := parseHookArgs([]string{"--tool", "cursor"}); err == nil {
		t.Error("missing event must fail")
	}
	if _, _, err := parseHookArgs([]string{"a", "b", "--tool", "x"}); err == nil {
		t.Error("two positional args must fail")
	}
}

func TestRunHookBuildsEvent(t *testing.T) {
	spool := hookcap.Spool{Dir: t.TempDir()}
	payload := map[string]any{
		"session_id": "s-777",
		"cwd":        "C:/work/repo",
		"prompt":     strings.Repeat("你", 3000), // 超 MaxPrompt，必须截断
	}
	kind, _ := hookcap.NormalizeKind("UserPromptSubmit")
	if err := runHook("UserPromptSubmit", "claude", kind, payload, spool); err != nil {
		t.Fatal(err)
	}
	events, err := spool.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	ev := events[0]
	if ev.Tool != "claude" || ev.Kind != hookcap.KindPromptSubmit || ev.SessionID != "s-777" {
		t.Errorf("event = %+v", ev)
	}
	if ev.Cwd != "C:/work/repo" {
		t.Errorf("cwd = %q", ev.Cwd)
	}
	if got := len([]rune(ev.Prompt)); got != hookcap.MaxPrompt {
		t.Errorf("prompt truncated to %d runes, want %d", got, hookcap.MaxPrompt)
	}
}

func TestRunHookUnknownKindDrops(t *testing.T) {
	spool := hookcap.Spool{Dir: t.TempDir()}
	if err := runHook("PreToolUse", "claude", "", map[string]any{}, spool); err != nil {
		t.Fatal(err) // 未知事件也不报错（fail-open）
	}
	if events, _ := spool.ReadAll(); len(events) != 0 {
		t.Fatalf("unknown kind must not spool: %+v", events)
	}
}

func TestRunHookCursorRoots(t *testing.T) {
	spool := hookcap.Spool{Dir: t.TempDir()}
	payload := map[string]any{"workspace_roots": []any{"file:///c:/Users/x/proj"}}
	kind, _ := hookcap.NormalizeKind("postToolUse")
	if err := runHook("postToolUse", "cursor", kind, payload, spool); err != nil {
		t.Fatal(err)
	}
	events, _ := spool.ReadAll()
	if len(events) != 1 || events[0].Cwd != "Users/x/proj" {
		t.Fatalf("cwd from workspace_roots = %+v", events)
	}
}

func TestHookSpoolDir(t *testing.T) {
	// 状态目录可推导时落 <stateDir>/hooks/spool
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	if dir := hookSpoolDir(); !strings.HasSuffix(strings.ReplaceAll(dir, "\\", "/"), "/hooks/spool") {
		t.Errorf("hookSpoolDir = %q", dir)
	}
}

func TestRunHookAntigravityCamelCasePayload(t *testing.T) {
	spool := hookcap.Spool{Dir: t.TempDir()}
	promptPayload := map[string]any{
		"conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587",
		"lastUserInput":  "帮我修个 bug",
		"workspacePaths": []any{`C:\work\lumen`},
	}
	kind, ok := hookcap.NormalizeKind("PreInvocation")
	if !ok {
		t.Fatal("PreInvocation should normalize")
	}
	if err := runHook("PreInvocation", "agy", kind, promptPayload, spool); err != nil {
		t.Fatal(err)
	}
	toolPayload := map[string]any{
		"conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587",
		"toolCall":       map[string]any{"name": "run_command"},
		"cwd":            `C:\work\lumen`,
	}
	tkind, _ := hookcap.NormalizeKind("PostToolUse")
	if err := runHook("PostToolUse", "agy", tkind, toolPayload, spool); err != nil {
		t.Fatal(err)
	}
	events, err := spool.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2: %+v", len(events), events)
	}
	if events[0].SessionID != "ec33ebf9-0cba-4100-8142-c61503f6c587" || events[0].Prompt != "帮我修个 bug" || events[0].Cwd != `C:\work\lumen` {
		t.Fatalf("prompt event = %+v", events[0])
	}
	if events[1].SessionID != "ec33ebf9-0cba-4100-8142-c61503f6c587" || events[1].ToolName != "run_command" {
		t.Fatalf("tool event = %+v", events[1])
	}
}
