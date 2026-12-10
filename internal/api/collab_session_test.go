package api

import (
	"testing"

	"lumen/internal/task"
)

type sessionListResp struct {
	Sessions       []task.SessionLink `json:"sessions"`
	HiddenSessions int                `json:"hiddenSessions"`
}

func TestSessionLinkEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	tk := f.mustCreateTask(t, "关联会话")
	path := "/api/tasks/" + tk.ID + "/sessions"
	repo := mustCreateRepo(t, f.s, "github.com/o/r")
	folder := `~\code\a`
	peerTr := mustCreateTranscriptInFolder(t, f.s, f.peer.ID, &folder, 1000, &repo)
	outsiderTr := mustCreateTranscript(t, f.s, repo, f.outsider.ID)
	mustStoreTranscriptJSON(t, f.s, peerTr, f.peer.ID, sampleTranscript)

	// 手工关联的前提是会话归属项目：peer 得先把自己会话所在的目录关联到项目。
	f.want(t, "peer", "POST", path, map[string]any{"transcriptId": peerTr}, 404, "not_found")
	f.ok(t, "peer", "POST", "/api/projects/"+id+"/folders", map[string]any{"folder": folder}, nil)

	// 手工关联：只能关联本人上传的会话，且必须是项目成员。不满足时与「不存在」同一个 404。
	f.want(t, "owner", "POST", path, map[string]any{"transcriptId": peerTr}, 404, "not_found")
	f.want(t, "outsider", "POST", path, map[string]any{"transcriptId": outsiderTr}, 404, "not_found")
	var list sessionListResp
	f.ok(t, "peer", "POST", path, map[string]any{"transcriptId": peerTr}, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].TranscriptID != peerTr || list.Sessions[0].How != "manual" || list.Sessions[0].Username != "peer" {
		t.Fatalf("after link = %+v", list.Sessions)
	}

	// D12 默认：owner 是项目管理员但没有这个仓库的 ACL——看得到数量，看不到内容
	f.ok(t, "owner", "GET", path, nil, &list)
	if len(list.Sessions) != 0 || list.HiddenSessions != 1 {
		t.Fatalf("owner without consent: %d visible, %d hidden", len(list.Sessions), list.HiddenSessions)
	}
	var detail taskDetail
	f.ok(t, "owner", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Sessions) != 0 || detail.HiddenSessions != 1 {
		t.Errorf("detail for owner = %d visible, %d hidden", len(detail.Sessions), detail.HiddenSessions)
	}
	// 任务页不是绕过 ACL 的后门：会话详情、列表仍然受会话谓词保护
	f.want(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, 404, "not_found")
	var transcripts listTranscriptsResp
	f.ok(t, "owner", "GET", "/api/transcripts", nil, &transcripts)
	for _, tr := range transcripts.Transcripts {
		if tr.ID == peerTr {
			t.Error("owner must not see peer's transcript in the list while consent is off")
		}
	}

	// 打开「关联即同意」：整个会话对项目成员可见
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": true}, nil)
	f.ok(t, "owner", "GET", path, nil, &list)
	if len(list.Sessions) != 1 || list.HiddenSessions != 0 {
		t.Errorf("owner with consent: %d visible, %d hidden", len(list.Sessions), list.HiddenSessions)
	}
	f.ok(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, nil)
	f.ok(t, "owner", "GET", "/api/transcripts", nil, &transcripts)
	found := false
	for _, tr := range transcripts.Transcripts {
		if tr.ID == peerTr {
			found = true
		}
	}
	if !found {
		t.Error("consent on: linked transcript must appear in the list")
	}
	// 站点 admin 与上传者本人不依赖这个开关
	f.ok(t, "root", "GET", "/api/transcripts/"+peerTr, nil, nil)
	f.ok(t, "peer", "GET", "/api/transcripts/"+peerTr, nil, nil)

	// 关掉开关，可见性立刻收回
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": false}, nil)
	f.want(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, 404, "not_found")

	// 解除：上传者本人或项目管理员
	f.want(t, "outsider", "DELETE", path+"/"+peerTr, nil, 404, "not_found")
	f.ok(t, "owner", "DELETE", path+"/"+peerTr, nil, nil)
	f.ok(t, "peer", "GET", path, nil, &list)
	if len(list.Sessions) != 0 || list.HiddenSessions != 0 {
		t.Errorf("after unlink = %+v", list)
	}
	// 重新关联会清掉墓碑
	f.ok(t, "peer", "POST", path, map[string]any{"transcriptId": peerTr}, &list)
	if len(list.Sessions) != 1 {
		t.Errorf("re-link = %+v", list)
	}

	// mine=1：只列本人上传的会话，给手工关联的挑选列表用
	f.ok(t, "peer", "GET", "/api/transcripts?mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != peerTr {
		t.Errorf("peer mine=1 = %+v", transcripts.Transcripts)
	}
	f.ok(t, "owner", "GET", "/api/transcripts?mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 0 {
		t.Errorf("owner mine=1 = %+v", transcripts.Transcripts)
	}
	// project 过滤：归属项目的会话（peer 关联了目录，owner 没有）；行上带着本项目里已挂的任务
	f.ok(t, "peer", "GET", "/api/transcripts?project="+id+"&mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != peerTr ||
		len(transcripts.Transcripts[0].Tasks) != 1 || transcripts.Transcripts[0].Tasks[0].ID != tk.ID {
		t.Errorf("peer project sessions = %+v", transcripts.Transcripts)
	}
	f.ok(t, "owner", "GET", "/api/transcripts?project="+id+"&mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 0 {
		t.Errorf("owner associated no folder: %+v", transcripts.Transcripts)
	}
	// 不带 mine：站点 admin 照旧看到全部
	f.ok(t, "root", "GET", "/api/transcripts", nil, &transcripts)
	if len(transcripts.Transcripts) != 2 {
		t.Errorf("root list = %+v", transcripts.Transcripts)
	}
}
