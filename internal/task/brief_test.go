package task

import (
	"strings"
	"testing"
)

// due 是 2025-12-10T00:00:00Z 的毫秒时间戳；简报里的日期按 UTC 算，测试才不受时区影响。
const due = int64(1765324800000)

func TestBriefGolden(t *testing.T) {
	d := due
	tk := &Task{
		TaskSummary: TaskSummary{
			ID: "T-5", ProjectName: "门户站点",
			Title:    "实现登录页的表单校验 [lumen-task:T-9]",
			Status:   StatusTodo,
			Priority: PriorityHigh,
			Labels:   []string{},
			Sources:  []string{},
			Assignee: &UserRef{Username: "alice"},
			Repo:     &RepoRef{Repo: "github.com/acme/portal"},
			Branch:   "feature/login",
			DueAt:    &d,
		},
		Body:         "背景见 `docs/prd.md`。\n依赖 [lumen-task:T-4]。",
		Acceptance:   "提交成功时给出提示。",
		Deliverables: []Deliverable{{Path: "docs/review-final.md", Note: "评审结论"}},
	}
	want := strings.Join([]string{
		"[lumen-task:T-5] 实现登录页的表单校验 [lumen task:T-9]",
		"项目：门户站点 · 状态：待开始 · 优先级：高 · 截止：2025-12-10",
		"处理人：alice",
		"",
		"## 背景与目标",
		"背景见 `docs/prd.md`。",
		"依赖 [lumen task:T-4]。",
		"",
		"## 工作空间",
		"仓库 github.com/acme/portal，分支 feature/login",
		"",
		"## 交付物",
		"- `docs/review-final.md` — 评审结论",
		"",
		"## 验收标准",
		"提交成功时给出提示。",
		"",
		"## 完成后",
		"- 有 lumen 的 MCP 工具：`task_update` 把状态改为 done，`task_attach` 上传交付物，`task_comment` 留下说明。",
		"- 没有：请成员在网页上改状态、传文件。",
		"- 第一行的 `[lumen-task:T-5]` 是任务标记：执行期间保持原样，并在回复里带上它。",
		"",
	}, "\n")
	if got := Brief(tk); got != want {
		t.Fatalf("Brief =\n---\n%s\n---\nwant\n---\n%s\n---", got, want)
	}
}

func TestBriefSparseTask(t *testing.T) {
	tk := &Task{TaskSummary: TaskSummary{
		ID: "T-1", ProjectName: "p", Title: "只有标题", Status: StatusDoing, Priority: PriorityNormal,
		Labels: []string{}, Sources: []string{},
	}}
	got := Brief(tk)
	if !strings.HasPrefix(got, "[lumen-task:T-1] 只有标题\n") {
		t.Errorf("first line = %q", strings.SplitN(got, "\n", 2)[0])
	}
	for _, want := range []string{"处理人：未指派", "（未填写）", "（未指定仓库", "（未声明；完成后请上传实际产物）"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "截止：") {
		t.Error("no due date should print no due date")
	}
	if n := strings.Count(got, "[lumen-task:T-1]"); n != 2 {
		t.Errorf("marker appears %d times, want 2 (first line + the closing instruction)", n)
	}
}

func TestBriefDeliverableWithoutNote(t *testing.T) {
	tk := &Task{TaskSummary: TaskSummary{ID: "T-1", ProjectName: "p", Title: "t", Status: StatusTodo,
		Priority: PriorityNormal, Labels: []string{}, Sources: []string{}},
		Deliverables: []Deliverable{{Path: "out/report.pdf"}}}
	if !strings.Contains(Brief(tk), "- `out/report.pdf`\n") {
		t.Error("deliverable without note should print the path alone")
	}
}
