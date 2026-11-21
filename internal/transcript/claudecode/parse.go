// Package claudecode 把 Claude Code 的 ~/.claude/projects/**/*.jsonl 会话流水
// 转换为统一的 UnifiedTranscript。语义对照 agentlogs packages/shared/src/claudecode.ts，
// 按 M2 计划做裁剪：sidechain 丢弃、uuid 去重、命令两阶段合并、Edit old/new→diff；
// 不做路径相对化与图片抽取。
package claudecode

import (
	"encoding/json"
	"sort"
	"strings"
)

// record 是一行会话记录的解析结果（仅保留转换关心的字段）。
type record struct {
	uuid             string
	typ              string // user / assistant / system / attachment / ...
	timestamp        string
	isSidechain      bool
	isMeta           bool
	isCompactSummary bool
	sessionID        string
	cwd              string
	gitBranch        string
	requestID        string
	costUSD          *float64

	// message 载荷（assistant/user 记录才有意义）
	msgID   string
	role    string
	model   string
	usage   claudeUsage
	content json.RawMessage

	// toolUseResult 是 Claude Code 附带的结构化工具结果（优先于 content 作为 Output）。
	toolUseResult json.RawMessage
}

// claudeUsage 是 message.usage 的数值化形式。
type claudeUsage struct {
	Input         int64
	CacheCreation int64
	CacheRead     int64
	Output        int64
	Reasoning     int64
	present       bool
}

// rawLine 直接映射 JSONL 一行的原始字段。
type rawLine struct {
	UUID             string          `json:"uuid"`
	Type             string          `json:"type"`
	Timestamp        string          `json:"timestamp"`
	IsSidechain      bool            `json:"isSidechain"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	SessionID        string          `json:"sessionId"`
	Cwd              string          `json:"cwd"`
	GitBranch        string          `json:"gitBranch"`
	RequestID        string          `json:"requestId"`
	CostUSD          *float64        `json:"costUSD"`
	Message          *rawMessage     `json:"message"`
	ToolUseResult    json.RawMessage `json:"toolUseResult"`
}

type rawMessage struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Usage   json.RawMessage `json:"usage"`
	Content json.RawMessage `json:"content"`
}

type rawUsage struct {
	InputTokens           *int64 `json:"input_tokens"`
	CacheCreationTokens   *int64 `json:"cache_creation_input_tokens"`
	CacheReadTokens       *int64 `json:"cache_read_input_tokens"`
	OutputTokens          *int64 `json:"output_tokens"`
	ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
}

// contentBlock 是 message.content 数组里的一块（text/thinking/tool_use/tool_result/image）。
type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	Source    *imageSource    `json:"source,omitempty"`
	Error     string          `json:"error"`
	IsError   bool            `json:"is_error"`
}

// imageSource 是 image 块的内联 base64 来源（Claude Code 形态：
// {type:"base64", media_type, data}）。
type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// parseJSONL 逐行解析并做记录级清洗：
//   - 坏行跳过；
//   - type=summary（历史摘要头）与无 uuid 的记录（file-history-snapshot 等）跳过；
//   - isSidechain=true 丢弃（旁路分支整体不入转换）；
//   - uuid 去重（同 uuid 后写覆盖前写，对齐 fork 的 records Map 语义）。
//
// 返回按 timestamp 升序（同刻按 uuid）扁平化的主链记录。
func parseJSONL(data []byte) []record {
	byUUID := make(map[string]record)
	var order []string // 保留首次出现顺序，供排序 tie-break 稳定

	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		var rl rawLine
		if err := json.Unmarshal([]byte(line), &rl); err != nil {
			continue // 坏行跳过
		}
		if rl.Type == "summary" || rl.UUID == "" || rl.IsSidechain {
			continue
		}

		rec := record{
			uuid:             rl.UUID,
			typ:              rl.Type,
			timestamp:        rl.Timestamp,
			isSidechain:      rl.IsSidechain,
			isMeta:           rl.IsMeta,
			isCompactSummary: rl.IsCompactSummary,
			sessionID:        rl.SessionID,
			cwd:              rl.Cwd,
			gitBranch:        rl.GitBranch,
			requestID:        rl.RequestID,
			costUSD:          rl.CostUSD,
			toolUseResult:    rl.ToolUseResult,
		}
		if rl.Message != nil {
			rec.msgID = rl.Message.ID
			rec.role = rl.Message.Role
			rec.model = rl.Message.Model
			rec.content = rl.Message.Content
			var u rawUsage
			if len(rl.Message.Usage) > 0 && json.Unmarshal(rl.Message.Usage, &u) == nil {
				rec.usage = claudeUsage{
					Input:         deref(u.InputTokens),
					CacheCreation: deref(u.CacheCreationTokens),
					CacheRead:     deref(u.CacheReadTokens),
					Output:        deref(u.OutputTokens),
					Reasoning:     deref(u.ReasoningOutputTokens),
					present:       true,
				}
			}
		}

		if _, seen := byUUID[rec.uuid]; !seen {
			order = append(order, rec.uuid)
		}
		byUUID[rec.uuid] = rec // 同 uuid 后写覆盖（fork 语义）
	}

	flat := make([]record, 0, len(order))
	for _, id := range order {
		flat = append(flat, byUUID[id])
	}
	sort.SliceStable(flat, func(i, j int) bool {
		ti, tj := tsMillis(flat[i].timestamp), tsMillis(flat[j].timestamp)
		if ti != tj {
			return ti < tj
		}
		return flat[i].uuid < flat[j].uuid
	})
	return flat
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
