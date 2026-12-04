package api

import (
	"encoding/json"
	"testing"
	"time"

	"lumen/internal/db"
	"lumen/internal/task"
	"lumen/internal/transcript"
)

// markedTranscript 造一份带（或不带）任务标记的最小会话 JSON，序列化是确定的：
// 同样的参数得到同样的字节，重复上传会落到 unchanged 分支。
func markedTranscript(id, userText, agentText string) string {
	tr := transcript.UnifiedTranscript{V: 1, ID: id, Source: transcript.SourceClaudeCode,
		Timestamp: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	if userText != "" {
		tr.Messages = append(tr.Messages, transcript.Message{Type: transcript.MsgUser, Text: userText})
	}
	if agentText != "" {
		tr.Messages = append(tr.Messages, transcript.Message{Type: transcript.MsgAgent, Text: agentText})
	}
	tr.MessageCount = len(tr.Messages)
	if userText != "" {
		tr.UserMsgCount = 1
	}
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

func TestIngestLinksTaskMarkers(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "贴了简报的任务") // T-1，owner 的项目
	// 圈外人自己的项目与任务 T-2
	other, err := f.s.DB.CreateProject(db.CreateProjectParams{Name: "别人的项目", CreatedBy: f.outsider.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.CreateTask(db.NewTask{ProjectID: other.ID, CreatedBy: f.outsider.ID,
		Fields: task.TaskUpdate{Title: pstr("别的任务")}}); err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + tk.ID + "/sessions"
	var list sessionListResp
	sessions := func(user string) int {
		t.Helper()
		f.ok(t, user, "GET", path, nil, &list)
		return len(list.Sessions)
	}

	// 成员贴了简报：created 之后自动关联
	row, status := f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 做这个", ""))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Fatalf("after first upload: %d sessions", n)
	}
	if list.Sessions[0].TranscriptID != row || list.Sessions[0].How != "marker" {
		t.Errorf("link = %+v", list.Sessions[0])
	}
	var feed eventListResp
	f.ok(t, "owner", "GET", "/api/events?task="+tk.ID, nil, &feed)
	found := false
	for _, e := range feed.Events {
		if e.Kind == "task_session_linked" {
			found = true
		}
	}
	if !found {
		t.Errorf("no task_session_linked event: %v", kinds(feed.Events))
	}

	// 圈外人也贴了同一个标记：不是成员，不关联，也不报错
	if _, status = f.ingest(t, "outsider", markedTranscript("sess-outsider", "[lumen-task:T-1] 我也想做", "")); status != "created" {
		t.Errorf("outsider ingest status = %q", status)
	}
	if n := sessions("root"); n != 1 {
		t.Errorf("outsider's marker must not link: %d sessions", n)
	}

	// 同一个会话内容变化后重新上传（updated）：不重复
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 继续", "")); status != "updated" {
		t.Errorf("second upload status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Errorf("after update: %d sessions", n)
	}
	// 内容没变的重传（unchanged）：不变
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 继续", "")); status != "unchanged" {
		t.Errorf("third upload status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Errorf("after unchanged: %d sessions", n)
	}

	// agent 回复里的标记也算（D17）：这是「agent 自己经 MCP 领任务」的流程
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner-2", "开始处理 T-1", "[lumen-task:T-1] 我开始处理")); status != "created" {
		t.Errorf("agent-marker upload status = %q", status)
	}
	if n := sessions("owner"); n != 2 {
		t.Errorf("agent marker: %d sessions", n)
	}

	// 不存在的任务、没有标记的会话：静默
	f.ingest(t, "owner", markedTranscript("sess-owner-3", "[lumen-task:T-999] 不存在的任务", ""))
	f.ingest(t, "owner", markedTranscript("sess-owner-4", "随便聊聊", ""))
	if n := sessions("owner"); n != 2 {
		t.Errorf("unknown marker / no marker: %d sessions", n)
	}

	// 一个会话里有两个标记，分别属于两个项目：各挂各的
	if _, status = f.ingest(t, "outsider", markedTranscript("sess-outsider-2", "[lumen-task:T-1] 和 [lumen-task:T-2]", "")); status != "created" {
		t.Errorf("two-marker upload status = %q", status)
	}
	f.ok(t, "outsider", "GET", "/api/tasks/T-2/sessions", nil, &list)
	if len(list.Sessions) != 1 {
		t.Errorf("outsider's own task should get the link: %+v", list.Sessions)
	}
}

// A7：关联出错不能影响采集。用一个触发器让关联写入失败，会话必须照常落库。
func TestIngestSurvivesLinkFailure(t *testing.T) {
	f := newCollabFixture(t)
	f.mustCreateTask(t, "任务")
	if _, err := f.s.DB.Exec(`CREATE TRIGGER block_task_session BEFORE INSERT ON task_sessions
		BEGIN SELECT RAISE(ABORT, 'blocked by test'); END`); err != nil {
		t.Fatal(err)
	}
	row, status := f.ingest(t, "owner", markedTranscript("sess-1", "[lumen-task:T-1] 做这个", ""))
	if status != "created" {
		t.Fatalf("ingest status = %q, want created", status)
	}
	f.want(t, "owner", "GET", "/api/transcripts/"+row, nil, 200, "")
}
