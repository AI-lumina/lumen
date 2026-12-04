package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"lumen/internal/task"
)

// newAttachment 造一个内容各不相同的附件（sha 由 i 决定）。
func newAttachment(taskID, uploaderID string, i int) NewAttachment {
	return NewAttachment{TaskID: taskID, SHA256: fmt.Sprintf("%064x", i), Name: "a.txt",
		MediaType: "text/plain", Size: 1, UploaderID: uploaderID}
}

func TestAttachments(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "附件")

	first, err := d.AddAttachment(newAttachment(tk.ID, owner.ID, 1))
	if err != nil || first.Uploader == nil || first.Uploader.Username != "owner" || first.ID == "" {
		t.Fatalf("AddAttachment = %+v, %v", first, err)
	}
	if _, err := d.AddAttachment(newAttachment(tk.ID, peer.ID, 2)); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListAttachments(tk.ID); err != nil || len(list) != 2 {
		t.Fatalf("ListAttachments = %+v, %v", list, err)
	}
	// 可见性跟着任务走：成员看得到，圈外人不行
	if got, err := d.GetAttachmentForUser(peer.ID, first.ID); err != nil || got.ID != first.ID {
		t.Errorf("member get = %+v, %v", got, err)
	}
	if _, err := d.GetAttachmentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider get: got %v", err)
	}
	// 总量上限：已有 2 字节，再放一个贴着上限的文件就超了
	big := NewAttachment{TaskID: tk.ID, SHA256: strings.Repeat("c", 64), Name: "big.bin",
		MediaType: "application/octet-stream", Size: task.MaxAttachmentTotal, UploaderID: owner.ID}
	if _, err := d.AddAttachment(big); !errors.Is(err, ErrAttachmentTooLarge) {
		t.Errorf("total limit: got %v", err)
	}
	// 数量上限：用一个新任务贴着上限加
	full := mustTask(t, d, pr.ID, owner.ID, "附件数量上限")
	for i := 0; i < task.MaxAttachments; i++ {
		if _, err := d.AddAttachment(newAttachment(full.ID, owner.ID, i)); err != nil {
			t.Fatalf("attachment %d: %v", i, err)
		}
	}
	if _, err := d.AddAttachment(newAttachment(full.ID, owner.ID, task.MaxAttachments)); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("count limit: got %v", err)
	}
	// 删除：上传者，或对该任务有管理权的人；peer 对 first 两者都不是
	if err := d.DeleteAttachmentForUser(peer.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer delete: got %v", err)
	}
	if err := d.DeleteAttachmentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider delete: got %v", err)
	}
	if err := d.DeleteAttachmentForUser(owner.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := d.ListAttachments(tk.ID); len(list) != 1 {
		t.Errorf("after delete = %+v", list)
	}
	// 圈外人不能往别人的任务上传
	if _, err := d.AddAttachment(newAttachment(tk.ID, outsider.ID, 9)); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider upload: got %v", err)
	}
}

func TestAttachmentCountInTaskSummary(t *testing.T) {
	// 表格视图的「附件」列来自列表接口的派生字段：随附件增删实时变化。
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	tk := mustTask(t, d, pr.ID, owner.ID, "附件计数")
	if _, err := d.AddAttachment(newAttachment(tk.ID, owner.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddAttachment(newAttachment(tk.ID, owner.ID, 2)); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTasksForUser(TaskFilter{UserID: owner.ID, ProjectID: pr.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AttachmentCount != 2 {
		t.Fatalf("attachmentCount = %d, want 2 (%+v)", list[0].AttachmentCount, list[0])
	}
}
