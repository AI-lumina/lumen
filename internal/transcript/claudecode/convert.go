package claudecode

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// Options 预留给调用方覆盖（M2 为空：git repo 由客户端上传前解析填充）。
type Options struct{}

var ErrNoRecords = errors.New("claudecode: no convertible records")

// Convert 把 Claude Code JSONL 会话转换为 ConversionResult：
// UnifiedTranscript + 消息内嵌图片的内容寻址 blob（sha256 → 原始字节）。
// 记录为空或转换不出任何消息时返回错误。
func Convert(data []byte, _ Options) (*transcript.ConversionResult, error) {
	flat := parseJSONL(data)
	if len(flat) == 0 {
		return nil, ErrNoRecords
	}

	blobs := make(map[string][]byte)
	messages := buildMessages(flat, blobs)
	if len(messages) == 0 {
		return nil, ErrNoRecords
	}

	modelUsages := aggregateUsage(flat)
	nativeCost := sumNativeCost(flat)

	tr := &transcript.UnifiedTranscript{
		V:          1,
		ID:         findSessionID(flat),
		Source:     transcript.SourceClaudeCode,
		Model:      primaryModel(modelUsages),
		TokenUsage: transcript.Aggregate(modelUsages),
	}
	tr.Timestamp = lastTimestamp(flat)
	tr.CostUSD = nativeCost
	if tr.CostUSD <= 0 {
		tr.CostUSD = transcript.CostUSD(modelUsages) // 原生 costUSD 缺失时按静态价表估算
	}
	tr.BlendedTokens = transcript.BlendedTokens(tr.TokenUsage)
	if cwd := deriveCwd(flat); cwd != "" {
		formatted := formatCwdWithTilde(cwd)
		tr.Cwd = &formatted
	}
	if branch := deriveGitBranch(flat); branch != "" {
		tr.Git = &transcript.GitContext{Branch: &branch}
	} else {
		tr.Git = &transcript.GitContext{}
	}

	tr.MessageCount = len(messages)
	for _, m := range messages {
		if m.Type == transcript.MsgToolCall {
			tr.ToolCount++
		}
		if m.Type == transcript.MsgUser {
			tr.UserMsgCount++
		}
	}
	tr.Messages = messages
	return &transcript.ConversionResult{Transcript: tr, Blobs: blobs}, nil
}

// ---------------------------------------------------------------------------
// usage

// usageKey 是 usage 去重键：(messageId, requestId) 组合，依次退化为 messageId、
// requestId 或记录 uuid（fork getAssistantUsageKey 语义）。
// Claude Code 会把同一次 API 响应按 content 块拆成多条记录，usage 相同或递增。
func usageKey(rec *record) string {
	switch {
	case rec.msgID != "" && rec.requestID != "":
		return rec.msgID + ":" + rec.requestID
	case rec.msgID != "":
		return rec.msgID
	case rec.requestID != "":
		return rec.requestID
	default:
		return rec.uuid
	}
}

// dedupUsageRecords 收集带 usage 的 assistant 记录并按 key 去重（后写覆盖：
// 保留块序最后的记录，其 usage 含最终 output_tokens）。
func dedupUsageRecords(flat []record) []*record {
	lastByKey := make(map[string]*record)
	var order []*record
	for i := range flat {
		rec := &flat[i]
		if rec.typ != "assistant" || !rec.usage.present {
			continue
		}
		key := usageKey(rec)
		if _, seen := lastByKey[key]; !seen {
			order = append(order, rec)
		} else {
			for j, prev := range order {
				if prev == lastByKey[key] {
					order[j] = rec // 原位替换，保持首次出现顺序
					break
				}
			}
		}
		lastByKey[key] = rec
	}
	return order
}

// aggregateUsage 把去重后的 usage 按模型聚合为 ModelUsage。字段映射约定：
//
//	InputTokens  = input_tokens + cache_creation（按全价计费的输入，与 CachedInputTokens 互斥）
//	CachedInputTokens = cache_read（按缓存价计费）
//	TotalTokens  = input + cache_creation + cache_read + output + reasoning（fork 全量口径）
//
// BlendedTokens 由此恒等于 fork 的 (input-cached)+output+reasoning。
func aggregateUsage(flat []record) []transcript.ModelUsage {
	var modelOrder []string
	perModel := make(map[string]claudeUsage)
	for _, rec := range dedupUsageRecords(flat) {
		if rec.model == "" {
			continue
		}
		if _, ok := perModel[rec.model]; !ok {
			modelOrder = append(modelOrder, rec.model)
		}
		perModel[rec.model] = addUsage(perModel[rec.model], rec.usage)
	}

	usages := make([]transcript.ModelUsage, 0, len(modelOrder))
	for _, model := range modelOrder {
		usages = append(usages, transcript.ModelUsage{
			Model: model,
			Usage: toTokenUsage(perModel[model]),
		})
	}
	return usages
}

func addUsage(acc, u claudeUsage) claudeUsage {
	acc.Input += u.Input
	acc.CacheCreation += u.CacheCreation
	acc.CacheRead += u.CacheRead
	acc.Output += u.Output
	acc.Reasoning += u.Reasoning
	return acc
}

func toTokenUsage(u claudeUsage) transcript.TokenUsage {
	return transcript.TokenUsage{
		InputTokens:           u.Input + u.CacheCreation,
		CachedInputTokens:     u.CacheRead,
		OutputTokens:          u.Output,
		ReasoningOutputTokens: u.Reasoning,
		TotalTokens:           u.Input + u.CacheCreation + u.CacheRead + u.Output + u.Reasoning,
	}
}

// sumNativeCost 汇总去重后记录自带的 costUSD（Claude Code 自报成本）；>0 时优先于价表估算。
func sumNativeCost(flat []record) float64 {
	var total float64
	for _, rec := range dedupUsageRecords(flat) {
		if rec.costUSD != nil {
			total += *rec.costUSD
		}
	}
	return total
}

// primaryModel 取 token 用量最大的模型（fork selectPrimaryModel 语义），保留原始模型名。
func primaryModel(usages []transcript.ModelUsage) *string {
	var best *string
	bestTokens := int64(-1)
	for i := range usages {
		tokens := usages[i].Usage.TotalTokens
		if tokens < 0 {
			tokens = 0
		}
		if tokens > bestTokens {
			bestTokens = tokens
			m := usages[i].Model
			best = &m
		}
	}
	return best
}

// ---------------------------------------------------------------------------
// messages

var (
	reCommandName    = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	reCommandArgs    = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	reLocalStdout    = regexp.MustCompile(`(?s)^<local-command-stdout>(.*)</local-command-stdout>$`)
	reSystemReminder = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	reANSICode       = regexp.MustCompile("\x1b\\[[0-9;]*m")
	ignoredCommands  = map[string]bool{"/clear": true}
)

// pendingCommand 是已见 <command-name>、等待相邻 <local-command-stdout> 的命令。
type pendingCommand struct {
	name      string
	args      string
	id        string
	timestamp string
}

// buildMessages 把扁平记录序列转换为统一消息（fork convertTranscriptToMessages 的 M2 裁剪版）。
// 提取到的图片以 sha256 引用挂到消息上，原始字节写入 blobs（内容寻址去重）。
func buildMessages(flat []record, blobs map[string][]byte) []transcript.Message {
	var messages []transcript.Message
	toolCallIdx := make(map[string]int) // tool_use id → messages 下标
	seenUser := make(map[string]bool)   // timestamp:text 去重
	seenAssistant := make(map[string]bool)
	var pending *pendingCommand
	skipNextStdout := false

	appendCommand := func(p *pendingCommand, stdout string) {
		input := struct {
			Name string `json:"name"`
			Args string `json:"args,omitempty"`
		}{Name: p.name, Args: p.args}
		inputRaw, err := json.Marshal(input)
		if err != nil {
			inputRaw = nil
		}
		m := transcript.Message{
			Type:      transcript.MsgCommand,
			Text:      p.name,
			Input:     inputRaw,
			Timestamp: parseTimestamp(p.timestamp),
		}
		if stdout != "" {
			if outRaw, err := json.Marshal(struct {
				Stdout string `json:"stdout"`
			}{Stdout: stdout}); err == nil {
				m.Output = outRaw
			}
		}
		messages = append(messages, m)
	}

	for i := range flat {
		rec := &flat[i]
		if rec.isMeta {
			continue
		}

		switch rec.typ {
		case "user":
			blocks := contentBlocks(rec.content)
			if rec.content != nil && len(blocks) == 0 {
				// content 为字符串：视作单个 text 块
				var s string
				if json.Unmarshal(rec.content, &s) == nil && s != "" {
					blocks = []contentBlock{{Type: "text", Text: s}}
				}
			}

			// content 里的直接 image 块（用户内嵌图片）：提取为引用，挂到本记录
			// 产生的第一条 user 消息上（fork addUserMessage 的 images 语义）。
			var userImages []transcript.ImageRef
			for _, b := range blocks {
				if b.Type == "image" {
					if ref, ok := extractBlockImage(b.Source, blobs); ok {
						userImages = append(userImages, ref)
					}
				}
			}

			for _, b := range blocks {
				if b.Type != "text" || strings.TrimSpace(b.Text) == "" {
					continue
				}
				if stdout, ok := matchLocalStdout(b.Text); ok {
					if skipNextStdout {
						skipNextStdout = false
						continue
					}
					if pending != nil {
						appendCommand(pending, strings.TrimSpace(stripANSI(stdout)))
						pending = nil
					}
					continue
				}
				if cmd, ok := matchCommand(b.Text); ok {
					if ignoredCommands[cmd.name] {
						skipNextStdout = true
						continue
					}
					if pending != nil {
						appendCommand(pending, "")
					}
					pending = &pendingCommand{name: cmd.name, args: cmd.args, id: rec.uuid, timestamp: rec.timestamp}
					continue
				}
				text := stripSystemReminders(b.Text)
				if text == "" {
					continue
				}
				if rec.isCompactSummary {
					messages = append(messages, transcript.Message{
						Type:      transcript.MsgCompactionSummary,
						Text:      text,
						Timestamp: parseTimestamp(rec.timestamp),
					})
					continue
				}
				dedupeKey := rec.timestamp + ":" + text
				if seenUser[dedupeKey] {
					continue
				}
				seenUser[dedupeKey] = true
				m := transcript.Message{
					Type:      transcript.MsgUser,
					Text:      text,
					Timestamp: parseTimestamp(rec.timestamp),
				}
				m.Images = userImages
				userImages = nil
				messages = append(messages, m)
			}

			// tool_result 按 tool_use_id 回填 Output/Error；Output 里的图片块
			// 提取为 blob 引用（base64 原文从 Output 中移除）。
			for _, b := range blocks {
				if b.Type != "tool_result" {
					continue
				}
				idx, ok := toolCallIdx[b.ToolUseID]
				if !ok {
					continue
				}
				tc := &messages[idx]
				if len(rec.toolUseResult) > 0 {
					tc.Output = json.RawMessage(rec.toolUseResult)
				} else if len(b.Content) > 0 {
					tc.Output = json.RawMessage(b.Content)
				}
				if len(tc.Output) > 0 {
					if cleaned, refs := sanitizeImagesInJSON(tc.Output, blobs); cleaned != nil {
						tc.Output = cleaned
						tc.Images = append(tc.Images, refs...)
					}
				}
				if b.Error != "" {
					errText := b.Error
					tc.Error = &errText
				} else if b.IsError {
					errText := "tool_result is_error"
					tc.Error = &errText
				}
				rewriteEditInput(tc)
			}

		case "assistant":
			for _, b := range contentBlocks(rec.content) {
				ts := parseTimestamp(rec.timestamp)
				switch b.Type {
				case "thinking":
					key := "thinking|" + rec.msgID + "|" + rec.timestamp + "|" + b.Thinking
					if seenAssistant[key] {
						continue
					}
					seenAssistant[key] = true
					messages = append(messages, transcript.Message{
						Type: transcript.MsgThinking, Text: b.Thinking,
						Model: modelPtr(rec.model), Timestamp: ts,
					})
				case "text":
					key := "agent|" + rec.msgID + "|" + rec.timestamp + "|" + b.Text
					if seenAssistant[key] {
						continue
					}
					seenAssistant[key] = true
					messages = append(messages, transcript.Message{
						Type: transcript.MsgAgent, Text: b.Text,
						Model: modelPtr(rec.model), Timestamp: ts,
					})
				case "tool_use":
					m := transcript.Message{
						Type:      transcript.MsgToolCall,
						ToolName:  &b.Name,
						Input:     b.Input,
						Model:     modelPtr(rec.model),
						Timestamp: ts,
					}
					messages = append(messages, m)
					if b.ID != "" {
						toolCallIdx[b.ID] = len(messages) - 1
					}
				}
			}
		}
	}

	if pending != nil {
		appendCommand(pending, "")
	}
	return messages
}

// rewriteEditInput 把 Edit 工具的 {file_path, old_string, new_string} 改写为
// {file_path, diff[, lineOffset]}：diff 优先取 toolUseResult.structuredPatch 的补丁行，
// 否则由 old/new 拼 "-old\n+new"；改写后删除 old/new（fork sanitizeToolCall 语义）。
func rewriteEditInput(tc *transcript.Message) {
	if tc.ToolName == nil || *tc.ToolName != "Edit" || len(tc.Input) == 0 || tc.Output == nil {
		return
	}
	var input struct {
		FilePath  string `json:"file_path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	}
	if err := json.Unmarshal(tc.Input, &input); err != nil || input.FilePath == "" {
		return
	}
	if input.OldString == "" && input.NewString == "" {
		return // 已是 diff 形态（或空输入），不动
	}

	var out struct {
		StructuredPatch []struct {
			OldStart int      `json:"oldStart"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	_ = json.Unmarshal(tc.Output, &out)

	var diff string
	var lineOffset int
	var diffLines []string
	for hi, hunk := range out.StructuredPatch {
		if hi == 0 {
			lineOffset = hunk.OldStart
		}
		diffLines = append(diffLines, hunk.Lines...)
	}
	if len(diffLines) > 0 {
		diff = strings.Join(diffLines, "\n") + "\n"
	} else {
		var parts []string
		for _, line := range strings.Split(input.OldString, "\n") {
			parts = append(parts, "-"+line)
		}
		for _, line := range strings.Split(input.NewString, "\n") {
			parts = append(parts, "+"+line)
		}
		if len(parts) > 0 {
			diff = strings.Join(parts, "\n") + "\n"
		}
	}
	if diff == "" {
		return // 无从构造 diff（如错误结果），保留原 input
	}

	rewritten := struct {
		FilePath   string `json:"file_path"`
		Diff       string `json:"diff"`
		LineOffset int    `json:"lineOffset,omitempty"`
	}{FilePath: input.FilePath, Diff: diff, LineOffset: lineOffset}
	if raw, err := json.Marshal(rewritten); err == nil {
		tc.Input = raw
	}
}

// ---------------------------------------------------------------------------
// content / text helpers

// contentBlocks 解析 message.content 为块数组；字符串内容返回空切片（由调用方兜底）。
func contentBlocks(raw json.RawMessage) []contentBlock {
	if len(raw) == 0 {
		return nil
	}
	var blocks []contentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	return blocks
}

func matchLocalStdout(text string) (string, bool) {
	m := reLocalStdout.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// parsedCommand 是 <command-name>/<command-args> 的解析结果。
type parsedCommand struct {
	name string
	args string
}

func matchCommand(text string) (parsedCommand, bool) {
	m := reCommandName.FindStringSubmatch(text)
	if m == nil {
		return parsedCommand{}, false
	}
	cmd := parsedCommand{name: strings.TrimSpace(m[1])}
	if a := reCommandArgs.FindStringSubmatch(text); a != nil {
		cmd.args = strings.TrimSpace(a[1])
	}
	return cmd, true
}

func stripSystemReminders(text string) string {
	return strings.TrimSpace(reSystemReminder.ReplaceAllString(text, ""))
}

func stripANSI(text string) string {
	return reANSICode.ReplaceAllString(text, "")
}

// ---------------------------------------------------------------------------
// transcript-level helpers

func findSessionID(flat []record) string {
	for i := range flat {
		if flat[i].sessionID != "" {
			return flat[i].sessionID
		}
	}
	if len(flat) > 0 {
		return flat[len(flat)-1].uuid
	}
	return ""
}

func lastTimestamp(flat []record) time.Time {
	for i := len(flat) - 1; i >= 0; i-- {
		if ts := parseTimestamp(flat[i].timestamp); ts != nil {
			return *ts
		}
	}
	return time.Time{}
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

// tsMillis 供排序用的毫秒时间戳；解析失败按 0（fork timestampToNumber 语义）。
func tsMillis(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func deriveCwd(flat []record) string {
	for i := range flat {
		if flat[i].cwd != "" {
			return flat[i].cwd
		}
	}
	return ""
}

func deriveGitBranch(flat []record) string {
	for i := range flat {
		if flat[i].gitBranch != "" {
			return flat[i].gitBranch
		}
	}
	return ""
}

func modelPtr(m string) *string {
	if m == "" {
		return nil
	}
	return &m
}

var reHomePrefix = regexp.MustCompile(`^(/Users/[^/]+|/home/[^/]+)`)

// formatCwdWithTilde 把家目录前缀折叠为 ~（fork formatCwdWithTilde 语义）。
func formatCwdWithTilde(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		rest := p[len(home):]
		if rest == "" || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "\\") {
			return "~" + rest
		}
	}
	if loc := reHomePrefix.FindString(p); loc != "" {
		return "~" + p[len(loc):]
	}
	return p
}
