package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// Options 预留给调用方覆盖（M2 为空）。
type Options struct{}

var ErrNoRecords = errors.New("codex: no convertible events")

// TOOL_NAMES 把 Codex 原生工具名映射到统一工具名（fork TOOL_NAMES）。
var toolNames = map[string]string{
	"shell":        "Bash",
	"exec_command": "Bash",
}

var ignoredUserPrefixes = []string{
	"<user_instructions",
	"<environment_context",
	"# agents.md instructions for",
	"<permissions instructions>",
}

var reWhitespace = regexp.MustCompile(`\s+`)

// rawAccum 是 token_count 原生字段的累加器（input 含 cached 子集）。
type rawAccum struct {
	input, cached, output, reasoning, total int64
}

func (a *rawAccum) add(b rawAccum) {
	a.input += b.input
	a.cached += b.cached
	a.output += b.output
	a.reasoning += b.reasoning
	a.total += b.total
}

// Convert 把 Codex rollout 事件流转换为 ConversionResult：
// UnifiedTranscript + 消息内嵌图片的内容寻址 blob（sha256 → 原始字节）。
// 输入已经整个在内存里时用它；输入是文件或压缩归档时用 ConvertReader。
func Convert(data []byte, opts Options) (*transcript.ConversionResult, error) {
	return ConvertReader(bytes.NewReader(data), opts)
}

// ConvertReader 逐行读取 rollout 事件流并转换。内存占用与最长的一行成正比：
// 一个线程的 rollout 可以到几百 MB，而转换真正留下的只有消息正文与工具的
// 输入输出（实测 318MB 的线程上传体 19MB）。读出错时原样返回读错误。
func ConvertReader(r io.Reader, opts Options) (*transcript.ConversionResult, error) {
	c := NewStreamConverter(opts)
	if err := transcript.FeedLines(r, c.Feed); err != nil {
		return nil, err
	}
	return c.Finish()
}

// Finish 在事件流喂完之后收尾：汇总用量、拼出 UnifiedTranscript。
func (c *StreamConverter) Finish() (*transcript.ConversionResult, error) {
	if c.events == 0 {
		return nil, ErrNoRecords
	}
	if len(c.messages) == 0 {
		return nil, ErrNoRecords
	}

	usage := transcript.TokenUsage{
		InputTokens:           max64(0, c.acc.input-c.acc.cached),
		CachedInputTokens:     c.acc.cached,
		OutputTokens:          c.acc.output,
		ReasoningOutputTokens: c.acc.reasoning,
		TotalTokens:           c.acc.total,
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = c.acc.input + c.acc.output // 原生 total 缺失时退回求和
	}
	model := c.primaryModel
	if model == "" {
		model = "openai/gpt-5-codex"
	}
	modelUsages := []transcript.ModelUsage{{Model: model, Usage: usage}}

	// 无 session_meta 时 ID 兜底 codex-<最后记录时间戳毫秒>（fork createFallbackId）
	id := c.sessionID
	if id == "" && !c.latestTS.IsZero() {
		id = fmt.Sprintf("codex-%d", c.latestTS.UnixMilli())
	}

	tr := &transcript.UnifiedTranscript{
		V:             1,
		ID:            id,
		Source:        transcript.SourceCodex,
		Timestamp:     c.latestTS,
		Model:         &model,
		TokenUsage:    transcript.Aggregate(modelUsages),
		CostUSD:       transcript.CostUSD(modelUsages),
		BlendedTokens: transcript.BlendedTokens(usage),
		Git:           &transcript.GitContext{},
	}
	if c.cwd != "" {
		formatted := transcript.FormatCwdWithTilde(c.cwd)
		tr.Cwd = &formatted
	}
	if c.gitBranch != "" {
		tr.Git.Branch = &c.gitBranch
	}
	if repo := parseGitRemoteURL(c.gitRepoURL); repo != "" {
		tr.Git.Repo = &repo
	}
	tr.MessageCount = len(c.messages)
	for _, m := range c.messages {
		if m.Type == transcript.MsgToolCall {
			tr.ToolCount++
		}
		if m.Type == transcript.MsgUser {
			tr.UserMsgCount++
		}
	}
	tr.Messages = c.messages
	return &transcript.ConversionResult{Transcript: tr, Blobs: c.blobs}, nil
}

// toolCallRef 记录 function_call 的消息下标与命令上下文，供 output 回填重建。
type toolCallRef struct {
	index   int
	cmd     string
	rawName string
}

// ---------------------------------------------------------------------------
// payload helpers

// extractCmd 从 function_call.arguments（JSON 字符串）里提取命令文本：
// 兼容 {cmd} / {command: string} / {command: ["bash","-lc",cmd]} 三种形态。
func extractCmd(arguments string) string {
	if arguments == "" {
		return ""
	}
	var obj map[string]interface{}
	if json.Unmarshal([]byte(arguments), &obj) != nil {
		return ""
	}
	if s, ok := obj["cmd"].(string); ok {
		return s
	}
	switch v := obj["command"].(type) {
	case string:
		return v
	case []interface{}:
		if len(v) >= 3 {
			shell, _ := v[0].(string)
			flag, _ := v[1].(string)
			cmdStr, _ := v[2].(string)
			if flag == "-lc" && (shell == "bash" || shell == "zsh" || shell == "/bin/bash" || shell == "/bin/zsh") {
				return cmdStr
			}
		}
	}
	return ""
}

// jsonStr 取 arguments JSON 里的字符串字段。
func jsonStr(arguments, key string) string {
	if arguments == "" {
		return ""
	}
	var obj map[string]interface{}
	if json.Unmarshal([]byte(arguments), &obj) != nil {
		return ""
	}
	s, _ := obj[key].(string)
	return s
}

// parsedJSONString 解析「JSON 字符串」形式的 output：内容本身是 JSON 时返回其原文，
// 否则返回重新编码的 JSON 字符串；空/非法返回 nil（fork parseJsonString 语义）。
func parsedJSONString(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || text == "" {
		return nil
	}
	var probe interface{}
	if json.Unmarshal([]byte(text), &probe) == nil {
		return json.RawMessage(text)
	}
	if quoted, err := json.Marshal(text); err == nil {
		return quoted
	}
	return nil
}

// userTexts 抽取 user message content 里的文本块（input_text/text/output_text）。
func userTexts(raw json.RawMessage) []string {
	var parts []map[string]interface{}
	if len(raw) == 0 || json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	var texts []string
	for _, part := range parts {
		switch t, _ := part["type"].(string); t {
		case "input_text", "text", "output_text":
			if s, ok := part["text"].(string); ok && strings.TrimSpace(s) != "" {
				texts = append(texts, s)
			}
		}
	}
	return texts
}

// textPieces 抽取 assistant message content 的文本（保留换行，逐块 trim）。
func textPieces(raw json.RawMessage) []string {
	var parts []map[string]interface{}
	if len(raw) == 0 || json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	var texts []string
	for _, part := range parts {
		t, _ := part["type"].(string)
		if t != "output_text" && t != "text" {
			continue
		}
		if s, ok := part["text"].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				texts = append(texts, trimmed)
			}
		}
	}
	return texts
}

// reasoningPieces 抽取 reasoning 的可读文本（summary 优先，content 兜底）。
func reasoningPieces(p *payload) []string {
	var pieces []string
	for _, src := range []json.RawMessage{p.Summary, p.Content} {
		if len(src) == 0 {
			continue
		}
		var parts []map[string]interface{}
		if json.Unmarshal(src, &parts) != nil {
			continue
		}
		for _, part := range parts {
			t, _ := part["type"].(string)
			if t != "summary_text" && t != "text" {
				continue
			}
			if s, ok := part["text"].(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					pieces = append(pieces, trimmed)
				}
			}
		}
		if len(pieces) > 0 {
			break // summary 非空即用 summary
		}
	}
	return pieces
}

func isIgnorableUserText(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, prefix := range ignoredUserPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func collapseWhitespace(v string) string {
	return strings.TrimSpace(reWhitespace.ReplaceAllString(v, " "))
}

// standardizeModelName 无 vendor 前缀时补 openai/（fork codex 语义）。
func standardizeModelName(model string) string {
	if strings.Contains(model, "/") {
		return model
	}
	return "openai/" + model
}

var reGitSSH = regexp.MustCompile(`git@([^:]+):(.+?)(?:\.git)?$`)
var reGitHTTPS = regexp.MustCompile(`https?://([^/]+)/(.+?)(?:\.git)?$`)

// parseGitRemoteURL 从 SSH/HTTPS remote URL 提取 host/owner/repo（统一小写：
// 服务端 repo id 按 BINARY 比较，`transcript.ParseRemoteURL` 亦产出小写）。
func parseGitRemoteURL(url string) string {
	if url == "" {
		return ""
	}
	if m := reGitSSH.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	if m := reGitHTTPS.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	return ""
}

func parseTimestamp(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	return &t
}

func modelPtr(m string) *string {
	if m == "" {
		return nil
	}
	return &m
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
