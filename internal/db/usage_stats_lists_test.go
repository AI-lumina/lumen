package db

import (
	"testing"
	"time"
)

func sessionIDs(sessions []UsageSession) []string {
	out := []string{}
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

func taskIDsOf(tasks []UsageTask) []string {
	out := []string{}
	for _, tk := range tasks {
		out = append(out, tk.ID)
	}
	return out
}

func trendNumbers(tr UsageTrend, pick func(b UsageTrendBucket) int64) []int64 {
	out := []int64{}
	for _, b := range tr.Buckets {
		out = append(out, pick(b))
	}
	return out
}

func sameInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 趋势与用法（设计 §4.1、§4.6）：按日 / 按周分桶；活跃数取自 active_days；两个直方图的档位；
// 两个榜单的排序；榜单只列调用者看得到的会话。
func TestUsageOverviewTrendAndUsage(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	now, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	// owner 从 12-04 到 12-08 每天开始一条，peer 在 12-09 开始一条；owner 的第一条与 peer 的那条
	// 今天也活跃过（active_days 里带 12-10）。
	_ = mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 15, tools: 0, prompts: 5, added: 10, days: daysOf(in, now.UnixMilli())})
	s2 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 24*hour, updatedAt: in + 24*hour,
		msgs: 45, tools: 10, prompts: 5, compactions: 3, added: 900, removed: 300, days: daysOf(in + 24*hour)})
	s3 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 2*24*hour, updatedAt: in + 2*24*hour,
		msgs: 80, tools: 30, prompts: 5, compactions: 1, added: 100, removed: 300, days: daysOf(in + 2*24*hour)})
	s4 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 3*24*hour, updatedAt: in + 3*24*hour,
		msgs: 150, tools: 60, prompts: 5, added: 50, removed: 50, days: daysOf(in + 3*24*hour)})
	_ = mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 4*24*hour, updatedAt: in + 4*24*hour,
		msgs: 300, tools: 0, prompts: 0, added: 10, removed: 5, days: daysOf(in + 4*24*hour)}) // 没有提问：不进工具分布
	s6 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + 5*24*hour, updatedAt: in + 5*24*hour,
		msgs: 20, tools: 4, prompts: 1, compactions: 2, added: 200, removed: 200, days: daysOf(in+5*24*hour, now.UnixMilli())})
	if err := d.AddProjectFolder(pr.ID, owner.ID, a); err != nil {
		t.Fatal(err)
	}
	if err := d.AddProjectFolder(pr.ID, peer.ID, a); err != nil {
		t.Fatal(err)
	}

	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	// 趋势：近 7 天按日，每格的活跃成员数与窗口内开始的会话数。
	if o.Trend.Unit != "day" || len(o.Trend.Buckets) != 7 {
		t.Fatalf("trend = %+v", o.Trend)
	}
	for i, want := range []string{"12-04", "12-05", "12-06", "12-07", "12-08", "12-09", "12-10"} {
		if o.Trend.Buckets[i].Label != want {
			t.Errorf("bucket %d label = %s, want %s", i, o.Trend.Buckets[i].Label, want)
		}
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 1, 2}) {
		t.Errorf("active members per day = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 1, 0}) {
		t.Errorf("sessions per day = %v", got)
	}
	// 会话长度：20 以内两条（15 与 20），其余各一档。
	lengths := []int64{}
	for _, b := range o.Lengths {
		lengths = append(lengths, b.Sessions)
	}
	if o.Lengths[0].Label != "≤20" || o.Lengths[4].Label != ">200" || !sameInt64s(lengths, []int64{2, 1, 1, 1, 1}) {
		t.Errorf("lengths = %+v", o.Lengths)
	}
	// 工具调用/提问：s1 是 0，s2 是 2，s3 与 s6 是 6 与 4，s4 是 12；没有提问的那条不参与。
	tools := []int64{}
	for _, b := range o.ToolsPerPrompt {
		tools = append(tools, b.Sessions)
	}
	if o.ToolsPerPrompt[1].Label != "0–2" || len(o.ToolsPerPrompt) != 4 || !sameInt64s(tools, []int64{1, 1, 2, 1}) {
		t.Errorf("toolsPerPrompt = %+v", o.ToolsPerPrompt)
	}
	// 榜单：压缩最多的在前；删行占比最高的在前，占比相同（都是 50%）时删行多的在前。
	if got := sessionIDs(o.TopCompactions); len(got) != 3 || got[0] != s2 || got[1] != s6 || got[2] != s3 {
		t.Errorf("topCompactions = %v, want [%s %s %s]", got, s2, s6, s3)
	}
	if got := sessionIDs(o.TopDeletions); len(got) != 4 || got[0] != s3 || got[1] != s6 || got[2] != s4 || got[3] != s2 {
		t.Errorf("topDeletions = %v, want [%s %s %s %s]", got, s3, s6, s4, s2)
	}

	// 我的：趋势的活跃数是桶内的活跃天数，不是人数。
	me, err := d.ResolveUsageScope(owner.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 0, 1}) {
		t.Errorf("my active days = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 0, 0}) {
		t.Errorf("my sessions per day = %v", got)
	}
	for _, s := range o.TopCompactions {
		if s.Username != "" {
			t.Errorf("me scope must not report the owner: %+v", s)
		}
	}

	// 近 30 天按周（周一起）：第一格从周三 11-11 起到周日，之后每格一周。
	w30 := NewUsageWindow(30, now)
	if o, err = d.UsageOverview(team, w30); err != nil {
		t.Fatal(err)
	}
	labels := []string{}
	for _, b := range o.Trend.Buckets {
		labels = append(labels, b.Label)
	}
	if o.Trend.Unit != "week" || len(labels) != 5 || labels[0] != "11-09" || labels[4] != "12-07" {
		t.Fatalf("weekly trend = %s %v", o.Trend.Unit, labels)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{0, 0, 0, 3, 3}) {
		t.Errorf("sessions per week = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{0, 0, 0, 1, 2}) {
		t.Errorf("active members per week = %v", got)
	}
	// To 正好落在周一零点：从它开始的那一格是空的，不生成，也不死循环。
	midnightMonday := time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local)
	bs, unit := usageTrendBuckets(NewUsageWindow(30, midnightMonday))
	if unit != "week" || len(bs) != 5 || bs[4].Label != "12-07" || !bs[4].End.Equal(midnightMonday) {
		t.Errorf("window ending on Monday midnight: %+v", bs)
	}

	// 项目管理员的榜单只列他看得到的会话：peer 的会话归属项目，但 owner 没有 ACL、项目没开
	// 「关联即同意」——汇总里有，榜单里没有。站点管理员看得到全部。
	proj, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	if got := sessionIDs(o.TopCompactions); len(got) != 2 || got[0] != s2 || got[1] != s3 {
		t.Errorf("project admin topCompactions = %v, want [%s %s]", got, s2, s3)
	}
	if got := sessionIDs(o.TopDeletions); len(got) != 3 || got[0] != s3 || got[1] != s4 || got[2] != s2 {
		t.Errorf("project admin topDeletions = %v, want [%s %s %s]", got, s3, s4, s2)
	}
}

// 会话下钻（设计 §5「汇总全量、下钻受限」）：只返回调用者看得到的行，另报无权查看的条数；
// 三个 view 的集合；分页；me 范围忽略 user。

func TestUsageSessionsDrilldown(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	if err := d.AddProjectFolder(pr.ID, peer.ID, a); err != nil {
		t.Fatal(err)
	}
	p1 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + hour, updatedAt: in + hour,
		msgs: 5, prompts: 1, days: daysOf(in + hour)})
	p2 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: w.From - hour, updatedAt: in + 2*hour,
		msgs: 6, prompts: 1, days: daysOf(w.From-hour, in+2*hour)}) // 开始于窗口之前，窗口内还在用
	p3 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + 3*hour, updatedAt: in + 3*hour,
		msgs: 7, prompts: 1, compactions: 2, days: daysOf(in + 3*hour)})

	proj, err := d.ResolveUsageScope(root.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	page := func(s *UsageScope, user, view string, limit, offset int) *UsageSessionPage {
		t.Helper()
		p, err := d.UsageSessions(s, w, user, view, limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 站点管理员看得到全部。
	if p := page(proj, "", "started", 50, 0); p.Total != 2 || p.Hidden != 0 || len(p.Sessions) != 2 ||
		p.Sessions[0].ID != p3 || p.Sessions[1].ID != p1 || p.Sessions[0].Username != "peer" {
		t.Errorf("started = %+v", p)
	}
	if p := page(proj, "", "active", 50, 0); p.Total != 3 || p.Sessions[0].ID != p3 || p.Sessions[1].ID != p2 ||
		p.Sessions[2].ID != p1 {
		t.Errorf("active = %+v", p)
	}
	if p := page(proj, "", "compacted", 50, 0); p.Total != 1 || p.Sessions[0].ID != p3 {
		t.Errorf("compacted = %+v", p)
	}
	// 分页。
	if p := page(proj, "", "started", 1, 1); p.Total != 2 || p.Hidden != 0 || len(p.Sessions) != 1 || p.Sessions[0].ID != p1 {
		t.Errorf("page 2 = %+v", p)
	}
	if p := page(proj, "", "started", 1, 2); p.Total != 2 || len(p.Sessions) != 0 {
		t.Errorf("page 3 = %+v", p)
	}
	// 按人筛。
	if p := page(proj, owner.ID, "started", 50, 0); p.Total != 0 || p.Hidden != 0 {
		t.Errorf("owner has no session in the project: %+v", p)
	}

	// 项目管理员 owner：汇总是全量的（peer 的两条在窗口内开始），但他看不到 peer 的会话——
	// 明细一行不给，只报条数。
	adminView, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p := page(adminView, "", "started", 50, 0); p.Total != 0 || p.Hidden != 2 || len(p.Sessions) != 0 {
		t.Errorf("project admin started = %+v, want 0 rows and 2 hidden", p)
	}
	if p := page(adminView, "", "active", 50, 0); p.Total != 0 || p.Hidden != 3 {
		t.Errorf("project admin active = %+v, want 0 rows and 3 hidden", p)
	}
	// 项目开了「关联即同意」、且 p1 挂到了任务上：owner 是项目成员，从此看得到 p1。
	tk := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{createdAt: in, updatedAt: in})
	mustLink(t, d, tk, p1)
	mustExec(t, d, `UPDATE projects SET link_consent = 1 WHERE id = ?`, pr.ID)
	if p := page(adminView, "", "started", 50, 0); p.Total != 1 || p.Hidden != 1 || p.Sessions[0].ID != p1 {
		t.Errorf("project admin after consent = %+v, want p1 visible and 1 hidden", p)
	}

	// 我的：只有本人看得到的，hidden 恒为 0；传入的 user 被忽略；行上不报归属人。
	mePeer, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := page(mePeer, owner.ID, "started", 50, 0); p.Total != 2 || p.Hidden != 0 || p.Sessions[0].Username != "" {
		t.Errorf("me = %+v", p)
	}
	meOutsider, err := d.ResolveUsageScope(outsider.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := page(meOutsider, "", "started", 50, 0); p.Total != 0 || p.Hidden != 0 || p.Sessions == nil {
		t.Errorf("me without sessions = %+v, want an empty list", p)
	}
}

// 任务列表（设计 §4.5）：五个筛选各自的集合与排序；回收站的不算；me 范围只看本人负责的。
func TestUsageTasksDrilldown(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	now, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	day := 24 * hour
	sBefore := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})
	sAfter := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 72*hour, updatedAt: in + 72*hour,
		msgs: 1, prompts: 1, days: daysOf(in + 72*hour)})
	sLate := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: w.From + 6*day, updatedAt: w.From + 6*day,
		msgs: 1, prompts: 1, days: daysOf(w.From + 6*day)}) // 12-10，只在更窄的窗口里

	done := in + day
	t1 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, dueAt: done + hour, updatedAt: done}) // 按时，周期 1 天
	t2 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, dueAt: done - hour, updatedAt: done}) // 超期
	t3 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, updatedAt: done})
	t4 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: done, updatedAt: done})
	t5 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: now.AddDate(0, 0, -30).UnixMilli(), updatedAt: now.AddDate(0, 0, -20).UnixMilli()}) // 20 天没动
	t6 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, status: "paused",
		createdAt: now.AddDate(0, 0, -15).UnixMilli(), updatedAt: now.AddDate(0, 0, -10).UnixMilli()}) // 10 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, // 待开始：不算停滞
		createdAt: now.AddDate(0, 0, -30).UnixMilli(), updatedAt: now.AddDate(0, 0, -30).UnixMilli()})
	t8 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: in + 5*hour, updatedAt: now.UnixMilli() - hour}) // 1 小时前动过
	t9 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: in + 7*hour, updatedAt: now.AddDate(0, 0, -20).UnixMilli()})
	t10 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{status: "doing", // 没有处理人
		createdAt: in + 6*hour, updatedAt: now.AddDate(0, 0, -20).UnixMilli()})
	t11 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: in + 10*hour, updatedAt: in + 10*hour})
	t12 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: in + 12*hour, updatedAt: in + 12*hour})
	mustExec(t, d, `UPDATE tasks SET deleted_at = ? WHERE id = ?`, now.UnixMilli(), t9) // 回收站
	mustCollaborator(t, d, t11, owner.ID, "participant")
	mustCollaborator(t, d, t12, root.ID, "watcher") // 仅关注不算参与
	mustLink(t, d, t1, sAfter)                      // 完成之后才开始的会话：返工线索
	mustLink(t, d, t2, sBefore)                     // 完成之前开始的：不算
	mustLink(t, d, t3, sAfter)
	mustExec(t, d, `UPDATE task_sessions SET removed_at = ? WHERE task_id = ?`, now.UnixMilli(), t3) // 已解除：不算
	mustLink(t, d, t4, sLate)

	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	list := func(s *UsageScope, user, filter string, win UsageWindow, idle int) *UsageTaskPage {
		t.Helper()
		p, err := d.UsageTasks(s, win, user, filter, idle, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 全部：窗口内完成的 6 个（回收站的不算），按完成时间倒序；行上带着周期、按期与关联数。
	p := list(team, "", "done", w, 14)
	if p.Total != 6 || len(p.Tasks) != 6 || p.Tasks[5].ID != t11 || p.Tasks[4].ID != t12 {
		t.Errorf("done = %+v", p.Tasks)
	}
	byID := map[string]UsageTask{}
	for _, tk := range p.Tasks {
		byID[tk.ID] = tk
	}
	if r := byID[t1]; r.OnTime == nil || !*r.OnTime || r.CycleDays == nil || *r.CycleDays != 1 || r.Links != 1 ||
		r.ProjectName != "项目-owner" || r.Assignee == nil || r.Assignee.Username != "owner" || r.IdleDays != nil {
		t.Errorf("t1 row = %+v", r)
	}
	if r := byID[t2]; r.OnTime == nil || *r.OnTime {
		t.Errorf("t2 row must be late: %+v", r)
	}
	if r := byID[t3]; r.OnTime != nil || r.CycleDays == nil || *r.CycleDays != 1 || r.Links != 0 {
		t.Errorf("t3 row (no due date, link removed) = %+v", r)
	}
	if r := byID[t11]; r.CycleDays == nil || *r.CycleDays != round1(10.0/24) {
		t.Errorf("t11 row = %+v", r)
	}

	// 完成后又开了会话：T1（sAfter）与 T4（sLate）；T2 的会话开始得太早，T3 的关联已解除。
	if got := taskIDsOf(list(team, "", "reworked", w, 14).Tasks); !sameIDs(got, t1, t4) {
		t.Errorf("reworked = %v, want %v", got, []string{t1, t4})
	}
	// 窗口缩到近 2 天：只有 T4 的那条会话（12-10）落在窗口里。
	narrow := NewUsageWindow(2, now)
	if got := taskIDsOf(list(team, "", "reworked", narrow, 14).Tasks); !sameIDs(got, t4) {
		t.Errorf("reworked in a narrow window = %v, want %v", got, []string{t4})
	}
	// 进行中很久：待开始的不算，回收站的不算；按没动的天数倒序，最久的在前。
	p = list(team, "", "stalled", w, 14)
	if got := taskIDsOf(p.Tasks); p.Total != 2 || !sameIDs(got, t5, t10) {
		t.Errorf("stalled 14 = %v (%d), want %v", got, p.Total, []string{t5, t10})
	}
	if r := p.Tasks[0]; r.IdleDays == nil || *r.IdleDays != 20 || r.OnTime != nil || r.CycleDays != nil {
		t.Errorf("stalled row = %+v", r)
	}
	if got := taskIDsOf(list(team, "", "stalled", w, 7).Tasks); !sameIDs(got, t5, t6, t10) {
		t.Errorf("stalled 7 = %v", got)
	}
	if got := list(team, "", "stalled", w, 30).Tasks; len(got) != 0 {
		t.Errorf("stalled 30 = %v, want none", got)
	}
	// 创建的、参与的：必须按人。
	if got := taskIDsOf(list(team, owner.ID, "created", w, 14).Tasks); !sameIDs(got, t1, t2, t3, t8, t10) {
		t.Errorf("created by owner = %v", got)
	}
	if got := taskIDsOf(list(team, peer.ID, "created", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("created by peer = %v", got)
	}
	if got := taskIDsOf(list(team, owner.ID, "collab", w, 14).Tasks); !sameIDs(got, t11) {
		t.Errorf("collab of owner = %v, want %v", got, []string{t11})
	}
	if got := taskIDsOf(list(team, root.ID, "collab", w, 14).Tasks); len(got) != 0 {
		t.Errorf("watching is not participating: %v", got)
	}
	// 带人筛 done / stalled：只看这个人的。
	if got := taskIDsOf(list(team, peer.ID, "done", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("done by peer = %v", got)
	}
	if got := taskIDsOf(list(team, peer.ID, "stalled", w, 7).Tasks); !sameIDs(got, t6) {
		t.Errorf("stalled of peer = %v", got)
	}
	// 分页。
	if p, err := d.UsageTasks(team, w, "", "done", 14, 2, 2); err != nil || p.Total != 6 || len(p.Tasks) != 2 {
		t.Errorf("page = %+v, %v", p, err)
	}

	// 我的：只看本人负责的；传入的 user 被忽略。
	mePeer, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := taskIDsOf(list(mePeer, owner.ID, "done", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("my done = %v", got)
	}
	if got := taskIDsOf(list(mePeer, "", "stalled", w, 7).Tasks); !sameIDs(got, t6) {
		t.Errorf("my stalled = %v", got)
	}
}
