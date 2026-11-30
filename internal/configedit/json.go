package configedit

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// JSON 两级成员编辑：顶层对象的一个表（如 mcpServers）的成员级 set/del。
// 只动目标成员的字节区间，文件其余内容（键顺序、缩进、换行风格、其他顶层键）
// 原样保留。BOM 在 Go 的 json.Valid 下非法——lumen 不编辑带 BOM 的文件，
// 遇到直接报错（Claude Code 自己写的文件没有 BOM）。

// jsonMember 是扫描出的一个对象成员：[KeyStart, ValEnd) 覆盖 "key":<value> 全部字节。
type jsonMember struct {
	Key      string // 解码后的键名
	KeyStart int
	ValEnd   int
}

// jsonScanObject 从 objStart（必须指向 '{'）扫出一个对象的成员与其闭合位置。
// 字符串感知：字符串里的 {}",' 都不参与结构。
func jsonScanObject(raw []byte, objStart int) (members []jsonMember, objEnd int, err error) {
	if raw[objStart] != '{' {
		return nil, 0, fmt.Errorf("json: 位置 %d 不是对象起点", objStart)
	}
	i := objStart + 1
	skipWS := func(i int) int {
		for i < len(raw) {
			switch raw[i] {
			case ' ', '\t', '\r', '\n':
				i++
			default:
				return i
			}
		}
		return i
	}
	i = skipWS(i)
	if i >= len(raw) {
		return nil, 0, fmt.Errorf("json: 对象未闭合")
	}
	if raw[i] == '}' {
		return nil, i, nil
	}
	for {
		if raw[i] != '"' {
			return nil, 0, fmt.Errorf("json: 位置 %d 期待成员键", i)
		}
		keyEnd, err := jsonScanString(raw, i)
		if err != nil {
			return nil, 0, err
		}
		keyStart := i
		var key string
		if err := json.Unmarshal(raw[keyStart:keyEnd], &key); err != nil {
			return nil, 0, fmt.Errorf("json: 键解码失败: %w", err)
		}
		i = skipWS(keyEnd)
		if i >= len(raw) || raw[i] != ':' {
			return nil, 0, fmt.Errorf("json: 位置 %d 期待 ':'", i)
		}
		i = skipWS(i + 1)
		valEnd, err := jsonScanValue(raw, i)
		if err != nil {
			return nil, 0, err
		}
		members = append(members, jsonMember{Key: key, KeyStart: keyStart, ValEnd: valEnd})
		i = skipWS(valEnd)
		if i >= len(raw) {
			return nil, 0, fmt.Errorf("json: 对象未闭合")
		}
		switch raw[i] {
		case ',':
			i = skipWS(i + 1)
			if i < len(raw) && raw[i] == '}' { // 尾逗号容错（Claude Code 不写，但手工编辑常见）
				return members, i, nil
			}
		case '}':
			return members, i, nil
		default:
			return nil, 0, fmt.Errorf("json: 位置 %d 期待 ',' 或 '}'", i)
		}
	}
}

// jsonScanString 返回字符串 token 的结束位置（闭引号之后）。
func jsonScanString(raw []byte, start int) (int, error) {
	if start >= len(raw) || raw[start] != '"' {
		return 0, fmt.Errorf("json: 位置 %d 不是字符串", start)
	}
	for i := start + 1; i < len(raw); {
		switch raw[i] {
		case '\\':
			// 转义：\" \ \/ \b \f \n \r \t \uXXXX。用 utf8.DecodeRune 处理多字节。
			if i+1 >= len(raw) {
				return 0, fmt.Errorf("json: 字符串未闭合")
			}
			if raw[i+1] == 'u' {
				if i+6 > len(raw) {
					return 0, fmt.Errorf("json: 坏的 \\u 转义")
				}
				i += 6
				continue
			}
			i += 2
		case '"':
			return i + 1, nil
		default:
			_, size := utf8.DecodeRune(raw[i:])
			i += size
		}
	}
	return 0, fmt.Errorf("json: 字符串未闭合")
}

// jsonScanValue 从 start 扫一个任意 JSON 值，返回结束位置（不含）。顶层调用
// 只发生在对象成员处，所以不需要处理顶层垃圾。
func jsonScanValue(raw []byte, start int) (int, error) {
	switch c := raw[start]; {
	case c == '"':
		return jsonScanString(raw, start)
	case c == '{' || c == '[':
		depth := 0
		for i := start; i < len(raw); {
			switch raw[i] {
			case '"':
				end, err := jsonScanString(raw, i)
				if err != nil {
					return 0, err
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, nil
				}
			}
			i++
		}
		return 0, fmt.Errorf("json: 容器未闭合")
	default:
		// 字面量或数字：读到结构字符为止
		i := start
		for i < len(raw) {
			switch raw[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return i, nil
			}
			i++
		}
		return i, nil
	}
}

// jsonSplice 把 raw[a:b] 替换为 ins，返回新字节切片。
func jsonSplice(raw []byte, a, b int, ins []byte) []byte {
	out := make([]byte, 0, len(raw)-(b-a)+len(ins))
	out = append(out, raw[:a]...)
	out = append(out, ins...)
	out = append(out, raw[b:]...)
	return out
}

// jsonEncodeKey 把键编码成带引号的 token。
func jsonEncodeKey(key string) []byte {
	b, _ := json.Marshal(key)
	return b
}

// SetJSONMember 设置 raw（整个文件）顶层 table 对象里的 key 成员为 value
// （已编码的 JSON 字节）。table 不存在则连表一起插入；key 不存在则插入。
// 原文件必须整体合法；改完后再次校验，不合法就拒绝（不产出坏文件）。
func SetJSONMember(raw []byte, table, key string, value []byte) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("json: 文件不是合法 JSON，拒绝编辑")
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
		if m.Key != table {
			continue
		}
		// 表存在：定位它的值对象
		vs := jsonFindValueStartAt(raw, m)
		tMembers, _, err := jsonScanObject(raw, vs)
		if err != nil {
			return nil, fmt.Errorf("json: %s 的值不是对象", table)
		}
		for _, tm := range tMembers {
			if tm.Key == key {
				ins := append(append(jsonEncodeKey(key), ':'), value...)
				return jsonGate(jsonSplice(raw, tm.KeyStart, tm.ValEnd, ins))
			}
		}
		// 插入：紧跟 '{' 之后（成为第一个成员），原有成员补逗号
		ins := append(append(jsonEncodeKey(key), ':'), value...)
		if len(tMembers) > 0 {
			ins = append(ins, ',')
		}
		return jsonGate(jsonSplice(raw, vs+1, vs+1, ins))
	}
	// 表不存在：整表插入为顶层第一个成员
	entry := append(append(jsonEncodeKey(key), ':'), value...)
	tableVal := append(append([]byte{'{'}, entry...), '}')
	ins := append(append(jsonEncodeKey(table), ':'), tableVal...)
	if len(top) > 0 {
		ins = append(ins, ',')
	}
	return jsonGate(jsonSplice(raw, start+1, start+1, ins))
}

// jsonGate 是 Set/DelJSONMember 的出口门禁：splice 后整体必须仍是合法
// JSON，不合法就拒绝（不产出坏文件）。
func jsonGate(out []byte) ([]byte, error) {
	if !json.Valid(out) {
		return nil, fmt.Errorf("json: 编辑后不是合法 JSON，拒绝写入")
	}
	return out, nil
}

// DelJSONMember 删除顶层 table 对象里的 key 成员。changed=false 表示本来
// 就没有（调用方按"目标已不存在，直接成功"处理，主设计 §7.5）。
func DelJSONMember(raw []byte, table, key string) (out []byte, changed bool, err error) {
	if !json.Valid(raw) {
		return nil, false, fmt.Errorf("json: 文件不是合法 JSON，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, jsonFindValueStart(raw))
	if err != nil {
		return nil, false, err
	}
	for _, m := range top {
		if m.Key != table {
			continue
		}
		vs := jsonFindValueStartAt(raw, m)
		tMembers, _, err := jsonScanObject(raw, vs)
		if err != nil {
			return nil, false, fmt.Errorf("json: %s 的值不是对象", table)
		}
		for i, tm := range tMembers {
			if tm.Key != key {
				continue
			}
			a, b := tm.KeyStart, tm.ValEnd
			// 连同后面的逗号一起删；若它是最后一个成员则连同前面的逗号
			if i+1 < len(tMembers) {
				b = nextByteIndex(raw, tm.ValEnd, ',') // 逗号必然紧随（skipWS 后）
				if b < 0 {
					b = tm.ValEnd
				} else {
					b++
				}
			} else if i > 0 {
				a = prevComma(raw, tMembers[i-1].ValEnd, tm.KeyStart)
			}
			out, gerr := jsonGate(jsonSplice(raw, a, b, nil))
			if gerr != nil {
				return nil, false, gerr
			}
			return out, true, nil
		}
		return raw, false, nil
	}
	return raw, false, nil
}

// jsonFindValueStart 返回文件第一个非空白字节的位置（应为 '{'）。
func jsonFindValueStart(raw []byte) int {
	for i, c := range raw {
		switch c {
		case ' ', '\t', '\r', '\n':
		default:
			return i
		}
	}
	return len(raw)
}

// jsonFindValueStartAt 返回成员 m 冒号之后的第一个非空白位置（值起点）。
func jsonFindValueStartAt(raw []byte, m jsonMember) int {
	i := m.KeyStart
	for i < len(raw) && raw[i] != ':' {
		i++
	}
	i++
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// nextByteIndex 返回 from 起第一个等于 c 的字节位置，找不到 -1。
func nextByteIndex(raw []byte, from int, c byte) int {
	for i := from; i < len(raw); i++ {
		if raw[i] == c {
			return i
		}
	}
	return -1
}

// prevComma 在 [lo, hi) 里找最后一个逗号（删最后成员时清理它前面的逗号）。
func prevComma(raw []byte, lo, hi int) int {
	for i := hi - 1; i >= lo; i-- {
		if raw[i] == ',' {
			return i
		}
	}
	return lo
}
