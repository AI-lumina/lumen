// Package redact 对 UnifiedTranscript 做两层脱敏：
//
//  1. 敏感文件（.env / 私钥 / 云凭证等）：Read/Write/Edit/Bash 触及时整段遮蔽（保留空白）；
//  2. 密钥正则（AI 供应商 token、云平台凭证、URI 内嵌凭证等）：全树等长替换为 '*'，
//     保留 JSON 结构字符与空白，保证替换后的 JSON 仍可解析。
//
// 模式来源：agentlogs fork 的 redact-sensitive-files.ts（文件规则照抄）与
// secret-patterns.ts（1647 条：27 条精选见 curatedSecretPatterns，其余长尾经
// tools/genredact 生成到 patterns_full.go，首次脱敏时才编译）。
//
// 应用模式表之前先过一遍必要条件预筛（prefilter.go）：每条模式只在它的锚点字面量
// 出现、且核匹配时才真正跑，比顺序跑全部模式快两个数量级，结果逐字节相同。
package redact

import (
	"log"
	"regexp"
	"sync"
)

// 精选高频密钥模式（RE2 语法，无 lookahead/lookbehind）。
// 逐条对照 agentlogs secret-patterns.ts；与原库的差异：
//   - 长度锚定放宽为下界（ghp_/gho_/ghr_/xoxb-/xoxp-）：脱敏宁可多遮不可漏遮，
//     且 ContainsSecret/等长替换语义下不会引入 JSON 结构破坏；
//   - Private Key 块增加 ECDSA 变体。
//
// 应用顺序即切片顺序：具体前缀（sk-ant-/sk-proj-）在泛化模式（sk-）之前，
// 等长替换后的 '*' 不在任何 token 字符类中，重复应用幂等。
var curatedSecretPatterns = []*regexp.Regexp{
	// AI 供应商
	regexp.MustCompile(`sk-ant-[a-zA-Z0-9\-_]{20,}`),  // Anthropic
	regexp.MustCompile(`sk-proj-[a-zA-Z0-9\-_]{20,}`), // OpenAI project key
	regexp.MustCompile(`sk-[a-zA-Z0-9]{20,}`),         // OpenAI
	regexp.MustCompile(`AIza[0-9a-z\-_]{35}`),         // Google API key
	regexp.MustCompile(`hf_[a-zA-Z0-9]{34,}`),         // HuggingFace
	// GitHub / GitLab
	regexp.MustCompile(`github_pat_[0-9a-zA-Z_]{20,}`), // fine-grained PAT
	regexp.MustCompile(`ghp_[0-9a-zA-Z]{36,}`),         // classic PAT
	regexp.MustCompile(`gho_[0-9a-zA-Z]{36,}`),         // OAuth token
	regexp.MustCompile(`ghr_[0-9a-zA-Z]{40,}`),         // refresh token
	regexp.MustCompile(`glpat-[a-zA-Z0-9_\-]{16,}`),    // GitLab PAT
	regexp.MustCompile(`glrt-[a-zA-Z0-9_\-]{16,}`),     // GitLab runner
	// 通用 HTTP 凭证
	regexp.MustCompile(`eyJ[A-Za-z0-9\-_]+\.[A-Za-z0-9\-_]+\.[A-Za-z0-9\-_.+/=]*`), // JWT
	regexp.MustCompile(`Bearer\s+[a-zA-Z0-9\-._~+/]+=*`),                           // Bearer 后接 token
	// 数据库 URI（user:pass@ 内嵌凭证）
	regexp.MustCompile(`mongodb(\+srv)?://[^\s'"]+`),
	regexp.MustCompile(`postgres(?:ql)?://[^\s'"]+`),
	regexp.MustCompile(`mysql://[^\s'"]+`),
	regexp.MustCompile(`redis://[^\s'"]+`),
	// 云 / IM 平台
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),                                        // AWS access key id
	regexp.MustCompile(`(A3T[A-Z0-9]|AGPA|AROA|AIPA|ANPA|ANVA|ASIA)[A-Z0-9]{16}`), // AWS 其他变体
	regexp.MustCompile(`xoxb-[0-9A-Za-z\-]{20,}`),                                 // Slack bot token
	regexp.MustCompile(`xoxp-[0-9A-Za-z\-]{20,}`),                                 // Slack user token
	regexp.MustCompile(`SG\.[\w\d\-_]{22}\.[\w\d\-_]{43}`),                        // SendGrid
	regexp.MustCompile(`[MN][A-Za-z\d]{23}\.[\w\-]{6}\.[\w\-]{27}`),               // Discord bot
	// 私钥块
	regexp.MustCompile(`-----BEGIN (RSA|DSA|EC|ECDSA|OPENSSH|PGP)?\s*PRIVATE\s+KEY`),
	// 泛化键值对（key 名 + 分隔符 + 长值）
	regexp.MustCompile(`(?i)(api[_\-]?key)['"\s:=]+[a-zA-Z0-9\-_.]{16,}`),
	regexp.MustCompile(`(?i)(secret|password|passwd|pwd)['"\s:=]+[^\s'"]{8,}`),
	regexp.MustCompile(`(?i)token['"\s:=]+[a-zA-Z0-9\-_.]{16,}`),
}

// compileFullPatterns 编译全量长尾模式表（patterns_full.go，tools/genredact 生成产物）。
// 生成器已保证条目全部可编译；此处编译失败仅在上游改动产物时出现——
// 跳过该条并记日志，绝不 panic（agentlogs 上游本就可能有坏模式）。
func compileFullPatterns() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(fullPatternsSrc))
	for i, src := range fullPatternsSrc {
		re, err := regexp.Compile(src)
		if err != nil {
			log.Printf("redact: skip longtail pattern #%d: %v (%.80s)", i, err, src)
			continue
		}
		out = append(out, re)
	}
	return out
}

// fullPatterns 是编译好的全量长尾模式表，首次使用时才编译（见 secretPatterns）。
var fullPatterns = sync.OnceValue(compileFullPatterns)

// secretPatterns 返回完整密钥模式表：精选在前、全量长尾（patterns_full.go）追加在后。
// 应用顺序即切片顺序：具体前缀（sk-ant-/sk-proj-）先于泛化模式（sk-）应用；
// 等长替换后的 '*' 不在任何 token 字符类中，重复应用幂等。
//
// 长尾表懒编译：本包经 hookcap / mcpserver 被客户端每个子命令 import，而包初始化
// 编译 1600+ 条正则要约 16ms——lumen hook 接收器每次工具事件都起一个进程，不该
// 白付这笔钱。第一次脱敏时才付，由 patterns() 统一触发。
func secretPatterns() []*regexp.Regexp {
	curated := curatedSecretPatterns[:len(curatedSecretPatterns):len(curatedSecretPatterns)]
	return append(curated, fullPatterns()...)
}

// preserveJSONBytes 是等长替换时保留的字节：全部空白 + JSON 结构字符。
// 与 fork redact.ts 的 PRESERVE_CHARS 一致，另按计划规格补入空格。
// 转义符 \ 与整个转义序列由 RedactString 的转义分支单独处理（优先于本表）。
var preserveJSONBytes = func() [256]bool {
	var t [256]bool
	for _, c := range []byte(" \t\n\v\f\r\"':,{}[]\\") {
		t[c] = true
	}
	return t
}()

// ContainsSecret 报告 s 是否命中任一密钥模式。
func ContainsSecret(s string) bool {
	p := patterns()
	c := p.candidates(s)
	return p.eachCandidate(&c, s, func(_ int, re *regexp.Regexp) bool {
		return re.MatchString(s)
	})
}

// RedactString 等长替换 s 中的密钥：命中片段逐字节检查，
// 保留字符（空白 + JSON 结构）原样，其余改写为 '*'。
// 字节级替换保证 len(out) == len(s)；多字节 UTF-8 字符按字节展开为多个 '*'，
// 结果仍是合法 UTF-8，可直接应用于原始 JSON 文本。
//
// 模式按顺序应用，预筛只跳过不可能命中的模式（见 prefilter.go）：锚点字面量出现
// 且核（锚点之后的必要子表达式）在当前字符串上匹配，才真正跑这条模式。
//
// 命中片段内的 JSON 转义序列逐字复制：转义指示字节若被掩码会产生非法转义
// （\n→\*、\uXXXX→\u****），破坏 JSON 合法性。泄漏面 ≤ 每转义 2-4 个指示字节，
// 可接受。匹配边界截断的转义序列（如片段止于 \u12）同样逐字复制，
// 片段外未触及的字节补全序列，整体仍是合法转义。
func RedactString(s string) string {
	p := patterns()
	c := p.candidates(s)
	p.eachCandidate(&c, s, func(_ int, re *regexp.Regexp) bool {
		s = re.ReplaceAllStringFunc(s, maskMatch)
		return false
	})
	return s
}

// maskMatch 把一次命中片段等长改写：转义序列与保留字符原样，其余 '*'。
func maskMatch(match string) string {
	out := make([]byte, 0, len(match))
	for i := 0; i < len(match); {
		c := match[i]
		if c == '\\' {
			// \X 两字节；\u 再带 4 字节。合法 JSON 转义仅
			// \" \\ \/ \b \f \n \r \t \uXXXX，输入为合法 JSON 时
			// 逐字复制即保持合法。
			out = append(out, '\\')
			i++
			if i >= len(match) {
				break
			}
			isUnicodeEscape := match[i] == 'u'
			out = append(out, match[i])
			i++
			if isUnicodeEscape {
				for k := 0; k < 4 && i < len(match); k++ {
					out = append(out, match[i])
					i++
				}
			}
			continue
		}
		if preserveJSONBytes[c] {
			out = append(out, c)
		} else {
			out = append(out, '*')
		}
		i++
	}
	return string(out)
}
