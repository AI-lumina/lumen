package api

import (
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/task"
)

// 项目目录关联：任何成员都能把自己的目录关联到项目，目录下的会话归属项目（按人，不按路径）。
func TestProjectFolderEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	path := "/api/projects/" + id + "/folders"
	a := `~\code\a`
	peerA := mustCreateTranscriptInFolder(t, f.s, f.peer.ID, &a, 1000, nil)
	mustCreateTranscriptInFolder(t, f.s, f.owner.ID, &a, 1100, nil)

	// 入参：folder 必填（空串 = 未归类，也算一个目录）；太长的拒掉。
	f.want(t, "peer", "POST", path, map[string]any{}, 400, "bad_request")
	f.want(t, "peer", "POST", path, "not an object", 400, "bad_request")
	f.want(t, "peer", "POST", path, map[string]any{"folder": strings.Repeat("x", 1025)}, 400, "validation_failed")
	// 看不到项目的人 404；站点 admin 看得到项目，但「让我的会话归属项目」只认成员身份。
	f.want(t, "outsider", "POST", path, map[string]any{"folder": a}, 404, "not_found")
	f.want(t, "root", "POST", path, map[string]any{"folder": a}, 403, "not_a_member")

	// 普通成员就能关联。响应是更新后的项目：folders 里是谁的目录、目录、这个人在该目录下的会话数。
	var pr task.Project
	f.ok(t, "peer", "POST", path, map[string]any{"folder": a}, &pr)
	if len(pr.Folders) != 1 || pr.Folders[0].User.Username != "peer" ||
		pr.Folders[0].Folder != a || pr.Folders[0].Sessions != 1 {
		t.Fatalf("folders = %+v", pr.Folders)
	}
	folderID := pr.Folders[0].ID
	// 重复关联是空操作；未归类也能关联。
	f.ok(t, "peer", "POST", path, map[string]any{"folder": a}, &pr)
	f.ok(t, "peer", "POST", path, map[string]any{"folder": ""}, &pr)
	if len(pr.Folders) != 2 {
		t.Fatalf("folders after re-adding = %+v", pr.Folders)
	}
	uncategorizedID := ""
	for _, pf := range pr.Folders {
		if pf.Folder == "" {
			uncategorizedID = pf.ID
		}
	}
	// 成员的只读项目视图里也带着 folders。
	var memberView task.Project
	f.ok(t, "owner", "GET", "/api/projects/"+id, nil, &memberView)
	if len(memberView.Folders) != 2 {
		t.Errorf("owner sees %d folders, want 2", len(memberView.Folders))
	}
	var feed eventListResp
	f.ok(t, "peer", "GET", "/api/events?project="+id, nil, &feed)
	added := 0
	for _, kind := range kinds(feed.Events) {
		if kind == "project_folder_added" {
			added++
		}
	}
	if added != 2 {
		t.Errorf("project_folder_added events = %d, want 2", added)
	}

	// 项目会话：只列归属项目、且观看者本来就看得到的会话。owner 的会话在同一个目录下，
	// 但 owner 没做关联——不归属项目。
	var transcripts listTranscriptsResp
	f.want(t, "outsider", "GET", "/api/transcripts?project="+id, nil, 404, "not_found")
	f.ok(t, "peer", "GET", "/api/transcripts?project="+id, nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != peerA {
		t.Errorf("peer project sessions = %+v", transcripts.Transcripts)
	}
	f.ok(t, "root", "GET", "/api/transcripts?project="+id, nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != peerA {
		t.Errorf("site admin project sessions = %+v, want only peer's (owner associated nothing)", transcripts.Transcripts)
	}
	// 没挂任务的行上没有 tasks（空数组被 omitempty 省掉）。
	if tasks := transcripts.Transcripts[0].Tasks; len(tasks) != 0 {
		t.Errorf("tasks on an unlinked row = %+v, want none", tasks)
	}

	// 解除：只能解除自己的。解除后这个人的会话不再归属项目。
	f.want(t, "owner", "DELETE", path+"/"+folderID, nil, 404, "not_found")
	f.want(t, "outsider", "DELETE", path+"/"+folderID, nil, 404, "not_found")
	f.ok(t, "peer", "DELETE", path+"/"+folderID, nil, nil)
	f.want(t, "peer", "DELETE", path+"/"+folderID, nil, 404, "not_found")
	f.ok(t, "root", "GET", "/api/transcripts?project="+id, nil, &transcripts)
	if len(transcripts.Transcripts) != 0 {
		t.Errorf("after removal the site admin sees %+v, want none", transcripts.Transcripts)
	}

	// 已归档的项目只读：不能再关联，也不能解除。
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/archive", nil, nil)
	f.want(t, "peer", "POST", path, map[string]any{"folder": a}, 403, "read_only")
	f.want(t, "peer", "DELETE", path+"/"+uncategorizedID, nil, 403, "read_only")
}

// 会话侧「关联任务」的状态：是不是上传者、已挂的任务、可挑选的项目与任务。
func TestTranscriptTasksEndpoint(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	a := `~\code\a`
	tk := f.mustCreateTask(t, "任务")
	peerTr := mustCreateTranscriptInFolder(t, f.s, f.peer.ID, &a, 1000, nil)
	path := "/api/transcripts/" + peerTr + "/tasks"
	var out db.TranscriptTasks

	// 目录还没关联：会话不归属任何项目——没有候选，也挂不上。
	f.ok(t, "peer", "GET", path, nil, &out)
	if !out.Owned || len(out.Tasks) != 0 || len(out.Projects) != 0 {
		t.Fatalf("before associating the folder = %+v", out)
	}
	f.want(t, "peer", "POST", "/api/tasks/"+tk.ID+"/sessions", map[string]any{"transcriptId": peerTr}, 404, "not_found")

	f.ok(t, "peer", "POST", "/api/projects/"+id+"/folders", map[string]any{"folder": a}, nil)
	f.ok(t, "peer", "GET", path, nil, &out)
	if !out.Owned || len(out.Projects) != 1 || out.Projects[0].ID != id ||
		len(out.Projects[0].Tasks) != 1 || out.Projects[0].Tasks[0].ID != tk.ID {
		t.Fatalf("candidates = %+v", out.Projects)
	}
	// 挂上之后出现在当前关联里。
	f.ok(t, "peer", "POST", "/api/tasks/"+tk.ID+"/sessions", map[string]any{"transcriptId": peerTr}, nil)
	f.ok(t, "peer", "GET", path, nil, &out)
	if len(out.Tasks) != 1 || out.Tasks[0].ID != tk.ID || out.Tasks[0].ProjectName != "门户" || out.Tasks[0].How != "manual" {
		t.Fatalf("links = %+v", out.Tasks)
	}

	// 观看者：owner 看不到 peer 的会话，404；站点 admin 看得到会话与任务，但不是上传者——没有候选。
	f.want(t, "owner", "GET", path, nil, 404, "not_found")
	f.ok(t, "root", "GET", path, nil, &out)
	if out.Owned || len(out.Projects) != 0 || len(out.Tasks) != 1 {
		t.Errorf("site admin view = %+v", out)
	}
	f.want(t, "root", "GET", "/api/transcripts/no-such/tasks", nil, 404, "not_found")
}
