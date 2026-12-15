// Package claudecode 把 Claude Code 的 ~/.claude/projects/**/*.jsonl 会话流水
// 转换为统一的 UnifiedTranscript。语义对照 agentlogs packages/shared/src/claudecode.ts，
// 按 M2 计划做裁剪：sidechain 丢弃、uuid 去重、命令两阶段合并、Edit old/new→diff；
// 不做路径相对化与图片抽取。
package claudecode

import (
	"bytes"
	"encoding/json"
	"sort"
	"time"
)

// record 是一行会话记录的解析结果（仅保留转换关心的字段）。
type record struct {
	uuid             string
	typ              string // user / assistant / system / attachment / ...
	timestamp        string
	ts               *time.Time
	tsMs             int64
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
	Usage   *rawUsage       `json:"usage"`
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
	p := newParser()
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		p.feed(line)
	}
	return p.finish()
}

// parser 是 parseJSONL 的累积状态：输入已经在内存里时按 "\n" 切分喂入，输入是
// 文件时由 transcript.FeedLines 逐行喂入（ConvertReader），两边走同一份逻辑。
// 记录要全量按时间排序、按 uuid 去重，所以记录本身得都留着；留下的是解码器
// 拷贝出来的字段（字符串、json.RawMessage），不指向输入的行缓冲。
type parser struct {
	byUUID map[string]record
	order  []string // 保留首次出现顺序，供排序 tie-break 稳定
}

func newParser() *parser {
	return &parser{byUUID: make(map[string]record)}
}

// feed 解析一行。line 只在这次调用期间有效。
func (p *parser) feed(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var rl rawLine
	if err := json.Unmarshal(line, &rl); err != nil {
		return // 坏行跳过
	}
	if rl.Type == "summary" || rl.UUID == "" || rl.IsSidechain {
		return
	}

	rec := record{
		uuid:             rl.UUID,
		typ:              rl.Type,
		timestamp:        rl.Timestamp,
		ts:               parseTimestamp(rl.Timestamp),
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
	if rec.ts != nil {
		rec.tsMs = rec.ts.UnixMilli()
	}
	if rl.Message != nil {
		rec.msgID = rl.Message.ID
		rec.role = rl.Message.Role
		rec.model = rl.Message.Model
		rec.content = rl.Message.Content
		if u := rl.Message.Usage; u != nil {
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

	if _, seen := p.byUUID[rec.uuid]; !seen {
		p.order = append(p.order, rec.uuid)
	}
	p.byUUID[rec.uuid] = rec // 同 uuid 后写覆盖（fork 语义）
}

// finish 把累积的记录按 timestamp 升序（同刻按 uuid）扁平化。
func (p *parser) finish() []record {
	flat := make([]record, 0, len(p.order))
	for _, id := range p.order {
		flat = append(flat, p.byUUID[id])
	}
	sort.SliceStable(flat, func(i, j int) bool {
		if flat[i].tsMs != flat[j].tsMs {
			return flat[i].tsMs < flat[j].tsMs
		}
		return flat[i].uuid < flat[j].uuid
	})
	return flat
}

// dedupeKey 是消息去重键。原先是把各部分拼成一个字符串——等于把正文再拷一份
// 留在 map 里；结构体键的字符串字段直接引用正文，不多占内存。
type dedupeKey struct {
	msgID    string // assistant 块所在消息的 id；user 消息留空
	ts       string
	text     string
	thinking bool // assistant：thinking 块与 text 块正文相同时也要分开算
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
