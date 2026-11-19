// Package transcript 定义两端共享的 UnifiedTranscript 类型。
// M1 仅顶层与统计字段（ingest 校验/入库所需）；消息联合类型在 M2 扩展。
package transcript

import (
	"encoding/json"
	"fmt"
	"time"
)

type Source string

const (
	SourceClaudeCode Source = "claude-code"
	SourceCodex      Source = "codex"
)

func (s Source) Valid() bool { return s == SourceClaudeCode || s == SourceCodex }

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

// Message 在 M1 是原始 JSON（仅校验为数组元素）；M2 引入强类型联合。
// 注意：类型定义不继承底层方法集，需自带 UnmarshalJSON。
type Message json.RawMessage

func (m *Message) UnmarshalJSON(b []byte) error {
	*m = Message(append((*m)[:0], b...))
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
