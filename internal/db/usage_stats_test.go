package db

import (
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"lumen/internal/task"
)

// usageClock 是统计测试的固定时钟：2026-12-10（周四）12:00，配一个近 7 天的窗口——
// 窗口从 12-04 的本地零点起，到这个时刻止。
func usageClock() (now time.Time, w UsageWindow) {
	now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	return now, NewUsageWindow(7, now)
}

func localDay(ms int64) string { return time.UnixMilli(ms).In(time.Local).Format("2006-01-02") }

// daysOf 把若干时刻的本地日期编成 active_days 的值（去重、升序）。
func daysOf(ms ...int64) string {
	seen := map[string]bool{}
	for _, m := range ms {
		seen[localDay(m)] = true
	}
	out := []string{}
	for d := range seen {
		out = append(out, d)
	}
	sort.Strings(out)
	b, _ := json.Marshal(out)
	return string(b)
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// agentTimeOf 把「日期 → 分钟」编成 agent_time 列的值（毫秒）。
func agentTimeOf(minutes map[string]int64) string {
	ms := map[string]int64{}
	for day, m := range minutes {
		ms[day] = m * 60_000
	}
	b, _ := json.Marshal(ms)
	return string(b)
}

func sameTaskSummary(a, b UsageTaskSummary) bool {
	return a.Done == b.Done && a.WithDue == b.WithDue && a.OnTime == b.OnTime && a.LinkedDone == b.LinkedDone &&
		sameFloat(a.SessionsPerDoneTask, b.SessionsPerDoneTask) && sameFloat(a.CycleMedianDays, b.CycleMedianDays)
}

// usageSession 是一条统计测试用的会话行：时间、计数、压缩次数、活跃日期全由调用者指定。
type usageSession struct {
	user                 string
	cwd                  string
	createdAt, updatedAt int64
	msgs, tools, prompts int
	compactions          int
	added, removed       int64
	days                 string
	agentTime            string // 空 = {}
}

func mustUsageSession(t *testing.T, d *DB, f usageSession) string {
	t.Helper()
	id := NewID()
	agentTime := f.agentTime
	if agentTime == "" {
		agentTime = "{}"
	}
	mustExec(t, d, `INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, cwd, message_count, tool_count, user_msg_count,
			lines_added, lines_removed, compaction_count, active_days, created_at, updated_at, agent_time)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, f.user, "tid-"+id, "claude-code", "sha256-"+id, f.cwd, f.msgs, f.tools, f.prompts,
		f.added, f.removed, f.compactions, f.days, f.createdAt, f.updatedAt, agentTime)
	return id
}

// usageTask 是统计测试用的任务：建好之后把处理人、状态和时间戳直接写成指定的值（0 = 不设）。
type usageTask struct {
	assignee             string
	status               task.Status // 空 = 待开始
	createdAt, updatedAt int64
	doneAt, dueAt        int64
}

func mustUsageTask(t *testing.T, d *DB, projectID, createdBy string, f usageTask) string {
	t.Helper()
	tk, err := d.CreateTask(NewTask{ProjectID: projectID, CreatedBy: createdBy,
		Fields: task.TaskUpdate{Title: pstr("任务")}})
	if err != nil {
		t.Fatal(err)
	}
	status := f.status
	if status == "" {
		status = task.StatusTodo
	}
	var doneAt, dueAt any
	if f.doneAt != 0 {
		doneAt = f.doneAt
	}
	if f.dueAt != 0 {
		dueAt = f.dueAt
	}
	mustExec(t, d, `UPDATE tasks SET assignee_id = ?, status = ?, created_at = ?, updated_at = ?,
		done_at = ?, due_at = ? WHERE id = ?`,
		nullable(f.assignee), string(status), f.createdAt, f.updatedAt, doneAt, dueAt, tk.ID)
	return tk.ID
}

func mustLink(t *testing.T, d *DB, taskID, transcriptID string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO task_sessions (task_id, transcript_id, how, created_at) VALUES (?,?,'manual',?)`,
		taskID, transcriptID, time.Now().UnixMilli())
}

func mustCollaborator(t *testing.T, d *DB, taskID, userID, role string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO task_collaborators (task_id, user_id, role, added_by, created_at) VALUES (?,?,?,?,?)`,
		taskID, userID, role, userID, time.Now().UnixMilli())
}

func TestUsageWindowStartsAtLocalMidnight(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	w := NewUsageWindow(7, now)
	want := time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local).UnixMilli()
	if w.From != want || w.To != now.UnixMilli() || w.Days != 7 {
		t.Fatalf("window = %+v, want [%d, %d]", w, want, now.UnixMilli())
	}
	if w := NewUsageWindow(1, now); w.From != time.Date(2026, 12, 10, 0, 0, 0, 0, time.Local).UnixMilli() {
		t.Errorf("one day = [%d, %d], want today from midnight", w.From, w.To)
	}
}

func TestUsageScopeResolve(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer) // owner 是项目管理员，peer 是普通成员
	other := mustProject(t, d, outsider)
	resolve := func(user, scope, project string) error {
		_, err := d.ResolveUsageScope(user, scope, project)
		return err
	}

	// 我的：人人可选。
	for _, u := range []*User{root, owner, peer, outsider} {
		if err := resolve(u.ID, "me", ""); err != nil {
			t.Errorf("scope=me as %s: %v", u.Username, err)
		}
	}
	// 全站：只有站点管理员。
	if err := resolve(root.ID, "team", ""); err != nil {
		t.Errorf("scope=team as site admin: %v", err)
	}
	for _, u := range []*User{owner, peer, outsider} {
		if err := resolve(u.ID, "team", ""); !errors.Is(err, ErrForbidden) {
			t.Errorf("scope=team as %s: got %v, want ErrForbidden", u.Username, err)
		}
	}
	// 某个项目：项目管理员与站点管理员可以；普通成员看得到项目但不是管理员（403）；
	// 圈外人连项目都看不到（404，不泄露存在性）。
	if err := resolve(owner.ID, "project", pr.ID); err != nil {
		t.Errorf("scope=project as project admin: %v", err)
	}
	if err := resolve(root.ID, "project", pr.ID); err != nil {
		t.Errorf("scope=project as site admin: %v", err)
	}
	if err := resolve(peer.ID, "project", pr.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("scope=project as plain member: got %v, want ErrForbidden", err)
	}
	if err := resolve(outsider.ID, "project", pr.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("scope=project as outsider: got %v, want ErrNotFound", err)
	}
	if err := resolve(owner.ID, "project", "no-such-project"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project: got %v, want ErrNotFound", err)
	}
	// 已归档的项目照常可看。
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := resolve(owner.ID, "project", pr.ID); err != nil {
		t.Errorf("archived project: %v", err)
	}
	if err := resolve(peer.ID, "project", other.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's project: got %v, want ErrNotFound", err)
	}
}

// 成员行（设计 §4.2、§4.3）：会话按开始时间归窗口；开始得早、窗口内还在用的会话不计入会话数，
// 但它窗口内的那天算活跃天数；没有会话的成员也在表里；项目范围只算归属项目的会话。
func TestUsageOverviewMembers(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`

	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in + 10*60*1000,
		msgs: 30, tools: 60, prompts: 10, days: daysOf(in)})
	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 2*hour, updatedAt: in + 3*24*hour,
		msgs: 120, tools: 300, prompts: 20, compactions: 2,
		days: daysOf(in, in+24*hour, in+2*24*hour, in+3*24*hour)})
	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: w.From - hour, updatedAt: w.From + 4*24*hour,
		msgs: 10, tools: 5, prompts: 2, days: daysOf(w.From-hour, w.From+4*24*hour)})

	// 全站：四个用户都在，活跃天数降序、用户名升序。
	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	if o.Scope != "team" || o.Me != nil || o.Team == nil {
		t.Fatalf("overview = %+v", o)
	}
	rows := o.Team.Rows
	if o.Team.Total != 4 || o.Team.Active != 1 || len(rows) != 4 {
		t.Fatalf("members = %+v", o.Team)
	}
	for i, name := range []string{"owner", "outsider", "peer", "root"} {
		if rows[i].User.Username != name {
			t.Errorf("rows[%d] = %s, want %s", i, rows[i].User.Username, name)
		}
	}
	got := rows[0]
	if got.ActiveDays != 5 || got.Sessions != 2 || got.Prompts != 30 || got.CompactedSessions != 1 {
		t.Errorf("owner row = %+v", got)
	}
	if got.ToolsPerPrompt == nil || *got.ToolsPerPrompt != 12 { // (60+300) / (10+20)
		t.Errorf("owner toolsPerPrompt = %v, want 12", got.ToolsPerPrompt)
	}
	if got.FoldersLinked != nil {
		t.Errorf("foldersLinked must be absent outside the project scope: %+v", got)
	}
	for _, r := range rows[1:] {
		if r.ActiveDays != 0 || r.Sessions != 0 || r.Prompts != 0 || r.CompactedSessions != 0 || r.ToolsPerPrompt != nil {
			t.Errorf("member without sessions = %+v, want zeros", r)
		}
	}

	// 项目范围：只算通过目录关联归属项目的会话；没关联目录的成员标出来。
	pr := mustProject(t, d, owner, peer)
	if err := d.AddProjectFolder(pr.ID, owner.ID, a); err != nil {
		t.Fatal(err)
	}
	// peer 有一条会话在同一个目录，但他没做关联——不归属项目。
	mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 5, tools: 5, prompts: 1, days: daysOf(in)})
	proj, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	rows = o.Team.Rows
	if o.Team.Total != 2 || o.Team.Active != 1 || len(rows) != 2 ||
		rows[0].User.Username != "owner" || rows[1].User.Username != "peer" {
		t.Fatalf("project members = %+v", o.Team)
	}
	if rows[0].ActiveDays != 5 || rows[0].Sessions != 2 || *rows[0].FoldersLinked != 1 {
		t.Errorf("owner in the project = %+v", rows[0])
	}
	if rows[1].ActiveDays != 0 || rows[1].Sessions != 0 || rows[1].FoldersLinked == nil || *rows[1].FoldersLinked != 0 {
		t.Errorf("peer in the project = %+v, want zeros and foldersLinked 0", rows[1])
	}

	// 我的：只有自己一行，没有成员表。
	me, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if o.Me == nil || o.Team != nil || o.Me.User.Username != "peer" || o.Me.Sessions != 1 || o.Me.ActiveDays != 1 ||
		o.Me.FoldersLinked != nil {
		t.Fatalf("me = %+v, team = %+v", o.Me, o.Team)
	}

	// 「我的」受查看范围约束：管理员把下限设在 12-09，peer 在那之前就不活跃的会话不再计入；
	// 站点管理员的全站汇总不受影响。
	if err := d.SetSessionVisibilitySince(w.From + 5*24*hour); err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if o.Me.Sessions != 0 || o.Me.ActiveDays != 0 {
		t.Errorf("me with a visibility window = %+v, want zeros", o.Me)
	}
	if o, err = d.UsageOverview(team, w); err != nil {
		t.Fatal(err)
	}
	if o.Team.Rows[0].User.Username != "owner" || o.Team.Rows[0].Sessions != 2 {
		t.Errorf("site admin must not be affected by the visibility window: %+v", o.Team.Rows)
	}
}

// 任务（设计 §4.3、§4.4）：任务按完成时间归窗口；按期只算有截止日的；周期取中位数；
// 回收站与窗口外完成的不算；汇总含没有处理人的任务，所以各行相加可以大于汇总。
func TestUsageOverviewTasks(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	s1 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})
	s2 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})

	t1 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 72*hour, dueAt: in + 73*hour, updatedAt: in + 72*hour}) // 按时，周期 3 天
	t2 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 24*hour, updatedAt: in + 24*hour}) // 没有截止日，周期 1 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 48*hour, dueAt: in + 47*hour, updatedAt: in + 48*hour}) // 超期，周期 2 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: w.From - 2*hour, doneAt: w.From - hour, updatedAt: w.From - hour}) // 窗口外完成
	_ = mustUsageTask(t, d, pr.ID, peer.ID, usageTask{status: task.StatusDone, // 没有处理人，peer 建的
		createdAt: in, doneAt: in + 96*hour, updatedAt: in + 96*hour}) // 周期 4 天
	t6 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 10*hour, updatedAt: in + 10*hour})
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, createdAt: w.To, updatedAt: w.To}) // 待开始
	t8 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 24*hour, updatedAt: in + 24*hour}) // peer 完成、owner 参与
	mustExec(t, d, `UPDATE tasks SET deleted_at = ? WHERE id = ?`, w.To, t6) // 回收站
	mustCollaborator(t, d, t8, owner.ID, "participant")
	mustCollaborator(t, d, t8, root.ID, "watcher") // 仅关注不算参与
	mustLink(t, d, t1, s1)
	mustLink(t, d, t1, s2)
	mustLink(t, d, t2, s1)

	// 完成 5 个（上面 5 个已完成的）；有截止日 2 个、按时 1 个；挂了会话的 2 个、共 3 条关联 → 1.5；
	// 周期 [1,1,2,3,4] 的中位数是 2。
	want := UsageTaskSummary{Done: 5, WithDue: 2, OnTime: 1, LinkedDone: 2,
		SessionsPerDoneTask: float64Ptr(1.5), CycleMedianDays: float64Ptr(2)}
	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	if !sameTaskSummary(o.Tasks, want) {
		t.Errorf("task summary = %+v, want %+v", o.Tasks, want)
	}
	byName := map[string]UsageMember{}
	for _, r := range o.Team.Rows {
		byName[r.User.Username] = r
	}
	if r := byName["owner"]; r.TasksDone != 3 || r.WithDue != 2 || r.OnTime != 1 ||
		r.TasksCreated != 5 /* T1、T2、超期那个、待开始、T8；回收站里的不算 */ || r.TasksCollab != 1 {
		t.Errorf("owner tasks = %+v", r)
	}
	if r := byName["peer"]; r.TasksDone != 1 || r.WithDue != 0 || r.OnTime != 0 || r.TasksCreated != 1 || r.TasksCollab != 0 {
		t.Errorf("peer tasks = %+v", r)
	}
	if r := byName["root"]; r.TasksDone != 0 || r.TasksCollab != 0 {
		t.Errorf("watching a task is not participating: %+v", r)
	}

	// 我的：任务只看本人负责的（处理人是本人）。owner 完成了 T1 T2 T3：周期中位数 2，每任务 1.5 条会话。
	me, err := d.ResolveUsageScope(owner.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	want = UsageTaskSummary{Done: 3, WithDue: 2, OnTime: 1, LinkedDone: 2,
		SessionsPerDoneTask: float64Ptr(1.5), CycleMedianDays: float64Ptr(2)}
	if !sameTaskSummary(o.Tasks, want) {
		t.Errorf("me task summary = %+v, want %+v", o.Tasks, want)
	}
	if o.Me.TasksCreated != 5 || o.Me.TasksCollab != 1 || o.Me.TasksDone != 3 {
		t.Errorf("me row tasks = %+v", o.Me)
	}

	// 没有完成任务的范围：比率和中位数都是空，不是 0。
	empty := mustProject(t, d, root, outsider)
	proj, err := d.ResolveUsageScope(root.ID, "project", empty.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	if o.Tasks != (UsageTaskSummary{}) {
		t.Errorf("empty project task summary = %+v, want all zero and nil", o.Tasks)
	}
}

func TestMedian(t *testing.T) {
	if got := median([]float64{3, 1, 2}); got != 2 {
		t.Errorf("odd median = %v, want 2", got)
	}
	if got := median([]float64{4, 1, 3, 2}); got != 2.5 {
		t.Errorf("even median = %v, want 2.5", got)
	}
	if got := median(nil); got != 0 {
		t.Errorf("empty median = %v, want 0", got)
	}
}
