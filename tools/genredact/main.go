// Command genredact 从 agentlogs 的 secret-patterns.ts 生成 lumen 的全量长尾密钥模式表。
//
// 用法（在 lumen 仓库根目录）：
//
//	go run ./tools/genredact [-src <secret-patterns.ts>] [-out <patterns_full.go>]
//
// 解析 TS 源（只读，绝不写入）中 SECRET_PATTERNS 数组的 {name, regex} 条目。
// regex 字段是 JS 字符串字面量：先按 JS 转义规则反转义得到原始正则文本
// （"\\d"→\d、"\u001b"→ESC 字符、'\/'→/ 等），再逐一 regexp.Compile：
//
//   - 编译成功 → 写入输出文件的 fullPatternsSrc（strconv.Quote 保真，逐字节原样）；
//   - 编译失败（RE2 不支持 lookahead/backref、非法字符类区间等）→ 跳过，
//     并在报告里给出 name + 原因；
//
// compiled < minCompiled（1500）时以非零码退出，防止上游大改后静默丢模式。
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultSrc  = "../agentlogs/packages/shared/src/secret-patterns.ts"
	defaultOut  = "internal/redact/patterns_full.go"
	minCompiled = 1500
)

// entry 是 TS 源里的一个 {name, regex} 条目，regex 已反转义为原始正则文本。
type entry struct {
	name  string
	regex string
	line  int // TS 源中 regex 字段所在行（1 起），供报告定位
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "genredact:", err)
		os.Exit(1)
	}
}

func run() error {
	src := flag.String("src", defaultSrc, "agentlogs secret-patterns.ts 源文件（只读）")
	out := flag.String("out", defaultOut, "输出 Go 文件路径")
	flag.Parse()

	raw, err := os.ReadFile(*src)
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}
	entries, anoms, perr := parseEntries(string(raw))
	if perr != nil {
		return fmt.Errorf("parse source: %w", perr)
	}
	for _, a := range anoms {
		fmt.Fprintf(os.Stderr, "anomaly: %s\n", a)
	}

	var (
		keep      []string
		skipLines []string
	)
	for _, e := range entries {
		if _, err := regexp.Compile(e.regex); err != nil {
			skipLines = append(skipLines, fmt.Sprintf("  SKIP %-42s L%-5d %v\n       pattern: %.160s",
				e.name, e.line, err, e.regex))
			continue
		}
		keep = append(keep, e.regex)
	}

	total := len(entries)
	compiled, skipped := len(keep), total-len(keep)

	fmt.Printf("genredact report\n")
	fmt.Printf("  source:   %s\n", *src)
	fmt.Printf("  total:    %d\n", total)
	fmt.Printf("  compiled: %d\n", compiled)
	fmt.Printf("  skipped:  %d\n", skipped)
	if skipped > 0 {
		fmt.Printf("skipped details (name | line | reason):\n%s\n", strings.Join(skipLines, "\n"))
	}

	if err := writePatternsFile(*out, keep, total, compiled, skipped); err != nil {
		return err
	}
	fmt.Printf("  wrote:    %s (%d patterns)\n", *out, compiled)

	if compiled < minCompiled {
		return fmt.Errorf("compiled %d < required %d — refusing to shrink the full set", compiled, minCompiled)
	}
	return nil
}

// parseEntries 按行扫描 TS 源，抽取 SECRET_PATTERNS 数组中的 name/regex 字符串对。
// 不依赖 TS 解析器：条目形状固定为 { name: "...", regex: "..." , }，
// regex 的值允许换行书写（值在下一行的行首）。interface 声明行（name: string;）
// 被天然跳过（值不是引号开头）。
func parseEntries(src string) (entries []entry, anoms []string, err error) {
	lines := strings.Split(src, "\n")
	var (
		cur    *entry
		wantRe bool // 上一行是裸 "regex:"，值在下一行
	)
	for i, line := range lines {
		ln := i + 1
		t := strings.TrimSpace(line)

		if wantRe {
			wantRe = false
			if isQuoted(t) {
				e, perr := buildEntry(cur, t, ln)
				if perr != nil {
					anoms = append(anoms, fmt.Sprintf("line %d: %v", ln, perr))
				} else {
					entries = append(entries, e)
				}
				cur = nil
			} else {
				anoms = append(anoms, fmt.Sprintf("line %d: bare 'regex:' not followed by a string literal", ln))
			}
			continue
		}

		switch {
		case strings.HasPrefix(t, "name:"):
			if cur != nil {
				anoms = append(anoms, fmt.Sprintf("line %d: new name while previous entry %q has no regex",
					ln, cur.name))
			}
			val := valueOf(t[len("name:"):])
			if !isQuoted(val) {
				cur = nil // interface 声明（name: string;）
				continue
			}
			lit, perr := parseLiteral(val)
			if perr != nil {
				anoms = append(anoms, fmt.Sprintf("line %d: bad name literal: %v", ln, perr))
				cur = nil
				continue
			}
			name, uerr := jsUnescape(lit)
			if uerr != nil {
				anoms = append(anoms, fmt.Sprintf("line %d: bad name escape: %v", ln, uerr))
				cur = nil
				continue
			}
			cur = &entry{name: name}

		case strings.HasPrefix(t, "regex:"):
			val := valueOf(t[len("regex:"):])
			if !isQuoted(val) && val != "" {
				cur = nil // interface 声明（regex: string;）
				continue
			}
			if cur == nil {
				if isQuoted(val) {
					anoms = append(anoms, fmt.Sprintf("line %d: regex without preceding name", ln))
				}
				continue
			}
			if val == "" {
				wantRe = true // 值在下一行
				continue
			}
			e, perr := buildEntry(cur, val, ln)
			if perr != nil {
				anoms = append(anoms, fmt.Sprintf("line %d: %v", ln, perr))
			} else {
				entries = append(entries, e)
			}
			cur = nil
		}
	}
	if cur != nil {
		anoms = append(anoms, fmt.Sprintf("trailing entry %q has no regex", cur.name))
	}
	return entries, anoms, nil
}

// buildEntry 解析 regex 字面量并反转义为原始正则文本。
func buildEntry(cur *entry, literal string, ln int) (entry, error) {
	if cur == nil {
		return entry{}, errors.New("regex without name")
	}
	lit, err := parseLiteral(literal)
	if err != nil {
		return entry{}, err
	}
	txt, err := jsUnescape(lit)
	if err != nil {
		return entry{}, err
	}
	return entry{name: cur.name, regex: txt, line: ln}, nil
}

// valueOf 取 "key: <rest>" 的值部分，去掉尾部逗号与空白。
func valueOf(rest string) string {
	v := strings.TrimSpace(rest)
	v = strings.TrimSuffix(v, ",")
	return strings.TrimSpace(v)
}

func isQuoted(s string) bool {
	return len(s) >= 2 && (s[0] == '"' || s[0] == '\'')
}

// parseLiteral 从行文本里扫描出一个完整的 JS 字符串字面量（含首尾引号）。
// 单/双引号皆可；反斜杠转义的引号不终止字面量。
func parseLiteral(s string) (string, error) {
	if !isQuoted(s) {
		return "", fmt.Errorf("not a quoted literal: %.30s", s)
	}
	q := s[0]
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			i++ // 跳过被转义字符
		case q:
			return s[:i+1], nil
		}
	}
	return "", errors.New("unterminated string literal")
}

// jsUnescape 把 JS 字符串字面量（含引号）反转为字符串值。
// 已知转义按 JS 语义展开；未知转义（正则元序列 \d \s \w \- \. \B 等）
// 原样保留反斜杠——这正是正则文本所需。
func jsUnescape(lit string) (string, error) {
	if len(lit) < 2 || !isQuoted(lit) || lit[len(lit)-1] != lit[0] {
		return "", fmt.Errorf("not a simple quoted literal: %.30s", lit)
	}
	body := lit[1 : len(lit)-1]
	var b strings.Builder
	b.Grow(len(body))
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(body) {
			return "", errors.New("dangling backslash")
		}
		switch e := body[i]; e {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte(0x08)
		case 'f':
			b.WriteByte(0x0c)
		case 'v':
			b.WriteByte(0x0b)
		case '0', '1', '2', '3', '4', '5', '6', '7': // JS 宽松模式八进制转义
			j := i
			for j < len(body) && j-i < 3 && body[j] >= '0' && body[j] <= '7' {
				j++
			}
			n, _ := strconv.ParseUint(body[i:j], 8, 32)
			b.WriteByte(byte(n))
			i = j - 1
		case '8', '9': // JS：非八进制数字，字面量本身
			b.WriteByte(e)
		case 'x':
			if i+2 >= len(body) || !isHex(body[i+1]) || !isHex(body[i+2]) {
				return "", fmt.Errorf(`bad \x escape at offset %d`, i)
			}
			n, _ := strconv.ParseUint(body[i+1:i+3], 16, 8)
			b.WriteByte(byte(n))
			i += 2
		case 'u':
			if i+1 < len(body) && body[i+1] == '{' { // ES6 \u{...}
				end := strings.IndexByte(body[i+2:], '}')
				if end < 0 {
					return "", fmt.Errorf(`bad \u{...} escape at offset %d`, i)
				}
				hex := body[i+2 : i+2+end]
				n, err := strconv.ParseUint(hex, 16, 32)
				if err != nil {
					return "", fmt.Errorf(`bad \u{...} value %q`, hex)
				}
				writeRune(&b, rune(n))
				i += 2 + end
			} else {
				if i+4 >= len(body) {
					return "", fmt.Errorf(`bad \u escape at offset %d`, i)
				}
				for k := 1; k <= 4; k++ {
					if !isHex(body[i+k]) {
						return "", fmt.Errorf(`bad \u escape at offset %d`, i)
					}
				}
				n, _ := strconv.ParseUint(body[i+1:i+5], 16, 32)
				r := rune(n)
				// 代理对合并：高代理 + \uDC00-\uDFFF
				if r >= 0xD800 && r <= 0xDBFF && i+11 < len(body) &&
					body[i+5] == '\\' && body[i+6] == 'u' &&
					isHex(body[i+7]) && isHex(body[i+8]) && isHex(body[i+9]) && isHex(body[i+10]) {
					n2, _ := strconv.ParseUint(body[i+7:i+11], 16, 32)
					if n2 >= 0xDC00 && n2 <= 0xDFFF {
						r = ((r - 0xD800) << 10) + (rune(n2) - 0xDC00) + 0x10000
						writeRune(&b, r)
						i += 11
						continue
					}
				}
				writeRune(&b, r)
				i += 4
			}
		case '\\':
			b.WriteByte('\\')
		case '/':
			b.WriteByte('/')
		case '\'':
			b.WriteByte('\'')
		case '"':
			b.WriteByte('"')
		case '\n': // 行续接：出现即空（行扫描后不应到达）
		default:
			// 正则元序列原样保留
			b.WriteByte('\\')
			b.WriteByte(e)
		}
	}
	return b.String(), nil
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func writeRune(b *strings.Builder, r rune) {
	if !utf8.ValidRune(r) {
		r = utf8.RuneError
	}
	var buf [4]byte
	n := utf8.EncodeRune(buf[:], r)
	b.Write(buf[:n])
}

// writePatternsFile 生成 internal/redact/patterns_full.go：
// 生成的源条目经 strconv.Quote 逐字节保真，可直接被 regexp.Compile 使用。
func writePatternsFile(out string, patterns []string, total, compiled, skipped int) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, `// Code generated by tools/genredact. DO NOT EDIT.
//
// 全量长尾密钥模式：原始正则文本（RE2 可编译子集），逐条提取自
// agentlogs/packages/shared/src/secret-patterns.ts 的 SECRET_PATTERNS 数组。
// RE2 不兼容条目（lookaround/backref/非法字符类区间等）已在生成期跳过，
// 明细见生成器 stdout 报告；重新生成：在 lumen 仓库根目录运行
// "go run ./tools/genredact"。
//
// total=%d compiled=%d skipped=%d

package redact

// fullPatternsSrc 由 patterns.go 的包初始化经 compileFullPatterns 编译，
// 追加在精选模式之后合并进完整密钥模式表。
var fullPatternsSrc = []string{
`, total, compiled, skipped)
	for _, p := range patterns {
		buf.WriteByte('\t')
		buf.WriteString(strconv.Quote(p))
		buf.WriteString(",\n")
	}
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		// 生成文本本身有语法问题的兜底：原样落盘，后续 gofmt/test 会暴露。
		fmt.Fprintf(os.Stderr, "genredact: go/format failed, writing unformatted: %v\n", err)
		formatted = buf.Bytes()
	}
	return os.WriteFile(out, formatted, 0o644)
}
