package configedit

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// 多级 JSON 成员编辑与 JSONC/JSON5 严格化。
//
// 与 SetJSONMember 的分工：那个函数只认「顶层对象的一个表 + 表里一个键」，
// 这里按任意父对象路径编辑（ZCode 的 mcp.servers、OpenCode 的 mcp 都是嵌套键）。
// 仍然只动目标成员的字节区间，其余内容逐字节保留。
//
// 带注释的文件（Qoder 的 settings.json）先经 SanitizeJSONC 严格化：注释替换成
// 等长空格、尾逗号替换成空格，再走同一套 splice。注释会丢（与 hook 安装同款），
// 但文件结构与未改区域保留。JSON5 的单引号/无引号键不支持——严格化后不是合法
// JSON 就拒绝，绝不整文件重写。

// SetJSONMemberAt 把 parent 对象（路径 path）里的 name 成员设为 value。
// path 为空表示文件顶层对象；中间对象不存在时按剩余路径补建。
func SetJSONMemberAt(raw []byte, path []string, name string, value []byte) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("json: 文件不是合法 JSON，拒绝编辑")
	}
	if len(path) == 0 {
		return jsonSetTopMember(raw, name, value)
	}
	start := jsonFindValueStart(raw)
	if start >= len(raw) || raw[start] != '{' {
		return nil, fmt.Errorf("json: 文件顶层不是对象，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, start)
	if err != nil {
		return nil, err
	}
	for _, m := range top {
		if m.Key != path[0] {
			continue
		}
		vs := jsonFindValueStartAt(raw, m)
		if vs >= len(raw) || raw[vs] != '{' {
			return nil, fmt.Errorf("json: %s 的值不是对象", path[0])
		}
		ve, err := jsonScanValue(raw, vs)
		if err != nil {
			return nil, err
		}
		sub, err := SetJSONMemberAt(raw[vs:ve], path[1:], name, value)
		if err != nil {
			return nil, err
		}
		return jsonGate(jsonSplice(raw, vs, ve, sub))
	}
	sub, err := buildJSONPath(path[1:], name, value)
	if err != nil {
		return nil, err
	}
	return jsonSetTopMember(raw, path[0], sub)
}

// DelJSONMemberAt 删除 parent 对象（路径 path）里的 name 成员。changed=false
// 表示父对象或成员本来就不存在。
func DelJSONMemberAt(raw []byte, path []string, name string) (out []byte, changed bool, err error) {
	if !json.Valid(raw) {
		return nil, false, fmt.Errorf("json: 文件不是合法 JSON，拒绝编辑")
	}
	if len(path) == 0 {
		return jsonDelTopMember(raw, name)
	}
	start := jsonFindValueStart(raw)
	if start >= len(raw) || raw[start] != '{' {
		return nil, false, fmt.Errorf("json: 文件顶层不是对象，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, start)
	if err != nil {
		return nil, false, err
	}
	for _, m := range top {
		if m.Key != path[0] {
			continue
		}
		vs := jsonFindValueStartAt(raw, m)
		if vs >= len(raw) || raw[vs] != '{' {
			return nil, false, fmt.Errorf("json: %s 的值不是对象", path[0])
		}
		ve, err := jsonScanValue(raw, vs)
		if err != nil {
			return nil, false, err
		}
		sub, changed, err := DelJSONMemberAt(raw[vs:ve], path[1:], name)
		if err != nil || !changed {
			return raw, changed, err
		}
		out, err := jsonGate(jsonSplice(raw, vs, ve, sub))
		return out, err == nil, err
	}
	return raw, false, nil
}

// buildJSONPath 为缺失的对象生成 JSON：buildJSONPath(["servers"], name, v)
// 得到 {"servers":{"<name>":v}}；路径为空时得到 {"<name>":v}。
func buildJSONPath(path []string, name string, value []byte) ([]byte, error) {
	entry := append(append(jsonEncodeKey(name), ':'), value...)
	obj := append(append([]byte{'{'}, entry...), '}')
	for i := len(path) - 1; i >= 0; i-- {
		obj = append(append(append(append([]byte{'{'}, jsonEncodeKey(path[i])...), ':'), obj...), '}')
	}
	return obj, nil
}

// jsonSetTopMember 设置顶层对象的一个成员。键不存在时插到最前面。
func jsonSetTopMember(raw []byte, key string, value []byte) ([]byte, error) {
	start := jsonFindValueStart(raw)
	if start >= len(raw) || raw[start] != '{' {
		return nil, fmt.Errorf("json: 文件顶层不是对象，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, start)
	if err != nil {
		return nil, err
	}
	for _, m := range top {
		if m.Key == key {
			ins := append(append(jsonEncodeKey(key), ':'), value...)
			return jsonGate(jsonSplice(raw, m.KeyStart, m.ValEnd, ins))
		}
	}
	ins := append(append(jsonEncodeKey(key), ':'), value...)
	if len(top) > 0 {
		ins = append(ins, ',')
	}
	return jsonGate(jsonSplice(raw, start+1, start+1, ins))
}

// jsonDelTopMember 删除顶层对象的一个成员。
func jsonDelTopMember(raw []byte, key string) ([]byte, bool, error) {
	start := jsonFindValueStart(raw)
	if start >= len(raw) || raw[start] != '{' {
		return nil, false, fmt.Errorf("json: 文件顶层不是对象，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, start)
	if err != nil {
		return nil, false, err
	}
	for i, m := range top {
		if m.Key != key {
			continue
		}
		a, b := m.KeyStart, m.ValEnd
		if i+1 < len(top) {
			b = nextByteIndex(raw, m.ValEnd, ',')
			if b < 0 {
				b = m.ValEnd
			} else {
				b++
			}
		} else if i > 0 {
			a = prevComma(raw, top[i-1].ValEnd, m.KeyStart)
		}
		out, err := jsonGate(jsonSplice(raw, a, b, nil))
		if err != nil {
			return nil, false, err
		}
		return out, true, nil
	}
	return raw, false, nil
}

// ErrUnsupportedJSON 表示文件严格化后仍不是合法 JSON（JSON5 的无引号键、
// 单引号字符串等）。调用方备份后拒绝编辑，不改写文件。
var ErrUnsupportedJSON = fmt.Errorf("json: 严格化后不是合法 JSON")

// SanitizeJSONC 把带注释与尾逗号的文件改成严格 JSON：注释与尾逗号替换成
// 等长空格（保留字节偏移与行号），字符串里的 // 与 /* 不动。结果不合法时
// 返回 ErrUnsupportedJSON。
func SanitizeJSONC(raw []byte) ([]byte, error) {
	out := bytes.Clone(raw)
	inString := false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '/':
			if i+1 >= len(out) {
				continue
			}
			switch out[i+1] {
			case '/':
				for i < len(out) && out[i] != '\n' {
					out[i] = ' '
					i++
				}
				if i < len(out) {
					i-- // 让外层循环停在换行上
				}
			case '*':
				out[i] = ' '
				out[i+1] = ' '
				i += 2
				for i < len(out) {
					if out[i] == '*' && i+1 < len(out) && out[i+1] == '/' {
						out[i] = ' '
						out[i+1] = ' '
						i++
						break
					}
					if out[i] != '\n' {
						out[i] = ' '
					}
					i++
				}
			}
		}
	}
	// 尾逗号：后面（跳过空白）是 } 或 ] 时替换成空格。
	inString = false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c != ',' {
			continue
		}
		j := i + 1
		for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\r' || out[j] == '\n') {
			j++
		}
		if j < len(out) && (out[j] == '}' || out[j] == ']') {
			out[i] = ' '
		}
	}
	if !json.Valid(out) {
		return nil, ErrUnsupportedJSON
	}
	return out, nil
}
