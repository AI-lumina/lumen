package db

import (
	"errors"
	"testing"
)

func TestComments(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "评论")

	first, err := d.AddComment(peer.ID, tk.ID, "第一条")
	if err != nil || first.Author == nil || first.Author.Username != "peer" || first.TaskID != tk.ID {
		t.Fatalf("AddComment = %+v, %v", first, err)
	}
	if _, err := d.AddComment(owner.ID, tk.ID, "第二条"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddComment(outsider.ID, tk.ID, "圈外人也想评论"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider comment: got %v", err)
	}
	list, err := d.ListComments(tk.ID, 50)
	if err != nil || len(list) != 2 || list[0].Body != "第一条" || list[1].Body != "第二条" {
		t.Fatalf("ListComments = %+v, %v", list, err)
	}

	// 作者本人可以改；项目管理员也可以改别人的；圈外人不行
	if err := d.EditCommentForUser(peer.ID, first.ID, "改过了"); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListComments(tk.ID, 50); list[0].Body != "改过了" || list[0].EditedAt == nil || list[1].EditedAt != nil {
		t.Errorf("after edit = %+v", list)
	}
	if err := d.EditCommentForUser(outsider.ID, first.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider edit: got %v", err)
	}
	if err := d.EditCommentForUser(owner.ID, first.ID, "项目管理员也能改"); err != nil {
		t.Errorf("project admin edit: %v", err)
	}
	if err := d.DeleteCommentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider delete: got %v", err)
	}
	if err := d.DeleteCommentForUser(peer.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListComments(tk.ID, 50); len(list) != 1 {
		t.Errorf("after delete = %+v", list)
	}
	// 动态里有一条 task_commented 指向被删掉的评论——事件不跟着删，界面要能显示「评论已删除」
	events, _, _ := d.ListEvents(EventQuery{UserID: peer.ID, TaskID: tk.ID})
	commented := 0
	for _, e := range events {
		if e.Kind == "task_commented" {
			commented++
		}
	}
	if commented != 2 {
		t.Errorf("task_commented events = %d, want 2", commented)
	}
}
