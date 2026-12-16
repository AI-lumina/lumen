package watcher

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
)

// commitTimeout 与上传对齐的单请求硬超时。
const commitTimeout = 10 * time.Second

// Commit 是从会话流水回读出的一次成功 git commit。
type Commit struct {
	Sha       string
	Title     string
	Branch    string
	Timestamp string // RFC3339/ISO；记录缺失时间时取扫描时刻
}

// 正则族照 fork hooks-shared 的 parse*FromOutput：[branch (注记) sha] title，
// 分支可含斜杠，(root-commit) 等括注可选。
var (
	reCommitLine   = regexp.MustCompile(`\[([\w/-]+)(?:\s+\([^)]+\))?\s+([a-f0-9]{7,40})\]\s+(.+)`)
	reGitCommitCmd = regexp.MustCompile(`\bgit\s+commit\b`)
)

// parseCommitFromOutput 从 git commit 成功输出解析 commit；三要素
// （sha/title/branch）任一缺失即为失败输出，忽略（fork 语义：失败 commit 不上报）。
func parseCommitFromOutput(output string, timestamp string) (Commit, bool) {
	m := reCommitLine.FindStringSubmatch(output)
	if m == nil {
		return Commit{}, false
	}
	return Commit{
		Sha:       m[2],
		Title:     strings.TrimSpace(m[3]),
		Branch:    m[1],
		Timestamp: timestamp,
	}, true
}

// commit 回读的行级预筛。上传之后整个文件还要再读一遍找 commit，而绝大多数行与
// commit 无关：只有带工具块 / 函数调用的记录才可能产出 commit，其余行连 JSON 都不用
// 解析。每次上传都会重扫，这笔钱省下来是纯赚。
//
//   - marker 必须逐字节出现在行里，解码出的类型才可能是目标类型（tool_use /
//     tool_result / function_call / function_call_output）；
//   - 行里带 \u 转义时不预筛：转义可以把这些字母拆开，老老实实解析。
//
// 两条合起来与「逐行解析」完全等价。
const (
	claudeToolMarker = `"tool_`
	codexCallMarker  = `"function_call`
	unicodeEscape    = `\u`
)

var (
	claudeToolBytes = []byte(claudeToolMarker)
	codexCallBytes  = []byte(codexCallMarker)
	unicodeEscBytes = []byte(unicodeEscape)
	gitWordBytes    = []byte("git")
)

func mayHold(line []byte, marker string) bool {
	return bytes.Contains(line, []byte(marker)) || bytes.Contains(line, unicodeEscBytes)
}

// claudeContentBlock 是 Claude 记录 message.content 数组的块超集。
type claudeContentBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"` // tool_use
	Input struct {
		Command string `json:"command"`
	} `json:"input"`
	ToolUseID string          `json:"tool_use_id"` // tool_result
	Content   json.RawMessage `json:"content"`     // tool_result：字符串或文本块数组
}

// ScanClaudeCommits 从 Claude Code JSONL 回读成功的 git commit：
// assistant 的 tool_use（command 含 git commit）与后续 user 的同 id tool_result
// 配对，从结果文本解析 [branch sha] title。
func ScanClaudeCommits(path string) ([]Commit, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &claudeCommitScanner{pending: make(map[string]bool)}
	if err := transcript.FeedLines(f, s.feed); err != nil {
		return nil, err
	}
	return s.commits, nil
}

// claudeCommitScanner 逐行回读 commit（ScanClaudeCommits 的累积状态）。采集时
// 它与转换器共用同一遍文件的读取，文件不用再读第二遍。
type claudeCommitScanner struct {
	pending map[string]bool // tool_use_id → 等待结果
	commits []Commit
}

// feed 处理会话文件的一行。绝大多数行与 commit 无关，先做字节级预筛：
// 没有挂起的 git commit 调用时，跳过不含 "git"（且无 \u 转义）的大体积 tool_result / 非 git tool_use 行，
// 消除采集流式转换时对 99% 大行的第二次 json.Unmarshal。
func (s *claudeCommitScanner) feed(line []byte) {
	hasEsc := bytes.Contains(line, unicodeEscBytes)
	if !hasEsc && !bytes.Contains(line, claudeToolBytes) {
		return
	}
	if len(s.pending) == 0 && !hasEsc && !bytes.Contains(line, gitWordBytes) {
		return
	}
	var rec struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if !jsonLineBytes(line, &rec) {
		return
	}
	var blocks []claudeContentBlock
	if json.Unmarshal(rec.Message.Content, &blocks) != nil {
		return // content 为字符串（普通消息）或坏块：与 commit 无关
	}

	switch rec.Type {
	case "assistant":
		for _, b := range blocks {
			if b.Type == "tool_use" && b.ID != "" && reGitCommitCmd.MatchString(b.Input.Command) {
				s.pending[b.ID] = true
			}
		}
	case "user":
		for _, b := range blocks {
			if b.Type != "tool_result" || !s.pending[b.ToolUseID] {
				continue
			}
			delete(s.pending, b.ToolUseID) // 一次调用至多消费一个结果
			if c, ok := parseCommitFromOutput(toolResultText(b.Content), recordTime(rec.Timestamp)); ok {
				s.commits = append(s.commits, c)
			}
		}
	}
}

func (s *claudeCommitScanner) finish() []Commit { return s.commits }

// toolResultText 归一化 tool_result content：字符串直取；文本块数组拼接 text。
func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var sb strings.Builder
		for i, b := range blocks {
			if i > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(b.Text)
		}
		return sb.String()
	}
	return string(raw)
}

// recordTime 用记录自带时间；缺失取扫描时刻（fork record.timestamp ?? now）。
func recordTime(ts string) string {
	if ts != "" {
		return ts
	}
	return time.Now().UTC().Format(time.RFC3339)
}

// ScanCodexCommits 从 Codex rollout JSONL 回读成功的 git commit：
// function_call（arguments 的 cmd/command 含 git commit）与同 call_id 的
// function_call_output 配对解析。失败输出（fatal 等）不匹配即忽略。
// 传入一个线程的全部 rollout 段（.jsonl / .jsonl.zst）时按顺序合并后再扫描：
// 一次调用与它的输出可能分落在相邻两段里。
func ScanCodexCommits(paths ...string) ([]Commit, error) {
	r, err := OpenCodexSegments(paths)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	s := &codexCommitScanner{pending: make(map[string]bool)}
	if err := transcript.FeedLines(r, s.feed); err != nil {
		return nil, err
	}
	return s.commits, nil
}

// codexCommitScanner 逐行回读 commit（ScanCodexCommits 的累积状态）；采集时
// 与转换器共用同一遍读取。
type codexCommitScanner struct {
	pending map[string]bool // call_id → 等待结果
	commits []Commit
}

// feed 处理 rollout 的一行（无 pending 时跳过不含 "git" 且无 \u 转义的大输出行）。
func (s *codexCommitScanner) feed(line []byte) {
	hasEsc := bytes.Contains(line, unicodeEscBytes)
	if !hasEsc && !bytes.Contains(line, codexCallBytes) {
		return
	}
	if len(s.pending) == 0 && !hasEsc && !bytes.Contains(line, gitWordBytes) {
		return
	}
	var rec struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Arguments string          `json:"arguments"`
			Output    json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	if !jsonLineBytes(line, &rec) {
		return
	}
	p := rec.Payload

	if p.Type == "function_call" && p.CallID != "" && p.Arguments != "" {
		if reGitCommitCmd.MatchString(execCommandText(p.Arguments)) {
			s.pending[p.CallID] = true
		}
		return
	}
	if p.Type == "function_call_output" && p.CallID != "" && s.pending[p.CallID] {
		delete(s.pending, p.CallID) // 一次调用至多消费一个结果
		if c, ok := parseCommitFromOutput(codexOutputText(p.Output), recordTime(rec.Timestamp)); ok {
			s.commits = append(s.commits, c)
		}
	}
}

func (s *codexCommitScanner) finish() []Commit { return s.commits }

// execCommandText 从 function_call arguments JSON 取 cmd/command 字符串。
func execCommandText(arguments string) string {
	var args map[string]any
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	for _, key := range []string{"cmd", "command"} {
		if s, ok := args[key].(string); ok {
			return s
		}
	}
	return ""
}

// codexOutputText 归一化 function_call_output 为命令输出文本（对照
// sanitizeExecOutput 的格式覆盖）：JSON 字符串内层可解析为对象时取
// stdout/output 字段（旧 shell 格式），否则文本本身（新 exec 文本格式）；
// 直接对象同样取字段；其余退化为原始 JSON 文本。
func codexOutputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(text), &obj) == nil {
			return execObjectText(obj)
		}
		return text
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		return execObjectText(obj)
	}
	return string(raw)
}

// execObjectText 从 exec 结果对象取实际输出文本（stdout 优先，兼容 output）。
func execObjectText(obj map[string]any) string {
	if s, ok := obj["stdout"].(string); ok && s != "" {
		return s
	}
	if s, ok := obj["output"].(string); ok && s != "" {
		return s
	}
	return ""
}

// scanZcodeCommits 从 ZCode 会话库回读成功的 git commit：取已完成的 Bash 调用，
// 命令含 git commit 且输出能解析出 [branch sha] title 的记为一条。
func scanZcodeCommits(zcodeDir, sessionID string) ([]Commit, error) {
	calls, err := zcode.BashOutputs(zcode.DBPath(zcodeDir), sessionID)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, call := range calls {
		if !reGitCommitCmd.MatchString(call.Command) {
			continue
		}
		ts := time.Now().UTC()
		if call.Time > 0 {
			ts = time.UnixMilli(call.Time).UTC()
		}
		if c, ok := parseCommitFromOutput(call.Output, ts.Format(time.RFC3339)); ok {
			commits = append(commits, c)
		}
	}
	return commits, nil
}

// antigravityCommitScanner 逐行扫描 Antigravity transcript.jsonl 中 run_command
// 产生的成功 git commit，逻辑与 claudeCommitScanner / codexCommitScanner 一致。
type antigravityCommitScanner struct {
	pending []bool
	commits []Commit
}

func (s *antigravityCommitScanner) feed(line []byte) {
	if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) && !bytes.Contains(line, []byte(`"GENERIC"`)) {
		return
	}
	var step struct {
		Source    string `json:"source"`
		Type      string `json:"type"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
		ExitCode  *int   `json:"exit_code"`
		ToolCalls []struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(line, &step) != nil || step.Source != "MODEL" {
		return
	}
	switch step.Type {
	case "PLANNER_RESPONSE":
		for _, tc := range step.ToolCalls {
			isCommit := false
			if tc.Name == "run_command" {
				if raw, ok := tc.Args["CommandLine"].(string); ok {
					var cmd string
					if json.Unmarshal([]byte(raw), &cmd) != nil {
						cmd = raw
					}
					isCommit = reGitCommitCmd.MatchString(cmd)
				}
			}
			s.pending = append(s.pending, isCommit)
		}
	case "GENERIC":
		if len(s.pending) == 0 {
			return
		}
		isCommit := s.pending[0]
		s.pending = s.pending[1:]
		if !isCommit || (step.ExitCode != nil && *step.ExitCode != 0) {
			return
		}
		if c, ok := parseCommitFromOutput(step.Content, step.CreatedAt); ok {
			s.commits = append(s.commits, c)
		}
	}
}

func (s *antigravityCommitScanner) finish() []Commit { return s.commits }

// ReportCommits 逐条上报 commit 到 /api/commit-track（Bearer；transcript_id 用
// agent 会话 id，服务端按它回链 transcript 行）。已上报的 sha（KnownCommit）跳过；
// 服务端成功后才 AddCommit —— 失败的 sha 留待下轮重试。
func ReportCommits(ctx context.Context, serverURL, token, sessionID, repoPath string, commits []Commit, store *LocalStore) error {
	for _, c := range commits {
		if c.Sha == "" || store.KnownCommit(c.Sha) {
			continue
		}
		if err := postCommitTrack(ctx, serverURL, token, sessionID, repoPath, c); err != nil {
			return err
		}
		if err := store.AddCommit(c.Sha); err != nil {
			return err
		}
	}
	return nil
}

// postCommitTrack 发送单条 commit-track 请求。
func postCommitTrack(ctx context.Context, serverURL, token, sessionID, repoPath string, c Commit) error {
	timestamp := c.Timestamp
	if timestamp == "" {
		timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	payload, err := json.Marshal(map[string]string{
		"transcript_id": sessionID,
		"repo_path":     repoPath,
		"timestamp":     timestamp,
		"commit_sha":    c.Sha,
		"commit_title":  c.Title,
		"branch":        c.Branch,
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, commitTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(serverURL, "/")+"/api/commit-track", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return &statusError{label: "commit-track " + c.Sha, code: resp.StatusCode, body: strings.TrimSpace(string(snippet))}
	}
	return nil
}
