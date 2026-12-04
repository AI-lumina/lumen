package task

import (
	"strings"
	"time"
)

var statusCN = map[Status]string{
	StatusTodo: "待开始", StatusDoing: "进行中", StatusPaused: "已暂停", StatusDone: "已完成",
}

var priorityCN = map[Priority]string{
	PriorityLow: "低", PriorityNormal: "普通", PriorityHigh: "高", PriorityUrgent: "紧急",
}

// Brief 渲染任务简报（协作设计 §9）。服务端是唯一的渲染点：网页的「复制简报」与 lumen mcp 的
// task_get 取的都是这里的结果，客户端不渲染。
//
// 首行是标记，后面紧跟标题。标题、正文、验收标准、交付物说明里的标记一律中和（Neutralize），
// 否则成员在标题里写了另一个任务的标记，一份简报会连到两个任务。
func Brief(t *Task) string {
	var b strings.Builder
	b.WriteString(Marker(t.ID) + " " + Neutralize(t.Title) + "\n")

	line := "项目：" + t.ProjectName + " · 状态：" + statusCN[t.Status] + " · 优先级：" + priorityCN[t.Priority]
	if t.DueAt != nil {
		line += " · 截止：" + time.UnixMilli(*t.DueAt).UTC().Format("2006-01-02")
	}
	b.WriteString(line + "\n")

	assignee := "未指派"
	if t.Assignee != nil {
		assignee = t.Assignee.Username
	}
	b.WriteString("处理人：" + assignee + "\n")

	b.WriteString("\n## 背景与目标\n" + section(t.Body) + "\n")
	b.WriteString("\n## 工作空间\n" + workspace(t) + "\n")
	b.WriteString("\n## 交付物\n" + deliverableList(t.Deliverables) + "\n")
	b.WriteString("\n## 验收标准\n" + section(t.Acceptance) + "\n")
	b.WriteString("\n## 完成后\n" +
		"- 有 lumen 的 MCP 工具：`task_update` 把状态改为 done，`task_attach` 上传交付物，`task_comment` 留下说明。\n" +
		"- 没有：请成员在网页上改状态、传文件。\n" +
		"- 第一行的 `" + Marker(t.ID) + "` 是任务标记：执行期间保持原样，并在回复里带上它。\n")
	return b.String()
}

func section(s string) string {
	s = strings.TrimSpace(Neutralize(s))
	if s == "" {
		return "（未填写）"
	}
	return s
}

func workspace(t *Task) string {
	if t.Repo == nil {
		return "（未指定仓库；需要改代码时请先向成员确认仓库与分支）"
	}
	s := "仓库 " + t.Repo.Repo
	if t.Branch != "" {
		s += "，分支 " + t.Branch
	} else {
		s += "，分支未指定"
	}
	return s
}

func deliverableList(ds []Deliverable) string {
	if len(ds) == 0 {
		return "（未声明；完成后请上传实际产物）"
	}
	var b strings.Builder
	for _, d := range ds {
		b.WriteString("- `" + Neutralize(strings.TrimSpace(d.Path)) + "`")
		if note := strings.TrimSpace(d.Note); note != "" {
			b.WriteString(" — " + Neutralize(note))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}
