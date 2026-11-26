package zcode

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// Options 是调用方对转换的可选覆盖。
type Options struct {
	// ZcodeDir 是 ZCode 根目录（~/.zcode），只用于解析图片（cli/artifacts/）。
	// 为空时不采集图片。
	ZcodeDir string
	// Logf 输出跳过项汇总；nil 表示不输出。
	Logf func(format string, args ...any)
}

var (
	// ErrNoRecords 表示会话还没有可映射的内容（如刚创建的空会话）。
	ErrNoRecords = errors.New("zcode: no mappable records")
	// ErrNotFound 表示会话不存在，或库文件本身不存在。
	ErrNotFound = errors.New("zcode: session not found")
)

// Convert 把一个 ZCode 会话转换为 UnifiedTranscript（含图片 blob）。
// 映射规则见设计文档 §6.3：消息级只排除明确标记为隐藏的，其余按 role 映射。
func Convert(dbPath, sessionID string, opts Options) (*transcript.ConversionResult, error) {
	db, sch, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, ErrNotFound
	}
	defer db.Close()

	dirCol := "''"
	if sch.hasDirectory {
		dirCol = "directory"
	}
	var created int64
	var dir sql.NullString
	err = db.QueryRow(`SELECT time_created, `+dirCol+` FROM session WHERE id = ?`, sessionID).Scan(&created, &dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	msgs, err := loadMessages(db, sch, sessionID)
	if err != nil {
		return nil, err
	}
	parts, err := loadParts(db, sch, sessionID)
	if err != nil {
		return nil, err
	}

	c := &converter{
		created:     created,
		images:      newImageLoader(opts.ZcodeDir),
		seenCompact: map[string]bool{},
		usage:       map[string]*transcript.TokenUsage{},
	}
	messages := c.build(msgs, parts)
	c.skipped.images = c.images.stats
	c.skipped.logf(opts.Logf, sessionID)
	if len(messages) == 0 {
		return nil, ErrNoRecords
	}

	usages := c.modelUsages()
	tr := &transcript.UnifiedTranscript{
		V:            1,
		ID:           sessionID,
		Source:       transcript.SourceZcode,
		Timestamp:    time.UnixMilli(created).UTC(),
		Git:          &transcript.GitContext{},
		TokenUsage:   transcript.Aggregate(usages),
		CostUSD:      transcript.CostUSD(usages),
		MessageCount: len(messages),
		Messages:     messages,
	}
	tr.BlendedTokens = transcript.BlendedTokens(tr.TokenUsage)
	for i := range messages {
		switch messages[i].Type {
		case transcript.MsgToolCall:
			tr.ToolCount++
		case transcript.MsgUser:
			tr.UserMsgCount++
		}
		// 仅 assistant 映射才带 Model；user/compaction 消息恒为 nil
		if name := messages[i].Model; name != nil && *name != "" {
			tr.Model = name // 最近一条带模型名的 assistant 消息
		}
	}
	if dir.Valid && dir.String != "" {
		formatted := transcript.FormatCwdWithTilde(dir.String)
		tr.Cwd = &formatted
	}
	return &transcript.ConversionResult{Transcript: tr, Blobs: c.images.blobs}, nil
}

// ---------------------------------------------------------------------------
// 加载

// msgRow 是 message 行的最小投影；part 行在 loadParts 里按 message_id 归组为 json.RawMessage 原文。
type msgRow struct {
	id      string
	created int64
	data    []byte
}

// msgOrder / partOrder：有 sequence 列（当前结构）按它排，否则退到时间序。
// 真实库里 sequence 无 NULL、无重复，是 ZCode 自己的排序键。
func msgOrder(sch *schema) string {
	if sch.hasMsgSequence {
		return "sequence, time_created, id"
	}
	return "time_created, id"
}

func partOrder(sch *schema) string {
	if sch.hasPartSequence {
		return "sequence, time_created, id"
	}
	return "time_created, id"
}

func loadMessages(db *sql.DB, sch *schema, sessionID string) ([]msgRow, error) {
	rows, err := db.Query(`SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY `+msgOrder(sch), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var r msgRow
		if err := rows.Scan(&r.id, &r.created, &r.data); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// loadParts 按 message_id 归组返回 part 原文（组内按 ZCode 的顺序键排）。
func loadParts(db *sql.DB, sch *schema, sessionID string) (map[string][]json.RawMessage, error) {
	rows, err := db.Query(`SELECT message_id, data FROM part WHERE session_id = ? ORDER BY message_id, `+partOrder(sch), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]json.RawMessage{}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[id] = append(out[id], json.RawMessage(data))
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// JSON 投影

// zcMessage 是 message.data 的投影。键名有新旧两套，读的时候两个都要认：
// 只认新版的 modelID 会让 58% 的消息归不到模型。
type zcMessage struct {
	Role       string       `json:"role"`
	Time       *zcTime      `json:"time"`
	ModelNew   string       `json:"modelID"` // 新版键
	ModelOld   string       `json:"modelId"` // 旧版键（小写 d）
	Tokens     *zcTokens    `json:"tokens"`
	Semantics  *zcSemantics `json:"semantics"`
	Synthetic  bool         `json:"synthetic"`
	Metadata   *zcMetadata  `json:"metadata"`
	Visibility string       `json:"visibility"`
}

type zcTime struct {
	Created int64 `json:"created"`
}

// zcTokens 是 assistant 消息自带的用量。input 含 cache.read（与 Codex 的 OpenAI
// 口径相同）；全版本都有，而 model_usage 表是 ZCode 后来才加的。Task 8 起由 addUsage 读取。
type zcTokens struct {
	Total     int64   `json:"total"`
	Input     int64   `json:"input"`
	Output    int64   `json:"output"`
	Reasoning int64   `json:"reasoning"`
	Cache     zcCache `json:"cache"`
}

type zcCache struct {
	Read  int64 `json:"read"`
	Write int64 `json:"write"`
}

type zcSemantics struct {
	Kind                 string `json:"kind"`
	TranscriptVisibility string `json:"transcriptVisibility"`
}

type zcMetadata struct {
	Visibility string `json:"visibility"`
}

// modelName 取模型名：新版键优先，其次旧版键。
func (m *zcMessage) modelName() string {
	if m.ModelNew != "" {
		return m.ModelNew
	}
	return m.ModelOld
}

// hidden 报告消息的内容部分是否应整体丢弃。只认明确的隐藏标记——没有
// semantics 字段的旧版消息必须保留，它们是真实用户提问。
func (m *zcMessage) hidden() bool {
	if m.Semantics != nil && m.Semantics.TranscriptVisibility == "hidden" {
		return true
	}
	return m.Visibility == "model-only" ||
		(m.Metadata != nil && m.Metadata.Visibility == "model-only") ||
		m.Synthetic
}

// zcPart 是 part.data 的投影。
type zcPart struct {
	Type          string       `json:"type"`
	Text          string       `json:"text"`
	Synthetic     bool         `json:"synthetic"`
	Visibility    string       `json:"visibility"`
	Tool          string       `json:"tool"`
	State         *zcToolState `json:"state"`
	OperationID   string       `json:"operationId"`
	CompactReason string       `json:"compactReason"`
	// 以下三个是 part 表 file 行的顶层字段
	Mime     string `json:"mime"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
}

type zcToolState struct {
	Status      string          `json:"status"` // 实测恒为 completed/error；本包不按 status 分支，判错只看 Error
	Input       json.RawMessage `json:"input"`
	Output      json.RawMessage `json:"output"`
	Error       string          `json:"error"`
	Attachments []zcFile        `json:"attachments"`
}

// ---------------------------------------------------------------------------
// 映射

// converter 承载单次转换的状态。
type converter struct {
	created     int64 // 会话创建时间（毫秒）；Task 8 起 fork 用量排除用
	images      *imageLoader
	seenCompact map[string]bool
	usage       map[string]*transcript.TokenUsage // 模型 → 累计
	usageOrder  []string                          // 模型首次出现顺序（输出稳定）
	skipped     skipStats
}

// skipStats 统计被跳过的项。只统计不中断：个别坏行不能让整个会话采不到。
type skipStats struct {
	badJSON     int
	badRole     int
	unknownPart int
	images      imageStats
}

// build 把消息与 part 行映射为统一消息。
func (c *converter) build(msgs []msgRow, parts map[string][]json.RawMessage) []transcript.Message {
	var out []transcript.Message
	for i := range msgs {
		var m zcMessage
		if err := json.Unmarshal(msgs[i].data, &m); err != nil {
			c.skipped.badJSON++
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			c.skipped.badRole++
			continue
		}
		ts := msgTimestamp(m.Time, msgs[i].created)
		hidden := m.hidden()
		last := -1 // 本条消息内最近产出的消息下标（assistant 图片的并入目标）
		var userTexts, userRefs []string
		var userImages []transcript.ImageRef

		for _, raw := range parts[msgs[i].id] {
			var p zcPart
			if err := json.Unmarshal(raw, &p); err != nil {
				c.skipped.badJSON++
				continue
			}
			if p.Type == "compaction" {
				c.compact(&out, p, ts) // 标记不受隐藏规则影响
				continue
			}
			if hidden {
				continue
			}
			switch p.Type {
			case "text":
				if p.Synthetic || p.Visibility == "model-only" || strings.TrimSpace(p.Text) == "" {
					continue
				}
				if m.Role == "user" {
					userTexts = append(userTexts, p.Text)
				} else {
					out = append(out, transcript.Message{
						Type: transcript.MsgAgent, Text: p.Text,
						Model: modelPtr(m.modelName()), Timestamp: ts,
					})
					last = len(out) - 1
				}
			case "reasoning":
				if m.Role != "assistant" || strings.TrimSpace(p.Text) == "" {
					continue
				}
				out = append(out, transcript.Message{
					Type: transcript.MsgThinking, Text: p.Text,
					Model: modelPtr(m.modelName()), Timestamp: ts,
				})
				last = len(out) - 1
			case "tool":
				if m.Role != "assistant" || p.State == nil {
					continue
				}
				out = append(out, c.toolCall(m, p, ts))
				last = len(out) - 1
			case "file":
				if !isImageMime(p.Mime) {
					if m.Role == "user" {
						// 文本附件只留引用，不读内容（可能含任意 token，密钥正则兜不住）
						userRefs = append(userRefs, "附件："+attachmentName(p)+"（内容未采集）")
					}
					continue
				}
				refs := c.images.store(zcFile{Type: "file", Mime: p.Mime, Filename: p.Filename, URL: p.URL})
				if len(refs) == 0 {
					continue
				}
				if m.Role == "user" {
					userImages = append(userImages, refs...)
				} else if last >= 0 {
					out[last].Images = append(out[last].Images, refs...)
				} else {
					out = append(out, transcript.Message{Type: transcript.MsgAgent, Images: refs, Timestamp: ts})
					last = len(out) - 1
				}
			case "step-start", "step-finish", "timeline":
				// 计量与步进事件：不映射为消息（用量另取，见 Task 8 的 addUsage）
			default:
				c.skipped.unknownPart++
			}
		}

		if m.Role == "user" {
			if msg, ok := userMessage(userTexts, userRefs, userImages, ts); ok {
				out = append(out, msg)
			}
		} else {
			c.addUsage(&m, msgs[i].created)
		}
	}
	return out
}

// toolCall 构造一条工具调用消息，并把工具结果里的图片并入。
func (c *converter) toolCall(m zcMessage, p zcPart, ts *time.Time) transcript.Message {
	tc := transcript.Message{
		Type:      transcript.MsgToolCall,
		ToolName:  &p.Tool,
		Input:     p.State.Input,
		Output:    toolOutput(p.State.Output),
		Model:     modelPtr(m.modelName()),
		Timestamp: ts,
	}
	if e := strings.TrimSpace(p.State.Error); e != "" {
		tc.Error = &e
	}
	for _, f := range p.State.Attachments {
		if f.Type == "file" && isImageMime(f.Mime) {
			tc.Images = append(tc.Images, c.images.store(f)...)
		}
	}
	// Edit 的 old_string/new_string 改写为前端 DiffView 认的 diff 形态（同 claudecode）。
	transcript.NormalizeEditInput(&tc)
	return tc
}

// toolOutput 归一化 state.output：实测恒为字符串，原样保留；防御性兼容对象/数组。
// 缺失或 JSON null 时返回 nil。
func toolOutput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// compact 产出上下文压缩标记。同一 operationId 只产出一次：同一次压缩常同时
// 挂在一条隐藏的 compact_summary 与一条可见的 timeline 消息上。
func (c *converter) compact(out *[]transcript.Message, p zcPart, ts *time.Time) {
	if p.OperationID != "" {
		if c.seenCompact[p.OperationID] {
			return
		}
		c.seenCompact[p.OperationID] = true
	}
	text := "上下文已压缩"
	if p.CompactReason != "" {
		text += "（" + p.CompactReason + "）"
	}
	*out = append(*out, transcript.Message{
		Type: transcript.MsgCompactionSummary, Text: text, Timestamp: ts,
	})
}

// userMessage 把一条 user 消息的文本、附件引用与图片合成一条消息；三者皆无则不产出。
func userMessage(texts, refs []string, images []transcript.ImageRef, ts *time.Time) (transcript.Message, bool) {
	text := strings.Join(texts, "\n\n")
	if len(refs) > 0 {
		if text != "" {
			text += "\n\n"
		}
		text += strings.Join(refs, "\n")
	}
	if text == "" && len(images) == 0 {
		return transcript.Message{}, false
	}
	return transcript.Message{Type: transcript.MsgUser, Text: text, Images: images, Timestamp: ts}, true
}

// attachmentName 取附件显示名：有 filename 用它，否则用 URL。
func attachmentName(p zcPart) string {
	if p.Filename != "" {
		return p.Filename
	}
	return p.URL
}

// msgTimestamp 取消息时间：优先 data.time.created，缺失或非正时用行的 time_created。
func msgTimestamp(t *zcTime, rowCreated int64) *time.Time {
	ms := rowCreated
	if t != nil && t.Created > 0 {
		ms = t.Created
	}
	at := time.UnixMilli(ms).UTC()
	return &at
}

func modelPtr(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

// logf 在有跳过项时输出一条汇总。
func (s skipStats) logf(logf func(string, ...any), sessionID string) {
	if logf == nil {
		return
	}
	var items []string
	if s.badJSON > 0 {
		items = append(items, fmt.Sprintf("%d bad json rows", s.badJSON))
	}
	if s.badRole > 0 {
		items = append(items, fmt.Sprintf("%d unknown roles", s.badRole))
	}
	if s.unknownPart > 0 {
		items = append(items, fmt.Sprintf("%d unknown part types", s.unknownPart))
	}
	if s.images.missing > 0 {
		items = append(items, fmt.Sprintf("%d missing images", s.images.missing))
	}
	if s.images.rejected > 0 {
		items = append(items, fmt.Sprintf("%d rejected images", s.images.rejected))
	}
	if len(items) == 0 {
		return
	}
	logf("zcode %s: skipped %s", sessionID, strings.Join(items, ", "))
}

// addUsage 把一条 assistant 消息的 tokens 累计到对应模型。
//
// 纳入条件：tokens.total > 0，且消息创建时间不早于会话创建时间。后一条是为
// fork 准备的：fork 从父会话复制来的消息自带 tokens，父会话已经计过一次。
//
// 字段映射（input 含 cache.read，与 Codex 的 OpenAI 口径相同）：
//
//	InputTokens       += input - cache.read
//	CachedInputTokens += cache.read
func (c *converter) addUsage(m *zcMessage, rowCreated int64) {
	u := m.Tokens
	if u == nil || u.Total <= 0 {
		return
	}
	created := rowCreated
	if m.Time != nil && m.Time.Created > 0 {
		created = m.Time.Created
	}
	if created < c.created {
		return
	}
	name := m.modelName()
	if name == "" {
		name = "unknown"
	}
	if _, ok := c.usage[name]; !ok {
		c.usage[name] = &transcript.TokenUsage{}
		c.usageOrder = append(c.usageOrder, name)
	}
	cached := min(u.Cache.Read, u.Input) // 防御：cache.read 不应超过 input
	acc := c.usage[name]
	acc.InputTokens += u.Input - cached
	acc.CachedInputTokens += cached
	acc.OutputTokens += u.Output
	acc.ReasoningOutputTokens += u.Reasoning
	acc.TotalTokens += u.Total
}

// modelUsages 按首次出现顺序输出逐模型用量（交给 transcript 的聚合与计价单点）。
func (c *converter) modelUsages() []transcript.ModelUsage {
	out := make([]transcript.ModelUsage, 0, len(c.usageOrder))
	for _, name := range c.usageOrder {
		out = append(out, transcript.ModelUsage{Model: name, Usage: *c.usage[name]})
	}
	return out
}
