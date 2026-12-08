package configedit

import (
	"bytes"
	"fmt"
	"strings"
)

// YAML 顶层块编辑（Hermes 的 mcp_servers、DSH 的 insert）。
//
// 不引 YAML 依赖，也不整文件重写：只认「顶层键 + 缩进 2 的子项」这一种形状，
// 定位到目标子项后整块替换，其余行逐行保留。生成的块由调用方给全（含首行），
// 这里只做结构校验：不许 tab、首行缩进必须是 2、子项缩进必须大于 2。
//
// 只支持 lumen 自己写出的形状（双引号标量、JSON 流式数组/对象）；读到别的
// 写法时由调用方按解析失败处理，不猜。

// SetYAMLMapEntry 把 topKey 下名为 name 的映射项替换成 lines（首行是
// "  name:"，后续行已带缩进）。不存在则插到块尾。
func SetYAMLMapEntry(raw []byte, topKey, name string, lines []string) ([]byte, error) {
	if err := yamlGateEntry(lines, "  "+name+":", "  "); err != nil {
		return nil, err
	}
	return yamlEditEntry(raw, topKey, "  "+name+":", lines, false)
}

// DelYAMLMapEntry 删除 topKey 下名为 name 的映射项。
func DelYAMLMapEntry(raw []byte, topKey, name string) ([]byte, bool, error) {
	return yamlDeleteEntry(raw, topKey, "  "+name+":", false)
}

// SetYAMLListEntry 把 topKey 列表中 idKey == id 的项替换成 lines（首行是
// "  - idKey: id"）。不存在则插到列表尾。
func SetYAMLListEntry(raw []byte, topKey, idKey, id string, lines []string) ([]byte, error) {
	if err := yamlGateEntry(lines, "  - "+idKey+": "+id, "  - "); err != nil {
		return nil, err
	}
	return yamlEditEntry(raw, topKey, "  - "+idKey+": "+id, lines, true)
}

// DelYAMLListEntry 删除 topKey 列表中 idKey == id 的项。
func DelYAMLListEntry(raw []byte, topKey, idKey, id string) ([]byte, bool, error) {
	return yamlDeleteEntry(raw, topKey, "  - "+idKey+": "+id, true)
}

// YAMLMapEntryBlock 返回 topKey 下 name 项的原始行（含首行），用于读回。
func YAMLMapEntryBlock(raw []byte, topKey, name string) ([]string, bool) {
	lines, _ := yamlSplit(raw)
	start, end, ok := yamlTopBlock(lines, topKey)
	if !ok {
		return nil, false
	}
	i, j, ok := yamlFindEntry(lines, start+1, end, "  "+name+":", false)
	if !ok {
		return nil, false
	}
	return append([]string{}, lines[i:j]...), true
}

// YAMLListEntryBlock 返回 topKey 列表中 idKey == id 的原始行（含首行）。
func YAMLListEntryBlock(raw []byte, topKey, idKey, id string) ([]string, bool) {
	lines, _ := yamlSplit(raw)
	start, end, ok := yamlTopBlock(lines, topKey)
	if !ok {
		return nil, false
	}
	i, j, ok := yamlFindEntry(lines, start+1, end, "  - "+idKey+": "+id, true)
	if !ok {
		return nil, false
	}
	return append([]string{}, lines[i:j]...), true
}

// YAMLMapEntryNames 返回 topKey 块里缩进 2 的映射项名字，按文件顺序。
func YAMLMapEntryNames(raw []byte, topKey string) []string {
	lines, _ := yamlSplit(raw)
	start, end, ok := yamlTopBlock(lines, topKey)
	if !ok {
		return nil
	}
	var out []string
	for i := start + 1; i < end; i++ {
		line := lines[i]
		if yamlIndent(line) != 2 || strings.HasPrefix(line, "- ") {
			continue
		}
		name, rest, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || (rest != "" && rest[0] != ' ') {
			continue
		}
		out = append(out, name)
	}
	return out
}

// YAMLListEntryIDs 返回 topKey 列表里各项的 idKey 值。
func YAMLListEntryIDs(raw []byte, topKey, idKey string) []string {
	lines, _ := yamlSplit(raw)
	start, end, ok := yamlTopBlock(lines, topKey)
	if !ok {
		return nil
	}
	prefix := "- " + idKey + ": "
	var out []string
	for i := start + 1; i < end; i++ {
		line := lines[i]
		if yamlIndent(line) != 2 {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		if v == "" || strings.Contains(v, " #") {
			continue
		}
		out = append(out, v)
	}
	return out
}

func yamlEditEntry(raw []byte, topKey, head string, lines []string, list bool) ([]byte, error) {
	src, crlf := yamlSplit(raw)
	start, end, ok := yamlTopBlock(src, topKey)
	if !ok {
		// 顶层键不存在：整块追加到文件末尾。
		if len(src) > 0 && strings.TrimSpace(src[len(src)-1]) == "" {
			src = src[:len(src)-1]
		}
		src = append(src, topKey+":")
		src = append(src, lines...)
		src = append(src, "")
		return yamlJoin(src, crlf), nil
	}
	i, j, found := yamlFindEntry(src, start+1, end, head, list)
	if !found {
		// 插到块尾；块尾的空行之前。
		at := end
		for at > start+1 && strings.TrimSpace(src[at-1]) == "" {
			at--
		}
		out := append([]string{}, src[:at]...)
		out = append(out, lines...)
		out = append(out, src[at:]...)
		return yamlJoin(out, crlf), nil
	}
	out := append([]string{}, src[:i]...)
	out = append(out, lines...)
	out = append(out, src[j:]...)
	return yamlJoin(out, crlf), nil
}

func yamlDeleteEntry(raw []byte, topKey, head string, list bool) ([]byte, bool, error) {
	src, crlf := yamlSplit(raw)
	start, end, ok := yamlTopBlock(src, topKey)
	if !ok {
		return raw, false, nil
	}
	i, j, found := yamlFindEntry(src, start+1, end, head, list)
	if !found {
		return raw, false, nil
	}
	out := append([]string{}, src[:i]...)
	out = append(out, src[j:]...)
	return yamlJoin(out, crlf), true, nil
}

// yamlSplit 统一成 LF 行，并记住原文件是不是 CRLF。
func yamlSplit(raw []byte) ([]string, bool) {
	crlf := bytes.Contains(raw, []byte("\r\n"))
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	return strings.Split(s, "\n"), crlf
}

func yamlJoin(lines []string, crlf bool) []byte {
	s := strings.Join(lines, "\n")
	if crlf {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	return []byte(s)
}

func yamlIndent(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func yamlIsTop(line string) bool {
	return line != "" && line[0] != ' ' && line[0] != '\t' && line[0] != '#'
}

// yamlTopBlock 找顶层键的行号与块结束（下一个顶层行）。键必须独占一行。
func yamlTopBlock(lines []string, key string) (start, end int, ok bool) {
	for i, line := range lines {
		if !yamlIsTop(line) {
			continue
		}
		t := strings.TrimRight(line, " \t")
		if t != key+":" && !strings.HasPrefix(t, key+": ") && !strings.HasPrefix(t, key+":#") {
			continue
		}
		end = len(lines)
		for j := i + 1; j < len(lines); j++ {
			if yamlIsTop(lines[j]) {
				end = j
				break
			}
		}
		return i, end, true
	}
	return 0, 0, false
}

// yamlFindEntry 在 [lo, hi) 里找以 head 开头的子项，返回 [i, j)。
// list=true 时项之间以缩进 2 的 "- " 分隔；否则以缩进 <= 2 的非空行结束。
func yamlFindEntry(lines []string, lo, hi int, head string, list bool) (i, j int, ok bool) {
	for k := lo; k < hi; k++ {
		line := lines[k]
		if yamlIndent(line) != 2 || !strings.HasPrefix(line, head) {
			continue
		}
		// head 之后必须是行尾或空白/冒号，避免 "a" 命中 "ab"。
		rest := line[len(head):]
		if rest != "" && rest[0] != ' ' && rest[0] != ':' {
			continue
		}
		i = k
		j = hi
		for m := k + 1; m < hi; m++ {
			if list {
				if strings.HasPrefix(lines[m], "  - ") {
					j = m
					break
				}
				continue
			}
			if strings.TrimSpace(lines[m]) != "" && yamlIndent(lines[m]) <= 2 {
				j = m
				break
			}
		}
		return i, j, true
	}
	return 0, 0, false
}

func yamlGateEntry(lines []string, head, prefix string) error {
	if len(lines) == 0 {
		return fmt.Errorf("yaml: 条目为空")
	}
	if lines[0] != head {
		return fmt.Errorf("yaml: 首行必须是 %q，得到 %q", head, lines[0])
	}
	for _, line := range lines {
		if strings.ContainsRune(line, '\t') {
			return fmt.Errorf("yaml: 不允许 tab 缩进")
		}
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if yamlIndent(line) <= 2 {
			return fmt.Errorf("yaml: 子项缩进必须大于 2：%q", line)
		}
	}
	if !strings.HasPrefix(lines[0], prefix) {
		return fmt.Errorf("yaml: 首行缩进不对：%q", lines[0])
	}
	return nil
}
