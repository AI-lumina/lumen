package transcript

import (
	"encoding/json"
	"regexp"

	"lumen/internal/task"
)

// bareIDRe 匹配裸的任务号，只用于预留的 lumen-task 斜杠命令的参数。
var bareIDRe = regexp.MustCompile(`\b(T-[1-9][0-9]{0,8})\b`) // 带捕获组：TaskMarkers 统一取 m[1]

// TaskMarkers 返回消息里出现的任务 id，去重，按首次出现的顺序（协作设计 §8.2）。
//
// 只看三类：用户说的话、斜杠命令（名字与参数）、agent 回复的正文。思考、工具的输入输出、
// 压缩摘要一律不看——交接简报与任务文档会引用旧任务的标记，agent 读到后引用它，不代表这个
// 会话在做那个任务。
//
// 识别放在这一层，对所有解析器（包括将来新增的）一次生效；调用点在服务端的 ingest，
// 设备端不做（D18）。语法的定义在 internal/task（task.MarkerRe / task.ValidID）。
func TaskMarkers(msgs []Message) []string {
	var out []string
	seen := map[string]bool{}
	add := func(re *regexp.Regexp, text string) {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			id := m[1]
			if seen[id] || !task.ValidID(id) {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	for i := range msgs {
		switch msgs[i].Type {
		case MsgUser, MsgAgent:
			add(task.MarkerRe, msgs[i].Text)
		case MsgCommand:
			add(task.MarkerRe, msgs[i].Text)
			add(task.MarkerRe, string(msgs[i].Input))
			if msgs[i].Text == "lumen-task" {
				var in struct {
					Args string `json:"args"`
				}
				if json.Unmarshal(msgs[i].Input, &in) == nil {
					add(bareIDRe, in.Args)
				}
			}
		}
	}
	return out
}
