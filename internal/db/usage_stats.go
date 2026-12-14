package db

import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"time"

	"lumen/internal/task"
)

// ErrForbidden：调用者看得到这个范围，但没有资格看它的统计——既不是站点管理员，也不是项目
// 管理员。与 ErrNotFound 分开：后者是「项目根本不让你看到」。
var ErrForbidden = errors.New("db: forbidden")

// ---- wire 类型（设计 2026-12-10 usage-stats §8）----

type UsageMember struct {
	User              task.UserRef `json:"user"`
	ActiveDays        int64        `json:"activeDays"`
	Sessions          int64        `json:"sessions"`
	Prompts           int64        `json:"prompts"`
	ToolsPerPrompt    *float64     `json:"toolsPerPrompt"` // 分母为 0 → null
	CompactedSessions int64        `json:"compactedSessions"`
	TasksDone         int64        `json:"tasksDone"`
	OnTime            int64        `json:"onTime"`
	WithDue           int64        `json:"withDue"`
	TasksCreated      int64        `json:"tasksCreated"`
	TasksCollab       int64        `json:"tasksCollab"`
	FoldersLinked     *int64       `json:"foldersLinked,omitempty"` // 仅项目范围
}

type UsageMembers struct {
	Total  int           `json:"total"`  // 成员表的行数
	Active int           `json:"active"` // ActiveDays ≥ 1 的行数
	Rows   []UsageMember `json:"rows"`
}

type UsageTaskSummary struct {
	Done                int64    `json:"done"`
	WithDue             int64    `json:"withDue"`
	OnTime              int64    `json:"onTime"`
	LinkedDone          int64    `json:"linkedDone"`
	SessionsPerDoneTask *float64 `json:"sessionsPerDoneTask"` // LinkedDone = 0 → null
	CycleMedianDays     *float64 `json:"cycleMedianDays"`     // Done = 0 → null
}

type UsageTrendBucket struct {
	Label    string `json:"label"`  // 按日 MM-DD；按周是周一的 MM-DD
	Active   int64  `json:"active"` // 管理范围：桶内活跃成员数；me：桶内活跃天数
	Sessions int64  `json:"sessions"`
}

type UsageTrend struct {
	Unit    string             `json:"unit"` // day | week
	Buckets []UsageTrendBucket `json:"buckets"`
}

type UsageBucket struct {
	Label    string `json:"label"`
	Sessions int64  `json:"sessions"`
}

type UsageSession struct {
	ID              string  `json:"id"`
	TranscriptID    string  `json:"transcriptId"`
	Source          string  `json:"source"`
	Model           *string `json:"model"`
	Cwd             *string `json:"cwd,omitempty"`
	Username        string  `json:"username,omitempty"` // 管理范围才有
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`
	MessageCount    int     `json:"messageCount"`
	ToolCount       int     `json:"toolCount"`
	UserMsgCount    int     `json:"userMsgCount"`
	CompactionCount int     `json:"compactionCount"`
	FilesChanged    int     `json:"filesChanged"`
	LinesAdded      int64   `json:"linesAdded"`
	LinesRemoved    int64   `json:"linesRemoved"`
}

type UsageTask struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Status      task.Status   `json:"status"`
	ProjectID   string        `json:"projectId"`
	ProjectName string        `json:"projectName"`
	Assignee    *task.UserRef `json:"assignee"`  // 没有处理人 → null
	DueAt       *int64        `json:"dueAt"`     // 没有截止日 → null
	OnTime      *bool         `json:"onTime"`    // 已完成且有截止日 → true/false，否则 null
	CycleDays   *float64      `json:"cycleDays"` // 已完成 → 创建到完成的天数
	Links       int64         `json:"links"`     // 有效关联数
	IdleDays    *float64      `json:"idleDays"`  // 仅 stalled
}

type UsageOverview struct {
	Scope          string           `json:"scope"` // me | team | project
	Days           int              `json:"days"`
	From           int64            `json:"from"` // 毫秒
	To             int64            `json:"to"`
	Me             *UsageMember     `json:"me,omitempty"`   // scope=me
	Team           *UsageMembers    `json:"team,omitempty"` // scope=team | project
	Tasks          UsageTaskSummary `json:"tasks"`
	Trend          UsageTrend       `json:"trend"`
	Lengths        []UsageBucket    `json:"lengths"`        // 五档，顺序固定，空档也返回
	ToolsPerPrompt []UsageBucket    `json:"toolsPerPrompt"` // 四档，同上
	TopCompactions []UsageSession   `json:"topCompactions"`
	TopDeletions   []UsageSession   `json:"topDeletions"`
}

// ---- 范围与窗口 ----

// UsageScope 是统计页选定的范围（设计 §5）。三个查询共用这一份判定，别处不得另写条件。
type UsageScope struct {
	Kind      string // me | team | project
	ProjectID string // 仅 project
	UserID    string // 调用者
}

// ResolveUsageScope 判定调用者能不能选这个范围：
//
//	ErrNotFound  scope=project 但调用者看不到这个项目（不存在，或不是成员）
//	ErrForbidden scope=team 而调用者不是站点管理员；或 scope=project 而调用者只是项目普通成员
//
// 参数本身的合法性（scope 的取值、project 是否缺失）由 HTTP 层负责。已归档项目照常可看。
func (d *DB) ResolveUsageScope(userID, scope, projectID string) (*UsageScope, error) {
	s := &UsageScope{Kind: scope, UserID: userID}
	switch scope {
	case "me":
		return s, nil
	case "team":
		u, err := d.GetUser(userID)
		if err != nil {
			return nil, err
		}
		if u.Role != "admin" {
			return nil, ErrForbidden
		}
		return s, nil
	case "project":
		seen, err := d.CanSeeProject(userID, projectID)
		if err != nil {
			return nil, err
		}
		if !seen {
			return nil, ErrNotFound
		}
		role, ok, err := d.ProjectRole(userID, projectID)
		if err != nil {
			return nil, err
		}
		if !ok || role != "admin" {
			return nil, ErrForbidden
		}
		s.ProjectID = projectID
		return s, nil
	}
	return nil, ErrNotFound
}

// sessionCond 返回范围内的会话条件（别名 t）及其参数。汇总不按调用者的可见性过滤——管理范围
// 内成员的数字是全量的；只有下钻列表和两个榜单再叠 TranscriptCanSeeSQL（设计 §5「汇总全量、
// 下钻受限」）。me 本来就只有本人的会话，且受查看范围约束。
func (s *UsageScope) sessionCond() (string, []any) {
	switch s.Kind {
	case "me":
		return `t.user_id = ? AND ` + TranscriptCanSeeSQL, append([]any{s.UserID}, CanSeeArgs(s.UserID)...)
	case "project":
		return projectFolderSQL, []any{s.ProjectID}
	}
	return `1=1`, nil
}

// taskScopeCond 返回范围内的任务条件（别名 k）：一律不含回收站，不按人筛。
// me 是本人看得到的项目里的任务（成员行上的创建、协作两个数用它）。
func (s *UsageScope) taskScopeCond() (string, []any) {
	switch s.Kind {
	case "me":
		return `k.deleted_at IS NULL AND ` + TaskCanSeeSQL, TaskCanSeeArgs(s.UserID)
	case "project":
		return `k.deleted_at IS NULL AND k.project_id = ?`, []any{s.ProjectID}
	}
	return `k.deleted_at IS NULL`, nil
}

// taskOwnedCond 是「本人负责的任务」：me 的任务汇总与任务列表只看处理人是本人的（设计 §4.3）。
func (s *UsageScope) taskOwnedCond() (string, []any) {
	cond, args := s.taskScopeCond()
	if s.Kind == "me" {
		return cond + ` AND k.assignee_id = ?`, usageArgs(args, s.UserID)
	}
	return cond, args
}

// UsageWindow 是统计的时间窗口 [From, To]，两端闭合。From 是本地时区下「今天减 (Days-1) 天」
// 那一天的零点（设计 §4.1），To 是请求时刻。now 由调用者传入，测试里是固定值。
type UsageWindow struct {
	Days int
	From int64
	To   int64
}

func NewUsageWindow(days int, now time.Time) UsageWindow {
	local := now.In(time.Local)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	return UsageWindow{Days: days, From: midnight.AddDate(0, 0, -(days - 1)).UnixMilli(), To: now.UnixMilli()}
}

// usageDay 返回某个毫秒时刻在服务器时区下的日期，与 active_days 里是同一种字符串。
func usageDay(ms int64) string { return time.UnixMilli(ms).In(time.Local).Format("2006-01-02") }

// usageArgs 把追加的参数接在 base 之后，不动 base 本身——同一份条件的参数要拼进多条查询。
func usageArgs(base []any, more ...any) []any {
	out := make([]any, 0, len(base)+len(more))
	out = append(out, base...)
	return append(out, more...)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func int64Ptr(v int64) *int64       { return &v }
func float64Ptr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool          { return &v }

// ---- 汇总 ----

// usageMemberRows 取成员表的行：team 是全部用户，project 是项目现任成员（带关联目录数），
// me 只有本人。按用户名升序；没有会话的成员也在。
func (d *DB) usageMemberRows(s *UsageScope) ([]UsageMember, error) {
	if s.Kind == "project" {
		rows, err := d.Query(`SELECT u.id, u.username, u.display_name,
			(SELECT COUNT(*) FROM project_folders pf WHERE pf.project_id = pm.project_id AND pf.user_id = u.id)
			FROM project_members pm JOIN users u ON u.id = pm.user_id
			WHERE pm.project_id = ? ORDER BY u.username, u.id`, s.ProjectID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []UsageMember{}
		for rows.Next() {
			var m UsageMember
			var folders int64
			if err := rows.Scan(&m.User.ID, &m.User.Username, &m.User.DisplayName, &folders); err != nil {
				return nil, err
			}
			m.FoldersLinked = int64Ptr(folders)
			out = append(out, m)
		}
		return out, rows.Err()
	}
	q, args := `SELECT id, username, display_name FROM users ORDER BY username, id`, []any{}
	if s.Kind == "me" {
		q, args = `SELECT id, username, display_name FROM users WHERE id = ?`, []any{s.UserID}
	}
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageMember{}
	for rows.Next() {
		var m UsageMember
		if err := rows.Scan(&m.User.ID, &m.User.Username, &m.User.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type usageSessionAgg struct {
	sessions, prompts, tools, compacted int64
}

// usageSessionAgg 按人汇总窗口内开始的会话：条数、提问数、工具调用数、压缩 2 次及以上的条数。
func (d *DB) usageSessionAgg(cond string, args []any, w UsageWindow) (map[string]*usageSessionAgg, error) {
	rows, err := d.Query(`SELECT t.user_id, COUNT(*), COALESCE(SUM(t.user_msg_count),0),
		COALESCE(SUM(t.tool_count),0),
		COALESCE(SUM(CASE WHEN t.compaction_count >= 2 THEN 1 ELSE 0 END),0)
		FROM transcripts t WHERE `+cond+` AND t.created_at BETWEEN ? AND ?
		GROUP BY t.user_id`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*usageSessionAgg{}
	for rows.Next() {
		var user string
		var a usageSessionAgg
		if err := rows.Scan(&user, &a.sessions, &a.prompts, &a.tools, &a.compacted); err != nil {
			return nil, err
		}
		out[user] = &a
	}
	return out, rows.Err()
}

type usageDayRow struct{ user, day string }

// usageActiveDays 取「某人某天有活动」的去重清单，只含窗口内的日期。活跃天数与趋势图共用它。
func (d *DB) usageActiveDays(cond string, args []any, fromDay, toDay string) ([]usageDayRow, error) {
	rows, err := d.Query(`SELECT t.user_id, j.value FROM transcripts t, json_each(t.active_days) j
		WHERE `+cond+` AND j.value >= ? AND j.value <= ?
		GROUP BY t.user_id, j.value`, usageArgs(args, fromDay, toDay)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []usageDayRow{}
	for rows.Next() {
		var r usageDayRow
		if err := rows.Scan(&r.user, &r.day); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UsageOverview 算一页的汇总（设计 §4）：成员行、任务汇总、趋势、两个直方图、两个榜单。
// 全部现算，不缓存。
func (d *DB) UsageOverview(s *UsageScope, w UsageWindow) (*UsageOverview, error) {
	o := &UsageOverview{Scope: s.Kind, Days: w.Days, From: w.From, To: w.To}
	cond, args := s.sessionCond()

	rows, err := d.usageMemberRows(s)
	if err != nil {
		return nil, err
	}
	agg, err := d.usageSessionAgg(cond, args, w)
	if err != nil {
		return nil, err
	}
	days, err := d.usageActiveDays(cond, args, usageDay(w.From), usageDay(w.To))
	if err != nil {
		return nil, err
	}
	tasks, err := d.usageMemberTasks(s, w)
	if err != nil {
		return nil, err
	}
	dayCount := map[string]int64{}
	for _, r := range days {
		dayCount[r.user]++
	}
	for i := range rows {
		u := rows[i].User.ID
		rows[i].ActiveDays = dayCount[u]
		if a := agg[u]; a != nil {
			rows[i].Sessions, rows[i].Prompts, rows[i].CompactedSessions = a.sessions, a.prompts, a.compacted
			if a.prompts > 0 {
				rows[i].ToolsPerPrompt = float64Ptr(round1(float64(a.tools) / float64(a.prompts)))
			}
		}
		if t := tasks.done[u]; t != nil {
			rows[i].TasksDone, rows[i].WithDue, rows[i].OnTime = t.n, t.due, t.onTime
		}
		rows[i].TasksCreated = tasks.created[u]
		rows[i].TasksCollab = tasks.collab[u]
	}
	if s.Kind == "me" {
		o.Me = &rows[0]
	} else {
		o.Team = &UsageMembers{Total: len(rows), Rows: rows}
		for _, r := range rows {
			if r.ActiveDays > 0 {
				o.Team.Active++
			}
		}
		// 查询按用户名排好了；稳定的降序排活跃天数，得到「活跃天数降序、用户名升序」。
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].ActiveDays > rows[j].ActiveDays })
	}

	if o.Trend, err = d.usageTrend(s, cond, args, w, days); err != nil {
		return nil, err
	}
	ownedCond, ownedArgs := s.taskOwnedCond()
	if o.Tasks, err = d.usageTaskSummary(ownedCond, ownedArgs, w); err != nil {
		return nil, err
	}
	if o.Lengths, err = d.usageHistogram(usageLengthBucketSQL, cond, args, w, usageLengthLabels, ``); err != nil {
		return nil, err
	}
	if o.ToolsPerPrompt, err = d.usageHistogram(usageToolBucketSQL, cond, args, w, usageToolLabels,
		` AND t.user_msg_count > 0`); err != nil {
		return nil, err
	}
	if o.TopCompactions, err = d.usageTopSessions(s, cond, args, w, `t.compaction_count >= 1`,
		`t.compaction_count DESC, t.created_at DESC`); err != nil {
		return nil, err
	}
	if o.TopDeletions, err = d.usageTopSessions(s, cond, args, w, `t.lines_added + t.lines_removed >= 100`,
		`t.lines_removed * 1.0 / (t.lines_added + t.lines_removed) DESC, t.lines_removed DESC`); err != nil {
		return nil, err
	}
	return o, nil
}

type usageDoneAgg struct{ n, due, onTime int64 }

type usageTaskAggs struct {
	done    map[string]*usageDoneAgg // 按处理人：窗口内完成的
	created map[string]int64         // 按创建人：窗口内创建的
	collab  map[string]int64         // 按参与人：窗口内完成且参与的（不含仅关注）
}

// usageMemberTasks 按人数任务，范围是 taskScopeCond（不按人筛）。
func (d *DB) usageMemberTasks(s *UsageScope, w UsageWindow) (*usageTaskAggs, error) {
	cond, args := s.taskScopeCond()
	out := &usageTaskAggs{done: map[string]*usageDoneAgg{}, created: map[string]int64{}, collab: map[string]int64{}}

	rows, err := d.Query(`SELECT k.assignee_id, COUNT(*),
		COALESCE(SUM(CASE WHEN k.due_at IS NOT NULL THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN k.due_at IS NOT NULL AND k.done_at <= k.due_at THEN 1 ELSE 0 END),0)
		FROM tasks k WHERE `+cond+` AND k.done_at BETWEEN ? AND ? GROUP BY k.assignee_id`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var user sql.NullString
		var a usageDoneAgg
		if err := rows.Scan(&user, &a.n, &a.due, &a.onTime); err != nil {
			rows.Close()
			return nil, err
		}
		if user.Valid {
			out.done[user.String] = &a
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = d.Query(`SELECT k.created_by, COUNT(*) FROM tasks k
		WHERE `+cond+` AND k.created_at BETWEEN ? AND ? GROUP BY k.created_by`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var user sql.NullString
		var n int64
		if err := rows.Scan(&user, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if user.Valid {
			out.created[user.String] = n
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = d.Query(`SELECT tc.user_id, COUNT(*) FROM tasks k
		JOIN task_collaborators tc ON tc.task_id = k.id AND tc.role = 'participant'
		WHERE `+cond+` AND k.done_at BETWEEN ? AND ? GROUP BY tc.user_id`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var user string
		var n int64
		if err := rows.Scan(&user, &n); err != nil {
			return nil, err
		}
		out.collab[user] = n
	}
	return out, rows.Err()
}

// usageTaskSummary 算任务区的四个数。窗口内完成的任务在这里全取出来（量很小），中位数在 Go 里算。
func (d *DB) usageTaskSummary(cond string, args []any, w UsageWindow) (UsageTaskSummary, error) {
	var sum UsageTaskSummary
	rows, err := d.Query(`SELECT k.created_at, k.done_at, k.due_at,
		(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL)
		FROM tasks k WHERE `+cond+` AND k.done_at BETWEEN ? AND ?`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return sum, err
	}
	defer rows.Close()
	var cycles []float64
	var links int64
	for rows.Next() {
		var created, done, due sql.NullInt64
		var n int64
		if err := rows.Scan(&created, &done, &due, &n); err != nil {
			return sum, err
		}
		sum.Done++
		if due.Valid {
			sum.WithDue++
			if done.Int64 <= due.Int64 {
				sum.OnTime++
			}
		}
		if n > 0 {
			sum.LinkedDone++
			links += n
		}
		cycles = append(cycles, float64(done.Int64-created.Int64)/86400000)
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	if sum.Done > 0 {
		sum.CycleMedianDays = float64Ptr(round1(median(cycles)))
		if sum.LinkedDone > 0 {
			sum.SessionsPerDoneTask = float64Ptr(round1(float64(links) / float64(sum.LinkedDone)))
		}
	}
	return sum, nil
}

// median 取中位数：偶数个时取中间两个的平均。空切片是 0（调用方保证非空）。
func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// ---- 趋势与用法 ----

// usageTrendBucket 是趋势图的一格 [Start, End)，左闭右开：按日是一天，按周从周一起。
// 第一格的 Start 是窗口的 From（可以是周中间），之后的格子都从周一开始。
type usageTrendBucket struct {
	Label      string
	Start, End time.Time
}

// usageTrendBuckets 把窗口切成趋势图的格子：days ≤ 7 按日，否则按周（周一起）。右端不截到
// To——零点属于新的一格，截断会把跨零点的活跃日算给前一天。To 正好落在边界上时，从它开始
// 的那一格是空的，不生成。
func usageTrendBuckets(w UsageWindow) ([]usageTrendBucket, string) {
	first := time.UnixMilli(w.From).In(time.Local)
	last := time.UnixMilli(w.To).In(time.Local)
	var out []usageTrendBucket
	if w.Days <= 7 {
		for d := first; d.Before(last); d = d.AddDate(0, 0, 1) {
			out = append(out, usageTrendBucket{Label: d.Format("01-02"), Start: d, End: d.AddDate(0, 0, 1)})
		}
		return out, "day"
	}
	for start := first; start.Before(last); {
		// Weekday：周日是 0。往前退到周一：(weekday + 6) % 7。
		next := start.AddDate(0, 0, 7-((int(start.Weekday())+6)%7))
		out = append(out, usageTrendBucket{
			Label: next.AddDate(0, 0, -7).Format("01-02"), // 本格的周一
			Start: start, End: next,
		})
		start = next
	}
	return out, "week"
}

// usageBucketIndex 找某个时刻落在哪一格（左闭右开）；落在窗口外返回 -1。
func usageBucketIndex(bs []usageTrendBucket, ms int64) int {
	for i, b := range bs {
		if ms >= b.Start.UnixMilli() && ms < b.End.UnixMilli() {
			return i
		}
	}
	return -1
}

// usageTrend 算趋势：每格的活跃数（管理范围是活跃成员数，me 是活跃天数）与窗口内开始的会话数。
// days 是 usageActiveDays 的结果（窗口内全部「人 × 日」）。
func (d *DB) usageTrend(s *UsageScope, cond string, args []any, w UsageWindow, days []usageDayRow) (UsageTrend, error) {
	bs, unit := usageTrendBuckets(w)
	t := UsageTrend{Unit: unit, Buckets: make([]UsageTrendBucket, len(bs))}
	active := make([]map[string]struct{}, len(bs))
	for i, b := range bs {
		t.Buckets[i].Label = b.Label
		active[i] = map[string]struct{}{}
	}
	for _, r := range days {
		day, err := time.ParseInLocation("2006-01-02", r.day, time.Local)
		if err != nil {
			continue
		}
		if idx := usageBucketIndex(bs, day.UnixMilli()); idx >= 0 {
			if s.Kind == "me" {
				active[idx][r.day] = struct{}{}
			} else {
				active[idx][r.user] = struct{}{}
			}
		}
	}
	for i := range active {
		t.Buckets[i].Active = int64(len(active[i]))
	}

	rows, err := d.Query(`SELECT t.created_at FROM transcripts t
		WHERE `+cond+` AND t.created_at BETWEEN ? AND ?`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var ms int64
		if err := rows.Scan(&ms); err != nil {
			return t, err
		}
		if idx := usageBucketIndex(bs, ms); idx >= 0 {
			t.Buckets[idx].Sessions++
		}
	}
	return t, rows.Err()
}

const usageLengthBucketSQL = `CASE WHEN t.message_count <= 20 THEN 0 WHEN t.message_count <= 50 THEN 1
	WHEN t.message_count <= 100 THEN 2 WHEN t.message_count <= 200 THEN 3 ELSE 4 END`

const usageToolBucketSQL = `CASE WHEN t.tool_count = 0 THEN 0 WHEN t.tool_count <= 2 * t.user_msg_count THEN 1
	WHEN t.tool_count <= 10 * t.user_msg_count THEN 2 ELSE 3 END`

var (
	usageLengthLabels = []string{"≤20", "21–50", "51–100", "101–200", ">200"}
	usageToolLabels   = []string{"0", "0–2", "2–10", ">10"}
)

// usageHistogram 数窗口内开始的会话落在各档的数量。桶号从 0 起连续，空档也占位。
func (d *DB) usageHistogram(bucket, cond string, args []any, w UsageWindow, labels []string, extra string) ([]UsageBucket, error) {
	out := make([]UsageBucket, len(labels))
	for i, l := range labels {
		out[i].Label = l
	}
	rows, err := d.Query(`SELECT `+bucket+` AS b, COUNT(*) FROM transcripts t
		WHERE `+cond+` AND t.created_at BETWEEN ? AND ?`+extra+` GROUP BY b`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b, n int64
		if err := rows.Scan(&b, &n); err != nil {
			return nil, err
		}
		if b >= 0 && b < int64(len(out)) {
			out[b].Sessions = n
		}
	}
	return out, rows.Err()
}

const usageSessionCols = `t.id, t.transcript_id, t.source, t.model, t.cwd, u.username,
	t.created_at, t.updated_at, t.message_count, t.tool_count, t.user_msg_count,
	t.compaction_count, t.files_changed, t.lines_added, t.lines_removed`

// usageTopSessions 取一个榜单的前 20 条：只列调用者看得到的会话。pickCond 是入榜条件，pickOrder
// 是排序；可见性谓词排在全部条件之后，参数的先后与它一致。
func (d *DB) usageTopSessions(s *UsageScope, cond string, args []any, w UsageWindow, pickCond, pickOrder string) ([]UsageSession, error) {
	q := `SELECT ` + usageSessionCols + ` FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE ` + cond + ` AND t.created_at BETWEEN ? AND ? AND ` + pickCond + `
			AND ` + TranscriptCanSeeSQL + `
		ORDER BY ` + pickOrder + ` LIMIT 20`
	return d.usageSessionRows(q, usageArgs(usageArgs(args, w.From, w.To), CanSeeArgs(s.UserID)...), s.Kind)
}

// usageSessionRows 跑一条 usageSessionCols 形态的查询。me 范围不报归属人。
func (d *DB) usageSessionRows(q string, args []any, scope string) ([]UsageSession, error) {
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageSession{}
	for rows.Next() {
		s, err := scanUsageSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		if scope == "me" {
			s.Username = ""
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func scanUsageSession(sc func(...any) error) (*UsageSession, error) {
	s := &UsageSession{}
	err := sc(&s.ID, &s.TranscriptID, &s.Source, &s.Model, &s.Cwd, &s.Username,
		&s.CreatedAt, &s.UpdatedAt, &s.MessageCount, &s.ToolCount, &s.UserMsgCount,
		&s.CompactionCount, &s.FilesChanged, &s.LinesAdded, &s.LinesRemoved)
	return s, err
}
