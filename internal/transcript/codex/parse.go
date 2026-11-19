// Package codex 把 Codex CLI 的 ~/.codex/sessions/**/rollout-*.jsonl 事件流
// 转换为统一的 UnifiedTranscript。语义对照 agentlogs packages/shared/src/codex.ts，
// 按 M2 计划裁剪：shell 重建仅覆盖 cat→Read / heredoc→Write / rg→Grep /
// apply_patch→Edit（custom_tool_call），其余保持 Bash；usage 取 event_msg
// token_count 的 last_token_usage 增量累加（缺 last 用 total 差分）。
package codex

import (
	"encoding/json"
	"strings"
)

// event 是 rollout JSONL 的一行。
type event struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// payload 是各事件 payload 的字段超集，按 Type 取用（json 缺字段即为零值）。
type payload struct {
	Type string `json:"type"`

	// session_meta
	ID         string   `json:"id"`
	Cwd        string   `json:"cwd"`
	CliVersion string   `json:"cli_version"`
	Git        *gitMeta `json:"git"`

	// turn_context
	Model string `json:"model"`

	// message
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`

	// reasoning
	Summary json.RawMessage `json:"summary"`

	// function_call / custom_tool_call
	Name      string          `json:"name"`
	CallID    string          `json:"call_id"`
	Arguments string          `json:"arguments"` // function_call：JSON 字符串
	Input     json.RawMessage `json:"input"`     // custom_tool_call：patch 文本（JSON 字符串）

	// function_call_output / custom_tool_call_output
	Output json.RawMessage `json:"output"`

	// token_count
	Info json.RawMessage `json:"info"`
}

type gitMeta struct {
	Branch        string `json:"branch"`
	RepositoryURL string `json:"repository_url"`
}

// tokenUsageRaw 对应 total/last_token_usage 的原生字段（input 含 cached 子集）。
type tokenUsageRaw struct {
	InputTokens           *int64 `json:"input_tokens"`
	CachedInputTokens     *int64 `json:"cached_input_tokens"`
	OutputTokens          *int64 `json:"output_tokens"`
	ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
	TotalTokens           *int64 `json:"total_tokens"`
}

// parseJSONL 逐行解析事件流，坏行与空行跳过。
func parseJSONL(data []byte) []event {
	var events []event
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Type == "" {
			continue
		}
		events = append(events, ev)
	}
	return events
}
