package configedit

import (
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// TOML 表级编辑：整块替换或删除一个表及其子表，其余行（注释、顺序、引号风格）
// 原样保留。go-toml/v2 只做编辑后的合法性门禁（解析失败拒绝产出），不参与改写。
// 换行统一 LF：lumen 写入的 config.toml 由我们全程管理（不存在 CRLF 历史包袱），
// 读进来先把 \r\n 归一。

// tomlRange 是一个表块在行切片里的闭区间 [start, end]。
type tomlRange struct{ start, end int }

// tomlHeaderKey 解析一行表头（含 [[…]] 数组表头）的点分键；非表头返回 (nil,false)。
// 定位配对闭括号时跳过引号段（引号里的 ] 不参与结构，如 [mcp_servers."a]b"]），
// 闭括号之后只接受空白与 # 注释（注释读到行尾，不解析内容）。其余一律不算表头：
// 表头尾注释在真实 Codex 配置里常见，多行数组值里行首恰为 [ 的行也必须放行——
// 误定界交由编辑后的 tomlValid 门禁兜底（产出非法即拒绝），扫描器自身不硬拒任何行。
func tomlHeaderKey(line string) ([]string, bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "[") {
		return nil, false
	}
	array := strings.HasPrefix(t, "[[")
	open := 1
	if array {
		open = 2
	}
	end := matchTOMLCloser(t, open, array)
	if end < 0 {
		return nil, false // 括号未闭合：不是表头
	}
	rest := strings.TrimSpace(t[end:])
	if rest != "" && rest[0] != '#' {
		return nil, false // 闭括号后不是空白/注释：数组内容或坏行
	}
	inner := strings.TrimSpace(t[open : end-1])
	if array {
		inner = strings.TrimSpace(t[open : end-2])
	}
	if inner == "" {
		return nil, false // [] 或 [[]]：只可能是多行数组值里的元素
	}
	parts, err := splitTOMLKey(inner)
	if err != nil {
		return nil, false // 键切不动（如 [[1, 2]] 数组元素）：不是表头
	}
	return parts, array
}

// matchTOMLCloser 从 s[open:] 找与行首括号配对的闭括号，返回闭括号之后的
// 下标；找不到返回 -1。引号段（双引号基本字符串与单引号字面量字符串）整体跳过，
// 引号里的 ] 或 ]] 不参与配对。
func matchTOMLCloser(s string, open int, array bool) int {
	i := open
	for i < len(s) {
		switch c := s[i]; {
		case c == '"':
			end, err := scanBasicString(s, i)
			if err != nil {
				return -1
			}
			i = end
		case c == '\'':
			end, err := scanLiteralString(s, i)
			if err != nil {
				return -1
			}
			i = end
		case array && c == ']' && i+1 < len(s) && s[i+1] == ']':
			return i + 2
		case !array && c == ']':
			return i + 1
		default:
			i++
		}
	}
	return -1
}

// splitTOMLKey 把表头点分键切成段：裸键 [A-Za-z0-9_-]+、基本字符串 "…" 或字面量字符串 '…'。
func splitTOMLKey(s string) ([]string, error) {
	var parts []string
	i := 0
	for {
		i = skipTOMLWS(s, i)
		if i >= len(s) {
			return nil, fmt.Errorf("toml: 键意外结束")
		}
		if s[i] == '"' {
			end, err := scanBasicString(s, i)
			if err != nil {
				return nil, err
			}
			unq, err := unquoteBasic(s[i+1 : end-1])
			if err != nil {
				return nil, err
			}
			parts = append(parts, unq)
			i = skipTOMLWS(s, end)
		} else if s[i] == '\'' {
			end, err := scanLiteralString(s, i)
			if err != nil {
				return nil, err
			}
			parts = append(parts, s[i+1:end-1])
			i = skipTOMLWS(s, end)
		} else {
			j := i
			for j < len(s) && isBareChar(s[j]) {
				j++
			}
			if j == i {
				return nil, fmt.Errorf("toml: 键里有意外字符 %q", s[i])
			}
			parts = append(parts, s[i:j])
			i = skipTOMLWS(s, j)
		}
		if i >= len(s) {
			return parts, nil
		}
		if s[i] != '.' {
			return nil, fmt.Errorf("toml: 键段之间期待 '.'")
		}
		i++
	}
}

func skipTOMLWS(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func isBareChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// scanBasicString 返回从 start（指向开引号）的字符串结束位置（闭引号之后）。
func scanBasicString(s string, start int) (int, error) {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // 跳过被转义的字符
		case '"':
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("toml: 字符串未闭合")
}

// scanLiteralString 返回从 start（指向开单引号）的 TOML 字面量字符串结束位置（闭单引号之后）。
// TOML 字面量字符串不做反斜杠转义（Windows 路径常见，如 [projects.'C:\Users\foo']）。
func scanLiteralString(s string, start int) (int, error) {
	for i := start + 1; i < len(s); i++ {
		if s[i] == '\'' {
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("toml: 字面量字符串未闭合")
}

func unquoteBasic(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			return "", fmt.Errorf("toml: 转义未结束")
		}
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		default:
			return "", fmt.Errorf("toml: 不支持的转义 \\%c", s[i])
		}
	}
	return b.String(), nil
}

// TOMLQuoteString 把任意字符串编码为 TOML 基本字符串字面量（含引号）。
func TOMLQuoteString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TOMLTableKey 渲染表头用的点分键：裸段原样，含其他字符的段加引号。
func TOMLTableKey(name []string) string {
	parts := make([]string, len(name))
	for i, p := range name {
		if isBareName(p) {
			parts[i] = p
		} else {
			parts[i] = TOMLQuoteString(p)
		}
	}
	return strings.Join(parts, ".")
}

func isBareName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isBareChar(s[i]) {
			return false
		}
	}
	return true
}

// tomlTableRange 在行切片里找 name 表（含其全部子表）的闭区间。同名数组表
// 报错拒绝（照 magpie 语义：数组表语义与单表替换冲突）。
func tomlTableRange(lines []string, name []string) (tomlRange, bool, error) {
	want := strings.Join(name, ".")
	var found *tomlRange
	for i, line := range lines {
		parts, array := tomlHeaderKey(line)
		if parts == nil {
			continue
		}
		got := strings.Join(parts, ".")
		if got == want && array {
			return tomlRange{}, false, fmt.Errorf("toml: %s 是数组表，不支持", want)
		}
		if got == want {
			r := tomlRange{start: i, end: len(lines) - 1}
			found = &r
			continue
		}
		if found != nil {
			// 不是 want 的子表（want. 前缀）→ 块到此为止。前缀比较用
			// got[:len(want)] == want 且下一个字符是 '.'，防 mcp_servers.a
			// 误吞 mcp_servers.ab。
			if !strings.HasPrefix(got, want+".") {
				found.end = i - 1
				break
			}
		}
	}
	if found != nil {
		return *found, true, nil
	}
	return tomlRange{}, false, nil
}

// SetTOMLTable 把 raw 里 name 表的整块（含子表）替换为 lines；表不存在则在
// 文件末尾追加（前面补一个空行）。编辑后整体解析校验，失败拒绝。
func SetTOMLTable(raw []byte, name []string, lines []string) ([]byte, error) {
	src := splitTOMLLines(raw)
	r, found, err := tomlTableRange(src, name)
	if err != nil {
		return nil, err
	}
	var out []string
	if found {
		out = append(out, src[:r.start]...)
		out = append(out, lines...)
		out = append(out, src[r.end+1:]...)
	} else {
		out = append(out, src...)
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, lines...)
	}
	res := []byte(strings.Join(out, "\n"))
	if !tomlValid(res) {
		return nil, fmt.Errorf("toml: 编辑后解析失败，拒绝写入")
	}
	return res, nil
}

// DelTOMLTable 删除 name 表及其子表的整块；没有则 changed=false。
func DelTOMLTable(raw []byte, name []string) ([]byte, bool, error) {
	src := splitTOMLLines(raw)
	r, found, err := tomlTableRange(src, name)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return raw, false, nil
	}
	out := append(append([]string{}, src[:r.start]...), src[r.end+1:]...)
	res := []byte(strings.Join(out, "\n"))
	if !tomlValid(res) {
		return nil, false, fmt.Errorf("toml: 编辑后解析失败，拒绝写入")
	}
	return res, true, nil
}

// splitTOMLLines 按 \n 切行并归一 CRLF（见包注释）。
func splitTOMLLines(raw []byte) []string {
	return strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
}

// tomlValid 用 go-toml/v2 做整文件解析门禁。
func tomlValid(raw []byte) bool {
	var v map[string]any
	return toml.Unmarshal(raw, &v) == nil
}
