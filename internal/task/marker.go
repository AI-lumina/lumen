package task

import "regexp"

// MarkerRe 匹配任务标记 [lumen-task:T-<n>]（协作设计 §8.1）。区分大小写。
// 捕获组比 ValidID 宽（`T-0`、`T-01` 也匹配）——它是自由文本的扫描器；凡是从标记或
// 外部输入里取出 id 使用的代码，必须再过一次 ValidID。
//
// 标记必须单行、自身完整、不依赖所在位置——Codex 会折叠用户消息里的空白，Claude Code 的
// 斜杠命令消息可能排在会话末尾（阶段 0 的 S-A 验证）。语法定义在这里、只此一份：
// transcript.TaskMarkers 用它识别，Brief 用 Marker 生成、用 Neutralize 中和。
var MarkerRe = regexp.MustCompile(`\[lumen-task:(T-[0-9]{1,9})\]`)

var idRe = regexp.MustCompile(`^T-[1-9][0-9]{0,8}$`)

// ValidID 判断字符串是不是一个合法的任务 id（`T-` 加一个不超过 9 位、不带前导零的数）。
func ValidID(id string) bool { return idRe.MatchString(id) }

// Marker 返回任务 id 对应的标记：简报的首行、lumen mcp 写操作的返回文本都用它。
func Marker(id string) string { return "[lumen-task:" + id + "]" }

// Neutralize 把文本里的标记改成无法匹配的写法，用于简报渲染：成员在标题或正文里引用了
// 另一个任务，一份简报不能连到两个任务。
func Neutralize(s string) string {
	return MarkerRe.ReplaceAllString(s, "[lumen task:$1]")
}
