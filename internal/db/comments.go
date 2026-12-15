package db

import (
	"database/sql"
	"time"

	"lumen/internal/task"
)

// userRef 把用户行转成公开引用。
func userRef(u *User) *task.UserRef {
	return &task.UserRef{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName}
}

// AddComment 给任务加评论。任务不可写时返回 taskProjectForWrite 的哨兵。
func (d *DB) AddComment(userID, taskID, body string) (*task.Comment, error) {
	id := NewID()
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO task_comments (id, task_id, author_id, body, created_at) VALUES (?,?,?,?,?)`,
		id, taskID, userID, body, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_commented", map[string]any{"comment_id": id}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	author, err := d.GetUser(userID)
	if err != nil {
		return nil, err
	}
	return &task.Comment{ID: id, TaskID: taskID, Author: userRef(author), Body: body, CreatedAt: now}, nil
}

// ListComments 返回任务最近的 limit 条评论，按时间正序（界面从上往下读）。
// 不带可见性判定——调用前 handler 已经确认调用者能看见任务。
func (d *DB) ListComments(taskID string, limit int) ([]task.Comment, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.Query(`SELECT cm.id, cm.task_id, cm.author_id, u.username, u.display_name, cm.body, cm.created_at, cm.edited_at
		FROM task_comments cm LEFT JOIN users u ON u.id = cm.author_id
		WHERE cm.task_id = ? ORDER BY cm.created_at DESC, cm.rowid DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Comment{}
	for rows.Next() {
		var c task.Comment
		var authorID, username, displayName sql.NullString
		if err := rows.Scan(&c.ID, &c.TaskID, &authorID, &username, &displayName, &c.Body, &c.CreatedAt, &c.EditedAt); err != nil {
			return nil, err
		}
		if authorID.Valid {
			c.Author = &task.UserRef{ID: authorID.String, Username: username.String, DisplayName: displayName.String}
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 { // 最新在前取出来，界面要最旧在前
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// EditCommentForUser 改评论正文：作者，或对该任务有管理权的人。找不到或无权时返回 ErrNotFound。
func (d *DB) EditCommentForUser(userID, commentID, body string) error {
	args := append([]any{body, time.Now().UnixMilli(), commentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`UPDATE task_comments SET body = ?, edited_at = ? WHERE id = ? AND (author_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_comments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCommentForUser 删评论：作者，或对该任务有管理权的人。
// 事件不跟着删——动态里那条 task_commented 仍指向它，界面要能显示「评论已删除」。
func (d *DB) DeleteCommentForUser(userID, commentID string) error {
	args := append([]any{commentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`DELETE FROM task_comments WHERE id = ? AND (author_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_comments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
