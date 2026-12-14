package api

import (
	"strings"
	"testing"

	"lumen/internal/task"
)

type taskListResp struct {
	Tasks []task.TaskSummary `json:"tasks"`
}

// taskDetail 是 GET /api/tasks/{id} 的响应形态。
type taskDetail struct {
	task.Task
	Comments       []task.Comment     `json:"comments"`
	Attachments    []task.Attachment  `json:"attachments"`
	Sessions       []task.SessionLink `json:"sessions"`
	HiddenSessions int                `json:"hiddenSessions"`
	Commits        []commitJSON       `json:"commits"`
}

func TestTaskEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	repo := mustCreateRepo(t, f.s, "github.com/o/r")
	if err := f.s.DB.AddProjectRepo(id, repo, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	create := "/api/projects/" + id + "/tasks"

	// 建：成员可以，圈外人不行；处理人必须是成员，仓库必须是项目仓库
	f.want(t, "outsider", "POST", create, map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "owner", "POST", create, map[string]any{"title": " "}, 400, "validation_failed")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x", "assigneeId": f.outsider.ID}, 400, "validation_failed")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x", "repoId": "no-such-repo"}, 400, "validation_failed")
	var tk task.Task
	f.ok(t, "peer", "POST", create, map[string]any{
		"title": "实现登录", "body": "背景", "acceptance": "能登录",
		"deliverables": []map[string]any{{"path": "docs/x.md", "note": "说明"}},
		"labels":       []string{"前端", "登录"},
		"assigneeId":   f.peer.ID, "repoId": repo, "branch": "feat", "priority": "high",
	}, &tk)
	if tk.ID != "T-1" || tk.Status != task.StatusTodo || tk.Body != "背景" || tk.Acceptance != "能登录" {
		t.Fatalf("created = %+v", tk)
	}
	if tk.Assignee == nil || tk.Assignee.Username != "peer" || tk.Repo == nil || tk.Repo.Repo != "github.com/o/r" || tk.Branch != "feat" {
		t.Errorf("refs = %+v / %+v / %q", tk.Assignee, tk.Repo, tk.Branch)
	}
	if len(tk.Labels) != 2 || len(tk.Deliverables) != 1 || tk.Priority != task.PriorityHigh {
		t.Errorf("fields = %q %+v %q", tk.Labels, tk.Deliverables, tk.Priority)
	}
	if tk.CreatedBy == nil || tk.CreatedBy.Username != "peer" || tk.ProjectName != "门户" {
		t.Errorf("creator / project = %+v / %q", tk.CreatedBy, tk.ProjectName)
	}
	var second task.Task
	f.ok(t, "root", "POST", create, map[string]any{"title": "站点 admin 建的"}, &second) // 站点 admin 不是成员也能建
	if second.ID != "T-2" {
		t.Errorf("second id = %q", second.ID)
	}

	// 列表与过滤
	var list taskListResp
	f.ok(t, "outsider", "GET", "/api/tasks", nil, &list)
	if len(list.Tasks) != 0 {
		t.Errorf("outsider list = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 2 || list.Tasks[0].ID != "T-1" { // 高优先级排在前面
		t.Errorf("project list = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?assignee=me", nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-1" {
		t.Errorf("assignee=me = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?label=前端", nil, &list)
	if len(list.Tasks) != 1 {
		t.Errorf("label filter = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?status=done", nil, &list)
	if len(list.Tasks) != 0 {
		t.Errorf("status filter = %+v", list.Tasks)
	}
	f.want(t, "peer", "GET", "/api/tasks?status=later", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/tasks?assignee=someone", nil, 400, "bad_request")

	// 详情：全文，附带空的评论 / 附件 / 会话 / 提交
	var detail taskDetail
	f.ok(t, "peer", "GET", "/api/tasks/T-1", nil, &detail)
	if detail.Title != "实现登录" || detail.Comments == nil || detail.Attachments == nil || detail.Sessions == nil || detail.Commits == nil {
		t.Errorf("detail = %+v / %d %d %d %d", detail.Task, len(detail.Comments), len(detail.Attachments), len(detail.Sessions), len(detail.Commits))
	}
	f.want(t, "outsider", "GET", "/api/tasks/T-1", nil, 404, "not_found")
	f.want(t, "peer", "GET", "/api/tasks/nope", nil, 404, "not_found")

	// 改：成员可改；清空处理人用空串；状态变了会带出 done_at
	f.want(t, "outsider", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"assigneeId": f.outsider.ID}, 400, "validation_failed")
	f.ok(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "doing", "assigneeId": ""}, &tk)
	if tk.Status != task.StatusDoing || tk.Assignee != nil || tk.Title != "实现登录" {
		t.Errorf("after patch = %+v", tk.TaskSummary)
	}
	f.ok(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "done"}, &tk)
	if tk.DoneAt == nil {
		t.Error("done should set doneAt")
	}
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "later"}, 400, "validation_failed")

	// 删除与恢复：创建者或项目管理员；回收站只对他们可见
	f.want(t, "outsider", "DELETE", "/api/tasks/T-1", nil, 404, "not_found")
	f.ok(t, "peer", "DELETE", "/api/tasks/T-1", nil, nil) // peer 是创建者
	f.ok(t, "peer", "GET", "/api/tasks?deleted=1", nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-1" {
		t.Errorf("recycle bin for creator = %+v", list.Tasks)
	}
	f.ok(t, "owner", "GET", "/api/tasks?deleted=1", nil, &list)
	if len(list.Tasks) != 1 {
		t.Errorf("recycle bin for project admin = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-2" {
		t.Errorf("board after delete = %+v", list.Tasks)
	}
	f.want(t, "peer", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "outsider", "POST", "/api/tasks/T-1/restore", nil, 404, "not_found")
	f.ok(t, "owner", "POST", "/api/tasks/T-1/restore", nil, nil)
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 2 {
		t.Errorf("board after restore = %+v", list.Tasks)
	}

	// 已归档的项目只读
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/archive", nil, nil)
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 403, "read_only")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x"}, 403, "read_only")
	f.want(t, "owner", "DELETE", "/api/tasks/T-1", nil, 403, "read_only")
}

func TestTaskBriefEndpoint(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "实现登录页")
	var out struct {
		Brief string `json:"brief"`
	}
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID+"/brief", nil, &out)
	// 首行是任务号加标题；会话挂到任务上改为手工关联，简报里不再带任务标记。
	if !strings.HasPrefix(out.Brief, "T-1 实现登录页\n") {
		t.Errorf("brief = %q", out.Brief)
	}
	if strings.Contains(out.Brief, "lumen-task") {
		t.Errorf("brief must not carry task markers: %q", out.Brief)
	}
	if !strings.Contains(out.Brief, "## 完成后") {
		t.Errorf("brief is truncated: %q", out.Brief)
	}
	f.want(t, "outsider", "GET", "/api/tasks/"+tk.ID+"/brief", nil, 404, "not_found")
}
