// 各解析器（claudecode / codex / zcode）共用的归一化助手。
// NormalizeEditInput 原为 claudecode/convert.go 的私有 rewriteEditInput；
// FormatCwdWithTilde 在 claudecode 与 codex 中各有一份逐字相同的私有副本。
// 上提为唯一实现，行为不变（原有 golden 测试保护）。
package transcript

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

// NormalizeEditInput 把 Edit 工具的 {file_path, old_string, new_string} 改写为
// {file_path, diff[, lineOffset]}：diff 优先取 output.structuredPatch 的补丁行，
// 否则由 old/new 拼 "-old\n+new"；改写后删除 old/new（fork sanitizeToolCall 语义）。
// 前端 DiffView 只认改写后的形态，所以每个产出 Edit 工具调用的解析器都要调用它。
// 非 Edit、无输入或无输出时不动。
func NormalizeEditInput(tc *Message) {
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

var reHomePrefix = regexp.MustCompile(`^(/Users/[^/]+|/home/[^/]+)`)

// FormatCwdWithTilde 把家目录前缀折叠为 ~（fork formatCwdWithTilde 语义）。
func FormatCwdWithTilde(p string) string {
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
