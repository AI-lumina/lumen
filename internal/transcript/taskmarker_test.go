package transcript_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)

const marker = "[lumen-task:T-123]"

// ---- 单元：直接喂 []Message ----

func TestTaskMarkersUnit(t *testing.T) {
	msg := func(ty transcript.MessageType, text string) transcript.Message {
		return transcript.Message{Type: ty, Text: text}
	}
	cases := []struct {
		name string
		msgs []transcript.Message
		want []string
	}{
		{"empty", nil, nil},
		{"user text", []transcript.Message{msg(transcript.MsgUser, marker+" 做这个")}, []string{"T-123"}},
		{"agent text", []transcript.Message{msg(transcript.MsgAgent, "已完成 "+marker)}, []string{"T-123"}},
		{
			"command carrying the marker",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "run",
				Input: json.RawMessage(`{"name":"run","args":"` + marker + `"}`)}},
			[]string{"T-123"},
		},
		{
			"reserved lumen-task command takes a bare id",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "lumen-task",
				Input: json.RawMessage(`{"name":"lumen-task","args":"T-123"}`)}},
			[]string{"T-123"},
		},
		{
			"other command with a bare id is ignored",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "deploy",
				Input: json.RawMessage(`{"name":"deploy","args":"T-123"}`)}},
			nil,
		},
		{"thinking is ignored", []transcript.Message{msg(transcript.MsgThinking, marker)}, nil},
		{
			"tool input and output are ignored",
			[]transcript.Message{{Type: transcript.MsgToolCall,
				Input:  json.RawMessage(`{"content":"` + marker + `"}`),
				Output: json.RawMessage(`"` + marker + `"}`)}},
			nil,
		},
		{"compaction summary is ignored", []transcript.Message{msg(transcript.MsgCompactionSummary, marker)}, nil},
		{
			"ordered by first appearance and deduped",
			[]transcript.Message{msg(transcript.MsgUser, "[lumen-task:T-2] 然后 [lumen-task:T-1] 再 [lumen-task:T-2]")},
			[]string{"T-2", "T-1"},
		},
		{"case variant is ignored", []transcript.Message{msg(transcript.MsgUser, "[LUMEN-TASK:T-1]")}, nil},
		{"leading zero is ignored", []transcript.Message{msg(transcript.MsgUser, "[lumen-task:T-01]")}, nil},
		{"marker in the middle of a long message", []transcript.Message{msg(transcript.MsgUser, strings.Repeat("闲聊。\n", 40)+marker)}, []string{"T-123"}},
		{
			"same id in user and agent counts once",
			[]transcript.Message{msg(transcript.MsgUser, marker), msg(transcript.MsgAgent, marker)},
			[]string{"T-123"},
		},
	}
	for _, c := range cases {
		if got := transcript.TaskMarkers(c.msgs); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: TaskMarkers = %q, want %q", c.name, got, c.want)
		}
	}
}

// ---- 夹具：标记经三家解析器后仍读得到 ----

// withFixtureLines 读夹具并逐行交给 edit；edit 返回 true 的行用改过的对象重新编码，其余行原样保留。
func withFixtureLines(t *testing.T, name string, edit func(line map[string]any) bool) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if edit(obj) {
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			line = b
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func convertClaude(t *testing.T, data []byte) []transcript.Message {
	t.Helper()
	res, err := claudecode.Convert(data, claudecode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func convertCodex(t *testing.T, data []byte) []transcript.Message {
	t.Helper()
	res, err := codex.Convert(data, codex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func assertMarked(t *testing.T, msgs []transcript.Message, want string) {
	t.Helper()
	if got := transcript.TaskMarkers(msgs); len(got) != 1 || got[0] != want {
		t.Fatalf("TaskMarkers = %q, want [%s]", got, want)
	}
}

// codexIgnorable 是 Codex 解析器会整条丢弃的用户消息前缀；标记不能放在这些消息里。
var codexIgnorable = []string{"<user_instructions", "<environment_context", "# AGENTS.md instructions for"}

func TestTaskMarkersClaudeCodeUser(t *testing.T) {
	done := false
	data := withFixtureLines(t, "crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "user" {
			return false
		}
		m, _ := obj["message"].(map[string]any)
		content, _ := m["content"].(string)
		if content == "" {
			return false
		}
		m["content"] = marker + " " + content
		done = true
		return true
	})
	if !done {
		t.Fatal("crud.jsonl has no user message with string content")
	}
	assertMarked(t, convertClaude(t, data), "T-123")
}

func TestTaskMarkersClaudeCodeAgent(t *testing.T) {
	done := false
	data := withFixtureLines(t, "crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "assistant" {
			return false
		}
		m, _ := obj["message"].(map[string]any)
		blocks, _ := m["content"].([]any)
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if text, _ := block["text"].(string); text != "" {
				block["text"] = marker + " 我开始处理。"
				done = true
				return true
			}
		}
		return false
	})
	if !done {
		t.Fatal("crud.jsonl has no assistant text block")
	}
	assertMarked(t, convertClaude(t, data), "T-123")
}

func TestTaskMarkersCodexUser(t *testing.T) {
	done := false
	data := withFixtureLines(t, "codex-crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "response_item" {
			return false
		}
		payload, _ := obj["payload"].(map[string]any)
		if payload["type"] != "message" || payload["role"] != "user" {
			return false
		}
		content, _ := payload["content"].([]any)
		if len(content) == 0 {
			return false
		}
		first, _ := content[0].(map[string]any)
		text, _ := first["text"].(string)
		for _, prefix := range codexIgnorable {
			if strings.HasPrefix(text, prefix) {
				return false
			}
		}
		first["text"] = marker + " " + text
		done = true
		return true
	})
	if !done {
		t.Fatal("codex-crud.jsonl has no real user message")
	}
	assertMarked(t, convertCodex(t, data), "T-123")
}

// agent 的回复在 Codex 的夹具里有两种落点（event_msg 的 agent_message、response_item 的
// assistant message）。解析器读哪一种以实现为准，所以两处都写上标记。
func TestTaskMarkersCodexAgent(t *testing.T) {
	changed := 0
	data := withFixtureLines(t, "codex-crud.jsonl", func(obj map[string]any) bool {
		payload, _ := obj["payload"].(map[string]any)
		switch {
		case obj["type"] == "event_msg" && payload["type"] == "agent_message":
			if text, _ := payload["message"].(string); text != "" {
				payload["message"] = marker + " " + text
				changed++
				return true
			}
		case obj["type"] == "response_item" && payload["type"] == "message" && payload["role"] == "assistant":
			content, _ := payload["content"].([]any)
			for _, b := range content {
				block, _ := b.(map[string]any)
				if text, _ := block["text"].(string); text != "" {
					block["text"] = marker + " " + text
					changed++
				}
			}
			if len(content) > 0 {
				return true
			}
		}
		return false
	})
	if changed == 0 {
		t.Fatal("codex-crud.jsonl has no agent text to mark")
	}
	msgs := convertCodex(t, data)
	assertMarked(t, msgs, "T-123")
	for _, m := range msgs {
		if m.Type == transcript.MsgAgent {
			return // 夹具里确实有 agent 正文，不是靠别的消息类型蒙对的
		}
	}
	t.Fatal("converted transcript has no agent message")
}

// zcodeMarked 用合成库造一个会话：一条真实提问、一条 agent 回复。
func zcodeMarked(t *testing.T, userText, agentText string) []transcript.Message {
	t.Helper()
	const ts = int64(1_700_000_000_000)
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts+9000, false)
	add := func(id, role string, offset int64, extra string, parts ...string) {
		zcodetest.InsertMessage(t, dbPath, id, "s1", ts+offset,
			`{"role":"`+role+`","time":{"created":`+strconv.FormatInt(ts+offset, 10)+`}`+extra+`}`)
		for i, p := range parts {
			zcodetest.InsertPart(t, dbPath, id+"-p"+strconv.Itoa(i+1), id, "s1", ts+offset, p)
		}
	}
	add("m1", "user", 100, `,"semantics":{"origin":"real_user","kind":"user_prompt","transcriptVisibility":"visible"}`,
		`{"type":"text","text":`+strconv.Quote(userText)+`}`)
	add("m2", "assistant", 200, `,"modelID":"GLM-5.3","tokens":{"total":1,"input":1,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}`,
		`{"type":"text","text":`+strconv.Quote(agentText)+`}`)
	res, err := zcode.Convert(dbPath, "s1", zcode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func TestTaskMarkersZCode(t *testing.T) {
	assertMarked(t, zcodeMarked(t, marker+" 做这个", "好的"), "T-123")
	assertMarked(t, zcodeMarked(t, "做 T-123 那个任务", "开始处理 "+marker), "T-123")
	// 只有裸的任务号、没有标记：不关联（ZCode 会丢掉合成文本，这里确认真实提问里的裸号也不算）
	if got := transcript.TaskMarkers(zcodeMarked(t, "做 T-123 那个任务", "好的")); got != nil {
		t.Fatalf("bare id must not link: %q", got)
	}
}

// 原始夹具本身不含标记：确保上面的测试是真的靠改写生效，而不是夹具里本来就有。
func TestFixturesHaveNoMarker(t *testing.T) {
	for _, name := range []string{"crud.jsonl", "codex-crud.jsonl"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("[lumen-task:")) {
			t.Errorf("%s already contains a task marker", name)
		}
	}
}
