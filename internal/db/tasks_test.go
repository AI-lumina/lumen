package db

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"lumen/internal/task"
)

func pstatus(s task.Status) *task.Status { return &s }
func pint64(n int64) *int64              { return &n }

func mustTask(t *testing.T, d *DB, projectID, createdBy, title string) *task.Task {
	t.Helper()
	tk, err := d.CreateTask(NewTask{ProjectID: projectID, CreatedBy: createdBy, Fields: task.TaskUpdate{Title: pstr(title)}})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestCreateTaskNumbersAndDefaults(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	repoID, err := d.EnsureRepo("github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	first, err := d.CreateTask(NewTask{ProjectID: pr.ID, CreatedBy: owner.ID,
		Fields: task.TaskUpdate{Title: pstr("第一个"), Labels: plabels([]string{" a ", "a", ""}), AssigneeID: pstr(peer.ID),
			RepoID: pstr(repoID), Branch: pstr("main"), StartAt: pint64(1765238400000), DueAt: pint64(1765324800000),
			Deliverables: &[]task.Deliverable{{Path: "out/report.md"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "T-1" || first.Status != task.StatusTodo || first.Priority != task.PriorityNormal {
		t.Fatalf("first = %+v", first.TaskSummary)
	}
	if len(first.Labels) != 1 || first.Labels[0] != "a" {
		t.Errorf("labels should be trimmed and deduped, got %q", first.Labels)
	}
	if first.Assignee == nil || first.Assignee.Username != "peer" || first.Repo == nil || first.Repo.ID != repoID {
		t.Errorf("refs = %+v / %+v", first.Assignee, first.Repo)
	}
	if first.CreatedBy == nil || first.CreatedBy.Username != "owner" || first.ProjectName != pr.Name {
		t.Errorf("creator / project = %+v / %q", first.CreatedBy, first.ProjectName)
	}
	if first.StartAt == nil || *first.StartAt != 1765238400000 {
		t.Errorf("start = %v", first.StartAt)
	}
	if first.DueAt == nil || *first.DueAt != 1765324800000 || first.Branch != "main" {
		t.Errorf("due / branch = %v / %q", first.DueAt, first.Branch)
	}
	if len(first.Deliverables) != 1 || first.Sources == nil || first.SessionCount != 0 || first.DoneAt != nil {
		t.Errorf("defaults = %+v", first)
	}
	second := mustTask(t, d, pr.ID, owner.ID, "第二个")
	if second.ID != "T-2" || second.Assignee != nil || second.Repo != nil || second.DueAt != nil || second.StartAt != nil || len(second.Labels) != 0 {
		t.Errorf("second = %+v", second.TaskSummary)
	}
}

// 任务号全局单调、互不相同（T10）。并发创建走 8 个 goroutine。
func TestCreateTaskConcurrentNumbers(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tk, err := d.CreateTask(NewTask{ProjectID: pr.ID, CreatedBy: owner.ID,
				Fields: task.TaskUpdate{Title: pstr("并发")}})
			ids[i], errs[i] = tk.ID, err
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if seen[ids[i]] || !strings.HasPrefix(ids[i], "T-") {
			t.Errorf("duplicate or malformed id %q (all: %q)", ids[i], ids)
		}
		seen[ids[i]] = true
	}
}

func TestTaskVisibility(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "可见性")
	for _, uid := range []string{owner.ID, peer.ID, root.ID} {
		if _, err := d.GetTaskForUser(uid, tk.ID); err != nil {
			t.Errorf("%s should see %s: %v", uid, tk.ID, err)
		}
	}
	if _, err := d.GetTaskForUser(outsider.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider: got %v", err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: outsider.ID}); len(list) != 0 {
		t.Errorf("outsider list = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 1 {
		t.Errorf("peer list = %+v", list)
	}

	// 回收站：只有创建者与有管理权的人看得到；peer 两者都不是
	if err := d.DeleteTaskForUser(owner.ID, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GetTaskForUser(owner.ID, tk.ID); got == nil || got.DeletedAt == nil {
		t.Fatal("deleted task should carry deletedAt")
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 0 {
		t.Errorf("deleted task must leave the board: %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Deleted: true}); len(list) != 0 {
		t.Errorf("peer must not see the recycle bin of someone else's task: %+v", list)
	}
	for _, uid := range []string{owner.ID, root.ID} {
		if list, _ := d.ListTasksForUser(TaskFilter{UserID: uid, Deleted: true}); len(list) != 1 {
			t.Errorf("%s should see the recycle bin", uid)
		}
	}
	if err := d.DeleteTaskForUser(peer.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer must not delete: got %v", err)
	}
	if err := d.RestoreTaskForUser(peer.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer must not restore: got %v", err)
	}
	if err := d.RestoreTaskForUser(owner.ID, tk.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 1 {
		t.Errorf("restored task should be back: %+v", list)
	}

	// 普通成员删得掉、恢复得了自己建的任务；而且只动这一个——同项目里别人建的任务留在原地
	mine := mustTask(t, d, pr.ID, peer.ID, "peer 建的")
	theirs := mustTask(t, d, pr.ID, owner.ID, "owner 建的")
	if err := d.DeleteTaskForUser(peer.ID, mine.ID); err != nil {
		t.Fatalf("creator delete: %v", err)
	}
	if got, _ := d.GetTaskForUser(owner.ID, theirs.ID); got == nil || got.DeletedAt != nil {
		t.Errorf("deleting one task must not touch its neighbours: %+v", got)
	}
	if err := d.RestoreTaskForUser(peer.ID, mine.ID); err != nil {
		t.Fatalf("creator restore: %v", err)
	}
	if got, _ := d.GetTaskForUser(peer.ID, theirs.ID); got == nil || got.DeletedAt != nil {
		t.Errorf("restoring one task must not touch its neighbours: %+v", got)
	}
}

func TestListTasksFilters(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	a := mustTask(t, d, pr.ID, owner.ID, "甲")
	b := mustTask(t, d, pr.ID, owner.ID, "乙")
	if _, _, err := d.UpdateTaskForUser(owner.ID, a.ID, task.TaskUpdate{Status: pstatus(task.StatusDone),
		AssigneeID: pstr(peer.ID), Labels: plabels([]string{"前端"})}); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Status: task.StatusDone})
	if err != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("status filter = %+v, %v", list, err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Assignee: peer.ID}); len(list) != 1 || list[0].ID != a.ID {
		t.Errorf("assignee filter = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Label: "前端"}); len(list) != 1 || list[0].ID != a.ID {
		t.Errorf("label filter = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Label: "后端"}); len(list) != 0 {
		t.Errorf("label filter miss = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Status: task.StatusTodo}); len(list) != 1 || list[0].ID != b.ID {
		t.Errorf("todo filter = %+v", list)
	}
}

func TestUpdateTaskFieldsAndEvents(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "原始标题")

	got, ch, err := d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusDoing),
		Branch: pstr("feat"), AssigneeID: pstr(peer.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != task.StatusDoing || got.Branch != "feat" || got.Assignee == nil || got.Assignee.Username != "peer" {
		t.Fatalf("after update = %+v", got.TaskSummary)
	}
	if ch.StatusFrom != task.StatusTodo || ch.StatusTo != task.StatusDoing || ch.AssigneeTo == nil || *ch.AssigneeTo != peer.ID {
		t.Errorf("change = %+v", ch)
	}
	if strings.Join(ch.Fields, ",") != "branch" {
		t.Errorf("fields = %q", ch.Fields)
	}

	// done_at 随状态走
	if got, _, err = d.UpdateTaskForUser(peer.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusDone)}); err != nil || got.DoneAt == nil {
		t.Fatalf("done: %+v, %v", got, err)
	}
	if got, _, _ = d.UpdateTaskForUser(peer.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusTodo)}); got.DoneAt != nil {
		t.Errorf("leaving done should clear done_at: %+v", got)
	}
	// 清空处理人、截止日期
	if got, ch, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{AssigneeID: pstr("")}); got.Assignee != nil || ch.AssigneeTo == nil || *ch.AssigneeTo != "" {
		t.Errorf("clear assignee = %+v, %+v", got.TaskSummary, ch)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{DueAt: pint64(5)}); got.DueAt == nil || *got.DueAt != 5 {
		t.Errorf("due = %v", got.DueAt)
	}
	// startAt 与 dueAt 同规：设了之后，不带它的 PATCH 不清空；传 0 清空
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{StartAt: pint64(7)}); got.StartAt == nil || *got.StartAt != 7 {
		t.Errorf("start = %v", got.StartAt)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{DueAt: pint64(6)}); got.StartAt == nil || *got.StartAt != 7 {
		t.Errorf("a patch without startAt must not clear it: %v", got.StartAt)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{StartAt: pint64(0)}); got.StartAt != nil {
		t.Errorf("zero start should clear: %v", got.StartAt)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{DueAt: pint64(0)}); got.DueAt != nil {
		t.Errorf("zero due should clear: %v", got.DueAt)
	}
	// 没有实际变化的修改：不更新、不记事件
	before, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID, Limit: 100})
	if _, ch, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Branch: pstr("feat")}); len(ch.Fields) != 0 {
		t.Errorf("no-op patch reported changes: %+v", ch)
	}
	after, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID, Limit: 100})
	if len(after) != len(before) {
		t.Errorf("no-op patch wrote events: %d -> %d", len(before), len(after))
	}
	// 圈外人改不了
	if _, _, err = d.UpdateTaskForUser(outsider.ID, tk.ID, task.TaskUpdate{Title: pstr("x")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider: got %v", err)
	}
	// 事件种类齐全
	kinds := map[string]int{}
	for _, e := range after {
		kinds[e.Kind]++
	}
	if kinds["task_status"] != 3 || kinds["task_assigned"] != 2 || kinds["task_updated"] < 1 {
		t.Errorf("events = %v", kinds)
	}
}

func TestTaskWriteStateSentinels(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	tk := mustTask(t, d, pr.ID, owner.ID, "哨兵")
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Title: pstr("x")}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("archived project: got %v", err)
	}
	if err := d.DeleteTaskForUser(owner.ID, tk.ID); !errors.Is(err, ErrReadOnly) {
		t.Errorf("deleting in an archived project: got %v", err)
	}
	if err := d.RestoreTaskForUser(owner.ID, tk.ID); !errors.Is(err, ErrReadOnly) {
		t.Errorf("restoring in an archived project: got %v", err)
	}
	if _, err := d.AddComment(owner.ID, tk.ID, "x"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("comment on archived project: got %v", err)
	}
}

// 落库的是空切片而不是 NULL 的 JSON 文本 "null"：前端拿到的永远是数组。
func TestTaskJSONColumnsAreArrays(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	tk := mustTask(t, d, pr.ID, owner.ID, "数组")
	var labels, dels string
	if err := d.QueryRow(`SELECT labels, deliverables FROM tasks WHERE id = ?`, tk.ID).Scan(&labels, &dels); err != nil {
		t.Fatal(err)
	}
	if labels != "[]" || dels != "[]" {
		t.Errorf("labels = %q, deliverables = %q", labels, dels)
	}
}
