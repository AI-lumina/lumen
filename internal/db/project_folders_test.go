package db

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"lumen/internal/task"
)

func TestProjectFolders(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	a, b := `~\code\a`, `~\code\b`
	ownerA1 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1000)
	ownerA2 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1100)
	ownerB := d.mustCreateTranscriptInFolder(t, owner.ID, &b, 1200)
	peerA := d.mustCreateTranscriptInFolder(t, peer.ID, &a, 1300)

	// 任何成员都能关联（peer 是普通成员）；重复关联是空操作。
	for _, err := range []error{
		d.AddProjectFolder(pr.ID, peer.ID, a),
		d.AddProjectFolder(pr.ID, peer.ID, a),
		d.AddProjectFolder(pr.ID, owner.ID, a),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// 不是成员的人关联不了：库里的复合外键挡下。站点 admin 也不算成员。
	if err := d.AddProjectFolder(pr.ID, outsider.ID, a); err == nil {
		t.Error("non-member association must be rejected")
	}
	if err := d.AddProjectFolder(pr.ID, root.ID, a); err == nil {
		t.Error("site admin who is not a member must not associate a folder")
	}

	// 项目响应带 folders：谁的目录、目录、这个人在该目录下的会话数（同目录下别人的不算）。
	got, err := d.GetProjectForUser(peer.ID, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Folders) != 2 {
		t.Fatalf("folders = %+v", got.Folders)
	}
	for _, f := range got.Folders {
		want := int64(1)
		if f.User.Username == "owner" {
			want = 2
		}
		if f.Folder != a || f.Sessions != want {
			t.Errorf("folder = %+v, want %s with %d sessions", f, a, want)
		}
	}
	events, _, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID})
	if err != nil {
		t.Fatal(err)
	}
	if n := countKind(events, "project_folder_added"); n != 2 {
		t.Errorf("project_folder_added events = %d, want 2 (the duplicate adds nothing)", n)
	}

	// 项目会话列表：只列归属项目的会话，按人算；以后新增的自动算；观看者仍然只看得到自己可见的。
	list := func(user string, projectID *string) []string {
		t.Helper()
		rows, err := d.ListVisibleTranscripts(user, nil, nil, projectID, false, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		sort.Strings(ids)
		return ids
	}
	peerView := list(peer.ID, &pr.ID)
	ownerView := list(owner.ID, &pr.ID)
	rootView := list(root.ID, &pr.ID)
	if !sameIDs(peerView, peerA) {
		t.Errorf("peer sees %v, want only their own session (owner's is not shared)", peerView)
	}
	if !sameIDs(ownerView, ownerA1, ownerA2) {
		t.Errorf("owner sees %v, want their two sessions in folder a", ownerView)
	}
	for _, id := range append(append([]string{}, ownerView...), peerView...) {
		if id == ownerB {
			t.Error("a session in a folder nobody associated must not belong to the project")
		}
	}
	if !sameIDs(rootView, ownerA1, ownerA2, peerA) {
		t.Errorf("site admin sees %v, want the three sessions belonging to the project", rootView)
	}
	if got := list(root.ID, nil); len(got) != 4 {
		t.Errorf("without the project filter the site admin sees %d sessions, want 4", len(got))
	}
	ownerA3 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1400)
	if got := list(owner.ID, &pr.ID); !sameIDs(got, ownerA1, ownerA2, ownerA3) {
		t.Errorf("sessions uploaded after the association must belong to the project: %v", got)
	}

	// 解除：只能解除自己的；解除后这个人的会话不再归属项目，别人的不受影响。
	ownerFolder := mustFolderID(t, d, pr.ID, owner.ID, a)
	if err := d.RemoveProjectFolder(pr.ID, peer.ID, ownerFolder); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing someone else's association: got %v", err)
	}
	if err := d.RemoveProjectFolder(pr.ID, owner.ID, ownerFolder); err != nil {
		t.Fatal(err)
	}
	if got := list(root.ID, &pr.ID); !sameIDs(got, peerA) {
		t.Errorf("after removal the site admin sees %v, want only peer's session", got)
	}
	if events, _, err = d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID}); err != nil {
		t.Fatal(err)
	}
	if n := countKind(events, "project_folder_removed"); n != 1 {
		t.Errorf("project_folder_removed events = %d, want 1", n)
	}

	// 成员被移出项目：关联随之消失。
	if err := d.AddProjectFolder(pr.ID, owner.ID, a); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProjectMember(pr.ID, peer.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = d.GetProjectForUser(owner.ID, pr.ID); err != nil {
		t.Fatal(err)
	}
	if len(got.Folders) != 1 || got.Folders[0].User.Username != "owner" {
		t.Errorf("removing a member must drop their folder associations: %+v", got.Folders)
	}
}

func TestTranscriptTasks(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	theirs := mustProject(t, d, peer)
	old := mustProject(t, d, peer)
	if err := d.ArchiveProject(old.ID, peer.ID); err != nil {
		t.Fatal(err)
	}
	a := `~\code\a`
	tk1 := mustTask(t, d, pr.ID, owner.ID, "本项目的任务")   // T-1
	tk2 := mustTask(t, d, theirs.ID, peer.ID, "另一个项目") // T-2
	tk3 := mustTask(t, d, old.ID, peer.ID, "已归档项目")    // T-3
	peerTr := d.mustCreateTranscriptInFolder(t, peer.ID, &a, 1000)
	for _, p := range []string{pr.ID, theirs.ID, old.ID} {
		if err := d.AddProjectFolder(p, peer.ID, a); err != nil {
			t.Fatal(err)
		}
	}

	// 看不到这条会话的人拿不到任何信息。
	if _, err := d.TranscriptTasks(outsider.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider: got %v", err)
	}
	if _, err := d.TranscriptTasks(peer.ID, "no-such-row"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing transcript: got %v", err)
	}

	// 上传者：候选 = 会话归属的未归档项目及其任务；已归档的项目不在候选里。
	got, err := d.TranscriptTasks(peer.ID, peerTr)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Owned || len(got.Tasks) != 0 || len(got.Projects) != 2 {
		t.Fatalf("owned view = %+v", got)
	}
	want := map[string][]string{pr.ID: {"T-1"}, theirs.ID: {"T-2"}}
	for _, p := range got.Projects {
		if ids := taskIDs(p.Tasks); !reflect.DeepEqual(ids, want[p.ID]) {
			t.Errorf("candidates of %s = %v", p.ID, ids)
		}
	}

	// 挂到两个任务上（含已归档项目里的）：当前关联按项目可见性列出。
	if _, err := d.LinkSessionForUser(peer.ID, tk1.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LinkSessionForUser(peer.ID, tk2.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LinkSessionForUser(peer.ID, tk3.ID, peerTr); err == nil {
		t.Error("archived project must not accept new links")
	}
	mustExec(t, d, `INSERT INTO task_sessions (task_id, transcript_id, how, created_at) VALUES (?,?, 'manual', 1)`, tk3.ID, peerTr)
	if got, err = d.TranscriptTasks(peer.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if ids := linkIDs(got.Tasks); !reflect.DeepEqual(ids, []string{"T-1", "T-2", "T-3"}) {
		t.Errorf("links = %v, want all three tasks", ids)
	}
	// 项目会话列表行上的任务：只算本项目里的、没进回收站的任务。
	links, err := d.TaskLinksInProject(pr.ID, []string{peerTr, "not-linked"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := taskIDs(links[peerTr]); !reflect.DeepEqual(ids, []string{"T-1"}) {
		t.Errorf("task links in the project = %v, want only T-1", ids)
	}
	mustExec(t, d, `UPDATE tasks SET deleted_at = 1 WHERE id = ?`, tk1.ID)
	if links, err = d.TaskLinksInProject(pr.ID, []string{peerTr}); err != nil || len(links[peerTr]) != 0 {
		t.Errorf("a recycled task must not show on the row: %v, %v", links, err)
	}
	if got, err = d.TranscriptTasks(peer.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if ids := linkIDs(got.Tasks); !reflect.DeepEqual(ids, []string{"T-2", "T-3"}) {
		t.Errorf("links with a recycled task = %v", ids)
	}

	// 观看者只看得到自己看得到的任务，没有候选：站点 admin 看得到全部项目。
	got, err = d.TranscriptTasks(root.ID, peerTr)
	if err != nil {
		t.Fatal(err)
	}
	if got.Owned || len(got.Projects) != 0 || len(got.Tasks) != 2 {
		t.Fatalf("site admin view = %+v", got)
	}
	// 上传者把会话分享给全体成员之后，圈外人看得到会话，但他不是任何项目的成员——
	// 看得到会话不等于看得到任务。
	if _, err := d.CreateSessionShares(peer.ID, "session", &peerTr, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	got, err = d.TranscriptTasks(outsider.ID, peerTr)
	if err != nil {
		t.Fatal(err)
	}
	if got.Owned || len(got.Tasks) != 0 || len(got.Projects) != 0 {
		t.Errorf("viewer without project membership = %+v", got)
	}
}

func mustFolderID(t *testing.T, d *DB, projectID, userID, folder string) string {
	t.Helper()
	var id string
	if err := d.QueryRow(`SELECT id FROM project_folders WHERE project_id = ? AND user_id = ? AND folder = ?`,
		projectID, userID, folder).Scan(&id); err != nil {
		t.Fatalf("folder %s of %s in %s: %v", folder, userID, projectID, err)
	}
	return id
}

func countKind(events []task.Event, kind string) int {
	n := 0
	for _, e := range events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// taskIDs 取任务引用里的任务号，排序后返回（关联时间的毫秒数在测试里不可靠，不断言顺序）。
func taskIDs(ts []task.TaskRef) []string {
	ids := []string{}
	for _, ref := range ts {
		ids = append(ids, ref.ID)
	}
	sort.Strings(ids)
	return ids
}

// linkIDs 是 taskIDs 的会话侧版本。
func linkIDs(ts []task.TranscriptTask) []string {
	ids := []string{}
	for _, l := range ts {
		ids = append(ids, l.ID)
	}
	sort.Strings(ids)
	return ids
}

// sameIDs 把两组 id 当集合比较（行 id 是随机的十六进制串，顺序没有意义）。
func sameIDs(got []string, want ...string) bool {
	g := append([]string{}, got...)
	sort.Strings(g)
	sort.Strings(want)
	return reflect.DeepEqual(g, want)
}

// 删除用户或项目时，目录关联跟着消失：用户那条同时挂在两条级联外键上（user_id 与
// project_members 的复合外键），不能留下悬空的行。
func TestProjectFoldersCascadeOnDelete(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	other := mustProject(t, d, owner, peer)
	a := `~\code\a`
	for _, p := range []string{pr.ID, other.ID} {
		if err := d.AddProjectFolder(p, peer.ID, a); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (n int) {
		t.Helper()
		if err := d.QueryRow(`SELECT COUNT(*) FROM project_folders`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count() != 2 {
		t.Fatalf("associations = %d, want 2", count())
	}
	if err := d.DeleteProject(other.ID); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Errorf("deleting a project must drop its associations: %d left", count())
	}
	if err := d.DeleteUser(peer.ID); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Errorf("deleting a user must drop their associations: %d left", count())
	}
}
