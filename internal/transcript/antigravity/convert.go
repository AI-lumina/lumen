package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// ErrNoRecords 表示会话不含任何可映射的用户对话（例如空会话或纯子代理会话）。
var ErrNoRecords = errors.New("antigravity: no mappable records")

// Options 是 Antigravity 转换器的可选参数。
type Options struct {
	SessionID string
	Cwd       string
}

type rawStep struct {
	StepIndex       int           `json:"step_index"`
	Source          string        `json:"source"`
	Type            string        `json:"type"`
	Status          string        `json:"status"`
	CreatedAt       string        `json:"created_at"`
	Content         string        `json:"content"`
	Model           string        `json:"model"`
	InputTokens     int64         `json:"input_tokens"`
	CacheReadTokens int64         `json:"cache_read_tokens"`
	OutputTokens    int64         `json:"output_tokens"`
	Thinking        string        `json:"thinking"`
	ExitCode        *int          `json:"exit_code"`
	ToolCalls       []rawToolCall `json:"tool_calls"`
}

type rawToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

// StreamConverter 逐行消费 Antigravity transcript.jsonl，输出 UnifiedTranscript。
type StreamConverter struct {
	opts         Options
	firstTS      time.Time
	hasFirstTS   bool
	lastModel    string
	hasUserInput bool
	messages     []transcript.Message
	pendingTools []int // messages 中待回填结果的 tool-call 下标队列
	userCount    int
	toolCount    int
	usageByModel map[string]*transcript.TokenUsage
}

// NewStreamConverter 构造 Antigravity 流式转换器。
func NewStreamConverter(opts Options) *StreamConverter {
	return &StreamConverter{
		opts:         opts,
		usageByModel: make(map[string]*transcript.TokenUsage),
	}
}

// Feed 处理 transcript.jsonl 的单行。损坏行或空行静默跳过。
func (c *StreamConverter) Feed(line []byte) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	var step rawStep
	if err := json.Unmarshal(trimmed, &step); err != nil {
		return
	}
	ts := parseTimestamp(step.CreatedAt)
	if ts != nil && !c.hasFirstTS {
		c.firstTS = *ts
		c.hasFirstTS = true
	}

	switch {
	case step.Source == "USER_EXPLICIT" && step.Type == "USER_INPUT":
		c.hasUserInput = true
		c.pendingTools = c.pendingTools[:0]
		text := extractUserRequest(step.Content)
		if text != "" {
			c.messages = append(c.messages, transcript.Message{
				Type:      transcript.MsgUser,
				Text:      text,
				Timestamp: ts,
			})
			c.userCount++
		}

	case step.Source == "MODEL" && step.Type == "PLANNER_RESPONSE":
		model := strings.TrimSpace(step.Model)
		if model != "" {
			c.lastModel = model
		}
		c.addUsage(model, step.InputTokens, step.CacheReadTokens, step.OutputTokens)

		var modelPtr *string
		if model != "" {
			m := model
			modelPtr = &m
		}
		if thinking := strings.TrimSpace(step.Thinking); thinking != "" {
			c.messages = append(c.messages, transcript.Message{
				Type:      transcript.MsgThinking,
				Text:      thinking,
				Timestamp: ts,
				Model:     modelPtr,
			})
		}
		for _, tc := range step.ToolCalls {
			name := strings.TrimSpace(tc.Name)
			if name == "" {
				continue
			}
			n := name
			msg := transcript.Message{
				Type:      transcript.MsgToolCall,
				ToolName:  &n,
				Input:     normalizeToolArgs(tc.Args),
				Timestamp: ts,
				Model:     modelPtr,
			}
			idx := len(c.messages)
			c.messages = append(c.messages, msg)
			c.pendingTools = append(c.pendingTools, idx)
			c.toolCount++
		}
		if content := strings.TrimSpace(step.Content); content != "" {
			c.messages = append(c.messages, transcript.Message{
				Type:      transcript.MsgAgent,
				Text:      content,
				Timestamp: ts,
				Model:     modelPtr,
			})
		}

	case step.Source == "MODEL" && step.Type == "GENERIC":
		if len(c.pendingTools) == 0 {
			return
		}
		idx := c.pendingTools[0]
		c.pendingTools = c.pendingTools[1:]
		outText := cleanToolOutput(step.Content)
		if outText != "" {
			if raw, err := json.Marshal(outText); err == nil {
				c.messages[idx].Output = raw
			}
		}
		if step.ExitCode != nil && *step.ExitCode != 0 {
			errMsg := outText
			if errMsg == "" {
				errMsg = "command failed"
			}
			c.messages[idx].Error = &errMsg
		}
	}
}

// Finish 汇总并返回 UnifiedTranscript。
func (c *StreamConverter) Finish() (*transcript.ConversionResult, error) {
	// 过滤不含任何用户主动输入的子代理/系统会话或空会话。
	if !c.hasUserInput || len(c.messages) == 0 {
		return nil, ErrNoRecords
	}
	usages := make([]transcript.ModelUsage, 0, len(c.usageByModel))
	for m, u := range c.usageByModel {
		usages = append(usages, transcript.ModelUsage{Model: m, Usage: *u})
	}
	totalUsage := transcript.Aggregate(usages)
	ts := c.firstTS
	if !c.hasFirstTS {
		ts = time.Now().UTC()
	}

	tr := &transcript.UnifiedTranscript{
		V:             1,
		ID:            c.opts.SessionID,
		Source:        transcript.SourceAntigravity,
		Timestamp:     ts,
		BlendedTokens: transcript.BlendedTokens(totalUsage),
		CostUSD:       transcript.CostUSD(usages),
		MessageCount:  len(c.messages),
		ToolCount:     c.toolCount,
		UserMsgCount:  c.userCount,
		TokenUsage:    totalUsage,
		Messages:      c.messages,
	}
	if c.lastModel != "" {
		m := c.lastModel
		tr.Model = &m
	}
	if c.opts.Cwd != "" {
		folded := transcript.FormatCwdWithTilde(c.opts.Cwd)
		tr.Cwd = &folded
	}
	return &transcript.ConversionResult{Transcript: tr}, nil
}

func (c *StreamConverter) addUsage(model string, input, cacheRead, output int64) {
	if input == 0 && cacheRead == 0 && output == 0 {
		return
	}
	u := c.usageByModel[model]
	if u == nil {
		u = &transcript.TokenUsage{}
		c.usageByModel[model] = u
	}
	u.InputTokens += input
	u.CachedInputTokens += cacheRead
	u.OutputTokens += output
	u.TotalTokens += input + cacheRead + output
}

func parseTimestamp(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	return nil
}

var (
	reUserRequest = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	reMetaBlock   = regexp.MustCompile(`(?s)<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>`)
)

// extractUserRequest 提取 Antigravity USER_INPUT 中 <USER_REQUEST> 内的纯净用户消息。
func extractUserRequest(content string) string {
	if m := reUserRequest.FindStringSubmatch(content); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	cleaned := reMetaBlock.ReplaceAllString(content, "")
	return strings.TrimSpace(cleaned)
}

// cleanToolOutput 剥离 Antigravity GENERIC 输出开头的 Created At / Completed At 噪声行。
func cleanToolOutput(content string) string {
	lines := strings.Split(content, "\n")
	i := 0
	for i < len(lines) {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "Created At:") || strings.HasPrefix(l, "Completed At:") {
			i++
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines[i:], "\n"))
}

// normalizeToolArgs 把 Antigravity transcript.jsonl 中 JSON-in-string 的参数值解包为原生 JSON。
func normalizeToolArgs(args map[string]any) json.RawMessage {
	if len(args) == 0 {
		return nil
	}
	clean := make(map[string]any, len(args))
	for k, v := range args {
		if s, ok := v.(string); ok {
			var decoded any
			if err := json.Unmarshal([]byte(s), &decoded); err == nil {
				clean[k] = decoded
				continue
			}
		}
		clean[k] = v
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return nil
	}
	return raw
}
