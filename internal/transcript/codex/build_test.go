package codex

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
)

var testBuild = BuildOptions{
	ThreadID:      "019b0000-0000-4000-8000-000000000001",
	Cwd:           `C:\work\demo`,
	ModelProvider: "my-provider",
	Author:        "alice",
	SyncedAt:      time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC),
}

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func sp(s string) *string { return &s }

// sampleTranscript 覆盖 Codex 会话会出现的四种消息形态；字段取值照着正向解析器
// 对真实 rollout 的产出（有输出的 Bash：Input 只有 command——结果到达时入参是按命令
// 重建的；Output 是 {stdout, exitCode, durationSeconds}；Read 的 Output 是文件内容的
// JSON 字符串）。
func sampleTranscript() *transcript.UnifiedTranscript {
	model := "openai/gpt-5-codex"
	return &transcript.UnifiedTranscript{
		V: 1, ID: "aaaaaaaa-0000-4000-8000-000000000006", Source: transcript.SourceCodex,
		Timestamp: *at("2026-12-10T03:01:03Z"),
		Model:     &model,
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Text: "帮我看看 main.go", Timestamp: at("2026-12-10T03:00:00Z"),
				Images: []transcript.ImageRef{{Sha256: "img-1", MediaType: "image/png"}}},
			{Type: transcript.MsgThinking, Text: "先读文件", Model: &model, Timestamp: at("2026-12-10T03:00:01Z")},
			{Type: transcript.MsgToolCall, ToolName: sp("Bash"),
				Input:  json.RawMessage(`{"command":"go build ./..."}`),
				Output: json.RawMessage(`{"stdout":"ok","exitCode":0,"durationSeconds":1.5}`),
				Model:  &model, Timestamp: at("2026-12-10T03:00:02Z")},
			{Type: transcript.MsgAgent, Text: "入口在第 12 行", Model: &model, Timestamp: at("2026-12-10T03:00:05Z")},
			{Type: transcript.MsgUser, Text: "那配置呢", Timestamp: at("2026-12-10T03:01:00Z")},
			{Type: transcript.MsgToolCall, ToolName: sp("Read"),
				Input: json.RawMessage(`{"file_path":"./config.go"}`), Output: json.RawMessage(`"package config"`),
				Model: &model, Timestamp: at("2026-12-10T03:01:01Z")},
			{Type: transcript.MsgAgent, Text: "配置在 config.go", Model: &model, Timestamp: at("2026-12-10T03:01:03Z")},
		},
	}
}

type lineMap = map[string]any

func buildSample(t *testing.T, tr *transcript.UnifiedTranscript) (*Built, []lineMap) {
	t.Helper()
	b, err := BuildRollout(tr, testBuild)
	if err != nil {
		t.Fatalf("BuildRollout: %v", err)
	}
	return b, parseLines(t, b.Data)
}

// parseLines 逐行解 JSON：任何一行解不开都直接判失败（Codex 遇到坏行会整行丢弃）。
func parseLines(t *testing.T, data []byte) []lineMap {
	t.Helper()
	var out []lineMap
	for i, raw := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		var m lineMap
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("第 %d 行不是合法 JSON：%v\n%s", i+1, err, raw)
		}
		out = append(out, m)
	}
	return out
}

// kind 把一行压成「行类型 / 载荷类型或角色」，便于断言骨架。
func kind(l lineMap) string {
	p := pl(l)
	if l["type"] == "response_item" {
		if role, ok := p["role"].(string); ok {
			return "response_item/message:" + role
		}
	}
	sub, _ := p["type"].(string)
	if sub == "" { // session_meta 的载荷没有 type 字段
		return l["type"].(string)
	}
	return l["type"].(string) + "/" + sub
}

func kinds(lines []lineMap) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = kind(l)
	}
	return out
}

func pl(l lineMap) map[string]any {
	p, _ := l["payload"].(map[string]any)
	return p
}

// uiText 取 mcp_tool_call_end 在工具卡上显示的文本。
func uiText(t *testing.T, l lineMap) string {
	t.Helper()
	result := pl(l)["result"].(map[string]any)
	ok, isOK := result["Ok"].(map[string]any)
	if !isOK {
		t.Fatalf("result 不是 Ok：%v", result)
	}
	return ok["content"].([]any)[0].(map[string]any)["text"].(string)
}

var (
	reStamp  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	reUUIDv7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	reCallID = regexp.MustCompile(`^call_[0-9a-f]{24}$`)
)

func TestBuildSessionMeta(t *testing.T) {
	_, lines := buildSample(t, sampleTranscript())
	first := lines[0]
	if first["type"] != "session_meta" {
		t.Fatalf("第一行应是 session_meta，得到 %v", first["type"])
	}
	want := map[string]any{
		"id": testBuild.ThreadID, "timestamp": "2026-12-10T03:00:00.000Z", "cwd": `C:\work\demo`,
		"originator": "lumen", "cli_version": "0.0.0", "source": "cli", "model_provider": "my-provider",
	}
	if got := pl(first); !reflect.DeepEqual(got, want) {
		t.Fatalf("session_meta = %v\n期望 %v", got, want)
	}
}

func TestBuildLineShape(t *testing.T) {
	b, lines := buildSample(t, sampleTranscript())
	want := []string{
		"session_meta",
		"event_msg/task_started",
		"event_msg/user_message",
		"response_item/message:user",
		"event_msg/agent_reasoning",
		"response_item/function_call",
		"response_item/function_call_output",
		"event_msg/mcp_tool_call_begin",
		"event_msg/mcp_tool_call_end",
		"event_msg/agent_message",
		"response_item/message:assistant",
		"event_msg/task_complete",
		"event_msg/task_started",
		"event_msg/user_message",
		"response_item/message:user",
		"response_item/function_call",
		"response_item/function_call_output",
		"event_msg/mcp_tool_call_begin",
		"event_msg/mcp_tool_call_end",
		"event_msg/agent_message",
		"response_item/message:assistant",
		"event_msg/agent_message", // 同步标记
		"event_msg/task_complete",
	}
	if got := kinds(lines); !reflect.DeepEqual(got, want) {
		t.Fatalf("行骨架不对：\n得到 %v\n期望 %v", got, want)
	}
	// 可同步的消息 = user / agent / tool-call；thinking 只给界面，不计。
	if b.Turns != 2 || b.Messages != 6 || b.Images != 1 {
		t.Fatalf("Turns/Messages/Images = %d/%d/%d，期望 2/6/1", b.Turns, b.Messages, b.Images)
	}
	// 每个轮次的 id 是 UUIDv7，事件里的 turn_id 与所属轮次对得上。
	turn1 := pl(lines[1])["turn_id"].(string)
	turn2 := pl(lines[12])["turn_id"].(string)
	if !reUUIDv7.MatchString(turn1) || !reUUIDv7.MatchString(turn2) || turn1 == turn2 {
		t.Fatalf("turn_id 不是互不相同的 UUIDv7：%q %q", turn1, turn2)
	}
	if pl(lines[7])["turn_id"] != turn1 || pl(lines[17])["turn_id"] != turn2 {
		t.Fatal("工具事件的 turn_id 与所属轮次对不上")
	}
}

func TestBuildToolCall(t *testing.T) {
	_, lines := buildSample(t, sampleTranscript())

	call := pl(lines[5]) // Bash → exec_command
	if call["name"] != "exec_command" || call["arguments"] != `{"cmd":"go build ./..."}` {
		t.Fatalf("Bash 的 function_call = %v", call)
	}
	// Bash 的输出写成 Codex 旧版 shell 输出的对象格式：再次采集时四个字段都能还原。
	var out map[string]any
	if err := json.Unmarshal([]byte(pl(lines[6])["output"].(string)), &out); err != nil {
		t.Fatalf("Bash 输出不是 JSON：%v", err)
	}
	want := map[string]any{"stdout": "ok", "metadata": map[string]any{"exit_code": float64(0), "duration_seconds": 1.5}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("Bash 输出 = %v，期望 %v", out, want)
	}
	// 四行同一个 call_id；界面上呈现为 server=lumen 的工具卡，文本取 stdout。
	ids := []any{call["call_id"], pl(lines[6])["call_id"], pl(lines[7])["call_id"], pl(lines[8])["call_id"]}
	for _, id := range ids[1:] {
		if id != ids[0] {
			t.Fatalf("工具调用四行的 call_id 不一致：%v", ids)
		}
	}
	if s, _ := ids[0].(string); !reCallID.MatchString(s) {
		t.Fatalf("call_id 形态不对：%q", s)
	}
	if inv := pl(lines[7])["invocation"].(map[string]any); inv["server"] != "lumen" || inv["tool"] != "exec_command" {
		t.Fatalf("Bash 的 invocation = %v", inv)
	}
	if got := uiText(t, lines[8]); got != "ok" {
		t.Fatalf("Bash 卡片文本 = %q", got)
	}

	read := pl(lines[15]) // 其他工具：名字与入参原样
	if read["name"] != "Read" || read["arguments"] != `{"file_path":"./config.go"}` {
		t.Fatalf("Read 的 function_call = %v", read)
	}
	if got := pl(lines[16])["output"]; got != "package config" {
		t.Fatalf("Read 的 output = %v（JSON 字符串应写它的内容）", got)
	}
	inv := pl(lines[17])["invocation"].(map[string]any)
	if inv["tool"] != "Read" || !reflect.DeepEqual(inv["arguments"], map[string]any{"file_path": "./config.go"}) {
		t.Fatalf("Read 的 invocation = %v", inv)
	}
	if got := uiText(t, lines[18]); got != "package config" {
		t.Fatalf("Read 卡片文本 = %q", got)
	}
}

func TestBuildToolEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		msg      transcript.Message
		wantArgs string
		wantOut  string
		wantUI   string
		wantErr  string
	}{
		{"自定义工具的字符串入参包成对象",
			transcript.Message{Type: transcript.MsgToolCall, ToolName: sp("freeform"), Input: json.RawMessage(`"一段自由文本"`), Output: json.RawMessage(`"done"`)},
			`{"input":"一段自由文本"}`, "done", "done", ""},
		{"没有入参",
			transcript.Message{Type: transcript.MsgToolCall, ToolName: sp("mcp__srv__tool"), Input: nil, Output: json.RawMessage(`{"ok":true}`)},
			`{}`, `{"ok":true}`, `{"ok":true}`, ""},
		{"没有输出的 Bash 保留 description",
			transcript.Message{Type: transcript.MsgToolCall, ToolName: sp("Bash"), Input: json.RawMessage(`{"command":"ls -la","description":"看看目录"}`), Output: nil},
			`{"cmd":"ls -la","description":"看看目录"}`, "", "", ""},
		{"没有输出（Write）",
			transcript.Message{Type: transcript.MsgToolCall, ToolName: sp("Write"), Input: json.RawMessage(`{"file_path":"./a.txt","content":"x"}`), Output: nil},
			`{"content":"x","file_path":"./a.txt"}`, "", "", ""},
		{"出错：输出写错误文本，界面 result 是 Err",
			transcript.Message{Type: transcript.MsgToolCall, ToolName: sp("Bash"), Input: json.RawMessage(`{"command":"ls"}`), Output: json.RawMessage(`{"stdout":""}`), Error: sp("command timed out")},
			`{"cmd":"ls"}`, "command timed out", "", "command timed out"},
	}
	skeleton := []string{
		"session_meta", "event_msg/task_started",
		"response_item/function_call", "response_item/function_call_output",
		"event_msg/mcp_tool_call_begin", "event_msg/mcp_tool_call_end",
		"event_msg/agent_message", "event_msg/task_complete",
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{c.msg}}
			_, lines := buildSample(t, tr)
			if got := kinds(lines); !reflect.DeepEqual(got, skeleton) {
				t.Fatalf("行骨架不对：\n得到 %v\n期望 %v", got, skeleton)
			}
			if got := pl(lines[2])["arguments"]; got != c.wantArgs {
				t.Fatalf("arguments = %v，期望 %s", got, c.wantArgs)
			}
			if got := pl(lines[3])["output"]; got != c.wantOut {
				t.Fatalf("output = %v，期望 %q", got, c.wantOut)
			}
			if got := pl(lines[3])["call_id"]; got != pl(lines[2])["call_id"] {
				t.Fatal("function_call 与 function_call_output 的 call_id 不一致")
			}
			result := pl(lines[5])["result"].(map[string]any)
			if c.wantErr != "" {
				if result["Err"] != c.wantErr {
					t.Fatalf("result = %v，期望 Err %q", result, c.wantErr)
				}
				return
			}
			if got := uiText(t, lines[5]); got != c.wantUI {
				t.Fatalf("卡片文本 = %q，期望 %q", got, c.wantUI)
			}
		})
	}
}

func TestBuildTimestamps(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Timestamp: *at("2026-12-10T03:00:10Z"), Messages: []transcript.Message{
		{Type: transcript.MsgUser, Text: "一", Timestamp: at("2026-12-10T03:00:05.500Z")},
		{Type: transcript.MsgAgent, Text: "二", Timestamp: at("2026-12-10T03:00:04Z")}, // 比上一条早：不许倒退
		{Type: transcript.MsgAgent, Text: "三"},                                        // 没有时间：比上一行晚 1 秒
	}}
	_, lines := buildSample(t, tr)
	var prev time.Time
	for i, l := range lines {
		s, _ := l["timestamp"].(string)
		if !reStamp.MatchString(s) {
			t.Fatalf("第 %d 行时间戳不是 UTC 毫秒格式：%q", i+1, s)
		}
		cur, err := time.Parse("2006-01-02T15:04:05.000Z", s)
		if err != nil {
			t.Fatal(err)
		}
		if cur.Before(prev) {
			t.Fatalf("第 %d 行时间倒退：%s 早于 %s", i+1, s, prev)
		}
		prev = cur
	}
	// 会话起始时间取消息时间的最小值（这里比首条用户消息还早：03:00:04）。
	if lines[0]["timestamp"] != "2026-12-10T03:00:04.000Z" {
		t.Fatalf("session_meta.timestamp = %v", lines[0]["timestamp"])
	}
	tc := pl(lines[len(lines)-1])
	end := time.Date(2026, 12, 10, 3, 0, 7, 500_000_000, time.UTC) // 三（+1s）、标记（再 +1s）
	if tc["completed_at"] != float64(end.Unix()) || tc["duration_ms"] != float64(2000) {
		t.Fatalf("task_complete = %v", tc)
	}
}

func TestBuildMarker(t *testing.T) {
	b, lines := buildSample(t, sampleTranscript())
	markerIdx := -1
	for i, l := range lines {
		if kind(l) == "event_msg/agent_message" && strings.Contains(pl(l)["message"].(string), syncMarker) {
			if markerIdx != -1 {
				t.Fatal("同步标记出现了多次")
			}
			markerIdx = i
		}
	}
	if markerIdx == -1 || markerIdx != len(lines)-2 {
		t.Fatalf("同步标记应在最后一条 task_complete 的前一行，实际下标 %d（共 %d 行）", markerIdx, len(lines))
	}
	msg := pl(lines[markerIdx])["message"].(string)
	if !strings.Contains(msg, "@alice") || !strings.Contains(msg, "2026-12-10 04:00") {
		t.Fatalf("同步标记 = %q", msg)
	}
	// 标记只给界面：文件里只出现这一次，说明没有对应的 response_item；
	// last_agent_message 仍是该轮真实的最后一条助手消息。
	if n := strings.Count(string(b.Data), syncMarker); n != 1 {
		t.Fatalf("文件里同步标记出现了 %d 次", n)
	}
	if got := pl(lines[len(lines)-1])["last_agent_message"]; got != "配置在 config.go" {
		t.Fatalf("last_agent_message = %v", got)
	}
	if len(b.Notes) != 1 || b.Notes[0] != "图片 1 张未同步" {
		t.Fatalf("Notes = %v", b.Notes)
	}
}

func TestBuildCarriesNoAuthorConfig(t *testing.T) {
	b, _ := buildSample(t, sampleTranscript())
	raw := string(b.Data)
	for _, forbidden := range []string{"turn_context", "base_instructions", "token_count", "gpt-5-codex", "img-1", `"sha256"`} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("同步文件里不该出现 %q", forbidden)
		}
	}
}

func toolJSON(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("工具入参/输出不是 JSON：%v（%s）", err, raw)
	}
	return v
}

// TestBuildRoundTrip：BuildRollout 的产物再过一遍正向解析器，得到的会话应与原会话
// 逐条一致（thinking 除外——它只写界面事件）。这同时保证 B 的采集能读这份文件。
func TestBuildRoundTrip(t *testing.T) {
	orig := sampleTranscript()
	b, _ := buildSample(t, orig)
	res, err := Convert(b.Data, Options{})
	if err != nil {
		t.Fatalf("Convert(BuildRollout(...)): %v", err)
	}
	var want []transcript.Message
	for _, m := range orig.Messages {
		if m.Type != transcript.MsgThinking {
			want = append(want, m)
		}
	}
	got := res.Transcript.Messages
	if len(got) != len(want) {
		t.Fatalf("消息数：得到 %d，期望 %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Type != want[i].Type || got[i].Text != want[i].Text {
			t.Fatalf("第 %d 条：得到 %s %q，期望 %s %q", i, got[i].Type, got[i].Text, want[i].Type, want[i].Text)
		}
		if want[i].Type != transcript.MsgToolCall {
			continue
		}
		if got[i].ToolName == nil || *got[i].ToolName != *want[i].ToolName {
			t.Fatalf("第 %d 条工具名：得到 %v，期望 %q", i, got[i].ToolName, *want[i].ToolName)
		}
		if !reflect.DeepEqual(toolJSON(t, got[i].Input), toolJSON(t, want[i].Input)) {
			t.Fatalf("第 %d 条 Input：得到 %s，期望 %s", i, got[i].Input, want[i].Input)
		}
		if !reflect.DeepEqual(toolJSON(t, got[i].Output), toolJSON(t, want[i].Output)) {
			t.Fatalf("第 %d 条 Output：得到 %s，期望 %s", i, got[i].Output, want[i].Output)
		}
	}
	if res.Transcript.ID != testBuild.ThreadID || res.Transcript.Source != transcript.SourceCodex {
		t.Fatalf("再次采集的会话 id / 来源 = %q / %q", res.Transcript.ID, res.Transcript.Source)
	}
}

func TestBuildLeadingNonUserAndCommand(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{
		{Type: transcript.MsgAgent, Text: "开场白"},
		{Type: transcript.MsgUser, Text: "问题"},
		{Type: transcript.MsgCommand, Text: "/compact"},
		{Type: transcript.MsgCompactionSummary, Text: "之前的摘要"},
	}}
	b, lines := buildSample(t, tr)
	want := []string{
		"session_meta",
		"event_msg/task_started", // 第一条用户消息之前的内容：没有 user_message 的轮次
		"event_msg/agent_message",
		"response_item/message:assistant",
		"event_msg/task_complete",
		"event_msg/task_started",
		"event_msg/user_message",
		"response_item/message:user",
		"event_msg/task_complete",
		"event_msg/task_started",
		"event_msg/user_message",
		"response_item/message:user",
		"event_msg/agent_message",
		"event_msg/task_complete",
	}
	if got := kinds(lines); !reflect.DeepEqual(got, want) {
		t.Fatalf("行骨架不对：\n得到 %v\n期望 %v", got, want)
	}
	if strings.Contains(string(b.Data), "之前的摘要") {
		t.Fatal("compaction-summary 不该写进文件")
	}
	if b.Turns != 3 || b.Messages != 3 {
		t.Fatalf("Turns/Messages = %d/%d，期望 3/3", b.Turns, b.Messages)
	}
}

func TestBuildErrors(t *testing.T) {
	base := sampleTranscript()
	if _, err := BuildRollout(base, BuildOptions{Cwd: "x", ModelProvider: "p"}); !errors.Is(err, ErrNoThreadID) {
		t.Fatalf("缺线程 id：%v", err)
	}
	if _, err := BuildRollout(base, BuildOptions{ThreadID: "t", ModelProvider: "p"}); !errors.Is(err, ErrNoCwd) {
		t.Fatalf("缺工作目录：%v", err)
	}
	for name, tr := range map[string]*transcript.UnifiedTranscript{
		"没有消息": {Messages: nil},
		"只有思考": {Messages: []transcript.Message{{Type: transcript.MsgThinking, Text: "……"}}},
	} {
		if _, err := BuildRollout(tr, testBuild); !errors.Is(err, ErrEmpty) {
			t.Fatalf("%s：%v，期望 ErrEmpty", name, err)
		}
	}
	// SyncedAt 为零值时用当前时间：只要求不报错、标记里带得上时间。
	b, err := BuildRollout(sampleTranscript(), BuildOptions{ThreadID: "t", Cwd: "x", ModelProvider: "p"})
	if err != nil || !strings.Contains(string(b.Data), syncMarker) {
		t.Fatalf("零值 SyncedAt：%v", err)
	}
}
