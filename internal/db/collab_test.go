package db

import (
	"errors"
	"strings"
	"testing"
	"time"

	"lumen/internal/task"
)

func TestCollabMigrationCreatesTables(t *testing.T) {
	d := newTestDB(t)
	for _, table := range []string{"counters", "projects", "project_members", "project_repos",
		"project_folders", "tasks", "task_sessions", "task_comments", "task_attachments", "project_events"} {
		var name string
		err := d.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
	// 约束是真的生效的，不只是写在 DDL 里：CHECK 挡住非法状态，外键挡住悬空引用。
	if _, err := d.Exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p1', '项目', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	const newTask = `INSERT INTO tasks (id, project_id, title, status, priority, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`
	if _, err := d.Exec(newTask, "T-1", "p1", "任务", "bogus", "normal", 1, 1); err == nil {
		t.Error("CHECK on tasks.status must reject an unknown status")
	}
	if _, err := d.Exec(newTask, "T-1", "no-such-project", "任务", "todo", "normal", 1, 1); err == nil {
		t.Error("foreign key on tasks.project_id must reject a dangling reference")
	}
}

// 占位符个数必须等于 Args 函数展开后的参数个数——否则运行时才报错。
// 三条谓词各一条断言，改了 SQL 忘了改 Args 会在这里先红。
func TestPredicatePlaceholdersMatchArgs(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		args func(string) []any
	}{
		{"TranscriptCanSeeSQL", TranscriptCanSeeSQL, CanSeeArgs},
		{"ProjectCanSeeSQL", ProjectCanSeeSQL, ProjectCanSeeArgs},
		{"TaskCanSeeSQL", TaskCanSeeSQL, TaskCanSeeArgs},
		{"taskAdminSQL", taskAdminSQL, taskAdminArgs},
	}
	for _, c := range cases {
		if got, want := strings.Count(c.sql, "?"), len(c.args("u")); got != want {
			t.Errorf("%s: %d placeholders, %d args", c.name, got, want)
		}
	}
}

// TestConsentBranch 是 D12 的契约：会话关联到任务不扩大可见范围；项目开了「关联即同意」后
// 只对项目成员生效，移出项目或关联被解除即失效；上传者本人与站点 admin 不依赖这个分支。
func TestConsentBranch(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 第一个用户 = 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	peer, _ := d.CreateUser(CreateUserParams{Username: "peer"})
	outsider, _ := d.CreateUser(CreateUserParams{Username: "outsider"})
	now := time.Now().UnixMilli()
	const projectID = "proj-1"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES (?,?,?,?)`, projectID, "门户", now, now)
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, owner.ID, now)
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, peer.ID, now)
	exec(`INSERT INTO tasks (id, project_id, title, created_at, updated_at) VALUES (?,?,?,?,?)`, "T-1", projectID, "任务", now, now)
	repo := d.mustCreateRepo(t, "github.com/o/r")
	tid := d.mustCreateTranscript(t, repo, owner.ID)
	exec(`INSERT INTO task_sessions (task_id, transcript_id, how, created_at) VALUES (?,?,'marker',?)`, "T-1", tid, now)

	sees := func(user string) bool {
		_, err := d.GetTranscriptForUser(user, tid)
		return err == nil
	}
	if sees(peer.ID) {
		t.Fatal("consent off: peer has no repo ACL and must not see")
	}
	if !sees(owner.ID) || !sees(root.ID) {
		t.Fatal("owner and site admin always see")
	}
	exec(`UPDATE projects SET link_consent = 1 WHERE id = ?`, projectID)
	if !sees(peer.ID) {
		t.Fatal("consent on: project member sees")
	}
	if sees(outsider.ID) {
		t.Fatal("consent on: non-member still denied")
	}
	exec(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, peer.ID)
	if sees(peer.ID) {
		t.Fatal("removed from project: must not see")
	}
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, peer.ID, now)
	// 任务被软删除也不收回可见性：SQL 故意没有 k.deleted_at IS NULL（协作设计 §7.2），
	// 收回只靠解除关联。把这条取舍钉死——将来有人「补安全」加过滤，这里先红。
	// 断言时关联必须完好（墓碑会把第四分支整个杀掉，测不到 deleted_at），所以排在墓碑之前。
	exec(`UPDATE tasks SET deleted_at = ? WHERE id = ?`, now, "T-1")
	if !sees(peer.ID) {
		t.Fatal("task recycled must NOT revoke consent-branch visibility (spec §7.2)")
	}
	exec(`UPDATE tasks SET deleted_at = NULL WHERE id = ?`, "T-1")
	exec(`UPDATE task_sessions SET removed_at = ? WHERE task_id = ? AND transcript_id = ?`, now, "T-1", tid)
	if sees(peer.ID) {
		t.Fatal("link removed (tombstone): must not see")
	}
}

func TestProjectRole(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	member, _ := d.CreateUser(CreateUserParams{Username: "member"})
	now := time.Now().UnixMilli()
	const projectID = "proj-1"
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, name, created_at, updated_at) VALUES (?,?,?,?)`, []any{projectID, "门户", now, now}},
		{`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'admin',?)`, []any{projectID, owner.ID, now}},
		{`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, []any{projectID, member.ID, now}},
	} {
		if _, err := d.Exec(stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		user, wantRole string
		wantOK         bool
	}{
		{owner.ID, "admin", true},
		{member.ID, "member", true},
		{root.ID, "admin", true}, // 站点 admin 不是成员，也按 admin 对待（D22）
		{"no-such-user", "", false},
	}
	for _, c := range cases {
		role, ok, err := d.ProjectRole(c.user, projectID)
		if err != nil || role != c.wantRole || ok != c.wantOK {
			t.Errorf("ProjectRole(%s) = %q,%v,%v; want %q,%v", c.user, role, ok, err, c.wantRole, c.wantOK)
		}
	}
}

// collabUsers 造四个用户：root 是站点 admin（第一个用户），其余是普通成员。
func collabUsers(t *testing.T, d *DB) (root, owner, peer, outsider *User) {
	t.Helper()
	root, _ = d.CreateUser(CreateUserParams{Username: "root"})
	owner, _ = d.CreateUser(CreateUserParams{Username: "owner"})
	peer, _ = d.CreateUser(CreateUserParams{Username: "peer"})
	outsider, _ = d.CreateUser(CreateUserParams{Username: "outsider"})
	return root, owner, peer, outsider
}

// mustProject 造一个项目：owner 是项目管理员，members 是普通成员。
func mustProject(t *testing.T, d *DB, owner *User, members ...*User) *task.Project {
	t.Helper()
	pr, err := d.CreateProject(CreateProjectParams{Name: "项目-" + owner.Username, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if err := d.SetProjectMember(pr.ID, m.ID, "member", owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	return pr
}

// 指针辅助：TaskUpdate / ProjectUpdate 的字段都是指针（nil = 不改）。
func pbool(b bool) *bool    { return &b }
func pstr(s string) *string { return &s }

func mustExec(t *testing.T, d *DB, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestProjectCRUD(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr, err := d.CreateProject(CreateProjectParams{Name: "门户", Description: "一句话", CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Role != "admin" || len(pr.Members) != 1 || pr.Counts[task.StatusTodo] != 0 {
		t.Fatalf("fresh project = %+v", pr)
	}
	if _, err := d.GetProjectForUser(peer.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member should get ErrNotFound, got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "member", owner.ID); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetProjectForUser(peer.ID, pr.ID)
	if err != nil || got.Role != "member" || len(got.Members) != 2 || got.ACLGaps != nil {
		t.Fatalf("member view = %+v, err = %v", got, err)
	}
	// 站点 admin 不是成员：能看，按 admin 对待（D22）
	if got, err = d.GetProjectForUser(root.ID, pr.ID); err != nil || got.Role != "admin" {
		t.Fatalf("site admin view = %+v, err = %v", got, err)
	}
	if _, err := d.GetProjectForUser(outsider.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider should get ErrNotFound, got %v", err)
	}

	mine, err := d.ListProjectsForUser(owner.ID)
	if err != nil || len(mine) != 1 || mine[0].Role != "admin" || len(mine[0].Counts) != 4 {
		t.Fatalf("owner list = %+v, err = %v", mine, err)
	}
	if theirs, err := d.ListProjectsForUser(outsider.ID); err != nil || len(theirs) != 0 {
		t.Fatalf("outsider list = %+v, err = %v", theirs, err)
	}
	if all, err := d.ListProjectsForUser(root.ID); err != nil || len(all) != 1 || all[0].Role != "site_admin" {
		t.Fatalf("site admin list = %+v, err = %v", all, err)
	}

	fields, err := d.UpdateProjectFields(pr.ID, task.ProjectUpdate{Name: pstr("新名字"), LinkConsent: pbool(true)}, owner.ID)
	if err != nil || strings.Join(fields, ",") != "name,linkConsent" {
		t.Fatalf("UpdateProjectFields = %v, %v", fields, err)
	}
	if got, err = d.GetProjectForUser(owner.ID, pr.ID); err != nil || got.Name != "新名字" || !got.LinkConsent {
		t.Fatalf("after update = %+v, err = %v", got, err)
	}
	if fields, err = d.UpdateProjectFields(pr.ID, task.ProjectUpdate{}, owner.ID); err != nil || fields != nil {
		t.Fatalf("empty update should be a no-op, got %v, %v", fields, err)
	}

	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = d.GetProjectForUser(owner.ID, pr.ID); err != nil || got.ArchivedAt == nil {
		t.Fatalf("archived = %+v, err = %v", got, err)
	}
	if err := d.DeleteProject(pr.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := d.GetProjectForUser(owner.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted project should be gone, got %v", err)
	}
}

func TestProjectDeleteWithTasks(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	now := time.Now().UnixMilli()
	mustExec(t, d, `INSERT INTO tasks (id, project_id, title, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"T-1", pr.ID, "有历史的任务", now, now)
	if err := d.DeleteProject(pr.ID); !errors.Is(err, ErrProjectHasTasks) {
		t.Fatalf("want ErrProjectHasTasks, got %v", err)
	}
}

func TestProjectMemberRules(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	// 最后一名项目管理员不能被移除或降级
	if err := d.RemoveProjectMember(pr.ID, owner.ID, peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("remove last admin: got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "admin", owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProjectMember(pr.ID, owner.ID, peer.ID); err != nil {
		t.Fatalf("remove one of two admins: %v", err)
	}
	if err := d.RemoveProjectMember(pr.ID, peer.ID, peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("remove the remaining admin: got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "member", peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("demote the remaining admin: got %v", err)
	}
	if err := d.RemoveProjectMember(pr.ID, outsider.ID, peer.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove a non-member: got %v", err)
	}
}

func TestProjectReposAndACLGap(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	repoID, err := d.EnsureRepo("github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := d.EnsureRepo("github.com/o/r"); err != nil || again != repoID {
		t.Fatalf("EnsureRepo is not idempotent: %q vs %q, %v", again, repoID, err)
	}
	if err := d.AddProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.AddProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatalf("AddProjectRepo is not idempotent: %v", err)
	}
	got, err := d.GetProjectForUser(owner.ID, pr.ID)
	if err != nil || len(got.Repos) != 1 || got.Repos[0].Repo != "github.com/o/r" {
		t.Fatalf("repos = %+v, err = %v", got.Repos, err)
	}
	// 缺口报告：owner 与 peer 都还没有这个仓库的 ACL
	if len(got.ACLGaps) != 2 || got.ACLGaps[0].HasACL || got.ACLGaps[1].HasACL {
		t.Fatalf("acl gaps = %+v", got.ACLGaps)
	}
	if err := d.GrantRepoAccess(peer.ID, repoID); err != nil {
		t.Fatal(err)
	}
	got, _ = d.GetProjectForUser(owner.ID, pr.ID)
	for _, g := range got.ACLGaps {
		if g.Username == "peer" && !g.HasACL {
			t.Errorf("peer has ACL now: %+v", got.ACLGaps)
		}
	}
	has, err := d.ProjectHasRepo(pr.ID, repoID)
	if err != nil || !has {
		t.Fatalf("ProjectHasRepo = %v, %v", has, err)
	}
	if has, err := d.ProjectHasMember(pr.ID, peer.ID); err != nil || !has {
		t.Fatalf("ProjectHasMember = %v, %v", has, err)
	}
	if has, _ := d.ProjectHasMember(pr.ID, outsider.ID); has {
		t.Error("outsider is not a member")
	}
	if err := d.RemoveProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProjectRepo(pr.ID, repoID, owner.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing twice: got %v", err)
	}
	if has, _ := d.ProjectHasRepo(pr.ID, repoID); has {
		t.Error("repo should be detached")
	}
}

func TestListEventsVisibilityAndScope(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	mine := mustProject(t, d, owner, peer) // 产生一条 project_member_added
	theirs := mustProject(t, d, outsider)
	now := time.Now().UnixMilli()
	// 任务要有创建人：「与我有关」按任务的负责人与创建人筛
	mustExec(t, d, `INSERT INTO tasks (id, project_id, title, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		"T-1", mine.ID, "任务", owner.ID, now, now)
	taskID := "T-1"
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := insertEvent(tx, mine.ID, &taskID, owner.ID, "task_created", map[string]any{"title": "任务"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// 可见性：peer 看得到 mine 的事件，看不到 theirs 的
	events, _, err := d.ListEvents(EventQuery{UserID: peer.ID})
	if err != nil || len(events) != 2 {
		t.Fatalf("peer events = %+v, err = %v", events, err)
	}
	for _, e := range events {
		if e.ProjectID != mine.ID {
			t.Errorf("peer sees event of another project: %+v", e)
		}
	}
	if events, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: theirs.ID}); len(events) != 0 {
		t.Errorf("owner must not see events of outsider's project: %+v", events)
	}
	// 与我有关 = 我负责的或我创建的任务上的事件
	if events, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, Scope: "me"}); len(events) != 1 || events[0].Kind != "task_created" {
		t.Errorf("owner scope=me = %+v", events)
	}
	if events, _, _ := d.ListEvents(EventQuery{UserID: peer.ID, Scope: "me"}); len(events) != 0 {
		t.Errorf("peer scope=me = %+v", events)
	}
	// 按任务过滤，actor 与任务标题被填充
	events, _, err = d.ListEvents(EventQuery{UserID: peer.ID, TaskID: "T-1"})
	if err != nil || len(events) != 1 {
		t.Fatalf("task events = %+v, err = %v", events, err)
	}
	if e := events[0]; e.Kind != "task_created" || e.Actor == nil || e.Actor.Username != "owner" || e.TaskTitle == nil || *e.TaskTitle != "任务" {
		t.Errorf("event = %+v", e)
	}
	// keyset 游标。项目里有两件事：project_member_added 与 task_created，每页一条。
	// 页满就带游标（与会话列表同一约定）：第二页虽已是最后一条，next 也不为空；第三页为空、没有游标。
	page1, next, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1})
	if err != nil || len(page1) != 1 || next == "" {
		t.Fatalf("page1 = %+v, next = %q, err = %v", page1, next, err)
	}
	page2, next2, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1, Cursor: next})
	if err != nil || len(page2) != 1 || next2 == "" || page2[0].ID == page1[0].ID {
		t.Fatalf("page2 = %+v, next = %q, err = %v", page2, next2, err)
	}
	if page1[0].CreatedAt < page2[0].CreatedAt {
		t.Errorf("events must be newest first: %d then %d", page1[0].CreatedAt, page2[0].CreatedAt)
	}
	if page3, next3, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1, Cursor: next2}); err != nil || len(page3) != 0 || next3 != "" {
		t.Errorf("page3 = %+v, next = %q, err = %v", page3, next3, err)
	}
	if _, _, err := d.ListEvents(EventQuery{UserID: owner.ID, Cursor: "bad"}); !errors.Is(err, ErrBadCursor) {
		t.Errorf("bad cursor: got %v", err)
	}
}

func plabels(ls []string) *[]string { return &ls }
