package db

import (
	"database/sql"
	"errors"
	"time"

	"lumen/internal/task"
)

// ListTaskSessionsForUser 返回任务的关联会话里调用者看得见的那部分，以及看不见的数量。
//
// 每一条都要再过一遍会话谓词（D12）：任务可见不等于会话可见，没有仓库 ACL 的项目成员
// 只看得到「另有 N 个」。调用前 handler 已确认调用者能看见任务。
func (d *DB) ListTaskSessionsForUser(userID, taskID string) ([]task.SessionLink, int, error) {
	args := append([]any{taskID}, CanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT t.id, t.transcript_id, t.source, u.username, t.model, t.cwd, t.message_count,
		t.created_at, t.updated_at, lnk.how, lnk.created_at
		FROM task_sessions lnk
		JOIN tasks tk ON tk.id = lnk.task_id
		JOIN transcripts t ON t.id = lnk.transcript_id
		JOIN users u ON u.id = t.user_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND tk.deleted_at IS NULL AND `+TranscriptCanSeeSQL+`
		ORDER BY lnk.created_at DESC`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []task.SessionLink{}
	for rows.Next() {
		var l task.SessionLink
		if err := rows.Scan(&l.TranscriptID, &l.SessionID, &l.Source, &l.Username, &l.Model, &l.Cwd,
			&l.MessageCount, &l.CreatedAt, &l.UpdatedAt, &l.How, &l.LinkedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := d.QueryRow(`SELECT COUNT(*) FROM task_sessions lnk JOIN tasks tk ON tk.id = lnk.task_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND tk.deleted_at IS NULL`, taskID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total - len(out), nil
}

// linkable 判断调用者能不能把会话关联到任务：任务是项目成员可见范围内未删除的、项目未归档，
// 且会话是这个人的。调用方已经另外确认过调用者是项目成员（见各调用点）。
func linkable(q rowQuerier, userID, taskID, transcriptRowID string) (projectID string, err error) {
	args := []any{userID, taskID, transcriptRowID, userID}
	err = q.QueryRow(`SELECT k.project_id FROM tasks k
		JOIN project_members pm ON pm.project_id = k.project_id AND pm.user_id = ?
		JOIN projects p ON p.id = k.project_id AND p.archived_at IS NULL
		WHERE k.id = ? AND k.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM transcripts t WHERE t.id = ? AND t.user_id = ?)`, args...).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return projectID, err
}

// LinkSessionForUser 是网页手工关联：只有会话的上传者本人能做，且必须是任务所在项目的成员。
// 重新关联会清掉墓碑并把 how 记为 manual。返回是否产生了新的关联（已关联的再次调用是空操作）。
func (d *DB) LinkSessionForUser(userID, taskID, transcriptRowID string) (bool, error) {
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	projectID, err := linkable(tx, userID, taskID, transcriptRowID)
	if err != nil {
		return false, err
	}
	var removed sql.NullInt64
	err = tx.QueryRow(`SELECT removed_at FROM task_sessions WHERE task_id = ? AND transcript_id = ?`,
		taskID, transcriptRowID).Scan(&removed)
	switch {
	case err == nil && !removed.Valid: // 已经关联着
		return false, tx.Rollback()
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.Exec(`INSERT INTO task_sessions (task_id, transcript_id, how, linked_by, created_at)
			VALUES (?,?,'manual',?,?)`, taskID, transcriptRowID, userID, time.Now().UnixMilli()); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	default: // 墓碑：清掉
		if _, err := tx.Exec(`UPDATE task_sessions SET removed_at = NULL, how = 'manual', linked_by = ?
			WHERE task_id = ? AND transcript_id = ?`, userID, taskID, transcriptRowID); err != nil {
			return false, err
		}
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_session_linked",
		map[string]any{"transcript_id": transcriptRowID, "how": "manual"}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// UnlinkSessionForUser 解除关联：写墓碑而不是删行，标记不会把解除掉的关联再加回来（D25）。
// 会话的上传者、或对该任务有管理权的人可以。不存在、已解除、或无权时返回 ErrNotFound。
func (d *DB) UnlinkSessionForUser(userID, taskID, transcriptRowID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args := []any{time.Now().UnixMilli(), taskID, transcriptRowID, userID}
	args = append(args, taskAdminArgs(userID)...)
	res, err := tx.Exec(`UPDATE task_sessions SET removed_at = ?
		WHERE task_id = ? AND transcript_id = ? AND removed_at IS NULL
		  AND (EXISTS (SELECT 1 FROM transcripts t WHERE t.id = task_sessions.transcript_id AND t.user_id = ?)
		    OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_sessions.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, taskID).Scan(&projectID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_session_unlinked",
		map[string]any{"transcript_id": transcriptRowID}); err != nil {
		return err
	}
	return tx.Commit()
}

// LinkTaskMarkers 把会话里的标记落成关联（ingest 提交之后调用，协作设计 §8.3）。
//
// 条件：任务存在、未删除、项目未归档，且上传者是该项目的成员。这里刻意不看站点 admin——
// 「关联即同意」的同意只能来自成员。已有的关联（含墓碑）不动。返回新建关联对应的任务 id。
func (d *DB) LinkTaskMarkers(userID, transcriptRowID string, ids []string) ([]string, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var linked []string
	for _, id := range ids {
		if !task.ValidID(id) {
			continue
		}
		res, err := tx.Exec(`INSERT INTO task_sessions (task_id, transcript_id, how, linked_by, created_at)
			SELECT k.id, ?, 'marker', ?, ? FROM tasks k
			JOIN project_members pm ON pm.project_id = k.project_id AND pm.user_id = ?
			JOIN projects p ON p.id = k.project_id AND p.archived_at IS NULL
			WHERE k.id = ? AND k.deleted_at IS NULL
			ON CONFLICT DO NOTHING`, transcriptRowID, userID, time.Now().UnixMilli(), userID, id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			var projectID string
			if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, id).Scan(&projectID); err != nil {
				return nil, err
			}
			if err := insertEvent(tx, projectID, &id, userID, "task_session_linked",
				map[string]any{"transcript_id": transcriptRowID, "how": "marker"}); err != nil {
				return nil, err
			}
			linked = append(linked, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return linked, nil
}
