// 团队仓库树的解析（阶段二设计 §2）：skills/<name>/SKILL.md 与 mcp/<name>.yaml。
// 解析只读检出的普通文件；名字约束在布局层收窄到 [a-z0-9-]（junction 与
// share_id 段都安全）。MCP 的 yaml 是 v1 schema 的手写子集解析——不引 YAML 依赖。
package reconcile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"lumen/internal/redact"
	"lumen/internal/share"
)

// SkillEntry 是仓库树里发现的一个 skill。
type SkillEntry struct {
	Name        string // 目录名（= 条目名）
	Dir         string // 检出内的绝对路径
	Description string // SKILL.md frontmatter 的 description
}

// MCPEntry 是仓库树里发现的一个 MCP 定义。
type MCPEntry struct {
	Name    string        // 文件名（去 .yaml/.yml）
	Spec    share.MCPSpec // Name 已填；值里的密钥是 {{lumen-secret:槽}} 引用
	Secrets []string      // 声明的槽（按 yaml 里首次出现的顺序去重）
	// Problem 非空 = 条目不可用（yaml 不合规、名字坏）：对账按失败计、保留现状。
	Problem string
	// Blocked 表示原始 yaml 里有明文密钥（redact 命中且不是槽引用）：拒装
	// （设计 §2「明文密钥 → 拒装」），已有安装保留旧版。
	Blocked       bool
	BlockedDetail string // 文件与行号，不含值
}

// entryNameRe 是布局层的名字约束（设计 §2）：目录名会成为 agent 目录里的目录名
// 与 share_id 的一段，收窄到小写字母数字与连字符。
var entryNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ScanRepo 解析检出的团队仓库（设计 §4）：skills/ 与 mcp/ 两个目录；其余条目
// 进 Ignored（docs/、rules/、lumen.yaml 是 v1 已知不消费的，未知条目也记一笔，
// status 里注明）。err 只用于整轮性失败（根目录读不了）；单条目的问题走
// Ignored / Problem / Blocked，不影响其余条目（冲突即停按条目）。
func ScanRepo(dir string) (skills []SkillEntry, mcps []MCPEntry, ignored []string, err error) {
	if entries, rerr := os.ReadDir(dir); rerr != nil {
		return nil, nil, nil, rerr
	} else {
		known := map[string]bool{
			"skills": true, "mcp": true, ".git": true,
			"docs": true, "rules": true, "lumen.yaml": true,
		}
		for _, e := range entries {
			switch {
			case e.Name() == "skills" || e.Name() == "mcp" || e.Name() == ".git":
				// 已消费 / 检出内部目录
			case known[e.Name()]:
				ignored = append(ignored, e.Name()+"（v1 对账不消费）")
			default:
				ignored = append(ignored, e.Name()+"（未知条目，未消费）")
			}
		}
	}
	skills, ig1, err := scanSkillsDir(filepath.Join(dir, "skills"))
	if err != nil {
		return nil, nil, nil, err
	}
	ignored = append(ignored, ig1...)
	mcps, ig2, err := scanMCPDir(filepath.Join(dir, "mcp"))
	if err != nil {
		return nil, nil, nil, err
	}
	ignored = append(ignored, ig2...)
	sort.Strings(ignored)
	return skills, mcps, ignored, nil
}

// scanSkillsDir 列出 skills/ 下的条目：每个子目录须有 SKILL.md 才算 skill，
// 目录名即条目名且须过名字正则。坏条目进 Ignored（带原因）。
func scanSkillsDir(dir string) ([]SkillEntry, []string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil // 没有 skills/ 目录：合法的空
	}
	if err != nil {
		return nil, nil, err
	}
	var out []SkillEntry
	var ignored []string
	for _, e := range entries {
		name := e.Name()
		p := filepath.Join(dir, name)
		switch {
		case !e.IsDir():
			ignored = append(ignored, "skills/"+name+"（不是目录）")
			continue
		case !entryNameRe.MatchString(name):
			ignored = append(ignored, "skills/"+name+"（名字不合规，应为 [a-z0-9][a-z0-9-]{0,63}）")
			continue
		}
		data, err := os.ReadFile(filepath.Join(p, "SKILL.md"))
		if errors.Is(err, os.ErrNotExist) {
			ignored = append(ignored, "skills/"+name+"（没有 SKILL.md，不是 skill）")
			continue
		}
		if err != nil {
			ignored = append(ignored, "skills/"+name+"（读 SKILL.md 失败："+err.Error()+"）")
			continue
		}
		_, desc := share.ParseFrontmatter(data)
		out = append(out, SkillEntry{Name: name, Dir: p, Description: desc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, ignored, nil
}

// scanMCPDir 列出 mcp/ 下的 .yaml/.yml 定义（文件名即条目名）。解析失败的条目
// 带 Problem 返回（不进 Ignored——它是团队仓库里的坏定义，对账要按失败计数）。
func scanMCPDir(dir string) ([]MCPEntry, []string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var out []MCPEntry
	var ignored []string
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			ignored = append(ignored, "mcp/"+name+"（是目录）")
			continue
		}
		base, ok := strings.CutSuffix(name, ".yaml")
		if !ok {
			if b2, ok2 := strings.CutSuffix(name, ".yml"); ok2 {
				base, ok = b2, true
			}
		}
		if !ok {
			ignored = append(ignored, "mcp/"+name+"（不是 .yaml/.yml）")
			continue
		}
		if !entryNameRe.MatchString(base) {
			ignored = append(ignored, "mcp/"+base+"（名字不合规，应为 [a-z0-9][a-z0-9-]{0,63}）")
			continue
		}
		if seen[base] {
			ignored = append(ignored, "mcp/"+name+"（同名条目重复）")
			continue
		}
		seen[base] = true
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			out = append(out, MCPEntry{Name: base, Problem: "读文件失败：" + err.Error()})
			continue
		}
		out = append(out, parseMCPEntry(base, name, raw))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, ignored, nil
}

// parseMCPEntry 解析一个 mcp/<name>.yaml：schema 见设计 §2，槽声明 = 原始文本
// 里的 {{lumen-secret:槽}}；redact 命中且不是槽引用的行 → Blocked。注意与分享
// 侧同规：裸的键名也能命中（如 "--api-key=" 这种前缀式规则），所以 args 里的
// 槽引用要配在不会单独命中规则的名下（--token 可以，--api-key 会被拦）。
// 密钥扫描跑在剥掉整行注释之后的文本上——与 parseMCPSpec「整行注释忽略」同约定，
// 注释里的语法示例（如 {{lumen-secret:槽}}）不会把条目挡下来。
// fileName 是真实文件名（含扩展名），只用于 blocked 明细的 file:line。
func parseMCPEntry(name, fileName string, raw []byte) MCPEntry {
	entry := MCPEntry{Name: name, Secrets: []string{}}
	spec, err := parseMCPSpec(raw)
	if err != nil {
		entry.Problem = err.Error()
		return entry
	}
	spec.Name = name
	entry.Spec = spec
	raw = stripWholeLineComments(raw)
	declared, illegal := extractSlotRefs(raw)
	if len(illegal) > 0 {
		// 槽形态但槽名不合法（如小写/连字符）：装出去就是字面量，agent 读到的是
		// 没解析的 {{...}}。槽名的字符集与 SecretEnvName 的环境变量约定一致。
		entry.Problem = "槽名只允许大写字母/数字/下划线：" + strings.Join(illegal, ", ")
		return entry
	}
	entry.Secrets = declared
	var hits []string
	for i, line := range strings.Split(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))), "\n") {
		stripped := stripSlotRefs(line)
		if strings.Contains(stripped, "{{lumen-secret:") {
			// 槽写法不合法（槽名超出 [A-Z0-9_]）：装出去也是字面量，拒。
			hits = append(hits, fmt.Sprintf("%s:%d", fileName, i+1))
			continue
		}
		if redact.ContainsSecret(stripped) {
			hits = append(hits, fmt.Sprintf("%s:%d", fileName, i+1))
		}
	}
	if len(hits) > 0 {
		entry.Blocked = true
		entry.BlockedDetail = strings.Join(hits, ", ")
	}
	return entry
}

var (
	slotRefRe = regexp.MustCompile(`\{\{lumen-secret:([A-Z0-9_]+)\}\}`)
	slotAnyRe = regexp.MustCompile(`\{\{lumen-secret:[^}]*\}\}`)
)

// extractSlotRefs 把原始文本里的槽引用分成两堆：declared 是合法槽名
// （[A-Z0-9_]+，与 SecretEnvName 的环境变量约定一致），illegal 是槽形态但
// 槽名不合法的原文（调用方据此拒装——装出去就是没解析的字面量）。
func extractSlotRefs(raw []byte) (declared []string, illegal []string) {
	seen := map[string]bool{}
	for _, m := range slotRefRe.FindAllStringSubmatch(string(raw), -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			declared = append(declared, m[1])
		}
	}
	for _, m := range slotAnyRe.FindAllStringSubmatch(string(raw), -1) {
		if !slotRefRe.MatchString(m[0]) {
			illegal = append(illegal, m[0])
		}
	}
	return declared, illegal
}

// stripSlotRefs 去掉 s 里的全部槽引用，剩下的才是要过密钥检查的部分。
func stripSlotRefs(s string) string { return slotAnyRe.ReplaceAllString(s, "") }

// stripWholeLineComments 把整行注释行置空（与 parseMCPSpec 的「整行注释忽略」同
// 约定）；行号保持不变，blocked 明细仍指向原文件行。
func stripWholeLineComments(raw []byte) []byte {
	lines := strings.Split(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))), "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines[i] = ""
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// parseMCPSpec 解析 mcp/<name>.yaml 的 v1 schema（设计 §2）：
//
//	transport: stdio   # 必填：stdio | http | sse
//	command: npx       # stdio 必填
//	url: https://…     # http/sse 必填
//	args:              # 可选，块列表（下行 "- 条目"）
//	env: / headers:    # 可选，块映射（下行 "键: 值"）
//
// 手写子集解析，不引 YAML 依赖：顶层未知键报错（拼写错误在这里拦住，比装出
// 坏配置好）；流式写法（args: [a, b]）与块标量（|、>）不支持，行内注释不支持，
// 整行注释忽略。
func parseMCPSpec(raw []byte) (share.MCPSpec, error) {
	var spec share.MCPSpec
	section := ""
	lines := strings.Split(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))), "\n")
	for i, rawLine := range lines {
		lineNo := i + 1
		line := strings.TrimRight(rawLine, " \t\r")
		trimmed := strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			// 缩进行：属于当前 section 的条目
			switch section {
			case "args":
				body := trimmed
				if body == "-" {
					spec.Args = append(spec.Args, "")
					continue
				}
				item, ok := strings.CutPrefix(body, "- ")
				if !ok {
					return spec, fmt.Errorf("第 %d 行：args 条目应是 \"- 内容\"", lineNo)
				}
				spec.Args = append(spec.Args, unquoteYAML(item))
			case "env", "headers":
				k, v, ok := strings.Cut(trimmed, ":")
				if !ok {
					return spec, fmt.Errorf("第 %d 行：%s 条目应是 \"键: 值\"", lineNo, section)
				}
				k = strings.TrimSpace(k)
				if k == "" {
					return spec, fmt.Errorf("第 %d 行：%s 键为空", lineNo, section)
				}
				if section == "env" {
					if spec.Env == nil {
						spec.Env = map[string]string{}
					}
					spec.Env[k] = unquoteYAML(strings.TrimSpace(v))
				} else {
					if spec.Headers == nil {
						spec.Headers = map[string]string{}
					}
					spec.Headers[k] = unquoteYAML(strings.TrimSpace(v))
				}
			default:
				return spec, fmt.Errorf("第 %d 行：缩进行没有所属的 args/env/headers", lineNo)
			}
			continue
		}
		// 顶层键
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			return spec, fmt.Errorf("第 %d 行：应为 \"键: 值\"", lineNo)
		}
		key = strings.TrimSpace(key)
		rest = strings.TrimSpace(rest)
		switch key {
		case "transport":
			if rest == "" {
				return spec, fmt.Errorf("第 %d 行：transport 缺值", lineNo)
			}
			spec.Transport = unquoteYAML(rest)
			section = ""
		case "command":
			if rest == "" {
				return spec, fmt.Errorf("第 %d 行：command 缺值", lineNo)
			}
			spec.Command = unquoteYAML(rest)
			section = ""
		case "url":
			if rest == "" {
				return spec, fmt.Errorf("第 %d 行：url 缺值", lineNo)
			}
			spec.URL = unquoteYAML(rest)
			section = ""
		case "name":
			// 条目名一律取文件名（与 skill 的目录名同规）；yaml 里写了 name 也忽略。
			section = ""
		case "args", "env", "headers":
			if rest != "" {
				return spec, fmt.Errorf("第 %d 行：%s 只支持块写法（下一行缩进），不支持流式", lineNo, key)
			}
			section = key
		default:
			return spec, fmt.Errorf("第 %d 行：未知键 %q（v1 schema 只有 transport/command/url/args/env/headers/name）", lineNo, key)
		}
	}
	if spec.Transport == "" {
		return spec, errors.New("缺少 transport")
	}
	switch spec.Transport {
	case share.TransportStdio:
		if spec.Command == "" {
			return spec, errors.New("stdio 传输需要 command")
		}
	case share.TransportHTTP, share.TransportSSE:
		if spec.URL == "" {
			return spec, fmt.Errorf("%s 传输需要 url", spec.Transport)
		}
	default:
		return spec, fmt.Errorf("transport 只支持 stdio|http|sse，得到 %q", spec.Transport)
	}
	return spec, nil
}

// unquoteYAML 去掉单行值首尾成对的引号。
func unquoteYAML(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
