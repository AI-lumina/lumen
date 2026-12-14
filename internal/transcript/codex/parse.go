package codex

import (
	"encoding/json"
)

// event 是 rollout JSONL 的一行。
type event struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   rawRef `json:"payload"`
}

// rawRef 是不拷贝的 json.RawMessage：只记下这段 JSON 在输入行里的位置
// （json.RawMessage 会把内容拷一份，一个几百 MB 的线程光这一项就要拷一遍）。
// 它只在处理当前这一行期间有效——转换器不把任何指向输入的引用留在事件之外：
// 留进消息的 Input / Output 都是重新序列化或解码出来的新字节。
type rawRef []byte

func (r *rawRef) UnmarshalJSON(data []byte) error {
	*r = rawRef(data)
	return nil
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
