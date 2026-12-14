package transcript

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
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

func TestSessionTimes(t *testing.T) {
	at := func(s string) *time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &ts
	}
	cases := []struct {
		name      string
		top       time.Time
		msgTimes  []*time.Time
		wantStart string
		wantLast  string
	}{
		{
			// claude-code / codex：顶层是收尾时间，起点从最早消息取。
			name:      "top-level is last activity",
			top:       *at("2026-11-19T10:30:00Z"),
			msgTimes:  []*time.Time{at("2026-11-19T10:00:00Z"), nil, at("2026-11-19T10:20:00Z")},
			wantStart: "2026-11-19T10:00:00Z",
			wantLast:  "2026-11-19T10:30:00Z",
		},
		{
			// zcode / hook：顶层是会话创建时间，最后活动从最晚消息取。
			name:      "top-level is session start",
			top:       *at("2026-11-19T09:59:00Z"),
			msgTimes:  []*time.Time{at("2026-11-19T10:00:00Z"), at("2026-11-19T10:20:00Z")},
			wantStart: "2026-11-19T09:59:00Z",
			wantLast:  "2026-11-19T10:20:00Z",
		},
		{
			// 消息没有时间戳：退化为顶层时间。
			name:      "messages without timestamps",
			top:       *at("2026-11-19T10:00:00Z"),
			msgTimes:  []*time.Time{nil, nil},
			wantStart: "2026-11-19T10:00:00Z",
			wantLast:  "2026-11-19T10:00:00Z",
		},
		{
			name:      "no time information",
			msgTimes:  nil,
			wantStart: "0001-01-01T00:00:00Z",
			wantLast:  "0001-01-01T00:00:00Z",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := UnifiedTranscript{Timestamp: c.top}
			for _, ts := range c.msgTimes {
				tr.Messages = append(tr.Messages, Message{Type: MsgUser, Timestamp: ts})
			}
			start, last := tr.SessionTimes()
			if got := start.UTC().Format(time.RFC3339); got != c.wantStart {
				t.Errorf("start = %s, want %s", got, c.wantStart)
			}
			if got := last.UTC().Format(time.RFC3339); got != c.wantLast {
				t.Errorf("last = %s, want %s", got, c.wantLast)
			}
		})
	}
}
