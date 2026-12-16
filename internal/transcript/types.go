// Package transcript 定义两端共享的 UnifiedTranscript 类型。
// M1 仅顶层与统计字段（ingest 校验/入库所需）；消息联合类型在 M2 扩展。
package transcript

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

type Source string

const (
	SourceClaudeCode  Source = "claude-code"
	SourceCodex       Source = "codex"
	SourceZcode       Source = "zcode"
	SourceAntigravity Source = "antigravity"
)

// hookSourceRe 是 hook 会话采集（设计 2026-12-04 §5.3）的来源模式：`hook-<工具id>`。
// transcript 只认模式，不认具体工具名——hook- 前缀下哪些 id 合法由
// internal/hookcap 的描述表定义（transcript 不反向依赖上层，与任务标记
// 语法定在 task 的理由相同）。
var hookSourceRe = regexp.MustCompile(`^hook-[a-z0-9][a-z0-9-]{0,30}$`)

func (s Source) Valid() bool {
	if s == SourceClaudeCode || s == SourceCodex || s == SourceZcode || s == SourceAntigravity {
		return true
	}
	return hookSourceRe.MatchString(string(s))
}

func (s *Source) UnmarshalJSON(b []byte) error {
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = Source(v)
	if !s.Valid() {
		return fmt.Errorf("transcript: invalid source %q", v)
	}
	return nil
}

type GitContext struct {
	Repo        *string `json:"repo,omitempty"`
	Branch      *string `json:"branch,omitempty"`
	RelativeCwd *string `json:"relativeCwd,omitempty"`
}

type TokenUsage struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

// MessageType 判别 Message 联合的六种消息形态。
type MessageType string

const (
	MsgUser              MessageType = "user"
	MsgAgent             MessageType = "agent"
	MsgThinking          MessageType = "thinking"
	MsgToolCall          MessageType = "tool-call"
	MsgCommand           MessageType = "command"
	MsgCompactionSummary MessageType = "compaction-summary"
)

func (t MessageType) valid() bool {
	switch t {
	case MsgUser, MsgAgent, MsgThinking, MsgToolCall, MsgCommand, MsgCompactionSummary:
		return true
	}
	return false
}

// ImageRef 以内容寻址方式引用消息内嵌图片（图片字节作为 blob 随 transcript 上传）。
type ImageRef struct {
	Sha256    string `json:"sha256"`
	MediaType string `json:"mediaType"`
}

// Message 是强类型消息联合：按 Type 判别其余字段的语义。
// 不同消息形态共用一套扁平字段，未参与该形态的字段保持零值并在序列化时省略。
type Message struct {
	Type      MessageType     `json:"type"`
	Text      string          `json:"text,omitempty"`
	Variant   string          `json:"variant,omitempty"`
	ToolName  *string         `json:"toolName,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	Error     *string         `json:"error,omitempty"`
	Images    []ImageRef      `json:"images,omitempty"`
	Timestamp *time.Time      `json:"timestamp,omitempty"`
	Model     *string         `json:"model,omitempty"`
}

// UnmarshalJSON 按 type 判别并校验；未知消息类型直接报错（宁可失败不可静默丢语义）。
// JSON null 同样被拒：null 反序列化后 Type 为零值，落入下方 valid() 检查报错，
// 不会静默产生一条无类型消息。
func (m *Message) UnmarshalJSON(b []byte) error {
	// 通过类型别名剥掉方法集，避免递归调用自身。
	type message Message
	var p message
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if !p.Type.valid() {
		return fmt.Errorf("transcript: invalid message type %q", string(p.Type))
	}
	*m = Message(p)
	return nil
}

type UnifiedTranscript struct {
	V             int         `json:"v"`
	ID            string      `json:"id"`
	Source        Source      `json:"source"`
	Timestamp     time.Time   `json:"timestamp"`
	Model         *string     `json:"model"`
	Cwd           *string     `json:"cwd"`
	Git           *GitContext `json:"git"`
	BlendedTokens int64       `json:"blendedTokens"`
	CostUSD       float64     `json:"costUsd"`
	MessageCount  int         `json:"messageCount"`
	ToolCount     int         `json:"toolCount"`
	UserMsgCount  int         `json:"userMessageCount"`
	FilesChanged  int         `json:"filesChanged"`
	LinesAdded    int64       `json:"linesAdded"`
	LinesRemoved  int64       `json:"linesRemoved"`
	TokenUsage    TokenUsage  `json:"tokenUsage"`
	Messages      []Message   `json:"messages"`
}

// rawMessageWire 是剥离了 Message.UnmarshalJSON 方法的镜像结构，用于 UnifiedTranscript
// 一次性单趟解码，避免 Go encoding/json 对每条 Message 的巨型 JSON 做两遍扫描。
type rawMessageWire Message

// UnmarshalJSON 单趟解码整个 UnifiedTranscript 后统一校验消息类型，消除 Message.UnmarshalJSON
// 带来的双重全量 JSON 扫描（大 transcript 解码提速 ~2x、分配降 ~40%）。
func (t *UnifiedTranscript) UnmarshalJSON(b []byte) error {
	type alias struct {
		V             int              `json:"v"`
		ID            string           `json:"id"`
		Source        Source           `json:"source"`
		Timestamp     time.Time        `json:"timestamp"`
		Model         *string          `json:"model"`
		Cwd           *string          `json:"cwd"`
		Git           *GitContext      `json:"git"`
		BlendedTokens int64            `json:"blendedTokens"`
		CostUSD       float64          `json:"costUsd"`
		MessageCount  int              `json:"messageCount"`
		ToolCount     int              `json:"toolCount"`
		UserMsgCount  int              `json:"userMessageCount"`
		FilesChanged  int              `json:"filesChanged"`
		LinesAdded    int64            `json:"linesAdded"`
		LinesRemoved  int64            `json:"linesRemoved"`
		TokenUsage    TokenUsage       `json:"tokenUsage"`
		Messages      []rawMessageWire `json:"messages"`
	}
	var a alias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	var msgs []Message
	if a.Messages != nil {
		msgs = make([]Message, len(a.Messages))
		for i := range a.Messages {
			if !a.Messages[i].Type.valid() {
				return fmt.Errorf("transcript: invalid message type %q", string(a.Messages[i].Type))
			}
			msgs[i] = Message(a.Messages[i])
		}
	}
	*t = UnifiedTranscript{
		V:             a.V,
		ID:            a.ID,
		Source:        a.Source,
		Timestamp:     a.Timestamp,
		Model:         a.Model,
		Cwd:           a.Cwd,
		Git:           a.Git,
		BlendedTokens: a.BlendedTokens,
		CostUSD:       a.CostUSD,
		MessageCount:  a.MessageCount,
		ToolCount:     a.ToolCount,
		UserMsgCount:  a.UserMsgCount,
		FilesChanged:  a.FilesChanged,
		LinesAdded:    a.LinesAdded,
		LinesRemoved:  a.LinesRemoved,
		TokenUsage:    a.TokenUsage,
		Messages:      msgs,
	}
	return nil
}

// ParseLightMeta 仅解析时间与消息类型/时间戳字段，跳过 text/input/output 等大字段，
// 专供后台回填任务（SessionTimes / CompactionCount / ActiveDays / AgentTime）快速计算使用。
func ParseLightMeta(b []byte) (*UnifiedTranscript, error) {
	type lightMsg struct {
		Type      MessageType `json:"type"`
		Timestamp *time.Time  `json:"timestamp,omitempty"`
	}
	type lightDoc struct {
		Timestamp time.Time  `json:"timestamp"`
		Messages  []lightMsg `json:"messages"`
	}
	var doc lightDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	msgs := make([]Message, len(doc.Messages))
	for i := range doc.Messages {
		if !doc.Messages[i].Type.valid() {
			return nil, fmt.Errorf("transcript: invalid message type %q", string(doc.Messages[i].Type))
		}
		msgs[i] = Message{
			Type:      doc.Messages[i].Type,
			Timestamp: doc.Messages[i].Timestamp,
		}
	}
	return &UnifiedTranscript{
		Timestamp: doc.Timestamp,
		Messages:  msgs,
	}, nil
}

// SessionTimes 返回会话内容的开始时间与最后活动时间：消息时间戳的最小/最大值，
// 再与顶层 Timestamp 取包络。
//
// 顶层 Timestamp 在各来源里的语义并不一致：claude-code / codex 取的是最后一条
// 记录（收尾），zcode / hook 取的是会话创建时间（起点）。取包络后，两种语义
// 都能得到正确的起止边界；消息完全没有时间戳时退化为顶层时间。
func (t *UnifiedTranscript) SessionTimes() (start, last time.Time) {
	for i := range t.Messages {
		ts := t.Messages[i].Timestamp
		if ts == nil || ts.IsZero() {
			continue
		}
		if start.IsZero() || ts.Before(start) {
			start = *ts
		}
		if last.IsZero() || ts.After(last) {
			last = *ts
		}
	}
	if !t.Timestamp.IsZero() {
		if start.IsZero() || t.Timestamp.Before(start) {
			start = t.Timestamp
		}
		if last.IsZero() || t.Timestamp.After(last) {
			last = t.Timestamp
		}
	}
	return start, last
}

// ConversionResult 是转换器的完整输出：统一 transcript 与其引用的内容寻址 blob。
// Blobs 键为小写 hex sha256（对应解码后的图片字节），值是原始图片字节；
// transcript 内 Message.Images 的 Sha256 与键一一对应（同一图片内容只存一份）。
type ConversionResult struct {
	Transcript *UnifiedTranscript
	Blobs      map[string][]byte
}
