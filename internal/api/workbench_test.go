package api

import (
	"encoding/json"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/task"
)

func benchTodoStatus(v task.TodoStatus) *task.TodoStatus { return &v }

func TestWorkbenchTodoEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	projectID := f.project.ID

	var td task.Todo
	f.ok(t, "owner", "POST", "/api/projects/"+projectID+"/todos", map[string]any{
		"title": "拆解发布计划", "description": "确认负责人和截止时间",
		"assigneeIds": []string{f.peer.ID}, "priority": "high",
	}, &td)
	if td.ID == "" || td.Status != task.TodoPending || len(td.Assignees) != 1 || td.Assignees[0].ID != f.peer.ID {
		t.Fatalf("created todo = %+v", td)
	}

	var list struct {
		Todos []task.Todo `json:"todos"`
	}
	f.ok(t, "peer", "GET", "/api/projects/"+projectID+"/todos", nil, &list)
	if len(list.Todos) != 1 || list.Todos[0].Title != "拆解发布计划" {
		t.Fatalf("todos = %+v", list.Todos)
	}
	mineEvents, _, err := f.s.DB.ListEvents(db.EventQuery{UserID: f.peer.ID, Scope: "me"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mineEvents) == 0 || mineEvents[0].Kind != "todo_created" {
		t.Fatalf("assignee scope=me must include todo events: %+v", mineEvents)
	}
	f.want(t, "outsider", "GET", "/api/projects/"+projectID+"/todos", nil, 404, "not_found")

	f.ok(t, "peer", "PATCH", "/api/projects/"+projectID+"/todos/"+td.ID, map[string]any{
		"status": "doing", "assigneeIds": []string{f.owner.ID, f.peer.ID},
	}, &td)
	if td.Status != task.TodoDoing || len(td.Assignees) != 2 {
		t.Fatalf("updated todo = %+v", td)
	}

	raw := f.want(t, "owner", "POST", "/api/projects/"+projectID+"/todos", map[string]any{
		"title": "坏指派", "assigneeIds": []string{f.outsider.ID},
	}, 400, "validation_failed")
	if !strings.Contains(string(raw), "assigneeIds") {
		t.Fatalf("validation body = %s", raw)
	}
	f.ok(t, "owner", "DELETE", "/api/projects/"+projectID+"/todos/"+td.ID, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+projectID+"/todos/"+td.ID, nil, 404, "not_found")

	events, _, err := f.s.DB.ListEvents(db.EventQuery{UserID: f.owner.ID, ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, e := range events {
		kinds[e.Kind] = true
	}
	for _, kind := range []string{"todo_created", "todo_status_changed", "todo_assignees_changed", "todo_deleted"} {
		if !kinds[kind] {
			t.Errorf("missing event %s: %+v", kind, events)
		}
	}
}

func TestWorkbenchAssetAndAttachmentMirror(t *testing.T) {
	f := newCollabFixture(t)
	projectID := f.project.ID
	link := "https://example.com/spec"
	var a task.Asset
	f.ok(t, "peer", "POST", "/api/projects/"+projectID+"/assets", map[string]any{
		"kind": "link", "name": "需求文档", "url": link, "description": "外部资料",
	}, &a)
	if a.ID == "" || a.Kind != task.AssetLink || a.URL != link {
		t.Fatalf("asset = %+v", a)
	}

	tk := f.mustCreateTask(t, "产出附件")
	att, err := f.s.DB.AddAttachment(db.NewAttachment{
		TaskID: tk.ID, SHA256: strings.Repeat("a", 64), Name: "报告.pdf",
		MediaType: "application/pdf", Size: 42, UploaderID: f.owner.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	var list struct {
		Assets []task.Asset `json:"assets"`
	}
	f.ok(t, "owner", "GET", "/api/projects/"+projectID+"/assets", nil, &list)
	if len(list.Assets) != 2 {
		t.Fatalf("assets = %+v", list.Assets)
	}
	foundMirror := false
	for _, item := range list.Assets {
		if item.AttachmentID != nil && *item.AttachmentID == att.ID {
			foundMirror = item.TaskID != nil && *item.TaskID == tk.ID && item.Kind == task.AssetFile
		}
	}
	if !foundMirror {
		t.Fatalf("attachment not mirrored into project assets: %+v", list.Assets)
	}

	f.ok(t, "owner", "PATCH", "/api/projects/"+projectID+"/assets/"+a.ID, map[string]any{
		"name": "需求文档 v2",
	}, &a)
	if a.Name != "需求文档 v2" {
		t.Fatalf("asset patch = %+v", a)
	}
	f.ok(t, "owner", "DELETE", "/api/projects/"+projectID+"/assets/"+a.ID, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+projectID+"/assets/"+a.ID, nil, 404, "not_found")
}

func TestWorkbenchExpertsAndSkills(t *testing.T) {
	f := newCollabFixture(t)
	projectID := f.project.ID

	f.want(t, "peer", "POST", "/api/projects/"+projectID+"/experts", map[string]any{
		"name": "产品专家",
	}, 403, "forbidden")
	var ex task.Expert
	f.ok(t, "owner", "POST", "/api/projects/"+projectID+"/experts", map[string]any{
		"name": "产品专家", "description": "负责需求拆解", "prompt": "先澄清目标",
		"source": "custom", "runtimeAlias": "product-expert",
	}, &ex)
	if ex.ID == "" || !ex.Enabled || ex.Source != task.ExpertCustom {
		t.Fatalf("expert = %+v", ex)
	}
	f.ok(t, "owner", "PATCH", "/api/projects/"+projectID+"/experts/"+ex.ID, map[string]any{
		"enabled": false,
	}, &ex)
	if ex.Enabled {
		t.Fatalf("expert not disabled: %+v", ex)
	}

	var skills struct {
		Skills []task.Skill `json:"skills"`
	}
	var sk task.Skill
	f.ok(t, "owner", "POST", "/api/projects/"+projectID+"/skills", map[string]any{
		"name": "发布检查", "slug": "release-check", "description": "检查发布清单",
		"source": "project", "version": "1.0.0",
	}, &sk)
	if sk.Slug != "release-check" {
		t.Fatalf("skill = %+v", sk)
	}
	f.want(t, "owner", "POST", "/api/projects/"+projectID+"/skills", map[string]any{
		"name": "重复", "slug": "release-check",
	}, 409, "conflict")
	f.ok(t, "peer", "GET", "/api/projects/"+projectID+"/skills", nil, &skills)
	if len(skills.Skills) != 1 {
		t.Fatalf("skills = %+v", skills.Skills)
	}
	f.ok(t, "owner", "DELETE", "/api/projects/"+projectID+"/experts/"+ex.ID, nil, nil)
	f.ok(t, "owner", "DELETE", "/api/projects/"+projectID+"/skills/"+sk.ID, nil, nil)

	events, _, err := f.s.DB.ListEvents(db.EventQuery{UserID: f.owner.ID, ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	for _, e := range events {
		raw = append(raw, map[string]any{"kind": e.Kind})
	}
	b, _ := json.Marshal(raw)
	for _, kind := range []string{"expert_added", "expert_updated", "expert_removed", "skill_added", "skill_removed"} {
		if !strings.Contains(string(b), kind) {
			t.Errorf("missing event %s in %s", kind, b)
		}
	}
}

func TestTaskCollaboratorEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "多人协作")

	var out struct {
		Collaborators []task.TaskCollaborator `json:"collaborators"`
	}
	f.ok(t, "owner", "POST", "/api/tasks/"+tk.ID+"/collaborators", map[string]any{
		"userId": f.peer.ID, "role": "participant",
	}, &out)
	if len(out.Collaborators) != 1 || out.Collaborators[0].User.ID != f.peer.ID {
		t.Fatalf("collaborators = %+v", out.Collaborators)
	}
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID+"/collaborators", nil, &out)
	if len(out.Collaborators) != 1 {
		t.Fatalf("collaborators read = %+v", out.Collaborators)
	}
	f.want(t, "owner", "POST", "/api/tasks/"+tk.ID+"/collaborators", map[string]any{
		"userId": f.outsider.ID,
	}, 404, "not_found")
	f.ok(t, "peer", "DELETE", "/api/tasks/"+tk.ID+"/collaborators/"+f.peer.ID, nil, nil)
}

func TestWorkbenchArchivedProjectReadOnly(t *testing.T) {
	f := newCollabFixture(t)
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/archive", nil, nil)
	f.want(t, "owner", "POST", "/api/projects/"+f.project.ID+"/todos", map[string]any{
		"title": "不能写",
	}, 403, "read_only")
	var list struct {
		Todos []task.Todo `json:"todos"`
	}
	f.ok(t, "owner", "GET", "/api/projects/"+f.project.ID+"/todos", nil, &list)
}

func TestTodoUpdateDoneClearedOnReopen(t *testing.T) {
	f := newCollabFixture(t)
	var td task.Todo
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/todos", map[string]any{
		"title": "完成再打开", "status": "done",
	}, &td)
	if td.DoneAt == nil {
		t.Fatal("done todo must have doneAt")
	}
	done := benchTodoStatus(task.TodoDoing)
	updated, err := f.s.DB.UpdateTodoForUser(f.owner.ID, f.project.ID, td.ID, task.TodoUpdate{Status: done})
	if err != nil {
		t.Fatal(err)
	}
	if updated.DoneAt != nil {
		t.Fatalf("reopened todo doneAt = %v", *updated.DoneAt)
	}
}
