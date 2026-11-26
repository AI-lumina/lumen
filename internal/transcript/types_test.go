package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUnmarshalTopLevel(t *testing.T) {
	raw := `{"v":1,"id":"sess-1","source":"codex","timestamp":"2026-11-19T10:00:00Z",
		"model":"gpt-5","cwd":"~/x","git":{"repo":"github.com/o/r","branch":"main"},
		"blendedTokens":10,"costUsd":0.1,"messageCount":2,"toolCount":1,"userMessageCount":1,
		"filesChanged":1,"linesAdded":3,"linesRemoved":1,
		"tokenUsage":{"inputTokens":1,"cachedInputTokens":2,"outputTokens":3,"reasoningOutputTokens":0,"totalTokens":6},
		"messages":[{"type":"user","text":"hi"}]}`
	var tr UnifiedTranscript
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		t.Fatal(err)
	}
	if tr.V != 1 || tr.ID != "sess-1" || tr.Source != "codex" || tr.Git.Repo == nil || *tr.Git.Repo != "github.com/o/r" {
		t.Fatalf("got %+v", tr)
	}
	if len(tr.Messages) != 1 {
		t.Fatalf("messages: %d", len(tr.Messages))
	}
}

func TestRejectUnknownSource(t *testing.T) {
	var tr UnifiedTranscript
	err := json.Unmarshal([]byte(`{"v":1,"id":"x","source":"nonsense","timestamp":"2026-11-19T10:00:00Z","messages":[]}`), &tr)
	if err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("expected source validation error, got %v", err)
	}
}

func TestZcodeSourceRoundtrip(t *testing.T) {
	var tr UnifiedTranscript
	raw := `{"v":1,"id":"x","source":"zcode","timestamp":"2026-11-26T10:00:00Z","messages":[]}`
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		t.Fatalf("zcode source rejected: %v", err)
	}
	if tr.Source != "zcode" {
		t.Fatalf("source = %q", tr.Source)
	}
	out, err := json.Marshal(tr)
	if err != nil || !strings.Contains(string(out), `"source":"zcode"`) {
		t.Fatalf("marshal = %s, %v", out, err)
	}
}
