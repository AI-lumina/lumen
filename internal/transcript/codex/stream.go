package codex

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// 去重键的消息类别。
const (
	dedupeUser uint8 = iota + 1
	dedupeAgent
	dedupeThinking
	dedupeToolCall
)

// dedupeKey 是去重键。原先是把各类别拼成一个字符串——等于把消息正文再拷一份
// 留在 map 里；结构体键的字符串字段直接引用消息正文，不多占内存。
type dedupeKey struct {
	kind uint8
	ts   string
	a, b string // 消息类：a = 正文；工具调用类：a = call_id，b = 工具名
}

// StreamConverter 逐行把 rollout 事件流转换成统一会话。Feed 一行、处理一行：
// 事件处理完就不再需要它，所以内存占用与最长的一行成正比，而不是整个事件流。
// 必须用 NewStreamConverter 创建（map 需要初始化）。
type StreamConverter struct {
	sessionID             string
	sessionCwd            string // session_meta.cwd（首次出现即固定）
	cwd                   string // turn_context 逐轮更新
	primaryModel          string
	gitBranch, gitRepoURL string
	acc, prevTotal        rawAccum
	messages              []transcript.Message
	seen                  map[dedupeKey]bool
	toolCalls             map[string]toolCallRef // call_id → 消息下标 + 命令上下文
	latestTS              time.Time
	blobs                 map[string][]byte
	events                int // 解析成功的事件数（含 payload 解不出的）
}

// NewStreamConverter 建一个流式转换器。
func NewStreamConverter(_ Options) *StreamConverter {
	return &StreamConverter{
		seen:      make(map[dedupeKey]bool),
		toolCalls: make(map[string]toolCallRef),
		blobs:     make(map[string][]byte),
	}
}

// Feed 处理事件流的一行：空行、坏行跳过。line 只在这次调用期间有效。
func (c *StreamConverter) Feed(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var ev event
	if err := json.Unmarshal(line, &ev); err != nil || ev.Type == "" {
		return
	}
	c.events++
	if ts := parseTimestamp(ev.Timestamp); ts != nil && ts.After(c.latestTS) {
		c.latestTS = *ts
	}
	// 高频 event_msg（如 agent_message_delta / agent_reasoning_delta）中仅 token_count 有效，
	// 字节预筛跳过 80%+ 增量流事件的 15 字段 payload 反序列化。
	if ev.Type == "event_msg" &&
		!bytes.Contains(ev.Payload, []byte(`"token_count"`)) &&
		!bytes.Contains(ev.Payload, []byte(`\u`)) {
		return
	}

	var p payload
	if len(ev.Payload) == 0 || json.Unmarshal([]byte(ev.Payload), &p) != nil {
		return
	}
	c.handle(ev.Type, ev.Timestamp, &p)
}

// applyToolIO 覆盖某条 tool-call 的工具名与 Input/Output（已相对化）。
func (c *StreamConverter) applyToolIO(idx int, name string, input, output json.RawMessage) {
	c.messages[idx].ToolName = &name
	c.messages[idx].Input = input
	c.messages[idx].Output = output
}

// handle 是单个事件到消息的转换（原 Convert 的循环体，从 switch 起）。
func (c *StreamConverter) handle(evType, evTS string, p *payload) {
	switch evType {
	case "session_meta":
		if p.ID != "" && c.sessionID == "" {
			c.sessionID = p.ID
		}
		if p.Cwd != "" && c.sessionCwd == "" {
			c.sessionCwd = p.Cwd
			if c.cwd == "" {
				c.cwd = p.Cwd
			}
		}
		if p.Git != nil {
			if p.Git.Branch != "" && c.gitBranch == "" {
				c.gitBranch = p.Git.Branch
			}
			if p.Git.RepositoryURL != "" && c.gitRepoURL == "" {
				c.gitRepoURL = p.Git.RepositoryURL
			}
		}

	case "turn_context":
		if p.Cwd != "" {
			c.cwd = p.Cwd
		}
		if p.Model != "" {
			c.primaryModel = standardizeModelName(p.Model)
		}

	case "event_msg":
		if p.Type != "token_count" || len(p.Info) == 0 {
			return // 事件流与 response_item 镜像，其余事件依赖 response_item，避免重复
		}
		var info struct {
			Last  *tokenUsageRaw `json:"last_token_usage"`
			Total *tokenUsageRaw `json:"total_token_usage"`
		}
		if json.Unmarshal(p.Info, &info) != nil {
			return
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
				input:     max64(0, deref64(info.Total.InputTokens)-c.prevTotal.input),
				cached:    max64(0, deref64(info.Total.CachedInputTokens)-c.prevTotal.cached),
				output:    max64(0, deref64(info.Total.OutputTokens)-c.prevTotal.output),
				reasoning: max64(0, deref64(info.Total.ReasoningOutputTokens)-c.prevTotal.reasoning),
				total:     max64(0, deref64(info.Total.TotalTokens)-c.prevTotal.total),
			}
			haveDelta = true
		}
		if haveDelta {
			c.acc.add(delta)
		}
		if info.Total != nil {
			c.prevTotal = rawAccum{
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
			ts := parseTimestamp(evTS)
			switch p.Role {
			case "user":
				text := collapseWhitespace(strings.Join(userTexts(p.Content), "\n\n"))
				if text == "" || isIgnorableUserText(text) {
					return
				}
				if c.seen[dedupeKey{kind: dedupeUser, ts: evTS, a: text}] {
					return
				}
				c.seen[dedupeKey{kind: dedupeUser, ts: evTS, a: text}] = true
				c.messages = append(c.messages, transcript.Message{
					Type: transcript.MsgUser, Text: text,
					Images: contentImages(p.Content, c.blobs), Timestamp: ts,
				})
			case "assistant":
				text := strings.Join(textPieces(p.Content), "\n\n")
				if text == "" {
					return
				}
				if c.seen[dedupeKey{kind: dedupeAgent, ts: evTS, a: text}] {
					return
				}
				c.seen[dedupeKey{kind: dedupeAgent, ts: evTS, a: text}] = true
				c.messages = append(c.messages, transcript.Message{
					Type: transcript.MsgAgent, Text: text,
					Images: contentImages(p.Content, c.blobs),
					Model:  modelPtr(c.primaryModel), Timestamp: ts,
				})
			}
			// role=developer 等其他角色不进入 transcript

		case "reasoning":
			ts := parseTimestamp(evTS)
			for _, piece := range reasoningPieces(p) {
				if c.seen[dedupeKey{kind: dedupeThinking, ts: evTS, a: piece}] {
					continue
				}
				c.seen[dedupeKey{kind: dedupeThinking, ts: evTS, a: piece}] = true
				c.messages = append(c.messages, transcript.Message{
					Type: transcript.MsgThinking, Text: piece,
					Model: modelPtr(c.primaryModel), Timestamp: ts,
				})
			}

		case "function_call":
			ts := parseTimestamp(evTS)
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
				input = marshalRelativized(bashInput, c.cwd)
			} else {
				// 非 shell 的 function_call（如 MCP 工具）：名字与参数原样保留
				name = p.Name
				input = json.RawMessage(p.Arguments)
			}
			// 按 type|timestamp|id|toolName 签名去重（fork buildMessageSignature；
			// rollout 偶发的重复 function_call 防双渲染）
			if key := (dedupeKey{kind: dedupeToolCall, ts: evTS, a: p.CallID, b: name}); c.seen[key] {
				return
			}
			c.messages = append(c.messages, transcript.Message{
				Type:      transcript.MsgToolCall,
				ToolName:  &name,
				Input:     input,
				Model:     modelPtr(c.primaryModel),
				Timestamp: ts,
			})
			c.seen[dedupeKey{kind: dedupeToolCall, ts: evTS, a: p.CallID, b: name}] = true
			if p.CallID != "" {
				c.toolCalls[p.CallID] = toolCallRef{index: len(c.messages) - 1, cmd: cmd, rawName: p.Name}
			}

		case "function_call_output":
			ref, ok := c.toolCalls[p.CallID]
			if !ok {
				return
			}
			if ref.rawName == "shell" || ref.rawName == "exec_command" {
				name, input, output := rebuildShellTool(ref.cmd, p.Output, c.cwd)
				c.applyToolIO(ref.index, name, input, output)
				return
			}
			// 其他工具：output 原样回填（JSON 字符串内容可解析为对象时用对象）；
			// 字符串内嵌的 data URL 提取为 blob 引用
			if out := parsedJSONString(p.Output); out != nil {
				c.messages[ref.index].Output = out
				attachOutputImages(&c.messages[ref.index], out, c.blobs)
			}

		case "custom_tool_call":
			ts := parseTimestamp(evTS)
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
				if filePath, diff, ok := parseApplyPatch(patch, c.cwd); ok {
					structured := map[string]interface{}{"diff": diff}
					if filePath != "" {
						structured["file_path"] = relPath(filePath, c.cwd)
					}
					input = marshalRelativized(structured, c.cwd)
				} else {
					input = mustJSON(patch)
				}
			} else {
				input = mustJSON(patch)
			}
			c.messages = append(c.messages, transcript.Message{
				Type:      transcript.MsgToolCall,
				ToolName:  &name,
				Input:     input,
				Model:     modelPtr(c.primaryModel),
				Timestamp: ts,
			})
			if p.CallID != "" {
				c.toolCalls[p.CallID] = toolCallRef{index: len(c.messages) - 1, cmd: patch, rawName: p.Name}
			}

		case "custom_tool_call_output":
			ref, ok := c.toolCalls[p.CallID]
			if !ok {
				return
			}
			if ref.rawName == "apply_patch" {
				if out := sanitizeApplyPatchOutput(p.Output); out != nil {
					c.messages[ref.index].Output = marshalRelativized(out, c.cwd)
				}
				return
			}
			// 其他 custom 工具：output 原样回填；data URL 同样提取
			if out := parsedJSONString(p.Output); out != nil {
				c.messages[ref.index].Output = out
				attachOutputImages(&c.messages[ref.index], out, c.blobs)
			}
		}
	}
}
