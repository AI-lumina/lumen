package zcode

import (
	"database/sql"
	"strings"
)

// Session 是发现到的一个可采集会话。
type Session struct {
	ID          string
	Dir         string // session.directory（工作目录）；旧版库无此列时为空
	TimeUpdated int64  // 毫秒；watcher 用它作指纹的主信号
	MsgCount    int
}

// Discover 按更新时间倒序返回可采集的会话：interactive 与 fork，且未被删除
// （归档的仍算——它还是真实会话，只是不在主列表）。limit <= 0 表示不限。
// 库文件不存在返回 (nil, nil)；打不开或结构不符返回错误。
func Discover(dbPath string, limit int) ([]Session, error) {
	db, sch, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()

	// 先按更新时间截断，再对返回的会话数消息数。计数子查询写在排序 LIMIT 的同一层时，
	// SQLite 要先算出全部会话的计数才能排序——watcher 每 10s 发现一轮，这笔钱白付
	//（实测 3000 会话 × 150 条消息：58ms → 6ms）。
	dirCol := "'' AS directory"
	if sch.hasDirectory {
		dirCol = "s.directory"
	}
	var conds []string
	if sch.hasTaskType {
		conds = append(conds, "s.task_type IN ('interactive', 'fork')")
	}
	if sch.hasTimeDeleted {
		conds = append(conds, "s.time_deleted IS NULL")
	}
	inner := `SELECT s.id, ` + dirCol + `, s.time_updated FROM session s`
	if len(conds) > 0 {
		inner += " WHERE " + strings.Join(conds, " AND ")
	}
	inner += " ORDER BY s.time_updated DESC, s.id"
	var args []any
	if limit > 0 {
		inner += " LIMIT ?"
		args = append(args, limit)
	}
	q := `SELECT s.id, s.directory, s.time_updated,
		(SELECT count(*) FROM message m WHERE m.session_id = s.id)
		FROM (` + inner + `) s
		ORDER BY s.time_updated DESC, s.id`

	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		var dir sql.NullString
		if err := rows.Scan(&s.ID, &dir, &s.TimeUpdated, &s.MsgCount); err != nil {
			return nil, err
		}
		s.Dir = dir.String
		out = append(out, s)
	}
	return out, rows.Err()
}
