package api

import (
	"reflect"
	"sort"
	"testing"

	"lumen/internal/task"
)

type eventListResp struct {
	Events     []task.Event `json:"events"`
	NextCursor string       `json:"nextCursor"`
}

func kinds(events []task.Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}

// newestFirst 断言事件按创建时间从新到旧。
func newestFirst(t *testing.T, events []task.Event) {
	t.Helper()
	for i := 1; i < len(events); i++ {
		if events[i-1].CreatedAt < events[i].CreatedAt {
			t.Fatalf("events are not newest first: %v", kinds(events))
		}
	}
}

func TestCommentEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "实现登录页")
	add := "/api/tasks/" + tk.ID + "/comments"

	f.want(t, "outsider", "POST", add, map[string]any{"body": "x"}, 404, "not_found")
	f.want(t, "peer", "POST", add, map[string]any{"body": "  "}, 400, "validation_failed")
	var c task.Comment
	f.ok(t, "peer", "POST", add, map[string]any{"body": "我来做"}, &c)
	if c.Author == nil || c.Author.Username != "peer" || c.TaskID != tk.ID {
		t.Fatalf("comment = %+v", c)
	}
	// 改：作者或项目管理员
	f.ok(t, "peer", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "改主意了"}, nil)
	f.want(t, "outsider", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "x"}, 404, "not_found")
	f.ok(t, "owner", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "项目管理员也能改"}, nil)
	var detail taskDetail
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Comments) != 1 || detail.Comments[0].Body != "项目管理员也能改" || detail.Comments[0].EditedAt == nil {
		t.Errorf("comments in detail = %+v", detail.Comments)
	}
	// 删
	f.want(t, "outsider", "DELETE", "/api/comments/"+c.ID, nil, 404, "not_found")
	f.ok(t, "peer", "DELETE", "/api/comments/"+c.ID, nil, nil)
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Comments) != 0 {
		t.Errorf("comments after delete = %+v", detail.Comments)
	}
	// 已归档的项目不能评论
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/archive", nil, nil)
	f.want(t, "owner", "POST", add, map[string]any{"body": "x"}, 403, "read_only")
}

func TestEventEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	tk := f.mustCreateTask(t, "实现登录页")
	f.ok(t, "peer", "POST", "/api/tasks/"+tk.ID+"/comments", map[string]any{"body": "我来做"}, nil)

	// 可见性跟着项目走。夹具本身会产生一条「成员加入」，所以这里一共三条
	var feed eventListResp
	f.ok(t, "peer", "GET", "/api/events?project="+id, nil, &feed)
	got := kinds(feed.Events)
	sort.Strings(got)
	if want := []string{"project_member_added", "task_commented", "task_created"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("feed = %v, want %v", got, want)
	}
	newestFirst(t, feed.Events)
	for _, e := range feed.Events {
		if e.Kind == "task_commented" && (e.Actor == nil || e.Actor.Username != "peer") {
			t.Errorf("actor = %+v", e.Actor)
		}
	}
	f.ok(t, "outsider", "GET", "/api/events?project="+id, nil, &feed)
	if len(feed.Events) != 0 {
		t.Errorf("outsider feed = %v", kinds(feed.Events))
	}
	f.want(t, "nobody", "GET", "/api/events", nil, 401, "unauthorized")

	// 与我有关 = 我负责的或我创建的任务上的事件（项目级的「成员加入」不算）
	f.ok(t, "peer", "GET", "/api/events?scope=me", nil, &feed)
	if len(feed.Events) != 0 {
		t.Errorf("peer scope=me = %v", kinds(feed.Events))
	}
	f.ok(t, "owner", "GET", "/api/events?scope=me", nil, &feed)
	if len(feed.Events) != 2 {
		t.Errorf("owner scope=me = %v", kinds(feed.Events))
	}
	f.ok(t, "peer", "GET", "/api/events?task="+tk.ID, nil, &feed)
	if len(feed.Events) != 2 {
		t.Errorf("task filter = %v", kinds(feed.Events))
	}

	// 参数校验与分页：三条事件，每页两条
	f.want(t, "peer", "GET", "/api/events?cursor=bad", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?limit=0", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?limit=101", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?scope=theirs", nil, 400, "bad_request")
	f.ok(t, "peer", "GET", "/api/events?project="+id+"&limit=2", nil, &feed)
	if len(feed.Events) != 2 || feed.NextCursor == "" {
		t.Fatalf("page1 = %v, cursor %q", kinds(feed.Events), feed.NextCursor)
	}
	newestFirst(t, feed.Events)
	f.ok(t, "peer", "GET", "/api/events?project="+id+"&limit=2&cursor="+feed.NextCursor, nil, &feed)
	if len(feed.Events) != 1 || feed.NextCursor != "" || feed.Events[0].Kind != "project_member_added" {
		t.Errorf("page2 = %v, cursor %q", kinds(feed.Events), feed.NextCursor)
	}
}
