# 会话同步到本地 Codex（`lumen pull`）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把平台上的一条 Codex 会话同步到当前用户的本机 Codex（逆转换成原生 rollout 写进 `$CODEX_HOME/sessions/`），用户 `codex resume` 接着聊；入口是桌面壳的详情页按钮和 CLI `lumen pull`。

**Architecture:** 服务端零改动，数据走现成的 `GET /api/transcripts/{id}`（同步者自己的凭据）。逆转换 `codex.BuildRollout` 放在正向解析器同包；编排（取数、校验、落盘、账本、目录建议）放新包 `internal/pull`，全部外部依赖经 `Deps` 注入；壳的本机端点 `GET /api/pull/preview`、`POST /api/pull` 与 CLI 都调它。设计文档：`docs/superpowers/specs/2026-12-10-session-pull-design.md`。

**Tech Stack:** Go 1.27（`encoding/json`、`go-toml/v2`）、React 19 + TanStack Query + Tailwind、bun test。

**执行须知**

- 在隔离 worktree 里执行：`cd "$HOME/.config/superpowers/worktrees/lumen/session-pull"`（分支 `session-pull`）。**不要动主检出 `collab-stage2`**。
- 仓库惯例是 spec / plan / 实现同属一个功能提交，所以各任务末尾不单独提交，由 Task 7 做一次提交。
- `web` 构建会把 `internal/webdist/dist/index.html` 显示成已修改——**不要提交它**（Task 7 的 `git add` 是逐路径的）。
- 下文的 `$WT` 指这个 worktree 的根目录。

---

## 文件结构

| 文件 | 动作 | 职责 |
|---|---|---|
| `internal/transcript/codex/build.go` | 新建 | `BuildRollout`：归一化会话 → Codex rollout（纯函数，不碰文件系统） |
| `internal/transcript/codex/build_test.go` | 新建 | 行形态、工具映射、时间戳、标记、往返、错误 |
| `internal/client/transcript.go` | 新建 | `FetchTranscript`：取会话详情（长超时、流式解码、体积上限） |
| `internal/client/transcript_test.go` | 新建 | 成功 / 404 / 非 JSON / 连不上 |
| `internal/pull/pull.go` | 新建 | `Deps`、`Preview`、`Codex`、目录建议、`DefaultDeps` |
| `internal/pull/errors.go` | 新建 | `Error`（码 + HTTP 状态 + 人话）与服务端错误翻译 |
| `internal/pull/ledger.go` | 新建 | 同步账本 `pull-ledger.json` |
| `internal/pull/install.go` | 新建 | 目录校验、落点路径、原子写、读 provider、生成线程 id |
| `internal/pull/pull_test.go` | 新建 | 编排全流程与各错误码 |
| `internal/pull/install_test.go` | 新建 | 安装层纯函数与账本 |
| `internal/pull/deps_test.go` | 新建 | `DefaultDeps` 的 Codex home 取值（`CODEX_HOME` 优先） |
| `internal/uiconsole/pull.go` | 新建 | 壳的两个本机端点 |
| `internal/uiconsole/pull_test.go` | 新建 | 端点行为 |
| `internal/uiconsole/console.go` | 修改 | `Opts` 两个注入项；端点表与 `LocalAPIPaths()` 各加两行 |
| `cmd/lumen/cmd_ui.go` | 修改 | 给壳接上生产依赖 |
| `cmd/lumen/cmd_pull.go` | 新建 | `lumen pull` |
| `cmd/lumen/cmd_pull_test.go` | 新建 | `parsePullArgs`、`pickSuggestion`、`printPullResult` |
| `cmd/lumen/main.go` | 修改 | 命令表、用法、帮助 |
| `web/src/lib/pull.ts` | 新建 | 错误码 → 人话、建议原因 → 标签（纯函数） |
| `web/test/pull.test.ts` | 新建 | 上面两个函数 |
| `web/src/components/PullDialog.tsx` | 新建 | 同步对话框 |
| `web/src/types.ts` | 修改 | 追加 `Pull*` 四个类型 |
| `web/src/pages/Detail.tsx` | 修改 | 入口按钮 + 挂对话框 |
| `scripts/session-pull-smoke.sh` | 新建 | 隔离环境冒烟 |
| `USAGE.md` | 修改 | §4.3、§11、§13 |
| `docs/superpowers/notes/2026-12-10-session-pull-acceptance.md` | 新建 | 验收记录 |

---

### Task 1: rollout 构建器 `codex.BuildRollout`

**Files:**
- Create: `internal/transcript/codex/build.go`
- Test: `internal/transcript/codex/build_test.go`

- [ ] **Step 1: 写失败的测试**

Create `internal/transcript/codex/build_test.go`:

```go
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
```

- [ ] **Step 2: 运行，确认编译失败**

Run: `cd "$WT" && go test ./internal/transcript/codex/ -count=1`
Expected: FAIL — `undefined: BuildOptions`、`undefined: BuildRollout` 等编译错误。

- [ ] **Step 3: 写实现**

Create `internal/transcript/codex/build.go`:

```go
package codex

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// BuildRollout 是 Convert 的逆运算：把归一化会话重建成 Codex 原生的 rollout（设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md §4）。同步到本地时在
// 同步者的机器上调用——服务端只存归一化结果，原始 rollout 不保留。
//
// 写出来的是 Codex 0.174 的 legacy 双轨格式：response_item 给模型、event_msg 给界面
// （只写 response_item 的话历史在界面上不可见）。只带对话内容，不带原作者的运行
// 配置（模型、provider、沙箱、审批策略、系统指令）：续聊时 Codex 用本机配置补齐。
// 纯函数，不碰文件系统。
type BuildOptions struct {
	ThreadID      string    // 必填：新线程 id（UUID）
	Cwd           string    // 必填：同步者选定的工作目录（绝对路径，原生写法）
	ModelProvider string    // 必填：同步者 Codex 的 model_provider
	Author        string    // 原作者用户名，写进同步标记；可空
	SyncedAt      time.Time // 同步时间，写进同步标记；零值取 time.Now
}

// Built 是重建结果。Data 是完整的 rollout 文件内容（JSONL，以换行结尾）。
type Built struct {
	Data     []byte
	ThreadID string
	Turns    int
	Messages int      // 可同步的消息数（user / agent / tool-call；thinking 不计）
	Images   int      // 没有同步的图片总数
	Notes    []string // 人话提示
}

var (
	ErrNoThreadID = errors.New("codex: BuildRollout 需要线程 id")
	ErrNoCwd      = errors.New("codex: BuildRollout 需要工作目录")
	ErrEmpty      = errors.New("codex: 会话里没有可同步的消息")
)

const (
	syncMarker = "<LUMEN SESSION SYNCED>"
	originator = "lumen"
	cliVersion = "0.0.0"
)

// BuildRollout 把 tr 重建成以 opts.ThreadID 为线程 id 的 rollout。
func BuildRollout(tr *transcript.UnifiedTranscript, opts BuildOptions) (*Built, error) {
	if opts.ThreadID == "" {
		return nil, ErrNoThreadID
	}
	if opts.Cwd == "" {
		return nil, ErrNoCwd
	}
	now := opts.SyncedAt
	if now.IsZero() {
		now = time.Now()
	}
	start, _ := tr.SessionTimes()
	if start.IsZero() {
		start = now
	}

	b := &rolloutBuilder{cursor: start}
	var turns []*turn
	var cur *turn
	out := &Built{ThreadID: opts.ThreadID}
	// finish 把当前轮次收尾。轮次在每条用户消息处切换。
	finish := func() {
		if cur != nil {
			cur.endedAt = b.cursor
			turns = append(turns, cur)
			cur = nil
		}
	}
	for i := range tr.Messages {
		m := &tr.Messages[i]
		out.Images += len(m.Images)
		switch m.Type {
		case transcript.MsgUser, transcript.MsgCommand:
			finish()
			t := b.timeFor(m.Timestamp)
			cur = newTurn(t)
			cur.lines = append(cur.lines,
				rolloutLine{b.stamp(t), "event_msg", evUserMessage{Type: "user_message", Message: m.Text}},
				rolloutLine{b.stamp(t), "response_item", itemMessage{Type: "message", Role: "user",
					Content: []itemContent{{Type: "input_text", Text: m.Text}}}},
			)
			out.Messages++
		case transcript.MsgThinking:
			if m.Text == "" {
				continue
			}
			t := b.timeFor(m.Timestamp)
			cur = startTurn(cur, t)
			cur.lines = append(cur.lines, rolloutLine{b.stamp(t), "event_msg", evAgentReasoning{Type: "agent_reasoning", Text: m.Text}})
		case transcript.MsgAgent:
			if m.Text == "" {
				continue
			}
			t := b.timeFor(m.Timestamp)
			cur = startTurn(cur, t)
			cur.lines = append(cur.lines,
				rolloutLine{b.stamp(t), "event_msg", evAgentMessage{Type: "agent_message", Message: m.Text}},
				rolloutLine{b.stamp(t), "response_item", itemMessage{Type: "message", Role: "assistant",
					Content: []itemContent{{Type: "output_text", Text: m.Text}}}},
			)
			cur.lastAgent = &m.Text
			out.Messages++
		case transcript.MsgToolCall:
			t := b.timeFor(m.Timestamp)
			cur = startTurn(cur, t)
			cur.lines = append(cur.lines, toolCall(cur, t, m, out.Messages, opts.ThreadID)...)
			out.Messages++
		default:
			// compaction-summary 等：Codex 来源不会产生，兜底跳过。
		}
	}
	// 同步标记挂在最后一轮的收尾之前：只给界面，告诉使用者这条会话从哪来。
	if cur != nil {
		mt := b.timeFor(nil)
		cur.lines = append(cur.lines, rolloutLine{b.stamp(mt), "event_msg",
			evAgentMessage{Type: "agent_message", Message: markerMessage(opts.Author, now)}})
	}
	finish()
	if out.Messages == 0 {
		return nil, ErrEmpty
	}

	lines := make([]rolloutLine, 0, out.Messages*3+len(turns)*2+1)
	lines = append(lines, rolloutLine{formatUTC(start), "session_meta", sessionMeta{
		ID: opts.ThreadID, Timestamp: formatUTC(start), Cwd: opts.Cwd,
		Originator: originator, CliVersion: cliVersion, Source: "cli", ModelProvider: opts.ModelProvider,
	}})
	for _, tn := range turns {
		lines = append(lines, rolloutLine{formatUTC(tn.startedAt), "event_msg", evTaskStarted{
			Type: "task_started", TurnID: tn.id, StartedAt: tn.startedAt.Unix(),
		}})
		lines = append(lines, tn.lines...)
		lines = append(lines, rolloutLine{formatUTC(tn.endedAt), "event_msg", evTaskComplete{
			Type: "task_complete", TurnID: tn.id, LastAgentMessage: tn.lastAgent,
			StartedAt: tn.startedAt.Unix(), CompletedAt: tn.endedAt.Unix(),
			DurationMS: tn.endedAt.Sub(tn.startedAt).Milliseconds(),
		}})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// 不转义 < > &：同步标记要能在文件里直接检索到。
	enc.SetEscapeHTML(false)
	for _, l := range lines {
		if err := enc.Encode(l); err != nil {
			return nil, err
		}
	}
	out.Turns = len(turns)
	out.Data = buf.Bytes()
	if out.Images > 0 {
		out.Notes = append(out.Notes, "图片 "+strconv.Itoa(out.Images)+" 张未同步")
	}
	return out, nil
}

// ─── 载荷类型（字段名与顺序照 Codex 自己写的行）──────────────────────────────

// rolloutLine 是 rollout JSONL 的一行（包内解析器有同名局部变量 line，故不叫 line）。
type rolloutLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   any    `json:"payload"`
}

// session_meta 只有这 7 个字段：不写 base_instructions / instructions / git /
// history_mode（缺省即 legacy）。
type sessionMeta struct {
	ID            string `json:"id"`
	Timestamp     string `json:"timestamp"`
	Cwd           string `json:"cwd"`
	Originator    string `json:"originator"`
	CliVersion    string `json:"cli_version"`
	Source        string `json:"source"`
	ModelProvider string `json:"model_provider"`
}

type evTaskStarted struct {
	Type               string `json:"type"`
	TurnID             string `json:"turn_id"`
	StartedAt          int64  `json:"started_at"`
	ModelContextWindow *int64 `json:"model_context_window"` // 恒为 null：这个键必须在，值不知道
}

type evUserMessage struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type evAgentMessage struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type evAgentReasoning struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type itemMessage struct {
	Type    string        `json:"type"`
	Role    string        `json:"role"`
	Content []itemContent `json:"content"`
}

type itemContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type itemFunctionCall struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON 字符串
}

type itemFunctionCallOutput struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"` // JSON 字符串
}

type evMCPToolCall struct {
	Type       string        `json:"type"`
	CallID     string        `json:"call_id"`
	TurnID     string        `json:"turn_id"`
	Invocation mcpInvocation `json:"invocation"`
	Duration   *mcpDuration  `json:"duration,omitempty"`
	Result     *mcpResult    `json:"result,omitempty"`
}

type mcpInvocation struct {
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

type mcpDuration struct {
	Secs  int64 `json:"secs"`
	Nanos int32 `json:"nanos"`
}

// mcpResult 序列化成 {"Ok":{"content":[…]}} 或 {"Err":"…"}（Rust 枚举的外 tagged 形态）。
type mcpResult struct {
	Ok  *mcpOK `json:"Ok,omitempty"`
	Err string `json:"Err,omitempty"`
}

type mcpOK struct {
	Content []mcpContent `json:"content"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type evTaskComplete struct {
	Type             string  `json:"type"`
	TurnID           string  `json:"turn_id"`
	LastAgentMessage *string `json:"last_agent_message"` // 没有助手消息时为 null
	StartedAt        int64   `json:"started_at"`
	CompletedAt      int64   `json:"completed_at"`
	DurationMS       int64   `json:"duration_ms"`
}

// ─── 构建过程的状态 ─────────────────────────────────────────────────────────

// rolloutBuilder.cursor 是上一行的落笔时间：各行时间单调不减的基准。
type rolloutBuilder struct{ cursor time.Time }

// timeFor 取一条消息的落笔时间并推进游标：消息自带时间就用它（不早于游标），
// 没有就比上一行晚 1 秒。
func (b *rolloutBuilder) timeFor(ts *time.Time) time.Time {
	t := b.cursor.Add(time.Second)
	if ts != nil && !ts.IsZero() {
		t = *ts
	}
	if t.Before(b.cursor) {
		t = b.cursor
	}
	b.cursor = t
	return t
}

func (b *rolloutBuilder) stamp(t time.Time) string { return formatUTC(t) }

// turn 是一个轮次：task_started 与 task_complete 之间的全部行。
type turn struct {
	id        string
	startedAt time.Time
	endedAt   time.Time
	lines     []rolloutLine
	lastAgent *string
}

func newTurn(t time.Time) *turn { return &turn{id: uuidV7(t), startedAt: t} }

// startTurn 在还没有轮次时（第一条用户消息之前的内容）开一个没有 user_message 的轮次。
func startTurn(cur *turn, t time.Time) *turn {
	if cur == nil {
		return newTurn(t)
	}
	return cur
}

// toolCall 产出一次工具调用的四行……
func toolCall(tn *turn, t time.Time, m *transcript.Message, seq int, threadID string) []rolloutLine {
	name := "unknown"
	if m.ToolName != nil && *m.ToolName != "" {
		name = *m.ToolName
	}
	callName := name
	if name == "Bash" {
		callName = "exec_command"
	}
	sum := sha256.Sum256([]byte(threadID + ":" + strconv.Itoa(seq)))
	callID := "call_" + hex.EncodeToString(sum[:12])
	args := callArguments(name, m.Input)
	invocation := mcpInvocation{Server: originator, Tool: callName, Arguments: json.RawMessage(args)}
	result := mcpResult{Ok: &mcpOK{Content: []mcpContent{{Type: "text", Text: resultText(name, m.Output)}}}}
	if m.Error != nil && *m.Error != "" {
		result = mcpResult{Err: *m.Error}
	}
	stamp := formatUTC(t)
	return []rolloutLine{
		{stamp, "response_item", itemFunctionCall{Type: "function_call", CallID: callID, Name: callName, Arguments: args}},
		{stamp, "response_item", itemFunctionCallOutput{Type: "function_call_output", CallID: callID, Output: callOutput(name, m.Output, m.Error)}},
		{stamp, "event_msg", evMCPToolCall{Type: "mcp_tool_call_begin", CallID: callID, TurnID: tn.id, Invocation: invocation}},
		{stamp, "event_msg", evMCPToolCall{Type: "mcp_tool_call_end", CallID: callID, TurnID: tn.id, Invocation: invocation,
			Duration: &mcpDuration{Secs: 0, Nanos: 1_000_000}, Result: &result}},
	}
}

// ─── 入参 / 输出的映射 ───────────────────────────────────────────────────────

// callArguments 把归一化 Input 变成 function_call 的 arguments（JSON 字符串）：
// 对象取紧凑文本；别的 JSON（自定义工具的字符串入参）包成 {"input":…}——模型接口
// 只认对象；为空用 {}。Bash 的 command 改名 cmd，其余字段原样带过去。
func callArguments(name string, input json.RawMessage) string {
	if isBlank(input) {
		return "{}"
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(input, &obj) != nil || obj == nil {
		return compactJSON(map[string]json.RawMessage{"input": input})
	}
	if name == "Bash" {
		if cmd, ok := obj["command"]; ok {
			if _, exists := obj["cmd"]; !exists {
				obj["cmd"] = cmd
			}
			delete(obj, "command")
		}
	}
	return compactJSON(obj)
}

// callOutput 把归一化 Output 变成 function_call_output 的 output（恒为字符串）……
func callOutput(name string, output json.RawMessage, errMsg *string) string {
	if errMsg != nil && *errMsg != "" {
		return *errMsg
	}
	if isBlank(output) {
		return ""
	}
	if name == "Bash" {
		if legacy := shellOutput(output); legacy != "" {
			return legacy
		}
	}
	return textOf(output)
}

// resultText 是工具卡上显示的文本：Bash 取 stdout（有 stderr 时另起一行接上），
// 其他工具同 output。
func resultText(name string, output json.RawMessage) string {
	if isBlank(output) {
		return ""
	}
	if name == "Bash" {
		var m map[string]any
		if json.Unmarshal(output, &m) == nil && m != nil {
			stdout, _ := m["stdout"].(string)
			stderr, _ := m["stderr"].(string)
			if stdout != "" || stderr != "" {
				if stderr != "" {
					return stdout + "\n" + stderr
				}
				return stdout
			}
		}
	}
	return textOf(output)
}

// shellOutput 把 Bash 的结构化输出写成 Codex 旧版 shell 输出的对象格式
// {stdout, stderr, metadata:{exit_code, duration_seconds}}。正向解析器
// （tools.go sanitizeShellObject）只认这个格式——这条会话被再次采集时，四个字段
// 才能原样还原。
func shellOutput(output json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(output, &m) != nil || m == nil {
		return ""
	}
	out := map[string]any{}
	if s, _ := m["stdout"].(string); s != "" {
		out["stdout"] = s
	}
	if s, _ := m["stderr"].(string); s != "" {
		out["stderr"] = s
	}
	meta := map[string]any{}
	if code, ok := m["exitCode"].(float64); ok {
		meta["exit_code"] = int64(code)
	}
	if d, ok := m["durationSeconds"].(float64); ok && d > 0 {
		meta["duration_seconds"] = d
	}
	if len(meta) > 0 {
		out["metadata"] = meta
	}
	if len(out) == 0 {
		return ""
	}
	return compactJSON(out)
}

// textOf：JSON 字符串取内容，其余取紧凑 JSON。
func textOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return compactJSON(json.RawMessage(raw))
}

// isBlank：空、null 或空串。
func isBlank(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null")) || bytes.Equal(t, []byte(`""`))
}

// compactJSON 紧凑序列化（不转义 HTML 字符）。
func compactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func markerMessage(author string, at time.Time) string {
	from := ""
	if author != "" {
		from = "来自 @" + author + "，"
	}
	return syncMarker + "\n本会话由 lumen 从团队平台同步而来（" + from + at.Format("2006-01-02 15:04") + "），可以在这里继续对话。"
}

// formatUTC 是 Codex 行内时间戳的写法：UTC、毫秒、字面量 Z。
func formatUTC(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// uuidV7 生成以 t 的毫秒数为前 48 位的 UUIDv7（Codex 自己的 turn id 也是 v7：按时间有序）。
func uuidV7(t time.Time) string {
	var b [16]byte
	binary.BigEndian.PutUint64(b[0:8], uint64(t.UnixMilli())<<16)
	_, _ = rand.Read(b[6:])
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	return hex.EncodeToString(b[0:4]) + "-" + hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" + hex.EncodeToString(b[8:10]) + "-" + hex.EncodeToString(b[10:16])
}
```

- [ ] **Step 4: 运行，确认通过**

Run: `cd "$WT" && go test ./internal/transcript/codex/ -count=1 -v 2>&1 | tail -30`
Expected: 全部 `--- PASS`，`ok  lumen/internal/transcript/codex`；`TestBuildToolCall` 等 `TestBuild*` 共 10 个测试通过，原有的 `convert_test.go` 不受影响。

- [ ] **Step 5: gofmt 与 vet**

Run: `cd "$WT" && gofmt -l internal/transcript/codex/ && go vet ./internal/transcript/codex/`
Expected: `gofmt -l` 无输出；`go vet` 无输出。


---

### Task 2: 取会话详情 `client.FetchTranscript`

现有 `doJSON` 的请求超时是 10 秒，对大会话不够；这里单写一个长超时、流式解码、带体积上限的取数函数。

**Files:**
- Create: `internal/client/transcript.go`
- Test: `internal/client/transcript_test.go`

- [ ] **Step 1: 写失败的测试**

Create `internal/client/transcript_test.go`:

```go
package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

func TestFetchTranscript(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/transcripts/row-1" {
			t.Errorf("请求路径 = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"id":"row-1","source":"codex","sha256":"abc","username":"alice","cwd":"~\\work",` +
			`"transcript":{"v":1,"id":"orig","source":"codex","timestamp":"2026-12-10T03:00:00Z",` +
			`"messages":[{"type":"user","text":"你好"}]}}`))
	}))
	defer srv.Close()

	d, err := FetchTranscript(context.Background(), srv.URL, "tok-1", "row-1")
	if err != nil {
		t.Fatalf("FetchTranscript: %v", err)
	}
	if d.ID != "row-1" || d.Source != "codex" || d.Sha256 != "abc" || d.Username != "alice" {
		t.Fatalf("行字段 = %+v", d)
	}
	if d.Cwd == nil || *d.Cwd != `~\work` {
		t.Fatalf("Cwd = %v", d.Cwd)
	}
	if d.Transcript.Source != transcript.SourceCodex || len(d.Transcript.Messages) != 1 || d.Transcript.Messages[0].Text != "你好" {
		t.Fatalf("Transcript = %+v", d.Transcript)
	}
}

func TestFetchTranscriptErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/transcripts/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		case "/api/transcripts/garbage":
			_, _ = w.Write([]byte("<html>not json</html>"))
		}
	}))
	defer srv.Close()

	_, err := FetchTranscript(context.Background(), srv.URL, "tok", "missing")
	status, code, ok := APIErrorStatus(err)
	if !ok || status != http.StatusNotFound || code != "not_found" {
		t.Fatalf("404 应还原成服务端的状态码与错误码，得到 %v", err)
	}
	if _, err := FetchTranscript(context.Background(), srv.URL, "tok", "garbage"); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("非 JSON 应答应报解码错误，得到 %v", err)
	}
	if _, err := FetchTranscript(context.Background(), "http://127.0.0.1:1", "tok", "row-1"); err == nil {
		t.Fatal("连不上服务器应报错")
	}
}
```

- [ ] **Step 2: 运行，确认编译失败**

Run: `cd "$WT" && go test ./internal/client/ -run TestFetchTranscript -count=1`
Expected: FAIL — `undefined: FetchTranscript`。

- [ ] **Step 3: 写实现**

Create `internal/client/transcript.go`:

```go
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"lumen/internal/transcript"
)

// 取会话详情的口径：会话正文可能有几十 MB，10 秒的通用超时不够；流式解码，
// 另设响应体上限防止异常应答把内存吃光。
const (
	transcriptTimeout  = 2 * time.Minute
	transcriptMaxBytes = 256 << 20
)

// TranscriptDetail 是 GET /api/transcripts/{id} 里同步会话用得到的部分：行字段取
// 判断来源、比对版本（Sha256）、写同步标记（Username）与推目录建议（Cwd）要用的几个，
// 外加归一化会话正文。
type TranscriptDetail struct {
	ID         string                       `json:"id"`
	Source     string                       `json:"source"`
	Sha256     string                       `json:"sha256"`
	Username   string                       `json:"username"`
	Cwd        *string                      `json:"cwd"`
	Transcript transcript.UnifiedTranscript `json:"transcript"`
}

// FetchTranscript 取一条会话的详情（Bearer 认证）。非 2xx 返回 *apiError——
// 「不存在」与「无权查看」在服务端是同一个 404。
func FetchTranscript(ctx context.Context, host, token, id string) (*TranscriptDetail, error) {
	path := "/api/transcripts/" + url.PathEscape(id)
	ctx, cancel := context.WithTimeout(ctx, transcriptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, normalizeHost(host)+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		_ = json.Unmarshal(data, &e)
		return nil, &apiError{Status: resp.StatusCode, Code: e.Error}
	}
	var d TranscriptDetail
	if err := json.NewDecoder(io.LimitReader(resp.Body, transcriptMaxBytes)).Decode(&d); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", path, err)
	}
	return &d, nil
}
```

- [ ] **Step 4: 运行，确认通过**

Run: `cd "$WT" && go test ./internal/client/ -count=1 && gofmt -l internal/client/`
Expected: `ok  lumen/internal/client`；`gofmt -l` 无输出。

---

### Task 3: 同步编排 `internal/pull`

四个文件：错误（`errors.go`）、账本（`ledger.go`）、安装层（`install.go`）、编排（`pull.go`）。先写全部测试，再写实现。

**Files:**
- Create: `internal/pull/errors.go`
- Create: `internal/pull/ledger.go`
- Create: `internal/pull/install.go`
- Create: `internal/pull/pull.go`
- Test: `internal/pull/pull_test.go`
- Test: `internal/pull/install_test.go`
- Test: `internal/pull/deps_test.go`

- [ ] **Step 1: 写失败的测试**

Create `internal/pull/pull_test.go`:

```go
package pull

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/client"
	"lumen/internal/transcript"
)

const testHost = "http://team.example.com:3000"

func timePtr(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// fixture 是一台隔离的"设备"：假服务器（httptest）+ 临时家目录（里面有 Codex home）
// + 临时状态目录。Fetch 走生产的 client.FetchTranscript——取数与错误翻译是真实链路。
type fixture struct {
	srv     *httptest.Server
	detail  *client.TranscriptDetail // nil = 服务器答 404
	status  int                      // 非 0：服务器照这个状态码答 {"error":"boom"}
	fetches atomic.Int32

	home      string
	codexHome string
	stateDir  string
	work      string // 同步时选的工作目录
	localDirs []string
	repos     map[string]string // 本机目录 → 归一化仓库
	now       time.Time
	threadSeq atomic.Int32

	deps Deps
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{repos: map[string]string{}}
	f.home = t.TempDir()
	f.codexHome = filepath.Join(f.home, ".codex")
	f.stateDir = filepath.Join(f.home, "state")
	f.work = filepath.Join(f.home, "proj")
	for _, d := range []string{f.codexHome, f.stateDir, f.work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	f.detail = &client.TranscriptDetail{
		ID: "row-1", Source: "codex", Sha256: "sha-1", Username: "alice",
		Transcript: transcript.UnifiedTranscript{
			V: 1, ID: "orig", Source: transcript.SourceCodex, Timestamp: *timePtr("2026-12-10T03:00:05Z"),
			Messages: []transcript.Message{
				{Type: transcript.MsgUser, Text: "帮我看看 main.go", Timestamp: timePtr("2026-12-10T03:00:00Z"),
					Images: []transcript.ImageRef{{Sha256: "i1"}, {Sha256: "i2"}}},
				{Type: transcript.MsgAgent, Text: "入口在第 12 行", Timestamp: timePtr("2026-12-10T03:00:05Z")},
			},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.fetches.Add(1)
		switch {
		case f.status != 0:
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		case f.detail == nil:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			_ = json.NewEncoder(w).Encode(f.detail)
		}
	}))
	t.Cleanup(f.srv.Close)

	f.deps = Deps{
		Fetch: func(ctx context.Context, _, token, id string) (*client.TranscriptDetail, error) {
			return client.FetchTranscript(ctx, f.srv.URL, token, id)
		},
		CodexHome:     func() (string, error) { return f.codexHome, nil },
		ModelProvider: ReadModelProvider,
		LocalDirs:     func() []string { return f.localDirs },
		ResolveRepo:   func(cwd string) string { return f.repos[cwd] },
		StateDir:      f.stateDir,
		UserHome:      f.home,
		Now:           func() time.Time { return f.now },
		NewThreadID: func() string {
			return fmt.Sprintf("019b0000-0000-4000-8000-%012d", f.threadSeq.Add(1))
		},
	}
	return f
}

func (f *fixture) pull(t *testing.T, id, cwd string) (*Result, error) {
	t.Helper()
	return f.deps.Codex(context.Background(), testHost, "tok", id, cwd)
}

func (f *fixture) preview(t *testing.T, id string) (*Preview, error) {
	t.Helper()
	return f.deps.Preview(context.Background(), testHost, "tok", id)
}

// rolloutFiles 列出 Codex home 下的全部 rollout（临时文件后缀不同，不算）。
func rolloutFiles(t *testing.T, codexHome string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(codexHome, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertCode(t *testing.T, err error, status int, code, messagePart string) {
	t.Helper()
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatalf("错误不是 *pull.Error：%v", err)
	}
	if pe.Status != status || pe.Code != code || !strings.Contains(pe.Message, messagePart) {
		t.Fatalf("错误 = %d %s %q，期望 %d %s 且含 %q", pe.Status, pe.Code, pe.Message, status, code, messagePart)
	}
}

func firstLine(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var l struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(string(data), "\n", 2)[0]), &l); err != nil {
		t.Fatalf("首行不是 JSON：%v", err)
	}
	if l.Type != "session_meta" {
		t.Fatalf("首行应是 session_meta，得到 %s", l.Type)
	}
	return l.Payload
}

func TestCodexInstallsRollout(t *testing.T) {
	f := newFixture(t)
	res, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatalf("Codex: %v", err)
	}
	const thread = "019b0000-0000-4000-8000-000000000001"
	wantPath := rolloutPath(f.codexHome, thread, *timePtr("2026-12-10T03:00:00Z"), time.Local)
	want := Result{
		ThreadID: thread, Path: wantPath, Cwd: f.work, ResumeCommand: "codex resume " + thread,
		Turns: 1, Messages: 2, ImagesSkipped: 2, Notes: []string{"图片 2 张未同步"},
		SyncedAt: "2026-12-10T12:00:00+08:00",
	}
	if !reflect.DeepEqual(*res, want) {
		t.Fatalf("Result = %+v\n期望 %+v", *res, want)
	}
	if files := rolloutFiles(t, f.codexHome); len(files) != 1 || files[0] != wantPath {
		t.Fatalf("落盘文件 = %v，期望 [%s]", files, wantPath)
	}
	meta := firstLine(t, wantPath)
	if meta["cwd"] != f.work || meta["model_provider"] != "openai" || meta["originator"] != "lumen" || meta["id"] != thread {
		t.Fatalf("session_meta = %v", meta)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<LUMEN SESSION SYNCED>") || !strings.Contains(string(data), "@alice") {
		t.Fatal("文件里应有带原作者的同步标记")
	}
	entries := loadLedger(f.stateDir)
	if len(entries) != 1 || entries[0].Host != testHost || entries[0].TranscriptID != "row-1" ||
		entries[0].Sha256 != "sha-1" || entries[0].ThreadID != thread || entries[0].Path != wantPath {
		t.Fatalf("账本 = %+v", entries)
	}
}

func TestCodexIdempotent(t *testing.T) {
	f := newFixture(t)
	first, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.pull(t, "row-1", f.work)
	if err != nil || !again.AlreadySynced || again.ThreadID != first.ThreadID {
		t.Fatalf("第二次同步 = %+v, %v（应直接返回第一次的结果）", again, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("第二次同步不该写文件，现有 %d 个", n)
	}
	// 上次写的文件被用户删了：当作没同步过，重新写一个（新线程 id）。
	if err := os.Remove(first.Path); err != nil {
		t.Fatal(err)
	}
	third, err := f.pull(t, "row-1", f.work)
	if err != nil || third.AlreadySynced || third.ThreadID == first.ThreadID {
		t.Fatalf("文件被删后再同步 = %+v, %v", third, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("应重新写一个文件，现有 %d 个", n)
	}
}

func TestCodexResyncsWhenContentChanged(t *testing.T) {
	f := newFixture(t)
	first, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatal(err)
	}
	f.detail.Sha256 = "sha-2" // 平台上的会话更新了
	second, err := f.pull(t, "row-1", f.work)
	if err != nil || second.AlreadySynced || second.ThreadID == first.ThreadID {
		t.Fatalf("内容更新后再同步 = %+v, %v", second, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 2 {
		t.Fatalf("应是两个文件，现有 %d 个", n)
	}
	entries := loadLedger(f.stateDir)
	if len(entries) != 1 || entries[0].Sha256 != "sha-2" {
		t.Fatalf("同一会话在账本里只留最新一条：%+v", entries)
	}
}

func TestCodexNeverOverwrites(t *testing.T) {
	f := newFixture(t)
	path := rolloutPath(f.codexHome, "019b0000-0000-4000-8000-000000000001", *timePtr("2026-12-10T03:00:00Z"), time.Local)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.pull(t, "row-1", f.work)
	assertCode(t, err, http.StatusConflict, CodeAlreadyExists, "没有覆盖")
	if data, _ := os.ReadFile(path); string(data) != "mine" {
		t.Fatalf("已有文件被改写了：%q", data)
	}
}

func TestCodexTildePath(t *testing.T) {
	f := newFixture(t)
	res, err := f.pull(t, "row-1", "~"+string(filepath.Separator)+"proj")
	if err != nil {
		t.Fatalf("~ 路径应展开到家目录下：%v", err)
	}
	if res.Cwd != f.work {
		t.Fatalf("Cwd = %q，期望 %q", res.Cwd, f.work)
	}
}

func TestCodexErrorCodes(t *testing.T) {
	t.Run("缺参数", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", "  ")
		assertCode(t, err, http.StatusBadRequest, CodeBadRequest, "缺少")
	})
	t.Run("目录不存在", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", filepath.Join(f.home, "nope"))
		assertCode(t, err, http.StatusBadRequest, CodeDirNotFound, "目录不存在")
	})
	t.Run("相对路径", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", "proj")
		assertCode(t, err, http.StatusBadRequest, CodeDirNotFound, "绝对路径")
	})
	t.Run("不是 Codex 会话", func(t *testing.T) {
		f := newFixture(t)
		f.detail.Source = "claude-code"
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadRequest, CodeSourceUnsupported, "claude-code")
	})
	t.Run("会话不存在或无权查看", func(t *testing.T) {
		f := newFixture(t)
		f.detail = nil
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	})
	t.Run("服务器其他错误", func(t *testing.T) {
		f := newFixture(t)
		f.status = http.StatusInternalServerError
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadGateway, CodeServerError, "500")
	})
	t.Run("服务器不可达", func(t *testing.T) {
		f := newFixture(t)
		f.srv.Close()
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadGateway, CodeUnreachable, "连不上服务器")
	})
	t.Run("会话太大", func(t *testing.T) {
		f := newFixture(t)
		old := MaxRolloutBytes
		MaxRolloutBytes = 200
		t.Cleanup(func() { MaxRolloutBytes = old })
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusRequestEntityTooLarge, CodeTooLarge, "会话太大")
	})
	t.Run("没有可同步的消息", func(t *testing.T) {
		f := newFixture(t)
		f.detail.Transcript.Messages = nil
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusUnprocessableEntity, CodeEmpty, "没有可同步的消息")
	})
	t.Run("本机没有 Codex home", func(t *testing.T) {
		f := newFixture(t)
		if err := os.RemoveAll(f.codexHome); err != nil {
			t.Fatal(err)
		}
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusPreconditionFailed, CodeNoCodexHome, "没有检测到 Codex")
		if n := f.fetches.Load(); n != 0 {
			t.Fatalf("目录与 Codex home 的检查应先于取数，实际取了 %d 次", n)
		}
	})
}

func TestCodexLedgerFailureIsNotFatal(t *testing.T) {
	f := newFixture(t)
	// 状态目录的位置放一个文件：账本写不进去。
	if err := os.RemoveAll(f.stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.stateDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatalf("账本写失败不算同步失败：%v", err)
	}
	want := []string{"图片 2 张未同步", "同步账本写入失败"}
	if len(res.Notes) != 2 || res.Notes[0] != want[0] || !strings.HasPrefix(res.Notes[1], want[1]) {
		t.Fatalf("Notes = %v", res.Notes)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("会话文件应已到位，现有 %d 个", n)
	}
}

func TestPreview(t *testing.T) {
	f := newFixture(t)
	sep := string(filepath.Separator)
	own := filepath.Join(f.home, "own")
	repoA := filepath.Join(f.home, "a")
	repoB := filepath.Join(f.home, "b")
	repoC := filepath.Join(f.home, "c")
	for _, d := range []string{own, repoA, repoB, repoC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const repo = "github.com/team/repo"
	other := "github.com/other/x"
	f.detail.Cwd = strPtr("~" + sep + "own") // 详情里的 cwd 是 ~ 折叠的展示格式
	f.detail.Transcript.Git = &transcript.GitContext{Repo: strPtr(repo)}
	f.localDirs = []string{repoA, own, repoB, repoC, ""} // 最近使用在前
	f.repos = map[string]string{repoA: repo, own: repo, repoB: other, repoC: repo}

	pv, err := f.preview(t, "row-1")
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	want := []Suggestion{{Cwd: own, Reason: "own-path"}, {Cwd: repoA, Reason: "same-repo"}, {Cwd: repoC, Reason: "same-repo"}}
	if !pv.Supported || pv.Source != "codex" || pv.Reason != "" || pv.Images != 2 || pv.Synced != nil {
		t.Fatalf("Preview = %+v", pv)
	}
	if !reflect.DeepEqual(pv.Suggestions, want) {
		t.Fatalf("Suggestions = %+v\n期望 %+v（会话原目录在前；同仓库按最近使用；同一目录只留前者）", pv.Suggestions, want)
	}

	// 同步过之后带上账本记录；sha 没变 → current。
	if _, err := f.pull(t, "row-1", f.work); err != nil {
		t.Fatal(err)
	}
	pv, err = f.preview(t, "row-1")
	if err != nil || pv.Synced == nil || !pv.Synced.Current || pv.Synced.ThreadID != "019b0000-0000-4000-8000-000000000001" {
		t.Fatalf("同步后的 Preview = %+v, %v", pv, err)
	}
	// 平台上的会话更新了 → current=false。
	f.detail.Sha256 = "sha-2"
	pv, err = f.preview(t, "row-1")
	if err != nil || pv.Synced == nil || pv.Synced.Current {
		t.Fatalf("会话更新后的 Preview = %+v, %v", pv, err)
	}
}

func TestPreviewUnsupportedAndErrors(t *testing.T) {
	f := newFixture(t)
	f.detail.Source = "claude-code"
	pv, err := f.preview(t, "row-1")
	if err != nil || pv.Supported || pv.Reason != CodeSourceUnsupported || len(pv.Suggestions) != 0 {
		t.Fatalf("非 Codex 会话的 Preview = %+v, %v", pv, err)
	}
	f.detail = nil
	if _, err := f.preview(t, "row-1"); err == nil {
		t.Fatal("会话不存在应报错")
	} else {
		assertCode(t, err, http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	}
	_, err = f.deps.Preview(context.Background(), testHost, "tok", "  ")
	assertCode(t, err, http.StatusBadRequest, CodeBadRequest, "缺少")
}

func strPtr(s string) *string { return &s }

// 详情里的 cwd 不一定是 ~ 折叠的：不在上传者家目录下时存的就是绝对路径。
func TestPreviewAbsoluteCwd(t *testing.T) {
	f := newFixture(t)
	f.detail.Cwd = strPtr(filepath.ToSlash(f.work))
	pv, err := f.preview(t, "row-1")
	want := []Suggestion{{Cwd: f.work, Reason: "own-path"}}
	if err != nil || !reflect.DeepEqual(pv.Suggestions, want) {
		t.Fatalf("Suggestions = %+v, %v\n期望 %+v", pv.Suggestions, err, want)
	}
	// 本机不存在：不给建议，也不报错。
	f.detail.Cwd = strPtr(filepath.Join(f.home, "gone"))
	if pv, err = f.preview(t, "row-1"); err != nil || len(pv.Suggestions) != 0 {
		t.Fatalf("不存在的原目录 = %+v, %v", pv.Suggestions, err)
	}
}
```

Create `internal/pull/install_test.go`:

```go
package pull

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func TestRolloutPathUsesLocalTime(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	// UTC 还是 12-10 23:30，本地已经是 12-11 07:30：目录与文件名都用本地时间。
	start := time.Date(2026, 12, 10, 23, 30, 5, 0, time.UTC)
	got := rolloutPath(filepath.Join("C", "Users", "b", ".codex"), "019b-x", start, cst)
	want := filepath.Join("C", "Users", "b", ".codex", "sessions", "2026", "12", "11",
		"rollout-2026-12-11T07-30-05-019b-x.jsonl")
	if got != want {
		t.Fatalf("rolloutPath = %q\n期望 %q", got, want)
	}
}

func TestReadModelProvider(t *testing.T) {
	home := t.TempDir()
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("没有 config.toml = %q", got)
	}
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte("model = \"gpt-5\"\nmodel_provider = \"my-proxy\"\n\n[model_providers.my-proxy]\nname = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "my-proxy" {
		t.Fatalf("model_provider = %q", got)
	}
	if err := os.WriteFile(cfg, []byte("model = \"gpt-5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("没配 model_provider = %q", got)
	}
	if err := os.WriteFile(cfg, []byte("model_provider = [broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("config.toml 坏了 = %q", got)
	}
}

func TestNewThreadID(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, b := NewThreadID(), NewThreadID()
	if !re.MatchString(a) || !re.MatchString(b) || a == b {
		t.Fatalf("线程 id = %q / %q（应是互不相同的 UUIDv4）", a, b)
	}
}

func TestValidateDir(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	cases := []struct {
		name, in, want, wantCode, wantMsg string
	}{
		{"存在的目录", proj, proj, "", ""},
		{"~ 展开", "~" + sep + "proj", proj, "", ""},
		{"~ 本身", "~", home, "", ""},
		{"不存在的目录", filepath.Join(home, "nope"), "", CodeDirNotFound, "目录不存在"},
		{"是个文件", file, "", CodeDirNotFound, "目录不存在"},
		{"相对路径", "proj", "", CodeDirNotFound, "绝对路径"},
		{"空", "  ", "", CodeDirNotFound, "不能为空"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := validateDir(c.in, home)
			if c.wantCode == "" {
				if err != nil || got != c.want {
					t.Fatalf("validateDir(%q) = %q, %v，期望 %q", c.in, got, err, c.want)
				}
				return
			}
			assertCode(t, err, 400, c.wantCode, c.wantMsg)
		})
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions", "2026", "12", "10")
	path := filepath.Join(dir, "rollout-x.jsonl")
	if err := writeAtomic(path, []byte("{}\n")); err != nil {
		t.Fatalf("writeAtomic（连目录一起建）: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}\n" {
		t.Fatalf("文件内容 = %q, %v", data, err)
	}
	// 改名到位后不留临时文件。
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("目录里应只有落点文件，得到 %v, %v", entries, err)
	}
}

func TestLedgerUpsertAndCap(t *testing.T) {
	var entries []ledgerEntry
	for i := 0; i < ledgerMax+30; i++ {
		entries = upsertLedger(entries, ledgerEntry{Host: "h", TranscriptID: "id-" + strconv.Itoa(i), ThreadID: "t" + strconv.Itoa(i)})
	}
	if len(entries) != ledgerMax {
		t.Fatalf("超过上限应截到 %d 条，得到 %d", ledgerMax, len(entries))
	}
	// 同一个（服务器, 会话行 id）再同步：新记录顶替旧记录并排到最前。
	entries = upsertLedger(entries, ledgerEntry{Host: "h", TranscriptID: "id-5", ThreadID: "t-new"})
	if len(entries) != ledgerMax || entries[0].ThreadID != "t-new" {
		t.Fatalf("upsert 后 = %d 条，首条 %q", len(entries), entries[0].ThreadID)
	}
	n := 0
	for _, e := range entries {
		if e.TranscriptID == "id-5" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("id-5 在账本里出现了 %d 次", n)
	}
	if e := findLedger(entries, "h", "id-5"); e == nil || e.ThreadID != "t-new" {
		t.Fatalf("findLedger = %v", e)
	}
	if e := findLedger(entries, "other-host", "id-5"); e != nil {
		t.Fatalf("账本按服务器区分，别的服务器不该命中：%v", e)
	}

	// 落盘再读回是同一份；账本坏了按空处理。
	dir := t.TempDir()
	if err := saveLedger(dir, entries[:3]); err != nil {
		t.Fatal(err)
	}
	if got := loadLedger(dir); !reflect.DeepEqual(got, entries[:3]) {
		t.Fatalf("读回 = %+v\n期望 %+v", got, entries[:3])
	}
	if err := os.WriteFile(ledgerPath(dir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadLedger(dir); got != nil {
		t.Fatalf("坏账本应按空处理，得到 %+v", got)
	}
}
```

Create `internal/pull/deps_test.go`:

```go
package pull

import (
	"path/filepath"
	"testing"

	"lumen/internal/agentcfg"
)

// Codex home 认 $CODEX_HOME（Codex 自己的规则）；没设时沿用 agent 目录表，再退到家目录。
func TestDefaultDepsCodexHome(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	lookup := func(k string) string { return env[k] }
	tableDir := filepath.Join(home, "from-table")

	if got, _ := DefaultDeps(agentcfg.Config{CodexDir: tableDir}, home, home, lookup).CodexHome(); got != tableDir {
		t.Fatalf("没设 CODEX_HOME = %q，期望沿用目录表 %q", got, tableDir)
	}
	env["CODEX_HOME"] = "  " + filepath.Join(home, "custom") + " "
	if got, _ := DefaultDeps(agentcfg.Config{CodexDir: tableDir}, home, home, lookup).CodexHome(); got != filepath.Join(home, "custom") {
		t.Fatalf("CODEX_HOME = %q，期望取环境变量（去首尾空白）", got)
	}
	delete(env, "CODEX_HOME")
	if got, _ := DefaultDeps(agentcfg.Config{}, home, home, lookup).CodexHome(); got != filepath.Join(home, ".codex") {
		t.Fatalf("目录表没给 = %q，期望家目录下的 .codex", got)
	}
}
```

- [ ] **Step 2: 运行，确认编译失败**

Run: `cd "$WT" && go test ./internal/pull/ -count=1`
Expected: FAIL — 包不存在 / `undefined: Deps` 等编译错误。

- [ ] **Step 3: 写错误类型**

Create `internal/pull/errors.go`:

```go
package pull

import (
	"fmt"
	"net/http"

	"lumen/internal/client"
)

// 同步失败的错误码（壳的本机端点原样放进应答的 error 字段，前端据码给人话）。
const (
	CodeBadRequest        = "bad_request"
	CodeNotLoggedIn       = "not_logged_in"
	CodeNotFound          = "not_found"
	CodeSourceUnsupported = "source_unsupported"
	CodeTooLarge          = "too_large"
	CodeEmpty             = "empty_transcript"
	CodeDirNotFound       = "dir_not_found"
	CodeNoCodexHome       = "codex_home_missing"
	CodeAlreadyExists     = "already_exists"
	CodeServerError       = "server_error"
	CodeUnreachable       = "server_unreachable"
	CodeInternal          = "internal"
)

// Error 是带错误码、HTTP 状态与人话的失败。CLI 只打印 Message；壳的本机端点把
// Status / Code / Message 原样变成应答。
type Error struct {
	Status  int
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s（%v）", e.Message, e.Err)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func fail(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func internalErr(message string, err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal, Message: message, Err: err}
}

// fetchError 把取会话时的失败翻译成同步的错误：服务端的应答按状态码归类
// （「不存在」与「无权查看」在服务端是同一个 404），其余是连不上。
func fetchError(err error) *Error {
	status, code, ok := client.APIErrorStatus(err)
	switch {
	case ok && status == http.StatusNotFound:
		return fail(http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	case ok && status == http.StatusUnauthorized:
		return fail(http.StatusUnauthorized, CodeNotLoggedIn, "登录已失效，请重新登录")
	case ok:
		return fail(http.StatusBadGateway, CodeServerError, fmt.Sprintf("服务器返回 %d %s", status, code))
	default:
		return &Error{Status: http.StatusBadGateway, Code: CodeUnreachable, Message: "连不上服务器", Err: err}
	}
}
```

- [ ] **Step 4: 写账本**

Create `internal/pull/ledger.go`:

```go
package pull

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// 同步账本：<状态目录>/pull-ledger.json。记「哪条会话以哪个版本同步成了哪个线程」——
// 幂等（同版本不重写）与界面上的「已同步」状态都靠它。不进 state.db：那个库被壳
// 长期打开着，且注销时会清 kv；本机有没有这份会话与登录身份无关。
const (
	ledgerName = "pull-ledger.json"
	ledgerMax  = 200
)

type ledgerEntry struct {
	Host         string `json:"host"`
	TranscriptID string `json:"transcriptId"` // 会话行 id
	Sha256       string `json:"sha256"`       // 同步时平台上的版本
	ThreadID     string `json:"threadId"`
	Path         string `json:"path"`
	Cwd          string `json:"cwd"`
	SyncedAt     string `json:"syncedAt"`
}

func ledgerPath(stateDir string) string { return filepath.Join(stateDir, ledgerName) }

// loadLedger 读账本；不存在或内容坏了都按空账本处理（最坏后果是重复写一个文件）。
func loadLedger(stateDir string) []ledgerEntry {
	data, err := os.ReadFile(ledgerPath(stateDir))
	if err != nil {
		return nil
	}
	var entries []ledgerEntry
	if json.Unmarshal(data, &entries) != nil {
		return nil
	}
	return entries
}

// findLedger 按（服务器, 会话行 id）找记录。
func findLedger(entries []ledgerEntry, host, transcriptID string) *ledgerEntry {
	for i := range entries {
		if entries[i].Host == host && entries[i].TranscriptID == transcriptID {
			return &entries[i]
		}
	}
	return nil
}

// upsertLedger 把记录放到最前，同一个（服务器, 会话行 id）的旧记录丢掉，整体截到上限。
func upsertLedger(entries []ledgerEntry, e ledgerEntry) []ledgerEntry {
	out := make([]ledgerEntry, 0, ledgerMax)
	out = append(out, e)
	for _, old := range entries {
		if len(out) >= ledgerMax {
			break
		}
		if old.Host == e.Host && old.TranscriptID == e.TranscriptID {
			continue
		}
		out = append(out, old)
	}
	return out
}

// saveLedger 先写临时文件再改名；stateDir 不存在就建（只跑过 CLI 的机器上可能还没有）。
func saveLedger(stateDir string, entries []ledgerEntry) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	path := ledgerPath(stateDir)
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
```

- [ ] **Step 5: 写安装层**

Create `internal/pull/install.go`:

```go
package pull

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// MaxRolloutBytes 是重建结果的体积上限。正常会话几 MB 以内；超限说明源头异常，直接
// 拒绝而不是写一个 Codex 也读不动的文件。是变量：测试调小它。
var MaxRolloutBytes = 64 << 20

// NewThreadID 生成新线程 id（随机 UUIDv4）。不复用原作者的会话 id：同步出来的是
// 本机的一条新会话。
func NewThreadID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[0:4]) + "-" + hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" + hex.EncodeToString(b[8:10]) + "-" + hex.EncodeToString(b[10:16])
}

// ReadModelProvider 读 <codexHome>/config.toml 根表的 model_provider。会话元数据里的
// provider 会被 Codex 原样使用，必须是同步者自己配的那个（缺它 resume 直接报
// modelProviderNotConfigured）。文件不存在、读不懂或没配都用 "openai"。
func ReadModelProvider(codexHome string) string {
	const fallback = "openai"
	data, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return fallback
	}
	var cfg struct {
		ModelProvider string `toml:"model_provider"`
	}
	if toml.Unmarshal(data, &cfg) != nil {
		return fallback
	}
	if v := strings.TrimSpace(cfg.ModelProvider); v != "" {
		return v
	}
	return fallback
}

// validateDir 校验同步时选的工作目录并返回规范化后的路径。接受 ~ 开头的路径（用
// 当前用户家目录展开），其余必须是绝对路径；必须是已存在的目录。Codex 自己不校验
// cwd 是否存在——不在这里拦，用户一续聊就落在一个不存在的目录里。
func validateDir(raw, home string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录不能为空")
	}
	if expanded, ok := expandHome(p, home); ok {
		p = expanded
	}
	if !filepath.IsAbs(p) {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录必须是绝对路径："+p)
	}
	p = filepath.Clean(p)
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录不存在："+p)
	}
	return p, nil
}

// expandHome 把 ~/x 展开成 <home>/x；不是 ~ 开头或没有家目录时 ok=false。
func expandHome(p, home string) (string, bool) {
	if home == "" || (p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`)) {
		return "", false
	}
	return filepath.Join(home, filepath.FromSlash(strings.TrimLeft(p[1:], `/\`))), true
}

// rolloutPath 算落点：<codexHome>/sessions/<YYYY>/<MM>/<DD>/rollout-<YYYY-MM-DDTHH-MM-SS>-<线程 id>.jsonl。
// 日期时间取会话起始时间在 loc（本地时区）的表示——与 Codex 自己写文件的做法一致
// （precompute_new_rollout_path 用 now_local）。loc 由调用方传，测试才不依赖机器时区。
func rolloutPath(codexHome, threadID string, start time.Time, loc *time.Location) string {
	local := start.In(loc)
	name := "rollout-" + local.Format("2006-01-02T15-04-05") + "-" + threadID + ".jsonl"
	return filepath.Join(codexHome, "sessions", local.Format("2006"), local.Format("01"), local.Format("02"), name)
}

// writeAtomic 先写同目录的临时文件，落盘后改名到位；任何一步失败都删掉临时文件。
// 临时文件名不以 .jsonl 结尾，Codex 的扫描不会读到半截文件。
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".lumen-tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }() // 改名成功后临时文件已不存在，这一下是空操作
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
```

- [ ] **Step 6: 写编排**

Create `internal/pull/pull.go`:

```go
// Package pull 把平台上的会话同步到本机的 agent（设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md）。v1 只做 Codex → Codex：
// 用登录态取回归一化会话 → 逆转换成 rollout → 写进 Codex home 的 sessions/。
// 桌面壳的本机端点与 `lumen pull` 共用这一条实现链；全部外部依赖经 Deps 注入，
// 测试不碰真实环境。
package pull

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/transcript"
	"lumen/internal/transcript/codex"
	"lumen/internal/watcher"
)

// Deps 是同步用到的全部外部依赖。生产值见 DefaultDeps；测试逐项替换。
type Deps struct {
	// Fetch 用登录态取会话详情（生产 = client.FetchTranscript）。
	Fetch func(ctx context.Context, host, token, transcriptID string) (*client.TranscriptDetail, error)
	// CodexHome 返回 Codex home（$CODEX_HOME，否则 ~/.codex）。
	CodexHome func() (string, error)
	// ModelProvider 读 Codex home 里 config.toml 的 model_provider。
	ModelProvider func(codexHome string) string
	// LocalDirs 返回本机 agent 会话用过的工作目录（最近使用在前），用于目录建议。
	LocalDirs func() []string
	// ResolveRepo 从目录读 git origin，返回归一化的 host/owner/repo；没有返回 ""。
	ResolveRepo func(cwd string) string
	// StateDir 是 lumen 状态目录（放同步账本）。
	StateDir string
	// UserHome 是当前用户家目录（展开 ~）。
	UserHome string
	// Now / NewThreadID 供测试注入；nil 用真实实现。
	Now         func() time.Time
	NewThreadID func() string
}

// Preview 是「同步前先看看」的结果：这条会话能不能同步、建议写到哪个目录、
// 以前同步过没有。
type Preview struct {
	Supported   bool         `json:"supported"`
	Source      string       `json:"source"`
	Reason      string       `json:"reason,omitempty"` // supported=false 的原因
	Suggestions []Suggestion `json:"suggestions"`
	Synced      *SyncedInfo  `json:"synced"`
	Images      int          `json:"images"` // 会话里的图片总数（图片不同步）
}

// Suggestion 是一个建议的工作目录。
type Suggestion struct {
	Cwd    string `json:"cwd"`
	Reason string `json:"reason"` // own-path：会话原目录；same-repo：本机用过的同仓库目录
}

// SyncedInfo 是账本里这条会话的同步记录。
type SyncedInfo struct {
	ThreadID string `json:"threadId"`
	Path     string `json:"path"`
	Cwd      string `json:"cwd"`
	SyncedAt string `json:"syncedAt"`
	Current  bool   `json:"current"` // 账本里的 sha256 仍是平台上的当前值
}

// Result 是一次同步的结果。transcriptID 在各处都指**会话行 id**（TranscriptRow.ID，
// 即详情页地址 /t/<id> 里那一个），不是原始会话的 transcriptId。
type Result struct {
	ThreadID      string   `json:"threadId"`
	Path          string   `json:"path"`
	Cwd           string   `json:"cwd"`
	ResumeCommand string   `json:"resumeCommand"`
	AlreadySynced bool     `json:"alreadySynced"` // 同版本已同步过，这次没有写文件
	Turns         int      `json:"turns"`
	Messages      int      `json:"messages"`
	ImagesSkipped int      `json:"imagesSkipped"`
	Notes         []string `json:"notes"`
	SyncedAt      string   `json:"syncedAt"`
}

// Preview 取会话详情并算出目录建议与同步状态。来源不支持时不是错误：
// Supported=false、Reason=source_unsupported。
func (d Deps) Preview(ctx context.Context, host, token, transcriptID string) (*Preview, error) {
	id := strings.TrimSpace(transcriptID)
	if id == "" {
		return nil, fail(http.StatusBadRequest, CodeBadRequest, "缺少会话 id")
	}
	det, err := d.Fetch(ctx, host, token, id)
	if err != nil {
		return nil, fetchError(err)
	}
	pv := &Preview{Source: det.Source, Suggestions: []Suggestion{}, Images: countImages(&det.Transcript)}
	if det.Source != string(transcript.SourceCodex) {
		pv.Reason = CodeSourceUnsupported
		return pv, nil
	}
	pv.Supported = true
	pv.Suggestions = d.suggestions(det)
	if e := findLedger(loadLedger(d.StateDir), host, id); e != nil {
		pv.Synced = &SyncedInfo{
			ThreadID: e.ThreadID, Path: e.Path, Cwd: e.Cwd, SyncedAt: e.SyncedAt,
			Current: e.Sha256 == det.Sha256,
		}
	}
	return pv, nil
}

// Codex 把一条 Codex 会话同步到本机 Codex：取数 → 幂等检查 → 重建 → 落盘 → 记账。
// 同版本已同步过（且文件还在）时直接返回原结果，不写文件。
func (d Deps) Codex(ctx context.Context, host, token, transcriptID, cwd string) (*Result, error) {
	id := strings.TrimSpace(transcriptID)
	if id == "" || strings.TrimSpace(cwd) == "" {
		return nil, fail(http.StatusBadRequest, CodeBadRequest, "缺少会话 id 或目录")
	}
	// 便宜的检查放在取数之前：目录不对、本机没有 Codex 时不用白等一次下载。
	dir, err := validateDir(cwd, d.UserHome)
	if err != nil {
		return nil, err
	}
	codexHome, err := d.CodexHome()
	if err != nil {
		return nil, internalErr("定位 Codex home 失败", err)
	}
	if st, err := os.Stat(codexHome); err != nil || !st.IsDir() {
		return nil, fail(http.StatusPreconditionFailed, CodeNoCodexHome,
			"本机没有检测到 Codex（"+codexHome+" 不存在）：先打开一次 Codex 再同步")
	}
	det, err := d.Fetch(ctx, host, token, id)
	if err != nil {
		return nil, fetchError(err)
	}
	if det.Source != string(transcript.SourceCodex) {
		return nil, fail(http.StatusBadRequest, CodeSourceUnsupported, "只支持 Codex 会话，这条会话来自 "+det.Source)
	}
	now := d.now()
	ledger := loadLedger(d.StateDir)
	if e := findLedger(ledger, host, id); e != nil && e.Sha256 == det.Sha256 {
		if _, err := os.Stat(e.Path); err == nil {
			return resultFrom(e, true), nil
		}
	}

	threadID := d.newThreadID()
	built, err := codex.BuildRollout(&det.Transcript, codex.BuildOptions{
		ThreadID: threadID, Cwd: dir, ModelProvider: d.provider(codexHome),
		Author: det.Username, SyncedAt: now,
	})
	if errors.Is(err, codex.ErrEmpty) {
		return nil, fail(http.StatusUnprocessableEntity, CodeEmpty, "这条会话里没有可同步的消息")
	}
	if err != nil {
		return nil, internalErr("重建会话失败", err)
	}
	if len(built.Data) > MaxRolloutBytes {
		return nil, fail(http.StatusRequestEntityTooLarge, CodeTooLarge, fmt.Sprintf(
			"会话太大（%d MB），超过上限 %d MB", len(built.Data)>>20, MaxRolloutBytes>>20))
	}
	start, _ := det.Transcript.SessionTimes()
	if start.IsZero() {
		start = now
	}
	path := rolloutPath(codexHome, threadID, start, time.Local)
	// 永远新建：线程 id 是随机的，撞车实际不会发生；真撞上也不覆盖。
	if _, err := os.Lstat(path); err == nil {
		return nil, fail(http.StatusConflict, CodeAlreadyExists, "目标文件已存在，没有覆盖："+path)
	}
	if err := writeAtomic(path, built.Data); err != nil {
		return nil, internalErr("写入会话文件失败", err)
	}

	e := ledgerEntry{
		Host: host, TranscriptID: id, Sha256: det.Sha256, ThreadID: threadID,
		Path: path, Cwd: dir, SyncedAt: now.Format(time.RFC3339),
	}
	res := resultFrom(&e, false)
	res.Turns, res.Messages, res.ImagesSkipped = built.Turns, built.Messages, built.Images
	res.Notes = append([]string{}, built.Notes...)
	// 账本写失败不算同步失败：文件已经到位了。
	if err := saveLedger(d.StateDir, upsertLedger(ledger, e)); err != nil {
		res.Notes = append(res.Notes, "同步账本写入失败（不影响本次同步）："+err.Error())
	}
	return res, nil
}

// DefaultDeps 组装生产依赖。agents 须已 Fill（Claude / ZCode 的目录与 Codex 的缺省
// 目录都在里面）；stateDir 是 watcher.StateDir()，userHome 是家目录，lookupEnv 读
// 环境变量（生产 os.Getenv）。
//
// Codex home 认 $CODEX_HOME——这是 Codex 自己的规则，同步出来的会话得写在 Codex 会
// 去读的地方。agentcfg 的目录表有意不读它（采集范围保持现状），所以这里单独判。
func DefaultDeps(agents agentcfg.Config, stateDir, userHome string, lookupEnv func(string) string) Deps {
	codexHome := ""
	if lookupEnv != nil {
		codexHome = strings.TrimSpace(lookupEnv("CODEX_HOME"))
	}
	if codexHome == "" {
		codexHome = agents.CodexDir
	}
	if codexHome == "" {
		codexHome = filepath.Join(userHome, ".codex")
	}
	return Deps{
		Fetch:         client.FetchTranscript,
		CodexHome:     func() (string, error) { return codexHome, nil },
		ModelProvider: ReadModelProvider,
		LocalDirs:     func() []string { return localSessionDirs(agents) },
		ResolveRepo:   resolveRepo,
		StateDir:      stateDir,
		UserHome:      userHome,
		Now:           time.Now,
		NewThreadID:   NewThreadID,
	}
}

// suggestions 算目录建议：① 会话原目录在本机存在；② 本机 agent 会话用过、且 git
// origin 与会话所属仓库相同的目录。两类命中同一目录时只留前者。
func (d Deps) suggestions(det *client.TranscriptDetail) []Suggestion {
	var out []Suggestion
	seen := make(map[string]bool)
	add := func(dir, reason string) {
		dir = filepath.Clean(dir)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Suggestion{Cwd: dir, Reason: reason})
	}
	// 详情里的 cwd 在上传者家目录下时是 ~ 折叠的展示格式，否则就是绝对路径：两种都
	// 要认，在本机存在才给出。
	if det.Cwd != nil {
		cwd := strings.TrimSpace(*det.Cwd)
		if expanded, ok := expandHome(cwd, d.UserHome); ok {
			cwd = expanded
		}
		if filepath.IsAbs(cwd) {
			if st, err := os.Stat(cwd); err == nil && st.IsDir() {
				add(cwd, reasonOwnPath)
			}
		}
	}
	var repo string
	if det.Transcript.Git != nil && det.Transcript.Git.Repo != nil {
		repo = *det.Transcript.Git.Repo
	}
	if repo != "" && d.LocalDirs != nil && d.ResolveRepo != nil {
		for i, dir := range d.LocalDirs() {
			if i >= suggestionScanLimit {
				break
			}
			if strings.TrimSpace(dir) == "" {
				continue
			}
			if d.ResolveRepo(dir) == repo {
				add(dir, reasonSameRepo)
			}
		}
	}
	return out
}

// 目录建议的原因。
const (
	reasonOwnPath  = "own-path"  // 会话原目录在本机存在
	reasonSameRepo = "same-repo" // 本机 agent 会话用过、且与会话同仓库的目录
)

// suggestionScanLimit 是算同仓库目录时最多看多少个本机目录（每个都要读一次 .git/config）。
const suggestionScanLimit = 40

// localSessionDirs 取本机 agent 会话用过的工作目录，最近使用在前、去重。
func localSessionDirs(agents agentcfg.Config) []string {
	files, _ := watcher.Discover(watcher.DiscoverConfig{
		CodexDir:  agents.CodexDir,
		ClaudeDir: agents.ClaudeDir,
		ZcodeDir:  agents.Homes["zcode"],
		Limit:     100,
	})
	seen := make(map[string]bool)
	out := []string{}
	for _, f := range files {
		dir := strings.TrimSpace(f.Cwd)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, dir)
	}
	return out
}

// resolveRepo 复用采集上传时的仓库识别（watcher.ResolveRepoID：读 .git/config 的 origin，
// 归一成小写 host/owner/repo），保证与会话的 Git.Repo 是同一口径。
func resolveRepo(cwd string) string {
	if r := watcher.ResolveRepoID(cwd); r != nil {
		return *r
	}
	return ""
}

func countImages(tr *transcript.UnifiedTranscript) int {
	n := 0
	for i := range tr.Messages {
		n += len(tr.Messages[i].Images)
	}
	return n
}

func resultFrom(e *ledgerEntry, already bool) *Result {
	return &Result{
		ThreadID: e.ThreadID, Path: e.Path, Cwd: e.Cwd,
		ResumeCommand: "codex resume " + e.ThreadID, AlreadySynced: already,
		Notes: []string{}, SyncedAt: e.SyncedAt,
	}
}

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d Deps) newThreadID() string {
	if d.NewThreadID != nil {
		return d.NewThreadID()
	}
	return NewThreadID()
}

func (d Deps) provider(codexHome string) string {
	if d.ModelProvider != nil {
		return d.ModelProvider(codexHome)
	}
	return "openai"
}
```

- [ ] **Step 7: 运行，确认通过**

Run: `cd "$WT" && go test ./internal/pull/ -count=1 -v 2>&1 | tail -60`
Expected: 全部 `--- PASS`，末行 `ok  	lumen/internal/pull`。测试清单：`TestCodexInstallsRollout`、`TestCodexIdempotent`、`TestCodexResyncsWhenContentChanged`、`TestCodexNeverOverwrites`、`TestCodexTildePath`、`TestCodexErrorCodes`（10 个子测试）、`TestCodexLedgerFailureIsNotFatal`、`TestPreview`、`TestPreviewUnsupportedAndErrors`、`TestPreviewAbsoluteCwd`、`TestRolloutPathUsesLocalTime`、`TestReadModelProvider`、`TestNewThreadID`、`TestValidateDir`（7 个子测试）、`TestWriteAtomic`、`TestLedgerUpsertAndCap`、`TestDefaultDepsCodexHome`。

- [ ] **Step 8: gofmt 与 vet**

Run: `cd "$WT" && gofmt -w internal/pull internal/client internal/transcript/codex && go vet ./internal/pull/ ./internal/client/ ./internal/transcript/codex/`
Expected: `go vet` 无输出。


---

### Task 4: 壳的本机端点 `GET /api/pull/preview`、`POST /api/pull`

实现不在壳里：`Opts` 多两个注入项，由 cmd 层接上 `internal/pull`（与 `lumen pull` 同一条链）。

**Files:**
- Create: `internal/uiconsole/pull.go`
- Modify: `internal/uiconsole/console.go`（包注释两处、`Opts` 两个字段、`Console` 一个字段、端点表两行、`LocalAPIPaths()` 两行、import 一行）
- Modify: `cmd/lumen/cmd_ui.go`（构造依赖 + `Opts` 两行 + import）
- Test: `internal/uiconsole/pull_test.go`

- [ ] **Step 1: 写失败的测试**

Create `internal/uiconsole/pull_test.go`:

```go
package uiconsole

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"lumen/internal/pull"
)

// 会话同步的本机端点（设计 2026-12-10-session-pull-design.md §6）：实现全部经 Opts
// 注入（与 `lumen pull` 同一条链），这里只测端点自己的事——登录态、参数、错误码到
// HTTP 状态的映射、未注入时的口径、方法匹配。
func TestPullEndpoints(t *testing.T) {
	f := newFixture(t)
	var seenHost, seenToken string
	f.start(t, func(o *Opts) {
		o.PullPreview = func(ctx context.Context, host, token, id string) (*pull.Preview, error) {
			seenHost, seenToken = host, token
			if id == "" {
				return nil, &pull.Error{Status: http.StatusBadRequest, Code: pull.CodeBadRequest, Message: "缺少会话 id"}
			}
			return &pull.Preview{Supported: true, Source: "codex",
				Suggestions: []pull.Suggestion{{Cwd: `C:\work\demo`, Reason: "same-repo"}}, Images: 2}, nil
		}
		o.PullCodex = func(ctx context.Context, host, token, id, cwd string) (*pull.Result, error) {
			switch cwd {
			case "missing":
				return nil, &pull.Error{Status: http.StatusBadRequest, Code: pull.CodeDirNotFound, Message: "目录不存在：missing"}
			case "boom":
				return nil, errors.New("disk on fire")
			}
			return &pull.Result{ThreadID: "t-1", Path: `C:\c\s\rollout-x.jsonl`, Cwd: cwd,
				ResumeCommand: "codex resume t-1", Notes: []string{}, SyncedAt: "2026-12-10T12:00:00+08:00"}, nil
		}
	})

	// 未登录 → 401（两个端点都是）。
	if code, _, _ := f.do(t, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil, true); code != http.StatusUnauthorized {
		t.Fatalf("未登录的 preview = %d，期望 401", code)
	}
	if code, _, _ := f.do(t, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work`}, true); code != http.StatusUnauthorized {
		t.Fatalf("未登录的 pull = %d，期望 401", code)
	}
	f.authErr = nil

	code, m := pullJSON(t, f, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil)
	if code != http.StatusOK || m["supported"] != true || m["images"] != float64(2) {
		t.Fatalf("preview = %d %v", code, m)
	}
	if suggestions, _ := m["suggestions"].([]any); len(suggestions) != 1 || suggestions[0].(map[string]any)["reason"] != "same-repo" {
		t.Fatalf("suggestions = %v", m["suggestions"])
	}
	if seenHost != f.serverURL || seenToken != "tok-xxxxxxxx" {
		t.Fatalf("登录态没传进去：host=%q token=%q", seenHost, seenToken)
	}

	code, m = pullJSON(t, f, http.MethodGet, "/api/pull/preview", nil) // 缺 id：实现层报 400，带人话
	if code != http.StatusBadRequest || m["error"] != pull.CodeBadRequest || m["message"] != "缺少会话 id" {
		t.Fatalf("缺 id 的 preview = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work\demo`})
	if code != http.StatusOK || m["threadId"] != "t-1" || m["resumeCommand"] != "codex resume t-1" {
		t.Fatalf("pull = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": "missing"})
	if code != http.StatusBadRequest || m["error"] != pull.CodeDirNotFound || m["message"] != "目录不存在：missing" {
		t.Fatalf("目录不存在的 pull = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": "boom"})
	if code != http.StatusInternalServerError || m["error"] != "internal" || m["message"] != "同步失败：disk on fire" {
		t.Fatalf("非 pull.Error 的失败 = %d %v", code, m)
	}

	if code, _, _ := f.do(t, http.MethodPost, "/api/pull", nil, true); code != http.StatusBadRequest {
		t.Fatalf("空请求体 = %d，期望 400", code)
	}
	// 本机端点表按方法精确匹配。
	if code, _, _ := f.do(t, http.MethodGet, "/api/pull", nil, true); code != http.StatusNotFound {
		t.Fatalf("GET /api/pull = %d，期望 404", code)
	}
	if code, _, _ := f.do(t, http.MethodPost, "/api/pull/preview", map[string]string{}, true); code != http.StatusNotFound {
		t.Fatalf("POST /api/pull/preview = %d，期望 404", code)
	}
}

func TestPullEndpointsNotConfigured(t *testing.T) {
	f := newFixture(t)
	f.authErr = nil
	f.start(t, nil) // 没注入 PullPreview / PullCodex
	code, m := pullJSON(t, f, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil)
	if code != http.StatusInternalServerError || m["error"] != "not_configured" {
		t.Fatalf("未注入的 preview = %d %v", code, m)
	}
	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work`})
	if code != http.StatusInternalServerError || m["error"] != "not_configured" {
		t.Fatalf("未注入的 pull = %d %v", code, m)
	}
}

// pullJSON 发请求并解 JSON 应答（成功与失败应答都是 JSON）。
func pullJSON(t *testing.T, f *fixture, method, path string, body any) (int, map[string]any) {
	t.Helper()
	code, data, _ := f.do(t, method, path, body, true)
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s %s 的应答不是 JSON（%d）：%v\n%s", method, path, code, err, data)
	}
	return code, m
}
```

- [ ] **Step 2: 运行，确认编译失败**

Run: `cd "$WT" && go test ./internal/uiconsole/ -run TestPullEndpoints -count=1`
Expected: FAIL — `undefined: field PullPreview`、路由不存在等编译错误。

- [ ] **Step 3: 写端点**

Create `internal/uiconsole/pull.go`:

```go
package uiconsole

import (
	"errors"
	"net/http"

	"lumen/internal/pull"
)

// ─── 会话同步到本地（设计 2026-12-10-session-pull-design.md §6）────────────────
// 实现不在壳里：Opts.PullPreview / PullCodex 由 cmd 层接上 internal/pull（与
// `lumen pull` 同一条实现链）。这里只管登录态、参数与错误码到 HTTP 状态的映射。

// handlePullPreview：GET /api/pull/preview?transcriptId=<会话行 id> —— 这条会话
// 能不能同步、建议写到哪个目录、以前同步过没有。
func (c *Console) handlePullPreview(w http.ResponseWriter, r *http.Request) {
	host, token, ok := c.pullAuth(w)
	if !ok {
		return
	}
	if c.opts.PullPreview == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	pv, err := c.opts.PullPreview(r.Context(), host, token, r.URL.Query().Get("transcriptId"))
	if err != nil {
		writePullError(w, err)
		return
	}
	writeJSON(w, pv)
}

// handlePull：POST /api/pull {transcriptId, cwd}。串行化：同步账本是整读整写的
// 一个文件，壳里同时来两个同步会互相覆盖。
func (c *Console) handlePull(w http.ResponseWriter, r *http.Request) {
	host, token, ok := c.pullAuth(w)
	if !ok {
		return
	}
	if c.opts.PullCodex == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	var req struct {
		TranscriptID string `json:"transcriptId"`
		Cwd          string `json:"cwd"`
	}
	if !readBody(w, r, &req) {
		return
	}
	c.pullMu.Lock()
	defer c.pullMu.Unlock()
	res, err := c.opts.PullCodex(r.Context(), host, token, req.TranscriptID, req.Cwd)
	if err != nil {
		writePullError(w, err)
		return
	}
	writeJSON(w, res)
}

// pullAuth 取登录态；没有就按 401 答（界面的请求层会带用户去登录）。
func (c *Console) pullAuth(w http.ResponseWriter) (host, token string, ok bool) {
	host, token, err := c.opts.LoadAuth()
	if err != nil || host == "" {
		writeErr(w, http.StatusUnauthorized, "not_logged_in")
		return "", "", false
	}
	return host, token, true
}

// writePullError：pull.Error 带着状态码、错误码与人话，原样变成应答；别的错误是壳
// 这一层的意外。
func writePullError(w http.ResponseWriter, err error) {
	var pe *pull.Error
	if errors.As(err, &pe) {
		writeErrDetail(w, pe.Status, pe.Code, pe.Message)
		return
	}
	writeErrDetail(w, http.StatusInternalServerError, pull.CodeInternal, "同步失败："+err.Error())
}
```

- [ ] **Step 4: 改 `console.go`（七处小改动）**

4a. import：在 `"lumen/internal/library"` 之后加一行

```go
	"lumen/internal/pull"
```

4b. 包注释两处（文档口径）：

```go
//   - 本机端点：状态总览、团队仓库对账、hook 采集、会话同步到本地——与 CLI 同一条实现链；
```

```go
// `lumen sync` 同一实现），会话同步走 internal/pull（与 `lumen pull` 同一实现），
// 登录 / 注销走 client 的同一组函数，全部依赖经 Opts 注入，测试不碰真实环境。
```

（第一处是整行替换；第二处只动两行——原来的 `// `lumen sync` 同一实现），登录 / 注销走 client 的同一组函数，全部依赖经 Opts` / `// 注入，测试不碰真实环境。` 换成上面这两行；它前一行 `// sync 动作走 client.Settings 与 reconcile.Reconciler（与 `lumen sync`` 不变。）

4c. `Opts`：在 `StartWatcher func() error` 之后、`// OnReady 在监听就绪后被调一次` 之前加：

```go
	// ── 会话同步到本地（与 `lumen pull` 同一条实现链）──
	// PullPreview 给目录建议与同步状态，PullCodex 执行同步；nil 时端点答
	// 500 not_configured（cmd 层接 internal/pull，测试注入假件）。
	PullPreview func(ctx context.Context, host, token, transcriptID string) (*pull.Preview, error)
	PullCodex   func(ctx context.Context, host, token, transcriptID, cwd string) (*pull.Result, error)
```

4d. `Console`：在 `syncMu   sync.Mutex` 之后加

```go
	pullMu   sync.Mutex // 串行化同步请求（账本整读整写）
```

4e. 端点表（`New` 里的 `c.local`）：在 `"/api/ui-theme": {"", c.handleUITheme},` 之后加

```go
		// 会话同步到本地：预览（目录建议 / 同步状态）与执行（设计
		// 2026-12-10-session-pull-design.md §6）。
		"/api/pull/preview": {http.MethodGet, c.handlePullPreview},
		"/api/pull":         {http.MethodPost, c.handlePull},
```

4f. `LocalAPIPaths()`：在 `"/api/ui-theme",` 之后加一行

```go
		"/api/pull/preview", "/api/pull",
```

4g. （无其他改动。）

- [ ] **Step 5: 改 `cmd/lumen/cmd_ui.go`（接线）**

5a. import：在 `"lumen/internal/library"` 之后加

```go
	"lumen/internal/pull"
```

5b. 在 `if err := agents.Fill(); err != nil { … }` 这一段之后加：

```go
	// 会话同步到本地：与 `lumen pull` 同一条实现链。
	pullDeps := pull.DefaultDeps(agents, stateDir, home, os.Getenv)
```

5c. `uiconsole.Opts{…}` 里，在 `LoadAuth:     client.LoadAuth,` 之后加：

```go
		PullPreview:  pullDeps.Preview,
		PullCodex:    pullDeps.Codex,
```

- [ ] **Step 6: 运行，确认通过**

Run: `cd "$WT" && gofmt -w internal/uiconsole cmd/lumen && go test ./internal/uiconsole/ ./internal/api/ -count=1 2>&1 | tail -5`
Expected: `ok  	lumen/internal/api`、`ok  	lumen/internal/uiconsole`（`internal/api` 里的 `TestShellLocalPathsDoNotShadowServerRoutes` 自动覆盖了两个新路径）。

---

### Task 5: CLI `lumen pull`

**Files:**
- Create: `cmd/lumen/cmd_pull.go`
- Modify: `cmd/lumen/main.go`（命令表一行、用法一行、帮助一行；不用改 import——`cmdPull` 与 `main.go` 同在 `package main`）
- Test: `cmd/lumen/cmd_pull_test.go`

- [ ] **Step 1: 写失败的测试**

Create `cmd/lumen/cmd_pull_test.go`:

```go
package main

import (
	"bytes"
	"strings"
	"testing"

	"lumen/internal/pull"
)

// parsePullArgs：`--cwd` 写在会话 id 前后都要认（文档形态是写在后面）。
func TestParsePullArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantID  string
		wantCwd string
		wantErr bool
	}{
		{"只有 id", []string{"row-1"}, "row-1", "", false},
		{"--cwd 在后（文档形态）", []string{"row-1", "--cwd", `C:\work`}, "row-1", `C:\work`, false},
		{"--cwd 在前", []string{"--cwd", `C:\work`, "row-1"}, "row-1", `C:\work`, false},
		{"--cwd= 形态", []string{"row-1", `--cwd=C:\work`}, "row-1", `C:\work`, false},
		{"--cwd 后面没值", []string{"row-1", "--cwd"}, "", "", true},
		{"没有参数", nil, "", "", true},
		{"多了位置参数", []string{"a", "b"}, "", "", true},
		{"未知 flag", []string{"row-1", "--nope"}, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id, cwd, err := parsePullArgs(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parsePullArgs(%v) 应报错", c.args)
				}
				return
			}
			if err != nil || id != c.wantID || cwd != c.wantCwd {
				t.Fatalf("parsePullArgs(%v) = %q, %q, %v", c.args, id, cwd, err)
			}
		})
	}
}

// pickSuggestion：没给 --cwd 时怎么从目录建议里定目录。
func TestPickSuggestion(t *testing.T) {
	a := pull.Suggestion{Cwd: `C:\work\a`, Reason: "own-path"}
	b := pull.Suggestion{Cwd: `C:\work\b`, Reason: "same-repo"}
	cases := []struct {
		name    string
		pv      *pull.Preview
		want    string
		wantErr string
	}{
		{"恰好一个就用它", &pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a}}, `C:\work\a`, ""},
		{"没有候选：要求 --cwd", &pull.Preview{Supported: true}, "", "--cwd"},
		{"多个候选：列出来要求 --cwd", &pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a, b}}, "", "--cwd"},
		{"来源不支持", &pull.Preview{Supported: false, Source: "claude-code", Reason: pull.CodeSourceUnsupported}, "", "只支持 Codex 会话"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := pickSuggestion(c.pv)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v，期望含 %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("pickSuggestion = %q, %v，期望 %q", got, err, c.want)
			}
		})
	}
	// 多个候选时全部列出来，带上原因标签。
	_, err := pickSuggestion(&pull.Preview{Supported: true, Suggestions: []pull.Suggestion{a, b}})
	for _, want := range []string{`C:\work\a`, "会话原目录", `C:\work\b`, "同一仓库"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("候选列表里缺 %q：\n%v", want, err)
		}
	}
}

func TestPrintPullResult(t *testing.T) {
	var buf bytes.Buffer
	printPullResult(&buf, &pull.Result{
		ThreadID: "019b-x", Path: `C:\c\s\rollout-x.jsonl`, Cwd: `C:\work\a`, ResumeCommand: "codex resume 019b-x",
		Notes: []string{"图片 2 张未同步"}, SyncedAt: "2026-12-10T12:00:00+08:00",
	})
	for _, want := range []string{"已同步到本机 Codex", "codex resume 019b-x", `C:\work\a`, `C:\c\s\rollout-x.jsonl`, "图片 2 张未同步", "作为你的会话上传"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("输出里缺 %q：\n%s", want, buf.String())
		}
	}
	buf.Reset()
	printPullResult(&buf, &pull.Result{ThreadID: "019b-x", ResumeCommand: "codex resume 019b-x", AlreadySynced: true, Notes: []string{}})
	if !strings.Contains(buf.String(), "已经同步过") {
		t.Fatalf("幂等结果应说明没有重复写入：\n%s", buf.String())
	}
}
```

- [ ] **Step 2: 运行，确认编译失败**

Run: `cd "$WT" && go test ./cmd/lumen/ -run 'TestParsePullArgs|TestPickSuggestion|TestPrintPullResult' -count=1`
Expected: FAIL — `undefined: parsePullArgs`、`undefined: pickSuggestion`、`undefined: printPullResult`。

- [ ] **Step 3: 写命令**

Create `cmd/lumen/cmd_pull.go`:

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/pull"
	"lumen/internal/watcher"
)

// cmdPull 实现 `lumen pull <会话行 id> [--cwd <目录>]`：把平台上的 Codex 会话同步到
// 本机 Codex，生成一条新会话接着聊（设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md §7）。与桌面壳详情页的
// 「同步到本地」是同一条实现链（internal/pull）。
//
// 会话行 id 是详情页地址 /t/<id> 里那一个。--cwd 缺省取目录建议：恰好一个就用它，
// 没有或多个都报错并列出候选，让用户带 --cwd 重来。
func cmdPull(args []string) error {
	id, cwdArg, err := parsePullArgs(args)
	if err != nil {
		return err
	}
	host, token, err := requireAuth()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	var agents agentcfg.Config
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	deps := pull.DefaultDeps(agents, stateDir, home, os.Getenv)
	// 取数 + 落盘：大会话的下载可能要一会儿，上限 3 分钟（与 sync 同）。
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	dir := strings.TrimSpace(cwdArg)
	if dir == "" {
		pv, err := deps.Preview(ctx, host, token, id)
		if err != nil {
			return err
		}
		if dir, err = pickSuggestion(pv); err != nil {
			return err
		}
	}
	res, err := deps.Codex(ctx, host, token, id, dir)
	if err != nil {
		return err
	}
	printPullResult(os.Stdout, res)
	return nil
}

// parsePullArgs 解析 `lumen pull <会话行 id> [--cwd <目录>]`，返回会话行 id 与 --cwd（没给为空）。
// 手写而不走 flag 包：flag 遇到第一个位置参数就停，文档形态 `<id> --cwd <目录>` 里的
// --cwd 会被整个漏掉。这里只有这一个选项，手写最短也最直白。
func parsePullArgs(args []string) (id, cwd string, err error) {
	usage := errors.New("用法：lumen pull <会话行 id> [--cwd <目录>]")
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "-help":
			return "", "", usage
		case a == "--cwd" || a == "-cwd":
			if i+1 >= len(args) {
				return "", "", errors.New("--cwd 后面要跟目录")
			}
			i++
			cwd = args[i]
		case strings.HasPrefix(a, "--cwd=") || strings.HasPrefix(a, "-cwd="):
			cwd = a[strings.IndexByte(a, '=')+1:]
		case strings.HasPrefix(a, "-"):
			return "", "", fmt.Errorf("未知参数 %s（%v）", a, usage)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) != 1 {
		return "", "", usage
	}
	return positional[0], cwd, nil
}

// pickSuggestion 在没给 --cwd 时从目录建议里定目录：恰好一个就用它，否则报错让
// 用户带 --cwd 重来。
func pickSuggestion(pv *pull.Preview) (string, error) {
	if !pv.Supported {
		return "", fmt.Errorf("只支持 Codex 会话（这条来自 %s）", pv.Source)
	}
	switch len(pv.Suggestions) {
	case 1:
		return pv.Suggestions[0].Cwd, nil
	case 0:
		return "", errors.New("没有找到合适的目录：请用 --cwd <目录> 指定一个本机上已有的目录")
	}
	var b strings.Builder
	b.WriteString("有多个候选目录，请用 --cwd <目录> 指定一个：\n")
	for _, s := range pv.Suggestions {
		reason := "同一仓库"
		if s.Reason == "own-path" {
			reason = "会话原目录"
		}
		fmt.Fprintf(&b, "  %s（%s）\n", s.Cwd, reason)
	}
	return "", errors.New(strings.TrimRight(b.String(), "\n"))
}

func printPullResult(w io.Writer, res *pull.Result) {
	if res.AlreadySynced {
		fmt.Fprintln(w, "这条会话已经同步过（内容没变），没有重复写入。")
	} else {
		fmt.Fprintln(w, "已同步到本机 Codex。")
	}
	fmt.Fprintf(w, "  线程：%s\n  目录：%s\n  文件：%s\n", res.ThreadID, res.Cwd, res.Path)
	for _, n := range res.Notes {
		fmt.Fprintf(w, "  提示：%s\n", n)
	}
	fmt.Fprintf(w, "继续对话：%s\n", res.ResumeCommand)
	if !res.AlreadySynced {
		fmt.Fprintln(w, "打开 Codex 的会话列表也能看到它；这条会话会被本机采集作为你的会话上传。")
	}
}
```

- [ ] **Step 4: 改 `cmd/lumen/main.go`**

4a. import：在 `"lumen/internal/client"` 之后按字母序加入 `"lumen/internal/pull"`（`main.go` 的 import 块里加一行）。

4b. 命令表：在 `"upload":      cmdUpload,` 之后加

```go
	"pull":        cmdPull,
```

4c. 用法：`lumen <login|status|watch|install|upload|allow|deny|share|secret|library|hooks|sync|mcp|ui|prune-codex|logout>` 里 `upload|` 之后插入 `pull|`。

4d. 帮助：在 `fmt.Fprintln(os.Stderr, "  upload <file>  手动上传单个会话文件")` 之后加

```go
		fmt.Fprintln(os.Stderr, "  pull <会话id>  把 Codex 会话同步到本机 Codex，接着聊 [--cwd <目录>]")
```

- [ ] **Step 5: 运行，确认通过**

Run: `cd "$WT" && gofmt -w cmd/lumen && go test ./cmd/lumen/ -count=1 && go build -o /tmp/lumen-session-pull/lumen-help.exe ./cmd/lumen && /tmp/lumen-session-pull/lumen-help.exe bogus 2>&1 | grep -n "pull"`
Expected: `ok  	lumen/cmd/lumen`；帮助输出里有 `lumen <login|…|upload|pull|allow|…>` 和 `pull <会话id> …` 两行。

- [ ] **Step 6: 清理临时二进制**

Run: `rm -f /tmp/lumen-session-pull/lumen-help.exe`


---

### Task 6: 前端——详情页入口与同步对话框

**Files:**
- Create: `web/src/lib/pull.ts`
- Create: `web/test/pull.test.ts`
- Modify: `web/src/types.ts`（文件末尾追加四个类型）
- Create: `web/src/components/PullDialog.tsx`
- Modify: `web/src/pages/Detail.tsx`（2 行 import、1 行 state、1 个按钮块、1 处挂载）

- [ ] **Step 1: 写失败的测试**

Create `web/test/pull.test.ts`:

```ts
// 同步到本地（PullDialog 的纯逻辑）：错误码 → 人话、目录建议原因 → 标签。
// 直接驱动打包前的前端源码（放 test/ 下，不参与 tsc 的页面类型检查）。
// shell.ts 在模块加载时读 document：先换成桩，再动态 import。

import { expect, test } from "bun:test";

function stubDom() {
  const g = globalThis as unknown as { document: unknown; window: unknown };
  g.document = { documentElement: { dataset: { lumenShell: "1" } } };
  g.window = {
    location: { pathname: "/t/x", search: "", assign() {}, replace() {} },
  };
}

test("目录建议原因 → 标签", async () => {
  stubDom();
  const { reasonLabel } = await import("../src/lib/pull");
  expect(reasonLabel("own-path")).toBe("会话原目录");
  expect(reasonLabel("same-repo")).toBe("同一仓库");
});

test("同步错误码 → 人话", async () => {
  stubDom();
  const { ApiError } = await import("../src/api");
  const { describePullError } = await import("../src/lib/pull");
  const cases: Array<[string, string]> = [
    ["not_found", "会话不存在或无权查看"],
    ["not_logged_in", "登录已失效，请重新登录"],
    ["source_unsupported", "只支持 Codex 会话"],
    ["dir_not_found", "目录不存在：请选一个本机上已有的目录"],
    ["codex_home_missing", "本机没有检测到 Codex：先打开一次 Codex 再同步"],
    ["too_large", "会话太大，超过 64 MB 上限"],
    ["empty_transcript", "这条会话里没有可同步的消息"],
    ["already_exists", "目标文件已存在，没有覆盖：请重试"],
    ["server_unreachable", "连不上服务器"],
    ["not_configured", "这个构建没有接上同步功能"],
  ];
  for (const [code, want] of cases) {
    expect(describePullError(new ApiError(400, code))).toBe(want);
  }
  // 端点带了人话就用它（比通用文案具体）；其余错误回到「状态码 + 错误码」。
  expect(describePullError(new ApiError(400, "dir_not_found", undefined, "目录不存在：C:\\nope"))).toBe(
    "目录不存在：C:\\nope",
  );
  expect(describePullError(new ApiError(502, "server_error"))).toBe("server_error（HTTP 502）");
  expect(describePullError(new Error("boom"))).toBe("boom");
  expect(describePullError("x")).toBe("同步失败");
});
```

- [ ] **Step 2: 运行，确认失败**

Run: `cd "$WT/web" && bun test test/pull.test.ts 2>&1 | tail -8`
Expected: FAIL — `Cannot find module "../src/lib/pull"`。

- [ ] **Step 3: 写纯函数**

Create `web/src/lib/pull.ts`:

```ts
// 同步到本地（PullDialog 的纯逻辑）：错误码 → 人话、目录建议原因 → 标签。
// 错误码出自 internal/pull/errors.go 与壳的本机端点（uiconsole/pull.go）。

import { ApiError } from "../api";

/** 目录建议的原因（internal/pull 的 Suggestion.reason）。 */
export function reasonLabel(reason: string): string {
  return reason === "own-path" ? "会话原目录" : "同一仓库";
}

/** 同步失败时给人看的一句话：端点带了人话就用它，已知错误码给固定文案。 */
export function describePullError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "同步失败";
  }
  if (err.humanMessage) return err.humanMessage;
  const known: Record<string, string> = {
    not_found: "会话不存在或无权查看",
    not_logged_in: "登录已失效，请重新登录",
    source_unsupported: "只支持 Codex 会话",
    dir_not_found: "目录不存在：请选一个本机上已有的目录",
    codex_home_missing: "本机没有检测到 Codex：先打开一次 Codex 再同步",
    too_large: "会话太大，超过 64 MB 上限",
    empty_transcript: "这条会话里没有可同步的消息",
    already_exists: "目标文件已存在，没有覆盖：请重试",
    server_unreachable: "连不上服务器",
    not_configured: "这个构建没有接上同步功能",
  };
  return known[err.code] ?? err.describe();
}
```

- [ ] **Step 4: 追加类型**

在 `web/src/types.ts` 文件末尾追加：

```ts

// 同步到本地 Codex：壳的本机端点 GET /api/pull/preview 的应答（internal/pull）。
export interface PullSuggestion {
  cwd: string;
  reason: "own-path" | "same-repo"; // 会话原目录 / 本机用过的同仓库目录
}

// 账本里这条会话的同步记录；current=false 表示平台上的会话在同步之后又更新过。
export interface PullSyncedInfo {
  threadId: string;
  path: string;
  cwd: string;
  syncedAt: string;
  current: boolean;
}

export interface PullPreview {
  supported: boolean; // false = 这个来源不支持同步（v1 只做 Codex）
  source: string;
  reason?: string;
  suggestions: PullSuggestion[];
  synced: PullSyncedInfo | null;
  images: number; // 会话里的图片总数（图片不同步）
}

// POST /api/pull 的应答：一次同步的结果。
export interface PullResult {
  threadId: string;
  path: string;
  cwd: string;
  resumeCommand: string; // codex resume <threadId>
  alreadySynced: boolean;
  turns: number;
  messages: number;
  imagesSkipped: number;
  notes: string[];
  syncedAt: string;
}
```

- [ ] **Step 5: 写对话框**

Create `web/src/components/PullDialog.tsx`:

```tsx
// 同步到本地 Codex：把平台上的会话写进本机的 Codex，生成一条新会话接着聊。
// 后端：壳的本机端点 GET /api/pull/preview、POST /api/pull（与 `lumen pull` 同一条
// 实现链，internal/pull）。入口：会话详情（仅桌面壳内、仅 Codex 会话）。设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md §8。

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost } from "../api";
import { describePullError, reasonLabel } from "../lib/pull";
import type { PullPreview, PullResult } from "../types";

// 「其他目录」这个选项的值：不会与任何真实路径撞上。
const CUSTOM = "__custom__";

export default function PullDialog({
  transcriptId,
  onClose,
}: {
  transcriptId: string;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [choice, setChoice] = useState(""); // 选中的建议目录或 CUSTOM；空 = 取默认
  const [custom, setCustom] = useState("");
  const [result, setResult] = useState<PullResult | null>(null);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const previewQ = useQuery({
    queryKey: ["pull-preview", transcriptId],
    queryFn: () =>
      api<PullPreview>(`/api/pull/preview?transcriptId=${encodeURIComponent(transcriptId)}`),
    retry: false,
  });
  const preview = previewQ.data;

  // 默认选中第一条建议；没有建议时落在「其他目录」。
  const selected =
    choice || (preview && preview.suggestions.length > 0 ? preview.suggestions[0].cwd : CUSTOM);
  const cwd = selected === CUSTOM ? custom.trim() : selected;

  const syncMut = useMutation({
    mutationFn: () => apiPost<PullResult>("/api/pull", { transcriptId, cwd }),
    onSuccess: (r) => {
      setError(null);
      setResult(r);
      // 账本变了：下次打开要看到「已同步」。
      void qc.invalidateQueries({ queryKey: ["pull-preview", transcriptId] });
    },
    onError: (err) => setError(describePullError(err)),
  });

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(t);
  }, [copied]);

  async function copyCommand() {
    if (!result) return;
    try {
      await navigator.clipboard.writeText(result.resumeCommand);
      setCopied(true);
    } catch {
      setError("复制失败：请手动选中命令复制");
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !syncMut.isPending) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">同步到本地 Codex</h3>
          <button
            onClick={onClose}
            disabled={syncMut.isPending}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>

        {result ? (
          <>
            <p className="mb-3 text-sm text-emerald-300">
              {result.alreadySynced
                ? "这条会话已经在本机（内容没变），没有重复写入。"
                : "已同步到本机 Codex。"}
            </p>
            <p className="mb-1 text-xs text-zinc-500">在终端里执行，接着聊：</p>
            <div className="flex items-center gap-2">
              <code
                className="min-w-0 flex-1 truncate rounded-md border border-zinc-800 bg-zinc-900 px-3 py-2 font-mono text-xs text-zinc-100"
                title={result.resumeCommand}
              >
                {result.resumeCommand}
              </code>
              <button
                type="button"
                onClick={copyCommand}
                className="shrink-0 rounded-md border border-zinc-700 px-2 py-1.5 text-xs text-zinc-300 hover:text-zinc-100"
              >
                {copied ? "已复制" : "复制"}
              </button>
            </div>
            <p className="mt-3 text-[11px] leading-4 text-zinc-500">
              打开 Codex 的会话列表也能看到它；工作目录是{" "}
              <span className="font-mono text-zinc-400">{result.cwd}</span>。
            </p>
            <p className="mt-1 truncate font-mono text-[10px] text-zinc-600" title={result.path}>
              {result.path}
            </p>
            {result.notes.length > 0 && (
              <ul className="mt-2 list-disc space-y-0.5 pl-5">
                {result.notes.map((n) => (
                  <li key={n} className="text-[11px] leading-4 text-zinc-500">
                    {n}
                  </li>
                ))}
              </ul>
            )}
            {error && <p className="mt-3 text-xs text-red-400">{error}</p>}
            <div className="mt-4 flex justify-end">
              <button
                type="button"
                onClick={onClose}
                className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500"
              >
                完成
              </button>
            </div>
          </>
        ) : (
          <>
            <p className="mb-4 text-[11px] leading-4 text-zinc-500">
              会把这条会话写进本机的 Codex，生成一条新会话；原作者的会话不受影响。
            </p>

            {previewQ.isLoading && <p className="mb-4 text-xs text-zinc-500">正在读取会话信息…</p>}
            {previewQ.error && (
              <div className="mb-4">
                <p className="mb-2 text-xs text-red-400">{describePullError(previewQ.error)}</p>
                <button
                  type="button"
                  onClick={() => void previewQ.refetch()}
                  className="rounded-md border border-zinc-700 px-2 py-1 text-xs text-zinc-300 hover:text-zinc-100"
                >
                  重试
                </button>
              </div>
            )}

            {preview?.supported && (
              <>
                <p className="mb-1.5 text-xs text-zinc-500">工作目录</p>
                <div className="rounded-md border border-zinc-800">
                  {preview.suggestions.map((s) => (
                    <label
                      key={s.cwd}
                      className="flex cursor-pointer items-center gap-2 px-3 py-2 hover:bg-zinc-900/60"
                    >
                      <input
                        type="radio"
                        name="pull-cwd"
                        checked={selected === s.cwd}
                        onChange={() => setChoice(s.cwd)}
                        className="h-4 w-4 accent-zinc-100"
                      />
                      <span className="min-w-0 flex-1 truncate font-mono text-xs text-zinc-300" title={s.cwd}>
                        {s.cwd}
                      </span>
                      <span className="shrink-0 text-[11px] text-zinc-500">{reasonLabel(s.reason)}</span>
                    </label>
                  ))}
                  <label className="flex items-center gap-2 px-3 py-2 hover:bg-zinc-900/60">
                    <input
                      type="radio"
                      name="pull-cwd"
                      checked={selected === CUSTOM}
                      onChange={() => setChoice(CUSTOM)}
                      className="h-4 w-4 accent-zinc-100"
                    />
                    <span className="shrink-0 text-xs text-zinc-300">其他目录…</span>
                    <input
                      type="text"
                      value={custom}
                      placeholder="C:\path\to\project"
                      spellCheck={false}
                      onChange={(e) => {
                        setCustom(e.target.value);
                        setChoice(CUSTOM);
                      }}
                      className="min-w-0 flex-1 rounded border border-zinc-800 bg-zinc-900 px-2 py-1 font-mono text-xs text-zinc-200 outline-none focus:border-zinc-600"
                    />
                  </label>
                </div>

                <div className="mt-2 space-y-1 text-[11px] leading-4 text-zinc-500">
                  {preview.synced && (
                    <p>
                      {preview.synced.current
                        ? "这条会话你已经同步过，再同步不会生成新会话。"
                        : "你之前同步过这条会话，平台上的内容此后有更新；这次会再生成一条新会话。"}
                    </p>
                  )}
                  <p>续聊用你本机 Codex 的模型、沙箱与审批策略。</p>
                  {preview.images > 0 && <p>图片不同步（{preview.images} 张）。</p>}
                </div>
              </>
            )}
            {preview && !preview.supported && (
              <p className="mb-4 text-xs text-red-400">这条会话不是 Codex 会话，暂不支持同步到本地。</p>
            )}

            {error && (
              <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
                {error}
              </p>
            )}

            <div className="mt-4 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={onClose}
                disabled={syncMut.isPending}
                className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-400 hover:text-zinc-200 disabled:opacity-50"
              >
                取消
              </button>
              <button
                type="button"
                onClick={() => syncMut.mutate()}
                disabled={!preview?.supported || cwd === "" || syncMut.isPending}
                className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
              >
                {syncMut.isPending ? "同步中…" : "同步"}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
```

- [ ] **Step 6: 详情页加入口**

6a. `web/src/pages/Detail.tsx` 的 import：在 `import ShareDialog, { type ShareTarget } from "../components/ShareDialog";` 之后加两行

```tsx
import PullDialog from "../components/PullDialog";
import { inShell } from "../shell";
```

6b. `useState` 那行之后加

```tsx
  const [pullOpen, setPullOpen] = useState(false);
```

6c. 在「分享」按钮的整个条件块（`{meName !== "" && d.username === meName && ( … )}`）**之后**加：

```tsx
          {inShell && d.source === "codex" && (
            <button
              type="button"
              onClick={() => setPullOpen(true)}
              title="把这条会话写进本机的 Codex，接着聊"
              className={`rounded-md border border-zinc-700 px-2 py-1 text-xs text-sky-400 transition-colors hover:border-sky-700 hover:text-sky-300 ${
                meName !== "" && d.username === meName ? "" : "ml-auto"
              }`}
            >
              同步到本地
            </button>
          )}
```

（分享按钮自己带 `ml-auto`：两个按钮都在时它把两者一起推到右边；只有同步按钮时由同步按钮自己推。）

6d. 在 `{shareTarget && ( <ShareDialog … /> )}` 之后加

```tsx
      {pullOpen && <PullDialog transcriptId={d.id} onClose={() => setPullOpen(false)} />}
```

- [ ] **Step 7: 类型检查、构建、测试**

Run: `cd "$WT/web" && bun test test 2>&1 | tail -6 && bunx tsc --noEmit && bunx vite build 2>&1 | tail -4`
Expected: bun test 全部 pass（含新增 2 个）；`tsc --noEmit` 无输出；`vite build` 输出 `✓ built in …`。

- [ ] **Step 8: 确认壳里的页面确实带上了入口（构建产物进二进制）**

Run: `cd "$WT" && go test ./internal/uiconsole/ -run 'TestServesEmbeddedUI|TestInjectShell' -count=1 && git status --short internal/webdist`
Expected: `ok  	lumen/internal/uiconsole`；`internal/webdist/dist/index.html` 显示为已修改——**不提交它**（Task 7 逐路径 add）。


---

### Task 7: 冒烟脚本、真实 Codex 验收、文档、回归、提交

**Files:**
- Create: `scripts/session-pull-smoke.sh`
- Create: `scripts/session-pull-codex-e2e.mjs`
- Modify: `USAGE.md`（§4.3 一条、§11 表格一行、§13 一问）
- Create: `docs/superpowers/notes/2026-12-10-session-pull-acceptance.md`

- [ ] **Step 1: 写冒烟脚本**

Create `scripts/session-pull-smoke.sh`:

```bash
#!/usr/bin/env bash
# lumen 会话同步冒烟：隔离环境里把「A 的 Codex 会话 → B 同步到本机 Codex」走通。
#
#   服务端起（隔离数据目录）→ admin 建三个成员（author / outsider / reader）→ author
#   用真实的 `lumen login` 登录、`lumen upload` 一条 Codex 会话、把它分享给 reader →
#   注销 → outsider 登录：没被分享，`lumen pull` 被拒 → 注销 → reader 登录 →
#   `lumen pull <会话行 id> --cwd <目录>` 写进隔离的 CODEX_HOME → 校验文件、账本、
#   幂等、目录建议与错误分支 → 真实的 `lumen watch --once` 把同步出来的会话当 reader
#   自己的会话采上来 → 注销。
#
# 用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>
# 不需要装 Codex：校验的是落盘文件本身。装了的话设 CODEX_EXE=<codex.exe 路径>，末尾
# 会多跑一步真实 Codex 的验收（scripts/session-pull-codex-e2e.mjs，需要 node）。
# 隔离口径同 full-pipeline-smoke.sh：USERPROFILE / HOME / LUMEN_CONFIG_DIR /
# LOCALAPPDATA / APPDATA / CODEX_HOME 都在工作目录里，不读真实家目录。
# **登录会往真实的系统凭据库写一条**（条目名带测试端口，碰不到成员自己的条目；注销
# 删除，退出钩子兜底删）。登录不弹浏览器：`lumen login` 靠 PATH 里的 cmd / start 开
# 浏览器，这里给它一个空 PATH——设备码流程本身不受影响，批准走 API。
# 端口：PORT（服务端，默认 3997）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh"

REPO="${1:?用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3997}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"

rm -rf "$WORK"
[ ! -e "$WORK" ] || { echo "FAIL 上一轮的工作目录清不掉：$WORK"; exit 1; }
mkdir -p "$WORK/data" "$WORK/cfg" "$WORK/lad" "$WORK/rad" "$WORK/home/.codex/sessions/2026/12/10" \
  "$WORK/codex-home" "$WORK/repo/.git"
cd "$REPO"

BASE="" SERVER_PID="" LOGIN_PID=""
cleanup() {
  [ -z "$LOGIN_PID" ] || kill "$LOGIN_PID" 2>/dev/null || true
  [ -z "$SERVER_PID" ] || kill "$SERVER_PID" 2>/dev/null || true
  [ -z "$BASE" ] || cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
}
trap cleanup EXIT

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
# Git Bash 会把 /list /delete 这类参数当路径改写：调 cmdkey 必须关掉参数转换。
cmdkey_() { MSYS2_ARG_CONV_EXCL='*' cmdkey "$@"; }
api() { # api <token> <method> <path> [json body]
  local tok="$1"; shift
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -d "$body"
  else
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok"
  fi
}
# jget <取值表达式，变量名是 d>：从 stdin 的 JSON 应答里取一个值。按字节读、按 UTF-8
# 解，不受控制台码页影响。
jget() { python -c "import json,sys; d=json.loads(sys.stdin.buffer.read().decode('utf-8')); print($1)"; }
web_token() { # web_token <用户名> <密码>：网页侧登录拿 token（批准设备码、建分享用）
  curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$1\",\"password\":\"$2\"}" | sed 's/.*"token":"\([^"]*\)".*/\1/'
}
# device_login <批准者的网页 token> <日志文件>：真实的 `lumen login`。PATH 清空后它开
# 不了浏览器（只提示一句），设备码与轮询照常；批准走 API。
device_login() {
  local approver="$1" log="$2" code=""
  PATH=/nonexistent "$WORK/lumen.exe" login "$BASE" > "$log" 2>&1 &
  LOGIN_PID=$!
  for _ in $(seq 1 50); do
    code=$(grep -ao '授权码：[A-HJ-NP-Z2-9]\{8\}' "$log" | tail -n1 | sed 's/.*：//' || true)
    [ -n "$code" ] && break
    sleep 0.2
  done
  [ -n "$code" ] || { echo "FAIL 没抓到设备码"; cat "$log"; exit 1; }
  expect "批准设备码" "$(api "$approver" POST /api/device/approve "{\"user_code\":\"$code\"}")" '"ok":true'
  for _ in $(seq 1 60); do
    grep -q "登录成功" "$log" && break
    sleep 0.5
  done
  grep -q "登录成功" "$log" || { echo "FAIL CLI 没等到授权"; cat "$log"; exit 1; }
  wait "$LOGIN_PID" 2>/dev/null || true
  LOGIN_PID=""
}
count_rollouts() { find "$CODEX_HOME/sessions" -name 'rollout-*.jsonl' 2>/dev/null | wc -l | tr -d ' '; }

# ---- A) 构建（先于隔离导出：USERPROFILE 一变 GOPATH 跟着变）与服务端 ----
build_bin "$WORK/lumen.exe" ./cmd/lumen
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin admin:AdminPass1 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done
ADMIN_TOKEN=$(web_token admin AdminPass1)
[[ "$ADMIN_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL admin 登录：$ADMIN_TOKEN"; cat "$WORK/server.log"; exit 1; }
echo "PASS 服务端起来了（$BASE，admin 预置）"

# ---- B) admin 建三个成员：author（上传并分享）、outsider（没被分享）、reader（同步）----
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"author","password":"AuthorPass1","displayName":"author"}' > /dev/null
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"outsider","password":"OutsiderPass1","displayName":"outsider"}' > /dev/null
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"reader","password":"ReaderPass1","displayName":"reader"}' > /dev/null
AUTHOR_TOKEN=$(web_token author AuthorPass1)
OUTSIDER_TOKEN=$(web_token outsider OutsiderPass1)
READER_TOKEN=$(web_token reader ReaderPass1)
[[ "$AUTHOR_TOKEN" =~ ^[0-9a-f]{64}$ && "$OUTSIDER_TOKEN" =~ ^[0-9a-f]{64}$ && "$READER_TOKEN" =~ ^[0-9a-f]{64}$ ]] \
  || { echo "FAIL 建成员 / 成员登录网页"; exit 1; }
READER_ID=$(api "$READER_TOKEN" GET /api/me | jget 'd["user"]["id"]')
[[ "$READER_ID" =~ ^[0-9a-f]{32}$ ]] || { echo "FAIL 取 reader 的用户 id：$READER_ID"; exit 1; }
echo "PASS admin 建了 author / outsider / reader，三个都能登录网页"

# ---- C) 客户端隔离 + 真实的设备码登录（= lumen login：token 进系统凭据库）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
export LOCALAPPDATA="$WORK/lad" APPDATA="$WORK/rad" LUMEN_SINGLETON_PORT="${WATCH_PORT:-49877}"
export CODEX_HOME="$NWORK/codex-home"
[ "$USERPROFILE" = "$WORK/home" ] && [ "$LUMEN_CONFIG_DIR" = "$WORK/cfg" ] && [ "$CODEX_HOME" = "$NWORK/codex-home" ] \
  || { echo "FAIL 隔离没生效"; exit 1; }
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL 全新环境应显示未登录"; exit 1; }

# ---- D) author 登录，上传一条 Codex 会话并分享给 reader ----
device_login "$AUTHOR_TOKEN" "$WORK/login-author.log"
expect "status 显示已登录 author" "$("$WORK/lumen.exe" status 2>&1)" "author"
# 拿 testdata 的 codex 会话改 id / cwd / 时间，并把首条用户消息换成已知文本。
# cwd 传 Windows 形态（解析器只认真实文件系统路径）。
SESS="$WORK/home/.codex/sessions/2026/12/10/rollout-author.jsonl"
python - "$REPO/internal/transcript/testdata/codex-crud.jsonl" "$SESS" pull-smoke-session "$NWORK/repo" <<'PY'
import json, pathlib, sys
from datetime import datetime, timedelta, timezone
src, dst, sess_id, cwd = sys.argv[1:5]
now = datetime.now(timezone.utc)
def retime(v, offset):
    if isinstance(v, dict):
        for k, item in v.items():
            if k == "timestamp" and isinstance(item, str):
                v[k] = (now - timedelta(seconds=offset)).isoformat().replace("+00:00", "Z")
            else:
                retime(item, offset)
    elif isinstance(v, list):
        for item in v:
            retime(item, offset)
out = []
for i, line in enumerate(pathlib.Path(src).read_text(encoding="utf-8").splitlines()):
    d = json.loads(line)
    retime(d, 100 - i)  # 先后的记录保持先后：整体落在过去一两分钟内
    p = d.get("payload", {})
    if not isinstance(p, dict):
        p = {}
    if p.get("cwd"):
        p["cwd"] = cwd
    if d.get("type") == "session_meta":
        p["id"] = sess_id
    if i == 2:  # 首条用户消息：换成已知文本，后面校验「内容真的带过来了」
        p["content"] = [{"type": "input_text", "text": "LUMEN-PULL-SMOKE 帮我把 crud 的接口过一遍"}]
    out.append(json.dumps(d, ensure_ascii=False))
pathlib.Path(dst).write_text("\n".join(out) + "\n", encoding="utf-8")
PY
expect "author 上传会话" "$("$WORK/lumen.exe" upload "$NWORK/home/.codex/sessions/2026/12/10/rollout-author.jsonl" 2>&1)" "上传成功"
ROW_ID=$(api "$AUTHOR_TOKEN" GET /api/transcripts | jget 'd["transcripts"][0]["id"]')
[[ "$ROW_ID" =~ ^[0-9a-f]{32}$ ]] || { echo "FAIL 取会话行 id：$ROW_ID"; exit 1; }
expect "author 把会话分享给 reader" \
  "$(api "$AUTHOR_TOKEN" POST /api/session-shares "{\"scope\":\"session\",\"transcriptId\":\"$ROW_ID\",\"grantees\":[\"$READER_ID\"]}")" '"id"'
expect "reader 网页侧看得到这条会话" "$(api "$READER_TOKEN" GET "/api/transcripts/$ROW_ID")" "\"id\":\"$ROW_ID\""
"$WORK/lumen.exe" logout > "$WORK/logout-author.log" 2>&1
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL author 注销后应显示未登录"; exit 1; }
echo "PASS author 上传并分享了一条 Codex 会话（行 id $ROW_ID），随后注销"

# ---- E) 没被分享的成员：看得到接口，但取不到会话 ----
device_login "$OUTSIDER_TOKEN" "$WORK/login-outsider.log"
set +e
OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1); RC=$?
set -e
[ "$RC" != 0 ] || { echo "FAIL outsider 不该同步成功：$OUT"; exit 1; }
expect "outsider 被拒" "$OUT" "会话不存在或无权查看"
[ "$(count_rollouts)" = 0 ] || { echo "FAIL outsider 被拒后不该有落盘文件"; exit 1; }
"$WORK/lumen.exe" logout > "$WORK/logout-outsider.log" 2>&1
echo "PASS 没被分享的成员同步不了（权限不扩大）"

# ---- F) reader 登录，同步到本机 ----
device_login "$READER_TOKEN" "$WORK/login-reader.log"
expect "status 显示已登录 reader" "$("$WORK/lumen.exe" status 2>&1)" "reader"
PULL_OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1)
expect "同步成功" "$PULL_OUT" "已同步到本机 Codex"
THREAD_ID=$(printf '%s\n' "$PULL_OUT" | sed -n 's/^  线程：//p')
[[ "$THREAD_ID" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$ ]] \
  || { echo "FAIL 没解析出线程 id：$PULL_OUT"; exit 1; }
FILE=$(ls "$CODEX_HOME"/sessions/*/*/*/"rollout-"*-"$THREAD_ID".jsonl)
python - "$FILE" "$NWORK/repo" <<'PY' || { echo "FAIL 落盘文件不对"; exit 1; }
import json, pathlib, sys
path, cwd = sys.argv[1], sys.argv[2]
raw = pathlib.Path(path).read_text(encoding="utf-8")
lines = [json.loads(l) for l in raw.splitlines() if l.strip()]
meta = lines[0]
assert meta["type"] == "session_meta", meta
p = meta["payload"]
assert sorted(p) == ["cli_version", "cwd", "id", "model_provider", "originator", "source", "timestamp"], sorted(p)
assert p["originator"] == "lumen" and p["source"] == "cli" and p["model_provider"] == "openai", p
assert pathlib.Path(p["cwd"]) == pathlib.Path(cwd), (p["cwd"], cwd)
assert "LUMEN-PULL-SMOKE" in raw, "session content missing"
assert "<LUMEN SESSION SYNCED>" in raw, "sync marker missing"
for bad in ("turn_context", "base_instructions", "token_count"):
    assert bad not in raw, "must not contain " + bad
kinds = [l["type"] + "/" + str((l.get("payload") or {}).get("type")) for l in lines]
assert "event_msg/user_message" in kinds, kinds
assert kinds.count("event_msg/task_started") == kinds.count("event_msg/task_complete") >= 1, kinds
calls = [l for l in lines if l["type"] == "response_item" and l["payload"].get("type") == "function_call"]
outs = {l["payload"].get("call_id") for l in lines if l["type"] == "response_item" and l["payload"].get("type") == "function_call_output"}
assert {c["payload"]["call_id"] for c in calls} == outs, "every function_call needs its output"
PY
echo "PASS 落盘文件：session_meta 7 个字段、内容完整、带同步标记、没有原作者的运行配置"

BEFORE=$(count_rollouts)
expect "同版本再同步：不重复写入" "$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1)" "已经同步过"
[ "$(count_rollouts)" = "$BEFORE" ] || { echo "FAIL 幂等失败：多出了文件"; exit 1; }
set +e
OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/nope" 2>&1); RC=$?
set -e
[ "$RC" != 0 ] && expect "目录不存在被拦住" "$OUT" "目录不存在"
expect "不带 --cwd：目录建议恰好一个（会话原目录），直接用" "$("$WORK/lumen.exe" pull "$ROW_ID" 2>&1)" "已经同步过"
[ "$(count_rollouts)" = "$BEFORE" ] || { echo "FAIL 幂等失败：多出了文件"; exit 1; }
# 账本在状态目录里（设了 LUMEN_CONFIG_DIR 时就是它）。
python - "$WORK/cfg/pull-ledger.json" "$ROW_ID" "$THREAD_ID" <<'PY' || { echo "FAIL 账本不对"; exit 1; }
import json, pathlib, sys
entries = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert len(entries) == 1, entries
e = entries[0]
assert e["transcriptId"] == sys.argv[2] and e["threadId"] == sys.argv[3] and e["host"], e
PY
echo "PASS 幂等 / 目录校验 / 目录建议 / 账本（线程 $THREAD_ID）"

# ---- F2) 同步出来的会话会被本机采集当成自己的会话上传 ----
# 不设 CODEX_HOME 时，同步的文件本来就落在采集看的 ~/.codex/sessions 里。这里 CODEX_HOME 是
# 隔离开的，所以把同一份文件原样放进隔离的 ~/.codex/sessions（一个字节不改），跑一轮真实
# 的采集：服务端应当多出一条 reader 名下的会话，线程 id 就是同步出来的那个，内容是同步过来
# 的对话。同步标记和思考过程只写了界面事件，正向解析器不读，所以不会回到平台。
cp "$FILE" "$WORK/home/.codex/sessions/2026/12/10/"
"$WORK/lumen.exe" watch --once --quiet > "$WORK/watch.log" 2>&1 || { echo "FAIL watch --once"; cat "$WORK/watch.log"; exit 1; }
python - "$BASE" "$READER_TOKEN" "$THREAD_ID" <<'PY' || { echo "FAIL 采集没有把同步出来的会话传上去"; cat "$WORK/watch.log" 2>/dev/null; exit 1; }
import json, sys, urllib.request
base, tok, thread = sys.argv[1:4]
def get(path):
    req = urllib.request.Request(base + path, headers={"Authorization": "Bearer " + tok})
    return json.load(urllib.request.urlopen(req))
rows = [r for r in get("/api/transcripts")["transcripts"] if r["username"] == "reader" and r["transcriptId"] == thread]
assert len(rows) == 1, f"reader 名下线程 {thread} 的会话应有 1 条，得到 {len(rows)}"
msgs = get("/api/transcripts/" + rows[0]["id"])["transcript"]["messages"]
text = json.dumps(msgs, ensure_ascii=False)
assert "LUMEN-PULL-SMOKE 帮我把 crud 的接口过一遍" in text, "同步过来的对话不在"
assert "Created `JOKE.md`" in text, "最后一条助手消息不在"
types = [m.get("type") for m in msgs]
assert "thinking" not in types, "思考过程只写给界面，不应随同步会话回到平台"
assert "<LUMEN SESSION SYNCED>" not in text, "同步标记只写给界面，不应随同步会话回到平台"
print("PASS 采集把同步出来的会话传了上去（reader 名下，%d 条消息：%s；不含思考过程和同步标记）"
      % (len(msgs), " ".join("%s×%d" % (t, types.count(t)) for t in dict.fromkeys(types))))
PY

# ---- G) （可选）真实 Codex：会话列表、轮次、resume、模型输入 ----
if [ -n "${CODEX_EXE:-}" ]; then
  node "$REPO/scripts/session-pull-codex-e2e.mjs" "$CODEX_EXE" "$NWORK/codex-home" "$THREAD_ID" "LUMEN-PULL-SMOKE"
else
  echo "SKIP 真实 Codex 验收（设 CODEX_EXE=<codex.exe 路径> 会跑）"
fi

# ---- H) reader 注销（凭据出系统凭据库）----
"$WORK/lumen.exe" logout > "$WORK/logout-reader.log" 2>&1
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL reader 注销后应显示未登录"; exit 1; }
echo "ok"
```

- [ ] **Step 2: 写真实 Codex 验收脚本**

Create `scripts/session-pull-codex-e2e.mjs`:

```js
#!/usr/bin/env node
// 真实 Codex 的端到端验收（可选）：验证 lumen 同步出来的会话 Codex 真的认识。
// 设计 docs/superpowers/specs/2026-12-10-session-pull-design.md §11.3。
//
//   会话列表里有它 → 能读出轮次 → resume → 发一条跟进消息，假模型端点收到的输入里
//   是「完整同步历史 + 跟进消息」、model 是本机配置的那个（不是原作者的）→
//   `codex exec resume` 同样成立。
//
// 用法：node session-pull-codex-e2e.mjs <codex.exe> <隔离的 CODEX_HOME> <线程 id> <应出现在模型输入里的文本>…
// <隔离的 CODEX_HOME> 里必须已经有同步出来的 rollout。脚本会改写其中的 config.toml
// （把会话用的那个 provider 指向本地的假模型端点）——所以拒绝真实的 ~/.codex。环境里
// 的 OPENAI_* / CHATGPT_* / CODEX_API_KEY 先抹掉；会话用的是内置 openai provider 时再放
// 一个假密钥（Codex 要求有凭据才发请求；它只会被发给本机的假端点）。假端点录下请求后
// 故意答 500。末行输出 ok = 通过。
import { spawn } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const [exe, homeArg, threadId, ...expectText] = process.argv.slice(2);
if (!exe || !homeArg || !threadId || expectText.length === 0) {
  console.error("用法：node session-pull-codex-e2e.mjs <codex.exe> <隔离的 CODEX_HOME> <线程 id> <应出现在模型输入里的文本>…");
  process.exit(2);
}
const home = resolve(homeArg);
if (home.toLowerCase() === join(homedir(), ".codex").toLowerCase()) {
  console.error(`拒绝：CODEX_HOME 不能是真实的 ~/.codex（脚本会改写其中的 config.toml）：${home}`);
  process.exit(2);
}
const FOLLOW_UP_APP = "LUMEN-E2E follow-up (app-server): what did we conclude above?";
const FOLLOW_UP_CLI = "LUMEN-E2E follow-up (cli exec resume): and what was the first question?";
// 本机 config.toml 里写的模型。会话文件不带模型，续聊必须用它。
const LOCAL_MODEL = "gpt-5-codex";

// ── 假模型端点：录下每个请求，答 500 ──
const captures = [];
const fake = createServer((req, res) => {
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    if (req.method === "GET") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end('{"data":[]}');
      return;
    }
    captures.push({ url: req.url, encoding: req.headers["content-encoding"] ?? "", body: Buffer.concat(chunks).toString("utf8") });
    res.writeHead(500, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "lumen-e2e: captured on purpose", type: "server_error" } }));
  });
});
await new Promise((ok) => fake.listen(0, "127.0.0.1", ok));
const port = fake.address().port;

// 会话用的 provider 写在 session_meta 里（同步时取自同步者的 config.toml）。Codex 的
// 会话列表只显示 provider 在当前配置里的会话，所以假端点必须顶替「这一个」provider。
function findRollout(dir) {
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, ent.name);
    if (ent.isDirectory()) {
      const hit = findRollout(p);
      if (hit) return hit;
    } else if (ent.name.endsWith(`-${threadId}.jsonl`)) {
      return p;
    }
  }
  return null;
}
const rollout = findRollout(join(home, "sessions"));
if (!rollout) {
  console.log(`FAIL ${home}/sessions 下没有线程 ${threadId} 的 rollout`);
  fake.close();
  process.exit(1);
}
const provider = JSON.parse(readFileSync(rollout, "utf8").split("\n")[0]).payload.model_provider;
const baseUrl = `http://127.0.0.1:${port}/v1`;
// 内置的 openai provider 不许在 model_providers 里改地址，顶层 openai_base_url 可以；
// 自定义 provider 则登记同一个 id。
const configLines =
  provider === "openai"
    ? [`model = "${LOCAL_MODEL}"`, 'model_provider = "openai"', `openai_base_url = "${baseUrl}"`, ""]
    : [
        `model = "${LOCAL_MODEL}"`,
        `model_provider = "${provider}"`,
        "",
        `[model_providers."${provider}"]`,
        `name = "${provider}"`,
        `base_url = "${baseUrl}"`,
        'wire_api = "responses"',
        "requires_openai_auth = false",
        "request_max_retries = 0",
        "stream_max_retries = 0",
        "",
      ];
writeFileSync(join(home, "config.toml"), configLines.join("\n"));

let finished = false;
function cleanup() {
  if (finished) return;
  finished = true;
  child.kill();
  cli?.kill();
  fake.close();
}
function fail(msg) {
  console.log(`FAIL ${msg}`);
  cleanup();
  process.exit(1);
}
process.on("exit", cleanup);

// ── app-server（stdio 上的 JSON-RPC）──
const env = { ...process.env, CODEX_HOME: home };
for (const k of Object.keys(env)) {
  if (/^(OPENAI_|CHATGPT_|CODEX_API_KEY)/i.test(k)) delete env[k];
}
if (provider === "openai") env.OPENAI_API_KEY = "lumen-e2e-fake-key"; // 只会发给上面的本机假端点
const child = spawn(exe, ["app-server", "--listen", "stdio://"], { env, stdio: ["pipe", "pipe", "pipe"] });
let cli = null;
let buf = "";
const pending = new Map();
let nextId = 1;
child.stderr.on("data", (d) => {
  const s = d.toString().trim();
  if (s && process.env.E2E_VERBOSE) process.stderr.write(`[codex] ${s.slice(0, 300)}\n`);
});
child.stdout.on("data", (d) => {
  buf += d.toString();
  let nl;
  while ((nl = buf.indexOf("\n")) >= 0) {
    const line = buf.slice(0, nl);
    buf = buf.slice(nl + 1);
    if (!line.trim()) continue;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      continue;
    }
    if (msg.id !== undefined && pending.has(msg.id)) {
      pending.get(msg.id)(msg);
      pending.delete(msg.id);
    }
  }
});
function call(method, params) {
  const id = nextId++;
  return new Promise((settle) => {
    pending.set(id, settle);
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params: params ?? {} }) + "\n");
  });
}
const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));

// 假端点答 500 后 Codex 会重试，所以不按「第几个请求」找，按请求里带着哪条跟进消息找。
async function waitForCapture(marker, ms, what) {
  const deadline = Date.now() + ms;
  while (!captures.some((c) => c.body.includes(marker))) {
    if (Date.now() > deadline) fail(`${what}：${ms}ms 内没有等到`);
    await sleep(100);
  }
  return captures.find((c) => c.body.includes(marker));
}

// checkHistory：一次模型请求的 input 里，每段期望文本都出现，且最后一条是跟进消息。
function checkHistory(cap, followUp) {
  if (cap.encoding) fail(`模型请求带 Content-Encoding: ${cap.encoding}，脚本不会解压`);
  let body;
  try {
    body = JSON.parse(cap.body);
  } catch {
    fail(`模型请求不是 JSON：${cap.body.slice(0, 200)}`);
  }
  if (body.model !== LOCAL_MODEL) {
    fail(`模型请求里的 model 是 ${JSON.stringify(body.model)}，不是本机配置的 ${LOCAL_MODEL}`);
  }
  const input = body.input;
  if (!Array.isArray(input)) fail(`模型请求没有 input 数组：${Object.keys(body).join(",")}`);
  const texts = input.map((it) => {
    if (it.type === "message") return (it.content ?? []).map((c) => c.text ?? "").join("\n");
    if (it.type === "function_call") return `${it.name} ${it.arguments ?? ""}`;
    if (it.type === "function_call_output") return String(it.output ?? "");
    return "";
  });
  for (const want of expectText) {
    if (!texts.some((t) => t.includes(want))) {
      fail(`模型输入里没有同步历史里的 ${JSON.stringify(want)}（共 ${input.length} 项）`);
    }
  }
  const last = texts[texts.length - 1] ?? "";
  if (!last.includes(followUp)) fail(`模型输入的最后一条不是跟进消息：${JSON.stringify(last.slice(0, 120))}`);
  console.log(`PASS 模型输入：${input.length} 项，同步历史 ${expectText.length}/${expectText.length} 段都在，最后一条是跟进消息；model=${body.model}（取自本机配置）`);
}

// 1) 会话列表里有它。刚启动时回填扫描可能还没扫到这个文件：轮询到出现为止。
await call("initialize", { clientInfo: { name: "lumen-e2e", title: "lumen e2e", version: "0.0.0" } });
child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "initialized" }) + "\n");
let entry;
let list;
for (let i = 0; i < 50 && !entry; i++) {
  list = await call("thread/list", { limit: 50 });
  entry = (list.result?.data ?? []).find((t) => t.id === threadId);
  if (!entry) await sleep(400);
}
if (!entry) fail(`thread/list 里没有 ${threadId}：${JSON.stringify(list).slice(0, 300)}`);
console.log(`PASS thread/list 里有这条会话（provider ${provider}；预览：${JSON.stringify(entry.preview)}）`);

// 2) 能读出轮次。
const turns = await call("thread/turns/list", { threadId });
const turnList = turns.result?.data ?? turns.result?.turns ?? [];
if (!Array.isArray(turnList) || turnList.length === 0) {
  fail(`thread/turns/list 读不出轮次：${JSON.stringify(turns).slice(0, 300)}`);
}
console.log(`PASS thread/turns/list 读出 ${turnList.length} 个轮次`);

// 3) resume + 跟进消息。
const resumed = await call("thread/resume", { threadId, excludeTurns: true });
if (resumed.error || resumed.result?.thread?.id !== threadId) {
  fail(`thread/resume 失败：${JSON.stringify(resumed).slice(0, 300)}`);
}
console.log(`PASS thread/resume（工作目录：${resumed.result.thread.environments?.[0]?.cwd ?? "?"}）`);
await call("turn/start", { threadId, input: [{ type: "text", text: FOLLOW_UP_APP, text_elements: [] }] });
checkHistory(await waitForCapture(FOLLOW_UP_APP, 30000, "app-server 的跟进消息没有打到模型端点"), FOLLOW_UP_APP);

// 4) `codex exec resume`：真实 CLI 的续聊路径。先收掉 app-server，只剩 CLI 一个客户端。
child.kill();
cli = spawn(exe, ["exec", "resume", threadId, FOLLOW_UP_CLI], { env, stdio: ["ignore", "pipe", "pipe"] });
cli.on("error", () => {});
const cliCapture = await waitForCapture(FOLLOW_UP_CLI, 60000, "codex exec resume 没有打到模型端点");
await sleep(1500);
cleanup();
checkHistory(cliCapture, FOLLOW_UP_CLI);
console.log("ok");
```

- [ ] **Step 3: 跑冒烟（不带 Codex）**

Run: `cd "$WT" && CODEX_EXE= bash scripts/session-pull-smoke.sh "$WT" /tmp/lumen-session-pull/smoke 2>&1 | tail -20`
Expected: 逐行 `PASS …`，`SKIP 真实 Codex 验收…`，末行 `ok`。（**把输出贴进 Step 5 的验收记录。**）

- [ ] **Step 4: 跑真实 Codex 验收**

Run: `cd "$WT" && CODEX_EXE="/c/Program Files/WindowsApps/OpenAI.Codex_26.1201.5006.0_x64__2p2nqsd0c76g0/app/resources/codex.exe" bash scripts/session-pull-smoke.sh "$WT" /tmp/lumen-session-pull/smoke 2>&1 | tail -24`
Expected: Step 3 的全部 PASS，外加 `PASS thread/list …`、`PASS thread/turns/list 读出 N 个轮次`、`PASS thread/resume（工作目录：…）`、两行 `PASS 模型输入：…`，末行 `ok`。

收尾检查（没有残留的 Codex / 假端点进程，系统凭据库里没有测试条目）：

Run: `powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='codex.exe'\" | Measure-Object | Select-Object -ExpandProperty Count"; MSYS2_ARG_CONV_EXCL='*' cmdkey /list | grep -a -c "lumen:http://127.0.0.1:3997" || true`
Expected: Codex 进程数等于运行前你自己开着的那几个（不是新增的）；`cmdkey` 计数为 `0`。

- [ ] **Step 5: 写验收记录**

Create `docs/superpowers/notes/2026-12-10-session-pull-acceptance.md`，把 Step 3 / Step 4 的实际输出贴进去（下面是骨架，`…` 处换成实测输出）：

```markdown
# 会话同步到本地 Codex：验收记录（2026-12-10）

设计：docs/superpowers/specs/2026-12-10-session-pull-design.md　　计划：docs/superpowers/plans/2026-12-10-session-pull.md
环境：Windows 10.0.26300，Codex 0.174.0-alpha.17（Codex 桌面版自带），lumen 分支 session-pull

## 自动化

- `go test ./...`：…
- `bun test test` / `tsc --noEmit` / `vite build`：…
- `bash scripts/session-pull-smoke.sh`（不带 Codex）：…
- `CODEX_EXE=… bash scripts/session-pull-smoke.sh`（带真实 Codex，隔离 CODEX_HOME、假模型端点）：…

## 对照验收清单（设计 §13）

- [x] …（逐条写实测结果；界面相关的条目写清是怎么验的）
```

- [ ] **Step 6: 更新 `USAGE.md`**

6a. §4.3 的列表里，「**分享（普通成员）**」那一条之后加一条：

```markdown
- **同步到本地（桌面客户端）**：Codex 会话的详情页头部有「同步到本地」。点开选一个工作目录（默认给出会话原目录或同仓库的本机目录），同步后在本机 Codex 里生成一条**新会话**——打开 Codex 的会话列表，或执行 `codex resume <会话 id>`，就能接着聊。只带对话内容：模型、沙箱、审批策略用你本机的配置；图片不同步；平台上的会话有更新时再同步会生成另一条新会话。同步出来的会话会被本机采集当作你的会话上传。服务器网页上没有这个入口（写不了本机文件）；CLI 等价命令是 `lumen pull`（§11）。
```

6b. §11 表格里 `lumen upload <file>` 那一行之后加一行：

```markdown
| `lumen pull <会话行 id> [--cwd <目录>]` | 把 Codex 会话同步到本机 Codex（`$CODEX_HOME/sessions`，未设则 `~/.codex`）并生成一条新会话（§4.3）。`--cwd` 缺省取目录建议（会话原目录 / 同仓库的本机目录），候选不是恰好一个时必须指定。会话行 id 就是详情页地址 `/t/<id>` 里那一个 |
```

6c. §13 末尾加一问：

```markdown
**Q：同步到本地的会话，在 Codex 里找不到 / 模型跟我平时用的不一样？**
同步进来的会话在 Codex 里就是一条普通会话（来源标着 lumen）；Codex 开着也会自动扫到，不用重启——列表里还没出现就重新进一次会话列表，或直接 `codex resume <会话 id>`。同步只带对话：模型、沙箱、审批策略、系统指令都取你**本机** Codex 的配置，所以看到的模型可能和原作者的不一样——这是有意的，原作者的运行环境不该跟着会话走。工作目录必须是本机已有的目录。设了 `$CODEX_HOME` 的话会话写到那里（Codex 从那里读）；但本机采集目前不读 `$CODEX_HOME`，这种情况下同步出来的会话不会被再次上传。
```

- [ ] **Step 7: 全量回归**

Run: `cd "$WT" && gofmt -l cmd internal; go build ./... && go vet ./... && go test ./... -count=1 2>&1 | grep -v "no test files" | tail -30`
Expected: `gofmt -l` 无输出；`go vet` 无输出；测试全部 `ok`，没有 `FAIL`（基线是 22 个包 ok）。

Run: `cd "$WT/web" && bun test test 2>&1 | tail -5 && bunx tsc --noEmit && bunx vite build 2>&1 | tail -3`
Expected: 全部 pass（基线 2 个 + 新增 2 个）；`tsc` 无输出；`vite build` 成功。

- [ ] **Step 8: 提交（仓库惯例：spec / plan / 实现同属一个功能提交；不 push）**

Run: `cd "$WT" && git status --short`
Expected: 新增与修改的文件如「文件结构」表所列，外加 `internal/webdist/dist/index.html`（**不提交**）。

Run:

```bash
cd "$WT" && git add \
  docs/superpowers/specs/2026-12-10-session-pull-design.md \
  docs/superpowers/plans/2026-12-10-session-pull.md \
  docs/superpowers/notes/2026-12-10-session-pull-acceptance.md \
  internal/transcript/codex/build.go internal/transcript/codex/build_test.go \
  internal/client/transcript.go internal/client/transcript_test.go \
  internal/pull \
  internal/uiconsole/pull.go internal/uiconsole/pull_test.go internal/uiconsole/console.go \
  cmd/lumen/cmd_pull.go cmd/lumen/cmd_pull_test.go cmd/lumen/cmd_ui.go cmd/lumen/main.go \
  web/src/lib/pull.ts web/test/pull.test.ts web/src/types.ts \
  web/src/components/PullDialog.tsx web/src/pages/Detail.tsx \
  scripts/session-pull-smoke.sh scripts/session-pull-codex-e2e.mjs \
  USAGE.md && git commit -m "feat(sessions): 同步到本地 Codex——详情页与 lumen pull 在本机重建 rollout，续聊用本机配置"
```

Run: `cd "$WT" && git log --oneline -1 && git status --short`
Expected: 新提交在 `session-pull` 上；`git status` 只剩 ` M internal/webdist/dist/index.html`。

- [ ] **Step 9: 清理临时目录**

Run: `rm -rf /tmp/lumen-session-pull /tmp/lumen-sync-probe /tmp/lumen-codex-src && powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='codex.exe' or Name='node.exe'\" | Where-Object { \$_.CommandLine -match 'lumen-(sync-probe|e2e|session-pull)' } | Measure-Object | Select-Object -ExpandProperty Count"`
Expected: 目录已删；计数 `0`。

---

## 自审记录（对照设计文档）

- **覆盖**：§4 转换规则 → Task 1；§5 落盘 → Task 2（取数）+ Task 3；§6 本机接口 → Task 4；§7 CLI → Task 5；§8 前端 → Task 6；§11.3 真实 Codex 端到端、§12 第 6–7 步、USAGE → Task 7。§13 验收清单逐条写进验收记录（Task 7 Step 5）。
- **类型一致性**：`pull.Deps.Preview / Codex` 的方法签名与 `uiconsole.Opts.PullPreview / PullCodex`、`cmd_pull.go` 的调用一致；`Result` / `Preview` 的 json 标签与 `web/src/types.ts` 的 `PullResult` / `PullPreview` 字段一一对应；错误码常量与 `web/src/lib/pull.ts` 的 `known` 表一致。
- **范围**：单个实现计划，7 个任务依次可验证；没有跨软件转换、图片、增量更新等非目标内容。
