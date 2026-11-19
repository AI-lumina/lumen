package codex

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// rebuildShellTool 根据命令文本与 function_call_output 组装重建后的工具调用。
// 返回 (toolName, input, output)；output 为 nil 表示该工具形态无输出。
func rebuildShellTool(cmd string, rawOutput json.RawMessage, cwd string) (string, json.RawMessage, json.RawMessage) {
	sanitized := sanitizeExecOutput(rawOutput) // {stdout?, stderr?, exitCode?, durationSeconds?}
	stdout := stringField(sanitized, "stdout")

	switch RebuildToolName(cmd) {
	case "Write":
		m := reHeredocWrite.FindStringSubmatch(cmd)
		if m == nil {
			break
		}
		return "Write", marshalRelativized(map[string]string{
			"file_path": relPath(m[1], cwd),
			"content":   m[2],
		}, cwd), nil
	case "Read":
		m := reCatRead.FindStringSubmatch(strings.TrimSpace(cmd))
		if m == nil {
			break
		}
		var output json.RawMessage
		if stdout != "" {
			if raw, err := json.Marshal(stdout); err == nil {
				output = raw
			}
		}
		return "Read", marshalRelativized(map[string]string{
			"file_path": relPath(m[1], cwd),
		}, cwd), output
	case "Grep":
		args := splitShellArgs(cmd)
		input := parseRgArgs(args)
		if input == nil {
			break
		}
		relativizeValue(input, cwd)
		var output json.RawMessage
		if stdout != "" {
			output = buildGrepOutput(input, stdout, nonEmptyLines(stdout))
		}
		return "Grep", mustJSON(input), output
	}
	// 其余保持 Bash 形态
	in := map[string]interface{}{}
	if cmd != "" {
		in["command"] = cmd
	}
	return "Bash", marshalRelativized(in, cwd), marshalRelativized(sanitized, cwd)
}

// RebuildToolName 把 shell 命令分类为应重建的结构化工具名；其余保持 Bash。
// 规则（M2 高频路径）：cat 无重定向→Read；cat <<'EOF' > path→Write；
// rg 可解析出 pattern→Grep；apply_patch 正文含 Update/Add/Delete File→Edit。
func RebuildToolName(cmd string) string {
	if reHeredocWrite.MatchString(cmd) {
		return "Write"
	}
	if reCatRead.MatchString(strings.TrimSpace(cmd)) {
		return "Read"
	}
	if args := splitShellArgs(cmd); len(args) > 0 && args[0] == "rg" && parseRgArgs(args) != nil {
		return "Grep"
	}
	if isApplyPatch(cmd) {
		return "Edit"
	}
	return "Bash"
}

func isApplyPatch(cmd string) bool {
	return strings.Contains(cmd, "*** Update File:") ||
		strings.Contains(cmd, "*** Add File:") ||
		strings.Contains(cmd, "*** Delete File:")
}

var (
	reHeredocWrite = regexp.MustCompile(`(?s)^cat\s+<<'EOF'\s+>\s+(\S+)\s*\n([\s\S]*?)EOF$`)
	reCatRead      = regexp.MustCompile(`^cat\s+(\S+)$`)
	reExecExitCode = regexp.MustCompile(`Process exited with code (\d+)`)
	reExecWallTime = regexp.MustCompile(`Wall time: ([\d.]+) seconds`)
	reExecOutput   = regexp.MustCompile(`(?s)Output:\n([\s\S]*)$`)
)

// sanitizeExecOutput 把 function_call_output.output 归一为
// {stdout?, stderr?, exitCode?, durationSeconds?}。
// 新格式为一段文本（Chunk ID / Wall time / Process exited with code / Output:\n…）；
// 旧格式为对象（stdout/stderr/metadata）。
// sanitizeExecOutput 把 function_call_output.output 归一为
// {stdout?, stderr?, exitCode?, durationSeconds?}。
// output 是 JSON 字符串：内容可解析为对象时按旧 shell 对象格式处理（fork parseJsonString），
// 否则按新 exec 文本格式（Chunk ID / Wall time / Process exited with code / Output:\n…）；
// output 直接是对象时同样按旧格式处理。
func sanitizeExecOutput(raw json.RawMessage) map[string]interface{} {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		var obj map[string]interface{}
		if json.Unmarshal([]byte(text), &obj) == nil {
			return sanitizeShellObject(obj)
		}
		return sanitizeExecText(text)
	}
	var obj map[string]interface{}
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return sanitizeShellObject(obj)
}

// sanitizeExecText 解析新 exec_command 文本输出格式。
func sanitizeExecText(text string) map[string]interface{} {
	out := map[string]interface{}{}
	if m := reExecExitCode.FindStringSubmatch(text); m != nil {
		if code, err := strconv.Atoi(m[1]); err == nil {
			out["exitCode"] = code
		}
	}
	if m := reExecWallTime.FindStringSubmatch(text); m != nil {
		if d, err := strconv.ParseFloat(m[1], 64); err == nil && d > 0 {
			out["durationSeconds"] = d
		}
	}
	if m := reExecOutput.FindStringSubmatch(text); m != nil {
		if s := strings.TrimSpace(m[1]); s != "" {
			out["stdout"] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// sanitizeShellObject 解析旧 shell 对象格式（stdout/stderr/metadata）。
func sanitizeShellObject(obj map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	if s := stringField(obj, "stdout"); s != "" {
		out["stdout"] = s
	} else if s := stringField(obj, "output"); s != "" {
		out["stdout"] = s
	}
	if s := stringField(obj, "stderr"); s != "" {
		out["stderr"] = s
	}
	if code := intField(obj, "exit_code"); code != nil {
		out["exitCode"] = *code
	} else if meta, ok := obj["metadata"].(map[string]interface{}); ok {
		if code := intField(meta, "exit_code"); code != nil {
			out["exitCode"] = *code
		}
		if d := floatField(meta, "duration_seconds"); d != nil && *d > 0 {
			out["durationSeconds"] = *d
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// sanitizeApplyPatchOutput 把 custom_tool_call_output.output（JSON 字符串包对象）
// 归一为 {message, exitCode?, durationSeconds?}。
func sanitizeApplyPatchOutput(raw json.RawMessage) map[string]interface{} {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) != nil || text == "" {
		return nil
	}
	var obj map[string]interface{}
	if json.Unmarshal([]byte(text), &obj) != nil {
		return nil
	}
	out := map[string]interface{}{}
	if s := stringField(obj, "output"); s != "" {
		out["message"] = s
	}
	if meta, ok := obj["metadata"].(map[string]interface{}); ok {
		if code := intField(meta, "exit_code"); code != nil {
			out["exitCode"] = *code
		}
		if d := floatField(meta, "duration_seconds"); d != nil && *d > 0 {
			out["durationSeconds"] = *d
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseApplyPatch 把 apply_patch 的 patch 正文解析为 {file_path, diff}：
// 去掉 "*** " 头尾行，其余行按序拼成 diff；file_path 取自 Update/Add/Delete File 标记。
func parseApplyPatch(patch string, cwd string) (filePath, diff string, ok bool) {
	var diffLines []string
	for _, line := range strings.Split(patch, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if strings.HasPrefix(trimmed, "*** ") {
			if m := rePatchFile.FindStringSubmatch(trimmed); m != nil {
				filePath = strings.TrimSpace(m[1])
			}
			continue
		}
		diffLines = append(diffLines, trimmed)
	}
	diff = strings.TrimSpace(strings.Join(diffLines, "\n"))
	if diff != "" {
		diff += "\n"
	}
	if filePath == "" && diff == "" {
		return "", "", false
	}
	return filePath, diff, true
}

var rePatchFile = regexp.MustCompile(`^\*\*\* (?:Update|Add|Delete) File: (.+)$`)

// splitShellArgs 是引号感知的 shell 参数切分（fork splitShellArgs 语义）。
func splitShellArgs(command string) []string {
	var args []string
	var current strings.Builder
	var quote byte
	escapeNext := false
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if escapeNext {
			current.WriteByte(ch)
			escapeNext = false
			continue
		}
		if ch == '\\' && quote != '\'' {
			escapeNext = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				current.WriteByte(ch)
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
			continue
		}
		current.WriteByte(ch)
	}
	if current.Len() > 0 {
		args = append(args, current.String())
	}
	return args
}

// parseRgArgs 解析 rg 命令行参数为 Grep 结构化输入；无法提取 pattern 返回 nil。
func parseRgArgs(args []string) map[string]interface{} {
	if len(args) < 2 {
		return nil
	}
	input := map[string]interface{}{}
	pattern, path := "", ""
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			next := func() string {
				if i+1 < len(args) {
					i++
					return args[i]
				}
				return ""
			}
			switch arg {
			case "-i":
				input["-i"] = true
			case "-U":
				input["multiline"] = true
			case "-A", "-B", "-C":
				if v := next(); v != "" {
					input[arg] = v
				}
			case "-l", "--files-with-matches":
				input["output_mode"] = "files_with_matches"
			case "-c", "--count":
				input["output_mode"] = "count"
			case "-g", "--glob":
				if v := next(); v != "" {
					input["glob"] = v
				}
			case "-t", "--type":
				if v := next(); v != "" {
					input["type"] = v
				}
			case "-e", "--regexp":
				if v := next(); v != "" {
					pattern = v
				}
			}
			continue
		}
		if pattern == "" {
			pattern = arg
			continue
		}
		if path == "" {
			path = arg
		}
	}
	if pattern == "" {
		return nil
	}
	input["pattern"] = pattern
	if path != "" {
		input["path"] = path
	}
	return input
}

// buildGrepOutput 按输出模式组装 Grep 的 output。
func buildGrepOutput(input map[string]interface{}, stdout string, lines []string) json.RawMessage {
	if input["output_mode"] == "files_with_matches" {
		return mustJSON(map[string]interface{}{
			"mode":       "files_with_matches",
			"filenames":  lines,
			"numMatches": len(lines),
		})
	}
	return mustJSON(map[string]interface{}{
		"mode":       "content",
		"content":    stdout,
		"numMatches": len(lines),
		"numLines":   len(lines),
	})
}

// ---------------------------------------------------------------------------
// path / json helpers

// relPath 把 cwd 下的绝对路径折叠为 ./relative（fork relativizePath 的常用分支）。
func relPath(p, cwd string) string {
	if cwd == "" || p == "" {
		return p
	}
	if p == cwd {
		return "."
	}
	if strings.HasPrefix(p, cwd+"/") {
		return "./" + p[len(cwd)+1:]
	}
	return p
}

// relativizeValue 遍历 JSON 树，把字符串值里出现的 cwd 前缀替换为 ./
// （fork paths.ts relativizePaths 语义：cwd+"/"→"./"，裸 cwd→"."）。
func relativizeValue(v interface{}, cwd string) {
	if cwd == "" {
		return
	}
	cwdSlash := cwd
	if !strings.HasSuffix(cwdSlash, "/") {
		cwdSlash += "/"
	}
	cwdBare := strings.TrimSuffix(cwdSlash, "/")
	var walk func(interface{}) interface{}
	walk = func(v interface{}) interface{} {
		switch t := v.(type) {
		case string:
			if strings.Contains(t, cwdSlash) {
				return strings.ReplaceAll(t, cwdSlash, "./")
			}
			if strings.Contains(t, cwdBare) {
				return strings.ReplaceAll(t, cwdBare, ".")
			}
			return t
		case map[string]interface{}:
			for k, item := range t {
				t[k] = walk(item)
			}
			return t
		case []interface{}:
			for i, item := range t {
				t[i] = walk(item)
			}
			return t
		}
		return v
	}
	walk(v)
}

// marshalRelativized 序列化并就地相对化（无内容时返回 nil）。
func marshalRelativized(v interface{}, cwd string) json.RawMessage {
	relativizeValue(v, cwd)
	if m, ok := v.(map[string]interface{}); ok && len(m) == 0 {
		return nil
	}
	return mustJSON(v)
}

func mustJSON(v interface{}) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func nonEmptyLines(s string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func stringField(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func intField(m map[string]interface{}, key string) *int64 {
	if m == nil {
		return nil
	}
	switch v := m[key].(type) {
	case float64:
		n := int64(v)
		return &n
	}
	return nil
}

func floatField(m map[string]interface{}, key string) *float64 {
	if m == nil {
		return nil
	}
	if v, ok := m[key].(float64); ok {
		return &v
	}
	return nil
}
