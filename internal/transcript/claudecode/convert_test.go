package claudecode

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	// 测试进程工作目录 = 本包目录 internal/transcript/claudecode
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func findTool(t *testing.T, msgs []transcript.Message, name string) *transcript.Message {
	t.Helper()
	for i := range msgs {
		m := &msgs[i]
		if m.Type == transcript.MsgToolCall && m.ToolName != nil && *m.ToolName == name {
			return m
		}
	}
	return nil
}

// TestClaudeCodeCrud 是 crud.jsonl 的 golden 行为规格：消息序列、tool_result 回填、
// usage 聚合、成本、git/cwd 元信息全部按 agentlogs fork 语义核对。
func TestClaudeCodeCrud(t *testing.T) {
	res, err := Convert(readTestdata(t, "crud.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.Source != transcript.SourceClaudeCode {
		t.Fatalf("source %q", tr.Source)
	}
	if tr.ID != "8122657c-fe54-4dc9-89a3-20049e8a84f7" {
		t.Fatalf("id %q", tr.ID)
	}
	if tr.MessageCount != len(tr.Messages) || tr.MessageCount < 5 {
		t.Fatalf("mc=%d msgs=%d", tr.MessageCount, len(tr.Messages))
	}
	// golden：1 user + 6 agent + 9 tool-call
	if tr.MessageCount != 16 {
		t.Fatalf("messageCount=%d, want 16", tr.MessageCount)
	}
	if tr.Messages[0].Type != transcript.MsgUser {
		t.Fatalf("first message %v, want user", tr.Messages[0].Type)
	}
	if tr.ToolCount != 9 || tr.UserMsgCount != 1 {
		t.Fatalf("toolCount=%d userMsgCount=%d", tr.ToolCount, tr.UserMsgCount)
	}

	var hasUser, hasTool, hasAgent bool
	for _, m := range tr.Messages {
		switch m.Type {
		case transcript.MsgUser:
			hasUser = true
		case transcript.MsgToolCall:
			hasTool = true
		case transcript.MsgAgent:
			hasAgent = true
		}
	}
	if !hasUser || !hasTool || !hasAgent {
		t.Fatal("missing message kinds")
	}

	// tool_result 按 tool_use_id 回填：Write 的 Output 来自 toolUseResult
	write := findTool(t, tr.Messages, "Write")
	if write == nil || write.Output == nil {
		t.Fatalf("write output not backfilled: %+v", write)
	}
	if !strings.Contains(string(write.Output), "JOKE.md") {
		t.Fatalf("write output %s", write.Output)
	}

	// Edit old/new → diff 改写：input 不再含 old_string，diff 来自 structuredPatch
	edit := findTool(t, tr.Messages, "Edit")
	if edit == nil {
		t.Fatal("no Edit tool-call")
	}
	in := string(edit.Input)
	if strings.Contains(in, "old_string") || strings.Contains(in, "new_string") {
		t.Fatalf("edit input keeps old/new: %s", in)
	}
	if !strings.Contains(in, `"diff"`) || !strings.Contains(in, "+Because it has too many bugs") {
		t.Fatalf("edit diff missing: %s", in)
	}

	// usage：assistant 记录按 (messageId, requestId) 去重后聚合（10 个唯一响应）
	if tr.TokenUsage.TotalTokens != 163084 {
		t.Fatalf("totalTokens=%d, want 163084", tr.TokenUsage.TotalTokens)
	}
	if tr.TokenUsage.InputTokens != 12618 || tr.TokenUsage.CachedInputTokens != 148958 ||
		tr.TokenUsage.OutputTokens != 1508 || tr.TokenUsage.ReasoningOutputTokens != 0 {
		t.Fatalf("%+v", tr.TokenUsage)
	}
	if tr.BlendedTokens != 14126 {
		t.Fatalf("blended=%d, want 14126", tr.BlendedTokens)
	}
	// sonnet-4-5 价表：12618×3 + 148958×0.3 + 1508×15 = 0.1051614/Mtok 折算。
	// 148958×0.3 的浮点中间舍入可差 1 ulp，故用 1e-12 容差（即 12 位小数一致）。
	if math.Abs(tr.CostUSD-0.1051614) > 1e-12 {
		t.Fatalf("cost=%v, want 0.1051614 (±1e-12)", tr.CostUSD)
	}

	// 元信息
	if tr.Model == nil || *tr.Model != "claude-sonnet-4-5-20250929" {
		t.Fatalf("model %+v", tr.Model)
	}
	if tr.Cwd == nil || *tr.Cwd != "~/dev/vibeinsights/fixtures/claudecode" {
		t.Fatalf("cwd %+v", tr.Cwd)
	}
	if tr.Git == nil || tr.Git.Branch == nil || *tr.Git.Branch != "main" {
		t.Fatalf("git context: %+v", tr.Git)
	}
	wantTS, err := time.Parse(time.RFC3339Nano, "2025-10-12T21:36:39.886Z")
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Timestamp.Equal(wantTS) {
		t.Fatalf("timestamp %v, want %v", tr.Timestamp, wantTS)
	}
}

func TestClaudeCodeSidechainDropped(t *testing.T) {
	res, err := Convert(readTestdata(t, "subagent.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	for _, m := range tr.Messages {
		if m.Variant == "sidechain" {
			t.Fatal("sidechain leaked")
		}
	}
	// subagent fixture 主链消息保留：user + 2 thinking + 2 agent + 1 Task tool-call
	if len(tr.Messages) != 6 {
		t.Fatalf("messages=%d, want 6", len(tr.Messages))
	}
	task := findTool(t, tr.Messages, "Task")
	if task == nil || task.Output == nil || !strings.Contains(string(task.Output), "doing well") {
		t.Fatalf("task output not backfilled: %+v", task)
	}
}

func TestClaudeCodeCompaction(t *testing.T) {
	res, err := Convert(readTestdata(t, "compact.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	found := false
	for _, m := range tr.Messages {
		if m.Type == transcript.MsgCompactionSummary {
			found = true
		}
	}
	if !found {
		t.Fatal("no compaction-summary")
	}
}

// /clear 被忽略、/compact 与相邻 stdout 两阶段合并为 command 消息。
func TestClaudeCodeCommandMerge(t *testing.T) {
	res, err := Convert(readTestdata(t, "compact.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	var compactCmd *transcript.Message
	for i := range tr.Messages {
		m := &tr.Messages[i]
		if m.Type != transcript.MsgCommand {
			continue
		}
		if m.Text == "/clear" {
			t.Fatal("ignored /clear leaked")
		}
		if m.Text == "/compact" {
			compactCmd = m
		}
	}
	if compactCmd == nil {
		t.Fatal("no /compact command message")
	}
	if compactCmd.Output == nil || !strings.Contains(string(compactCmd.Output), "Compacted") {
		t.Fatalf("stdout not merged: %s", compactCmd.Output)
	}
}

// TodoWrite 工具调用保留且 input 原样透传（todos 数组不被改写）。
func TestClaudeCodeTodos(t *testing.T) {
	res, err := Convert(readTestdata(t, "todos.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	todo := findTool(t, tr.Messages, "TodoWrite")
	if todo == nil {
		t.Fatal("no TodoWrite tool-call")
	}
	in := string(todo.Input)
	if !strings.Contains(in, `"todos"`) || !strings.Contains(in, "Complete first task") {
		t.Fatalf("todos input not passthrough: %s", in)
	}
	// TodoWrite 的 tool_result 带结构化 toolUseResult（oldTodos/newTodos），Output 取该对象
	if todo.Output == nil || !strings.Contains(string(todo.Output), `"newTodos"`) ||
		!strings.Contains(string(todo.Output), "Complete first task") {
		t.Fatalf("todos output not backfilled: %s", todo.Output)
	}
	if tr.TokenUsage.TotalTokens == 0 {
		t.Fatal("usage not aggregated")
	}
}

// fork claudecode.test.ts "prefers native costUSD"：记录自带 costUSD 时直接求和，
// 无 costUSD 的记录不影响总额（价表估算仅在无原生值时兜底）。
func TestClaudeCodeNativeCostUSDPriority(t *testing.T) {
	lines := []string{
		`{"uuid":"u1","type":"user","sessionId":"cost-native","cwd":"/tmp/p","gitBranch":"main","timestamp":"2026-02-05T13:00:00.000Z","message":{"role":"user","content":"hello"}}`,
		`{"uuid":"a1","parentUuid":"u1","type":"assistant","sessionId":"cost-native","requestId":"r1","costUSD":0.123,"timestamp":"2026-02-05T13:00:01.000Z","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"text","text":"hi there"}],"usage":{"input_tokens":100,"output_tokens":50}}}`,
		`{"uuid":"a2","parentUuid":"a1","type":"assistant","sessionId":"cost-native","requestId":"r2","timestamp":"2026-02-05T13:00:02.000Z","message":{"id":"msg_2","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"text","text":"second reply"}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.CostUSD != 0.123 {
		t.Fatalf("cost %v, want native 0.123 (pricing-table math would give %v)", tr.CostUSD, 150*15.0/1e6)
	}
}

// 无 message.id 时 usage 去重键退化为 requestId（fork getAssistantUsageKey 分支）。
func TestClaudeCodeUsageDedupByRequestIdOnly(t *testing.T) {
	lines := []string{
		`{"uuid":"u1","type":"user","sessionId":"s","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":"hi"}}`,
		`{"uuid":"a1","type":"assistant","sessionId":"s","requestId":"r1","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"text","text":"one"}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"uuid":"a2","type":"assistant","sessionId":"s","requestId":"r1","timestamp":"2026-01-01T00:00:02.000Z","message":{"role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"text","text":"two"}],"usage":{"input_tokens":1,"output_tokens":5}}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	// 同 requestId 保留块序最后一条 → output 5 而非 1+5=6
	if tr.TokenUsage.OutputTokens != 5 {
		t.Fatalf("outputTokens=%d, want 5 (dedup by requestId)", tr.TokenUsage.OutputTokens)
	}
}

// ---------------------------------------------------------------------------
// 图片提取（M4 Task 3）：base64 图片块 → 内容寻址 blob + Message.Images 引用

// 1x1 PNG（红点）的标准 base64，供合成用例复用。
const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// TestClaudeCodeImagesExtracted 是 images fixture 的行为规格：截图 tool-call 的
// Output（toolUseResult）中的 base64 图片被提取为 sha256 引用 + blob，原 base64
// 不再随 transcript 传输。
func TestClaudeCodeImagesExtracted(t *testing.T) {
	res, err := Convert(readTestdata(t, "claude-images.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript

	var refs []transcript.ImageRef
	for _, m := range tr.Messages {
		refs = append(refs, m.Images...)
	}
	if len(refs) == 0 {
		t.Fatal("no image refs extracted")
	}
	if len(res.Blobs) == 0 {
		t.Fatal("no blobs")
	}
	if len(res.Blobs) != len(refs) {
		t.Fatalf("blobs=%d refs=%d, want one blob per unique ref", len(res.Blobs), len(refs))
	}

	// sha ↔ blob 一致：sha256(blob) == 键 == 引用；mediaType 全部在白名单内
	for sha, b := range res.Blobs {
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != sha {
			t.Fatalf("blob %s content sha mismatch", sha)
		}
		if len(b) > 10<<20 {
			t.Fatalf("blob %s too big: %d", sha, len(b))
		}
	}
	for _, r := range refs {
		if _, ok := res.Blobs[r.Sha256]; !ok {
			t.Fatalf("ref %s has no blob", r.Sha256)
		}
		switch r.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			t.Fatalf("mediaType %q outside whitelist", r.MediaType)
		}
	}

	// 截图 tool-call 消息带引用；Output 不再内联 base64，而是 sha256 引用形态
	shot := findTool(t, tr.Messages, "mcp__chrome-devtools__take_screenshot")
	if shot == nil || len(shot.Images) != 1 {
		t.Fatalf("screenshot tool-call images: %+v", shot)
	}
	if strings.Contains(string(shot.Output), "iVBORw0KGgo") {
		t.Fatal("base64 still inlined in output")
	}
	if !strings.Contains(string(shot.Output), `"type":"sha256"`) ||
		!strings.Contains(string(shot.Output), shot.Images[0].Sha256) {
		t.Fatalf("output not rewritten to sha256 reference: %.200s", shot.Output)
	}
	if shot.Images[0].MediaType != "image/png" {
		t.Fatalf("mediaType = %q, want image/png", shot.Images[0].MediaType)
	}
	if len(res.Blobs[shot.Images[0].Sha256]) < 300<<10 {
		t.Fatalf("blob suspiciously small: %d", len(res.Blobs[shot.Images[0].Sha256]))
	}
}

// 同一图片内容出现两次（同一条 toolUseResult 数组内重复）→ blob 只存一份
// （内容寻址去重），引用各处保留。
func TestClaudeCodeImageBlobDedup(t *testing.T) {
	img := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + testPNGBase64 + `"}}`
	lines := []string{
		`{"uuid":"a1","type":"assistant","sessionId":"img-dedup","timestamp":"2026-02-05T13:00:00.000Z","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"tool_use","id":"t1","name":"Shot","input":{}}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"uuid":"u1","parentUuid":"a1","type":"user","sessionId":"img-dedup","cwd":"/tmp/p","timestamp":"2026-02-05T13:00:01.000Z","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result"}]},"toolUseResult":[` + img + `,` + img + `]}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var shot *transcript.Message
	for i := range res.Transcript.Messages {
		m := &res.Transcript.Messages[i]
		if m.Type == transcript.MsgToolCall {
			shot = m
		}
	}
	if shot == nil || len(shot.Images) != 2 {
		t.Fatalf("tool-call images = %+v, want 2 refs", shot)
	}
	if len(res.Blobs) != 1 {
		t.Fatalf("blobs = %d, want 1 (content-addressed dedup)", len(res.Blobs))
	}
	if shot.Images[0].Sha256 != shot.Images[1].Sha256 {
		t.Fatal("identical content produced different shas")
	}
}

// 白名单外的 media type（如 image/svg+xml）不产生引用与 blob，且 base64 被剥离。
func TestClaudeCodeImageNonWhitelistStripped(t *testing.T) {
	img := `{"type":"image","source":{"type":"base64","media_type":"image/svg+xml","data":"` + testPNGBase64 + `"}}`
	lines := []string{
		`{"uuid":"a1","type":"assistant","sessionId":"img-svg","timestamp":"2026-02-05T13:00:00.000Z","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"tool_use","id":"t1","name":"Shot","input":{}}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"uuid":"u1","parentUuid":"a1","type":"user","sessionId":"img-svg","cwd":"/tmp/p","timestamp":"2026-02-05T13:00:01.000Z","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result"}]},"toolUseResult":[` + img + `]}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Transcript.Messages {
		if len(m.Images) != 0 {
			t.Fatalf("non-whitelist image leaked a ref: %+v", m)
		}
	}
	if len(res.Blobs) != 0 {
		t.Fatalf("non-whitelist image produced blobs: %d", len(res.Blobs))
	}
	for i := range res.Transcript.Messages {
		if out := res.Transcript.Messages[i].Output; out != nil && strings.Contains(string(out), "iVBORw0KGgo") {
			t.Fatal("base64 not stripped from output")
		}
	}
}

// 用户消息 content 里的直接 image 块同样提取，引用挂在 user 消息上。
func TestClaudeCodeUserContentImage(t *testing.T) {
	img := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + testPNGBase64 + `"}}`
	lines := []string{
		`{"uuid":"u1","type":"user","sessionId":"img-user","cwd":"/tmp/p","timestamp":"2026-02-05T13:00:00.000Z","message":{"role":"user","content":[` + img + `,{"type":"text","text":"look at this"}]}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range res.Transcript.Messages {
		if m.Type == transcript.MsgUser {
			if len(m.Images) != 1 || m.Images[0].MediaType != "image/png" {
				t.Fatalf("user images = %+v", m.Images)
			}
			if !strings.Contains(m.Text, "look at this") {
				t.Fatalf("user text lost: %q", m.Text)
			}
			found = len(res.Blobs) == 1
		}
	}
	if !found {
		t.Fatal("user image not extracted to a single blob")
	}
}
