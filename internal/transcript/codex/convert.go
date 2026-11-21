package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
func Convert(data []byte, _ Options) (*transcript.ConversionResult, error) {
	events := parseJSONL(data)
	if len(events) == 0 {
		return nil, ErrNoRecords
	}

	var (
		sessionID             string
		sessionCwd            string // session_meta.cwd（首次出现即固定）
		cwd                   string // turn_context 逐轮更新
		primaryModel          string
		gitBranch, gitRepoURL string
		acc, prevTotal        rawAccum
		messages              []transcript.Message
		seen                  = make(map[string]bool)
		toolCalls             = make(map[string]toolCallRef) // call_id → 消息下标 + 命令上下文
		latestTS              time.Time
		blobs                 = make(map[string][]byte)
	)

	// applyToolIO 覆盖某条 tool-call 的工具名与 Input/Output（已相对化）。
	applyToolIO := func(idx int, name string, input, output json.RawMessage) {
		messages[idx].ToolName = &name
		messages[idx].Input = input
		messages[idx].Output = output
	}

	for _, ev := range events {
		if ts := parseTimestamp(ev.Timestamp); ts != nil && ts.After(latestTS) {
			latestTS = *ts
		}

		var p payload
		if len(ev.Payload) == 0 || json.Unmarshal(ev.Payload, &p) != nil {
			continue
		}

		switch ev.Type {
		case "session_meta":
			if p.ID != "" && sessionID == "" {
				sessionID = p.ID
			}
			if p.Cwd != "" && sessionCwd == "" {
				sessionCwd = p.Cwd
				if cwd == "" {
					cwd = p.Cwd
				}
			}
			if p.Git != nil {
				if p.Git.Branch != "" && gitBranch == "" {
					gitBranch = p.Git.Branch
				}
				if p.Git.RepositoryURL != "" && gitRepoURL == "" {
					gitRepoURL = p.Git.RepositoryURL
				}
			}

		case "turn_context":
			if p.Cwd != "" {
				cwd = p.Cwd
			}
			if p.Model != "" {
				primaryModel = standardizeModelName(p.Model)
			}

		case "event_msg":
			if p.Type != "token_count" || len(p.Info) == 0 {
				continue // 事件流与 response_item 镜像，其余事件依赖 response_item，避免重复
			}
			var info struct {
				Last  *tokenUsageRaw `json:"last_token_usage"`
				Total *tokenUsageRaw `json:"total_token_usage"`
			}
			if json.Unmarshal(p.Info, &info) != nil {
				continue
			}
			// 优先 last_token_usage（每轮增量）累加；缺 last 时用 total 差分兜底。
			var delta rawAccum
			var haveDelta bool
			if info.Last != nil {
				delta = rawAccum{
					input:     deref64(info.Last.InputTokens),
					cached:    deref64(info.Last.CachedInputTokens),
					output:    deref64(info.Last.OutputTokens),
					reasoning: deref64(info.Last.ReasoningOutputTokens),
					total:     deref64(info.Last.TotalTokens),
				}
				haveDelta = true
			} else if info.Total != nil {
				delta = rawAccum{
					input:     max64(0, deref64(info.Total.InputTokens)-prevTotal.input),
					cached:    max64(0, deref64(info.Total.CachedInputTokens)-prevTotal.cached),
					output:    max64(0, deref64(info.Total.OutputTokens)-prevTotal.output),
					reasoning: max64(0, deref64(info.Total.ReasoningOutputTokens)-prevTotal.reasoning),
					total:     max64(0, deref64(info.Total.TotalTokens)-prevTotal.total),
				}
				haveDelta = true
			}
			if haveDelta {
				acc.add(delta)
			}
			if info.Total != nil {
				prevTotal = rawAccum{
					input:     deref64(info.Total.InputTokens),
					cached:    deref64(info.Total.CachedInputTokens),
					output:    deref64(info.Total.OutputTokens),
					reasoning: deref64(info.Total.ReasoningOutputTokens),
					total:     deref64(info.Total.TotalTokens),
				}
			}

		case "response_item":
			switch p.Type {
			case "message":
				ts := parseTimestamp(ev.Timestamp)
				switch p.Role {
				case "user":
					text := collapseWhitespace(strings.Join(userTexts(p.Content), "\n\n"))
					if text == "" || isIgnorableUserText(text) {
						continue
					}
					if seen["user|"+ev.Timestamp+"|"+text] {
						continue
					}
					seen["user|"+ev.Timestamp+"|"+text] = true
					messages = append(messages, transcript.Message{
						Type: transcript.MsgUser, Text: text,
						Images: contentImages(p.Content, blobs), Timestamp: ts,
					})
				case "assistant":
					text := strings.Join(textPieces(p.Content), "\n\n")
					if text == "" {
						continue
					}
					if seen["agent|"+ev.Timestamp+"|"+text] {
						continue
					}
					seen["agent|"+ev.Timestamp+"|"+text] = true
					messages = append(messages, transcript.Message{
						Type: transcript.MsgAgent, Text: text,
						Images: contentImages(p.Content, blobs),
						Model:  modelPtr(primaryModel), Timestamp: ts,
					})
				}
				// role=developer 等其他角色不进入 transcript

			case "reasoning":
				ts := parseTimestamp(ev.Timestamp)
				for _, piece := range reasoningPieces(&p) {
					if seen["thinking|"+ev.Timestamp+"|"+piece] {
						continue
					}
					seen["thinking|"+ev.Timestamp+"|"+piece] = true
					messages = append(messages, transcript.Message{
						Type: transcript.MsgThinking, Text: piece,
						Model: modelPtr(primaryModel), Timestamp: ts,
					})
				}

			case "function_call":
				ts := parseTimestamp(ev.Timestamp)
				isShell := p.Name == "shell" || p.Name == "exec_command"
				var name string
				var input json.RawMessage
				cmd := ""
				if isShell {
					cmd = extractCmd(p.Arguments)
					name = "Bash"
					bashInput := map[string]interface{}{}
					if cmd != "" {
						bashInput["command"] = cmd
					}
					if desc := jsonStr(p.Arguments, "description"); desc != "" {
						bashInput["description"] = desc
					}
					input = marshalRelativized(bashInput, cwd)
				} else {
					// 非 shell 的 function_call（如 MCP 工具）：名字与参数原样保留
					name = p.Name
					input = json.RawMessage(p.Arguments)
				}
				// 按 type|timestamp|id|toolName 签名去重（fork buildMessageSignature；
				// rollout 偶发的重复 function_call 防双渲染）
				if sig := "tool-call|" + ev.Timestamp + "|" + p.CallID + "|" + name; seen[sig] {
					continue
				}
				messages = append(messages, transcript.Message{
					Type:      transcript.MsgToolCall,
					ToolName:  &name,
					Input:     input,
					Model:     modelPtr(primaryModel),
					Timestamp: ts,
				})
				seen["tool-call|"+ev.Timestamp+"|"+p.CallID+"|"+name] = true
				if p.CallID != "" {
					toolCalls[p.CallID] = toolCallRef{index: len(messages) - 1, cmd: cmd, rawName: p.Name}
				}

			case "function_call_output":
				ref, ok := toolCalls[p.CallID]
				if !ok {
					continue
				}
				if ref.rawName == "shell" || ref.rawName == "exec_command" {
					name, input, output := rebuildShellTool(ref.cmd, p.Output, cwd)
					applyToolIO(ref.index, name, input, output)
					continue
				}
				// 其他工具：output 原样回填（JSON 字符串内容可解析为对象时用对象）；
				// 字符串内嵌的 data URL 提取为 blob 引用
				if out := parsedJSONString(p.Output); out != nil {
					messages[ref.index].Output = out
					attachOutputImages(&messages[ref.index], out, blobs)
				}

			case "custom_tool_call":
				ts := parseTimestamp(ev.Timestamp)
				var patch string
				if len(p.Input) > 0 {
					_ = json.Unmarshal(p.Input, &patch)
				}
				// 仅 apply_patch 强制改写为 Edit（fork sanitizeToolCall）；其余 custom 工具
				// 保留原名与原文。patch 解析失败时保留原文本（fork 语义：不丢调用）
				name := p.Name
				var input json.RawMessage
				if p.Name == "apply_patch" {
					name = "Edit"
					if filePath, diff, ok := parseApplyPatch(patch, cwd); ok {
						structured := map[string]interface{}{"diff": diff}
						if filePath != "" {
							structured["file_path"] = relPath(filePath, cwd)
						}
						input = marshalRelativized(structured, cwd)
					} else {
						input = mustJSON(patch)
					}
				} else {
					input = mustJSON(patch)
				}
				messages = append(messages, transcript.Message{
					Type:      transcript.MsgToolCall,
					ToolName:  &name,
					Input:     input,
					Model:     modelPtr(primaryModel),
					Timestamp: ts,
				})
				if p.CallID != "" {
					toolCalls[p.CallID] = toolCallRef{index: len(messages) - 1, cmd: patch, rawName: p.Name}
				}

			case "custom_tool_call_output":
				ref, ok := toolCalls[p.CallID]
				if !ok {
					continue
				}
				if ref.rawName == "apply_patch" {
					if out := sanitizeApplyPatchOutput(p.Output); out != nil {
						messages[ref.index].Output = marshalRelativized(out, cwd)
					}
					continue
				}
				// 其他 custom 工具：output 原样回填；data URL 同样提取
				if out := parsedJSONString(p.Output); out != nil {
					messages[ref.index].Output = out
					attachOutputImages(&messages[ref.index], out, blobs)
				}
			}
		}
	}

	if len(messages) == 0 {
		return nil, ErrNoRecords
	}

	usage := transcript.TokenUsage{
		InputTokens:           max64(0, acc.input-acc.cached),
		CachedInputTokens:     acc.cached,
		OutputTokens:          acc.output,
		ReasoningOutputTokens: acc.reasoning,
		TotalTokens:           acc.total,
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = acc.input + acc.output // 原生 total 缺失时退回求和
	}
	model := primaryModel
	if model == "" {
		model = "openai/gpt-5-codex"
	}
	modelUsages := []transcript.ModelUsage{{Model: model, Usage: usage}}

	// 无 session_meta 时 ID 兜底 codex-<最后记录时间戳毫秒>（fork createFallbackId）
	id := sessionID
	if id == "" && !latestTS.IsZero() {
		id = fmt.Sprintf("codex-%d", latestTS.UnixMilli())
	}

	tr := &transcript.UnifiedTranscript{
		V:             1,
		ID:            id,
		Source:        transcript.SourceCodex,
		Timestamp:     latestTS,
		Model:         &model,
		TokenUsage:    transcript.Aggregate(modelUsages),
		CostUSD:       transcript.CostUSD(modelUsages),
		BlendedTokens: transcript.BlendedTokens(usage),
		Git:           &transcript.GitContext{},
	}
	if cwd != "" {
		formatted := formatCwdWithTilde(cwd)
		tr.Cwd = &formatted
	}
	if gitBranch != "" {
		tr.Git.Branch = &gitBranch
	}
	if repo := parseGitRemoteURL(gitRepoURL); repo != "" {
		tr.Git.Repo = &repo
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
// 服务端 repo id 按 BINARY 比较，watcher parseRemoteURL 亦产出小写）。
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

var reHomePrefix = regexp.MustCompile(`^(/Users/[^/]+|/home/[^/]+)`)

// formatCwdWithTilde 把家目录前缀折叠为 ~。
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
