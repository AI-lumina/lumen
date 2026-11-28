// 打包阻断用的内容检测入口（分享 S2，设计文档 §7.3）：对"文件名 + 字节"判定
// 是否包含敏感内容。命中信息只到文件与行号，绝不含值——错误信息会被展示给
// 用户并存日志。
package redact

import (
	"strconv"
	"strings"
)

// Hit 是一处命中的描述。Line 为 0 表示按文件名整文件阻断；否则是 1 起始的行号。
// Reason 是给用户看的原因，不含值。
type Hit struct {
	Line   int
	Reason string
}

// MatchFileBytes 检测一个待打包文件：文件名命中敏感文件规则 → 整文件阻断；
// 否则按行跑密钥正则，命中的行逐个报告。
func MatchFileBytes(name string, data []byte) []Hit {
	// 文件名已命中敏感规则：整文件阻断，不再逐行报（行级命中的信息是多余的，
	// 且错误信息只报一处更清晰）。
	if IsSensitiveFile(name) {
		return []Hit{{Line: 0, Reason: "敏感文件名：" + name}}
	}
	var hits []Hit
	for i, line := range strings.Split(string(data), "\n") {
		if ContainsSecret(line) {
			hits = append(hits, Hit{Line: i + 1, Reason: "第 " + strconv.Itoa(i+1) + " 行命中密钥规则"})
		}
	}
	return hits
}
