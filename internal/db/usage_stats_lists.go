package db

import (
	"database/sql"

	"lumen/internal/task"
)

// UsageSessionPage 是会话下钻的一页：Total 是返回给调用者的行数，Hidden 是范围内但调用者
// 无权查看的条数——两者相加正好对上汇总里的数字。
type UsageSessionPage struct {
	Total    int64          `json:"total"`
	Hidden   int64          `json:"hidden"`
	Sessions []UsageSession `json:"sessions"`
}

// UsageTaskPage 是任务列表的一页。
type UsageTaskPage struct {
	Total int64       `json:"total"`
	Tasks []UsageTask `json:"tasks"`
}

// usageSessionFilter 在范围条件之后追加「某个人的」与 view 对应的集合条件（设计 §4.2）。
// 占位符的先后与片段拼接的先后一致。
func usageSessionFilter(cond string, args []any, userID, view string, w UsageWindow) (string, []any) {
	where, args := cond, usageArgs(args)
	if userID != "" {
		where += ` AND t.user_id = ?`
		args = usageArgs(args, userID)
	}
	switch view {
	case "active": // 窗口内有活动的会话：开始于窗口之前、窗口内还在用的也算
		where += ` AND t.created_at <= ? AND t.updated_at >= ?`
		args = usageArgs(args, w.To, w.From)
	case "compacted": // 窗口内开始、且压缩了 2 次及以上
		where += ` AND t.compaction_count >= 2 AND t.created_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
	default: // started：窗口内开始
		where += ` AND t.created_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
	}
	return where, args
}

func usageSessionOrder(view string) string {
	if view == "active" {
		return ` ORDER BY t.updated_at DESC, t.id DESC`
	}
	return ` ORDER BY t.created_at DESC, t.id DESC`
}

// UsageSessions 列出下钻的会话。汇总里的数字是全量的，这里只返回调用者看得到的行，并用 Hidden
// 报告其余有多少条（设计 §5「汇总全量、下钻受限」）。view 取 active / started / compacted；
// userID 为空是范围内全部人；me 范围忽略 userID，恒为本人。
func (d *DB) UsageSessions(s *UsageScope, w UsageWindow, userID, view string, limit, offset int) (*UsageSessionPage, error) {
	if s.Kind == "device" {
		cond, args := s.sessionCond()
		where, args := usageSessionFilter(cond, args, "", view, w)
		var total int64
		if err := d.QueryRow(`SELECT COUNT(*) FROM transcripts t WHERE `+where, args...).Scan(&total); err != nil {
			return nil, err
		}
		sessions, err := d.usageSessionRows(`SELECT `+usageSessionCols+` FROM transcripts t
			LEFT JOIN users u ON u.id = t.user_id
			LEFT JOIN devices d ON d.id = t.device_id
			WHERE `+where+usageSessionOrder(view)+` LIMIT ? OFFSET ?`,
			usageArgs(args, limit, offset), s.Kind)
		if err != nil {
			return nil, err
		}
		return &UsageSessionPage{Total: total, Hidden: 0, Sessions: sessions}, nil
	}
	if s.Kind == "me" {
		userID = s.UserID
	}
	cond, args := s.sessionCond()
	where, args := usageSessionFilter(cond, args, userID, view, w)

	// 范围内共多少条、其中调用者看得到多少条。可见性谓词写在 SELECT 列表里，所以它的参数排在最前。
	var total, visible int64
	err := d.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN `+TranscriptCanSeeSQL+` THEN 1 ELSE 0 END),0)
		FROM transcripts t WHERE `+where, usageArgs(CanSeeArgs(s.UserID), args...)...).Scan(&total, &visible)
	if err != nil {
		return nil, err
	}
	// 这一页只给看得到的：可见性谓词接在全部条件之后。
	args = usageArgs(args, CanSeeArgs(s.UserID)...)
	sessions, err := d.usageSessionRows(`SELECT `+usageSessionCols+` FROM transcripts t
		LEFT JOIN users u ON u.id = t.user_id
		LEFT JOIN devices d ON d.id = t.device_id
		WHERE `+where+` AND `+TranscriptCanSeeSQL+usageSessionOrder(view)+` LIMIT ? OFFSET ?`,
		usageArgs(args, limit, offset), s.Kind)
	if err != nil {
		return nil, err
	}
	return &UsageSessionPage{Total: visible, Hidden: total - visible, Sessions: sessions}, nil
}

// UsageTasks 列出任务区的任务（设计 §4.5）。created 与 collab 必须带 userID——HTTP 层已校验。
// 带 userID 时 done / reworked / stalled 限定处理人；me 范围忽略传入的 userID，恒为本人。
// device 范围无任务概念，直接返回空列表。
func (d *DB) UsageTasks(s *UsageScope, w UsageWindow, userID, filter string, idleDays, limit, offset int) (*UsageTaskPage, error) {
	if s.Kind == "device" {
		return &UsageTaskPage{Total: 0, Tasks: []UsageTask{}}, nil
	}
	if s.Kind == "me" {
		userID = s.UserID
	}
	where, args := s.taskScopeCond()
	var byAssignee bool
	switch filter {
	case "created":
		where += ` AND k.created_at BETWEEN ? AND ? AND k.created_by = ?`
		args = usageArgs(args, w.From, w.To, userID)
	case "collab":
		where += ` AND k.done_at BETWEEN ? AND ? AND EXISTS (SELECT 1 FROM task_collaborators tc
			WHERE tc.task_id = k.id AND tc.user_id = ? AND tc.role = 'participant')`
		args = usageArgs(args, w.From, w.To, userID)
	case "reworked": // 已完成，且挂着一条在完成之后才开始、并在窗口内开始的会话
		where += ` AND k.status = 'done' AND k.done_at IS NOT NULL AND EXISTS (
			SELECT 1 FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
			WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL AND t.created_at > k.done_at
				AND t.created_at BETWEEN ? AND ?)`
		args = usageArgs(args, w.From, w.To)
		byAssignee = true
	case "stalled": // 进行中或暂停，且已经 idleDays 天没有任何更新；不受窗口限制
		where += ` AND k.status IN ('doing','paused') AND k.updated_at < ?`
		args = usageArgs(args, w.To-int64(idleDays)*86400000)
		byAssignee = true
	default: // done：窗口内完成
		where += ` AND k.done_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
		byAssignee = true
	}
	if byAssignee && userID != "" {
		where += ` AND k.assignee_id = ?`
		args = usageArgs(args, userID)
	}
	// 排序：完成的按完成时间倒序，创建的按创建时间倒序，停滞的把最久没动的排在最前。
	order := map[string]string{
		"created": ` ORDER BY k.created_at DESC, k.id DESC`,
		"stalled": ` ORDER BY k.updated_at ASC, k.id ASC`,
	}[filter]
	if order == "" {
		order = ` ORDER BY k.done_at DESC, k.id DESC`
	}

	var total int64
	if err := d.QueryRow(`SELECT COUNT(*) FROM tasks k WHERE `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT k.id, k.title, k.status, k.project_id, p.name,
		a.id, a.username, a.display_name,
		k.due_at, k.created_at, k.done_at, k.updated_at,
		(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL)
		FROM tasks k
		LEFT JOIN projects p ON p.id = k.project_id
		LEFT JOIN users a ON a.id = k.assignee_id
		WHERE `+where+order+` LIMIT ? OFFSET ?`, usageArgs(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageTask{}
	for rows.Next() {
		var tk UsageTask
		var status string
		var assigneeID, assigneeName, assigneeDisplay sql.NullString
		var due, created, done, updated sql.NullInt64
		var links int64
		if err := rows.Scan(&tk.ID, &tk.Title, &status, &tk.ProjectID, &tk.ProjectName,
			&assigneeID, &assigneeName, &assigneeDisplay,
			&due, &created, &done, &updated, &links); err != nil {
			return nil, err
		}
		tk.Status, tk.Links = task.Status(status), links
		if assigneeID.Valid {
			tk.Assignee = &task.UserRef{ID: assigneeID.String, Username: assigneeName.String,
				DisplayName: assigneeDisplay.String}
		}
		if due.Valid {
			tk.DueAt = int64Ptr(due.Int64)
		}
		if done.Valid {
			tk.CycleDays = float64Ptr(round1(float64(done.Int64-created.Int64) / 86400000))
			if due.Valid {
				tk.OnTime = boolPtr(done.Int64 <= due.Int64)
			}
		}
		if filter == "stalled" {
			tk.IdleDays = float64Ptr(round1(float64(w.To-updated.Int64) / 86400000))
		}
		out = append(out, tk)
	}
	return &UsageTaskPage{Total: total, Tasks: out}, rows.Err()
}
