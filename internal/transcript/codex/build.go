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
	var est int
	for i := range tr.Messages {
		m := &tr.Messages[i]
		est += len(m.Text) + len(m.Input) + len(m.Output) + 256
	}
	var buf bytes.Buffer
	buf.Grow(est + 1024)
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
