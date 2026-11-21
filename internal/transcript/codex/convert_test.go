package codex

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	// 测试进程工作目录 = 本包目录 internal/transcript/codex
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func findTool(msgs []transcript.Message, name string) *transcript.Message {
	for i := range msgs {
		m := &msgs[i]
		if m.Type == transcript.MsgToolCall && m.ToolName != nil && *m.ToolName == name {
			return m
		}
	}
	return nil
}

// session_meta 的 git.repository_url 混合大小写 → Git.Repo 必须全小写：
// watcher 侧 parseRemoteURL 产出小写，服务端 repo id 按 BINARY 比较，
// 大小写分裂会导致同一仓库两行 + ACL 判断分裂。
func TestCodexRepoURLLowercased(t *testing.T) {
	data := []byte(strings.Join([]string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-1","cwd":"/work/x","git":{"branch":"main","repository_url":"git@GitHub.com:Owner/Repo.git"}}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`,
	}, "\n"))

	res, err := Convert(data, Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.ID != "sess-1" {
		t.Fatalf("id = %q, want sess-1", tr.ID)
	}
	if tr.Git == nil || tr.Git.Repo == nil {
		t.Fatalf("git.repo missing: %+v", tr.Git)
	}
	if *tr.Git.Repo != "github.com/owner/repo" {
		t.Fatalf("repo = %q, want github.com/owner/repo (lowercased)", *tr.Git.Repo)
	}
}

// TestCodexCrud 是 codex-crud.jsonl 的 golden 行为规格：消息序列、shell 工具重建、
// token_count 聚合与元信息全部按 agentlogs fork 语义核对。
func TestCodexCrud(t *testing.T) {
	res, err := Convert(readTestdata(t, "codex-crud.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.Source != transcript.SourceCodex {
		t.Fatalf("source %q", tr.Source)
	}
	if tr.ID != "019bf4b5-e7b0-75a0-8bf2-05fbf1b13c9b" {
		t.Fatalf("id %q", tr.ID)
	}
	// golden：1 user + 3 thinking + 4 tool-call + 1 agent
	if tr.MessageCount != 9 || len(tr.Messages) != 9 {
		t.Fatalf("messageCount=%d len=%d, want 9", tr.MessageCount, len(tr.Messages))
	}

	// 序列：user → (thinking|tool-call)+ → agent
	if tr.Messages[0].Type != transcript.MsgUser {
		t.Fatalf("first %v, want user", tr.Messages[0].Type)
	}
	if last := tr.Messages[len(tr.Messages)-1]; last.Type != transcript.MsgAgent ||
		!strings.Contains(last.Text, "JOKE.md") {
		t.Fatalf("last %+v, want agent final answer", last)
	}
	for _, m := range tr.Messages[1 : len(tr.Messages)-1] {
		if m.Type != transcript.MsgThinking && m.Type != transcript.MsgToolCall {
			t.Fatalf("middle message %v", m.Type)
		}
	}

	// 工具重建：cat→Read / heredoc→Write / apply_patch→Edit；rm 保持 Bash
	var rebuilt, bash bool
	for _, m := range tr.Messages {
		if m.Type != transcript.MsgToolCall {
			continue
		}
		if *m.ToolName == "Bash" {
			bash = true
		} else {
			rebuilt = true
		}
	}
	if !bash {
		t.Fatal("no Bash tool-call")
	}
	if !rebuilt {
		t.Fatal("no rebuilt tool-call (cat/rg/apply_patch)")
	}

	// Write：heredoc 重建为 {file_path, content}，无输出
	write := findTool(tr.Messages, "Write")
	if write == nil {
		t.Fatal("no Write rebuild")
	}
	if in := string(write.Input); !strings.Contains(in, `"./JOKE.md"`) ||
		!strings.Contains(in, "The Late Comedian") || !strings.Contains(in, `"content"`) {
		t.Fatalf("write input %s", in)
	}
	if write.Output != nil {
		t.Fatalf("write output should be cleared, got %s", write.Output)
	}

	// Read：cat 重建为 {file_path}，Output 取 function_call_output 的 stdout 文本
	read := findTool(tr.Messages, "Read")
	if read == nil {
		t.Fatal("no Read rebuild")
	}
	if in := string(read.Input); !strings.Contains(in, `"./JOKE.md"`) {
		t.Fatalf("read input %s", in)
	}
	if read.Output == nil || !strings.Contains(string(read.Output), "The Late Comedian") {
		t.Fatalf("read output not backfilled: %s", read.Output)
	}

	// Edit：apply_patch 重建为 {file_path, diff}，output 来自 custom_tool_call_output
	edit := findTool(tr.Messages, "Edit")
	if edit == nil {
		t.Fatal("no Edit rebuild")
	}
	in := string(edit.Input)
	if !strings.Contains(in, `"diff"`) || !strings.Contains(in, "+Footer note: The office cactus") ||
		strings.Contains(in, "*** Begin Patch") {
		t.Fatalf("edit input %s", in)
	}
	if edit.Output == nil || !strings.Contains(string(edit.Output), "Updated the following files") {
		t.Fatalf("edit output %s", edit.Output)
	}

	// Bash：rm 保持 {command} 形态，输出含 exit code
	bashTool := findTool(tr.Messages, "Bash")
	if bashTool == nil || !strings.Contains(string(bashTool.Input), "rm ./JOKE.md") {
		t.Fatalf("bash input %s", bashTool.Input)
	}
	if bashTool.Output == nil || !strings.Contains(string(bashTool.Output), `"exitCode":0`) {
		t.Fatalf("bash output %s", bashTool.Output)
	}

	// token_count 聚合：每个 token_count 事件按 last_token_usage 累加
	// （Codex CLI 每轮重复发两次该事件，fork 语义照抄不去重）。
	if tr.TokenUsage.TotalTokens != 85411 {
		t.Fatalf("totalTokens=%d, want 85411", tr.TokenUsage.TotalTokens)
	}
	if tr.TokenUsage.InputTokens != 5986 || tr.TokenUsage.CachedInputTokens != 78848 ||
		tr.TokenUsage.OutputTokens != 577 || tr.TokenUsage.ReasoningOutputTokens != 128 {
		t.Fatalf("%+v", tr.TokenUsage)
	}
	if tr.BlendedTokens != 6691 {
		t.Fatalf("blended=%d, want 6691", tr.BlendedTokens)
	}
	// reasoning 与 output 同价计费后与 fork 快照逐位一致（codex.test.ts crud.jsonl）
	if tr.CostUSD != 0.0243885 {
		t.Fatalf("cost=%v, want 0.0243885", tr.CostUSD)
	}

	// 元信息
	if tr.Model == nil || *tr.Model != "openai/gpt-5.2-codex" {
		t.Fatalf("model %+v", tr.Model)
	}
	if tr.Cwd == nil || *tr.Cwd != "~/dev/agentlogs/fixtures" {
		t.Fatalf("cwd %+v", tr.Cwd)
	}
	if tr.Git == nil || tr.Git.Branch == nil || *tr.Git.Branch != "main" {
		t.Fatalf("git %+v", tr.Git)
	}
	if tr.Git.Repo == nil || *tr.Git.Repo != "github.com/agentlogs/agentlogs" {
		t.Fatalf("git repo %+v", tr.Git.Repo)
	}
	wantTS, err := time.Parse(time.RFC3339Nano, "2026-01-25T10:32:11.490Z")
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Timestamp.Equal(wantTS) {
		t.Fatalf("timestamp %v, want %v", tr.Timestamp, wantTS)
	}
}

// TestShellRebuildRules 是 tools.go 的单元级验收（表驱动）。
func TestShellRebuildRules(t *testing.T) {
	cases := []struct{ cmd, want string }{
		{`cat src/main.go`, "Read"},
		{"cat <<'EOF' > file.txt\nhello\nEOF", "Write"},
		{`rg -n "foo" src/`, "Grep"},
		{`git status`, "Bash"},        // 不重建
		{`rm -rf build/`, "Bash"},     // 不重建
		{`cat a.go b.go`, "Bash"},     // 多文件非单读
		{`cat x > other.txt`, "Bash"}, // 重定向写但非 heredoc 形态，保持 Bash
	}
	for _, c := range cases {
		if got := RebuildToolName(c.cmd); got != c.want {
			t.Errorf("%q → %q want %q", c.cmd, got, c.want)
		}
	}
}

// TestRgRebuildOutput 校验 rg→Grep 重建的 output 组装（按行计数）。
func TestRgRebuildOutput(t *testing.T) {
	toolName, input, output := rebuildShellTool(`rg -n "foo" src/`,
		[]byte(`"{\"stdout\":\"src/a.go:1:foo\\nsrc/b.go:2:foobar\\n\",\"exitCode\":0}"`), "")
	if toolName != "Grep" {
		t.Fatalf("toolName %q", toolName)
	}
	if !strings.Contains(string(input), `"pattern":"foo"`) || !strings.Contains(string(input), `"path":"src/"`) {
		t.Fatalf("grep input %s", input)
	}
	if !strings.Contains(string(output), `"numMatches":2`) || !strings.Contains(string(output), `"mode":"content"`) {
		t.Fatalf("grep output %s", output)
	}
}

// 非 apply_patch 的 custom_tool_call 保留原工具名与原文（fork 仅对 apply_patch 强制 Edit）。
func TestCodexCustomToolKeepsRawName(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-01-25T10:32:08.476Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"mcp_tool","input":"do something"}}`,
		`{"timestamp":"2026-01-25T10:32:08.509Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"{\"result\":\"ok\"}"}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	m := findTool(tr.Messages, "mcp_tool")
	if m == nil {
		t.Fatal("no mcp_tool tool-call (raw name must be kept)")
	}
	if !strings.Contains(string(m.Input), "do something") {
		t.Fatalf("input %s", m.Input)
	}
	if m.Output == nil || !strings.Contains(string(m.Output), `"result"`) {
		t.Fatalf("output %s", m.Output)
	}
}

// function_call 按 type|timestamp|id|toolName 签名去重（rollout 重复项防双渲染）。
func TestCodexFunctionCallDedup(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-01-25T10:32:10.281Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls\"}","call_id":"dup1"}}`,
		`{"timestamp":"2026-01-25T10:32:10.281Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls\"}","call_id":"dup1"}}`,
		`{"timestamp":"2026-01-25T10:32:10.376Z","type":"response_item","payload":{"type":"function_call_output","call_id":"dup1","output":"\"Output:\\nfile\\n\""}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.ToolCount != 1 {
		t.Fatalf("toolCount=%d, want 1 (duplicate function_call dropped)", tr.ToolCount)
	}
}

// 无 session_meta 时 ID 兜底 codex-<最后记录时间戳毫秒>（fork createFallbackId）。
func TestCodexIDFallback(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-01-25T10:32:00.708Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`,
		`{"timestamp":"2026-01-25T10:32:11.490Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.ID != "codex-1769337131490" {
		t.Fatalf("id %q, want codex-1769337131490", tr.ID)
	}
}

// ---------------------------------------------------------------------------
// 图片提取（M4 Task 3）：content 部件 / output 文本中的 data URL → 内容寻址 blob

// 1x1 PNG（红点）的标准 base64，供合成用例复用。
const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// images fixture：用户消息 content 里的 input_image data URL 提取为引用 + blob，
// 原始 data URL 不进任何消息文本。
func TestCodexImagesExtracted(t *testing.T) {
	res, err := Convert(readTestdata(t, "codex-images.jsonl"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript

	var refs []transcript.ImageRef
	for _, m := range tr.Messages {
		refs = append(refs, m.Images...)
		if strings.Contains(m.Text, "data:image") {
			t.Fatalf("data URL leaked into message text: %.80s", m.Text)
		}
	}
	if len(refs) != 1 {
		t.Fatalf("refs = %d, want 1 (fixture has a single image)", len(refs))
	}
	if len(res.Blobs) != 1 {
		t.Fatalf("blobs = %d, want 1", len(res.Blobs))
	}
	ref := refs[0]
	b, ok := res.Blobs[ref.Sha256]
	if !ok {
		t.Fatalf("ref %s has no blob", ref.Sha256)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != ref.Sha256 {
		t.Fatal("blob content sha mismatch")
	}
	if ref.MediaType != "image/png" {
		t.Fatalf("mediaType = %q, want image/png", ref.MediaType)
	}
	// 引用挂在带图的用户消息上
	found := false
	for _, m := range tr.Messages {
		if m.Type == transcript.MsgUser && len(m.Images) == 1 && strings.Contains(m.Text, "claude code label break") {
			found = true
		}
	}
	if !found {
		t.Fatal("image ref not attached to the user message")
	}
}

// 白名单外的 media type（image/avif）丢弃引用与 blob，不报错。
func TestCodexImageNonWhitelistDropped(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-02-01T01:07:46.801Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"weird format"},{"type":"input_image","image_url":"data:image/avif;base64,` + testPNGBase64 + `"}]}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Transcript.Messages {
		if len(m.Images) != 0 {
			t.Fatalf("non-whitelist image leaked a ref: %+v", m)
		}
		if strings.Contains(m.Text, "data:image") {
			t.Fatal("data URL leaked into text")
		}
	}
	if len(res.Blobs) != 0 {
		t.Fatalf("non-whitelist image produced blobs: %d", len(res.Blobs))
	}
}

// 解码后超过 10MB 的图片拒绝（无引用无 blob）。
func TestCodexImageOversizeRejected(t *testing.T) {
	big := base64.StdEncoding.EncodeToString(make([]byte, 10<<20+1))
	lines := []string{
		`{"timestamp":"2026-02-01T01:07:46.801Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"huge"},{"type":"input_image","image_url":"data:image/png;base64,` + big + `"}]}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Transcript.Messages {
		if len(m.Images) != 0 {
			t.Fatalf("oversize image leaked a ref: %+v", m)
		}
	}
	if len(res.Blobs) != 0 {
		t.Fatalf("oversize image produced blobs: %d", len(res.Blobs))
	}
}

// output 字符串内嵌 data URL：提取入库，原 URL 替换为 blob:<sha> 引用。
func TestCodexOutputDataURLExtracted(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-02-01T01:07:46.801Z","type":"session_meta","payload":{"id":"img-out","cwd":"/work/x"}}`,
		`{"timestamp":"2026-02-01T01:07:47.000Z","type":"response_item","payload":{"type":"function_call","call_id":"c1","name":"view_image","arguments":"{\"path\":\"shot.png\"}"}}`,
		`{"timestamp":"2026-02-01T01:07:48.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"captured:\ndata:image/png;base64,` + testPNGBase64 + `\nend"}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	var shot *transcript.Message
	for i := range tr.Messages {
		m := &tr.Messages[i]
		if m.Type == transcript.MsgToolCall {
			shot = m
		}
	}
	if shot == nil || len(shot.Images) != 1 {
		t.Fatalf("tool-call images = %+v, want 1 ref", shot)
	}
	out := string(shot.Output)
	if strings.Contains(out, "iVBORw0KGgo") || strings.Contains(out, "data:image") {
		t.Fatalf("data URL still inlined in output: %.120s", out)
	}
	if !strings.Contains(out, "blob:"+shot.Images[0].Sha256) {
		t.Fatalf("output missing blob reference: %.200s", out)
	}
	if len(res.Blobs) != 1 {
		t.Fatalf("blobs = %d, want 1", len(res.Blobs))
	}
}
