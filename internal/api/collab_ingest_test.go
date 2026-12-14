package api

import (
	"encoding/json"
	"testing"
	"time"

	"lumen/internal/transcript"
)

// plainTranscript 造一份最小会话 JSON（cwd 决定它在哪个目录下），序列化是确定的：
// 同样的参数得到同样的字节，重复上传会落到 unchanged 分支。
func plainTranscript(id, userText, cwd string) string {
	tr := transcript.UnifiedTranscript{V: 1, ID: id, Source: transcript.SourceClaudeCode,
		Timestamp: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Cwd: &cwd}
	if userText != "" {
		tr.Messages = append(tr.Messages, transcript.Message{Type: transcript.MsgUser, Text: userText})
		tr.UserMsgCount = 1
	}
	tr.MessageCount = len(tr.Messages)
	b, _ := json.Marshal(tr) // 这个结构体的序列化不会失败
	return string(b)
}

// ingest 以 user 的身份上传会话 JSON，返回 transcript 行 id 与三态之一。
func (f *collabFixture) ingest(t *testing.T, user, tr string) (string, string) {
	t.Helper()
	body, ctype := ingestBody(t, tr, "")
	resp := postIngest(t, f.ts.URL, f.tokens[user], body, ctype)
	defer resp.Body.Close()
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 {
		t.Fatalf("ingest as %s: status %d, err %v", user, resp.StatusCode, err)
	}
	return out.ID, out.Status
}

// 会话里的任务标记不再自动关联：会话挂到任务上只认手工（项目「会话」页 / 任务页的「关联会话」）。
func TestIngestIgnoresTaskMarkers(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "贴了简报的任务") // T-1，owner 的项目
	folder := `~\code\a`
	path := "/api/tasks/" + tk.ID + "/sessions"
	var list sessionListResp

	// 上传者是项目成员：升级前这两步都会靠消息里的标记自动挂上任务。
	row, status := f.ingest(t, "owner", plainTranscript("sess-owner", "[lumen-task:T-1] 做这个", folder))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	if _, status = f.ingest(t, "owner", plainTranscript("sess-owner", "[lumen-task:T-1] 继续", folder)); status != "updated" {
		t.Fatalf("second upload status = %q", status)
	}
	f.ok(t, "owner", "GET", path, nil, &list)
	if len(list.Sessions) != 0 || list.HiddenSessions != 0 {
		t.Fatalf("markers must not link sessions any more: %+v", list)
	}
	var feed eventListResp
	f.ok(t, "owner", "GET", "/api/events?task="+tk.ID, nil, &feed)
	for _, kind := range kinds(feed.Events) {
		if kind == "task_session_linked" {
			t.Errorf("no link must happen at ingest, got event %q in %v", kind, kinds(feed.Events))
		}
	}

	// 采集本身照常：会话在，把它所在的目录关联到项目后归属项目，然后可以手工挂上。
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/folders", map[string]any{"folder": folder}, nil)
	var transcripts listTranscriptsResp
	f.ok(t, "owner", "GET", "/api/transcripts?project="+f.project.ID, nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != row || len(transcripts.Transcripts[0].Tasks) != 0 {
		t.Fatalf("project sessions = %+v", transcripts.Transcripts)
	}
	f.ok(t, "owner", "POST", path, map[string]any{"transcriptId": row}, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].How != "manual" {
		t.Fatalf("manual link = %+v", list.Sessions)
	}
	f.ok(t, "owner", "GET", "/api/transcripts?project="+f.project.ID, nil, &transcripts)
	if tasks := transcripts.Transcripts[0].Tasks; len(tasks) != 1 || tasks[0].ID != tk.ID {
		t.Errorf("tasks on the project session row = %+v, want %s", tasks, tk.ID)
	}
}
