package api

import (
	"encoding/json"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/task"
)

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
	f.want(t, "owner", "POST", "/api/projects/"+f.project.ID+"/assets", map[string]any{
		"kind": "link", "name": "不能写", "url": "https://example.com/spec",
	}, 403, "read_only")
	var list struct {
		Assets []task.Asset `json:"assets"`
	}
	f.ok(t, "owner", "GET", "/api/projects/"+f.project.ID+"/assets", nil, &list)
}
