package db

import (
	"database/sql"
	"errors"
	"time"

	"lumen/internal/task"
)

// SessionShareRow 是「我创建的会话分享」的读模型。Grantee 为 nil 表示全体成员；
// TranscriptID/Folder 按 scope 二选一。用户 id 会出现在 grantee/目录里（分享对象
// 由本人显式选择），与 transcript owner 的「不外露内部 id」惯例不冲突。
type SessionShareRow struct {
	ID           string        `json:"id"`
	Scope        string        `json:"scope"` // session | folder
	TranscriptID *string       `json:"transcriptId,omitempty"`
	Folder       *string       `json:"folder,omitempty"`
	Everyone     bool          `json:"everyone"`
	Grantee      *task.UserRef `json:"grantee,omitempty"`
	CreatedAt    int64         `json:"createdAt"`
}

// SessionShareFilter 过滤「我创建的分享」；Scope 为空表示全部。
type SessionShareFilter struct {
	Scope        string // session | folder
	TranscriptID *string
	Folder       *string
}

// SessionShareGrantee 展开分享对象：userID 为空 = 全体成员。
type SessionShareGrantee struct {
	UserID string
}

// CreateSessionShares 为 owner 的某个目标（会话或文件夹）批量写入分享行。
// 重复分享靠唯一表达式索引 + ON CONFLICT DO NOTHING 幂等；返回该目标当前的分享列表。
func (d *DB) CreateSessionShares(
	ownerID, scope string, transcriptID, folder *string, grantees []string, everyone bool,
) ([]SessionShareRow, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := time.Now().UnixMilli()
	insert := func(granteeID *string) error {
		_, err := tx.Exec(`INSERT INTO session_shares
			(id, owner_id, scope, transcript_id, folder, grantee_id, created_at)
			VALUES (?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			NewID(), ownerID, scope, transcriptID, folder, granteeID, now)
		return err
	}
	if everyone {
		if err := insert(nil); err != nil {
			return nil, err
		}
	} else {
		for i := range grantees {
			if err := insert(&grantees[i]); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.ListSessionSharesForOwner(ownerID, SessionShareFilter{
		Scope: scope, TranscriptID: transcriptID, Folder: folder,
	})
}

// ListSessionSharesForOwner 列出 ownerID 创建的全部/指定目标的分享，含对象用户名。
func (d *DB) ListSessionSharesForOwner(ownerID string, f SessionShareFilter) ([]SessionShareRow, error) {
	q := `SELECT s.id, s.scope, s.transcript_id, s.folder, s.grantee_id,
		g.username, g.display_name, s.created_at
		FROM session_shares s
		LEFT JOIN users g ON g.id = s.grantee_id
		WHERE s.owner_id = ?`
	args := []any{ownerID}
	if f.Scope != "" {
		q += ` AND s.scope = ?`
		args = append(args, f.Scope)
		if f.Scope == "session" && f.TranscriptID != nil {
			q += ` AND s.transcript_id = ?`
			args = append(args, *f.TranscriptID)
		}
		if f.Scope == "folder" && f.Folder != nil {
			q += ` AND s.folder = ?`
			args = append(args, *f.Folder)
		}
	}
	q += ` ORDER BY s.created_at DESC, s.id DESC`

	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionShareRow{}
	for rows.Next() {
		var (
			r         SessionShareRow
			granteeID sql.NullString
			username  sql.NullString
			display   sql.NullString
		)
		if err := rows.Scan(&r.ID, &r.Scope, &r.TranscriptID, &r.Folder, &granteeID,
			&username, &display, &r.CreatedAt); err != nil {
			return nil, err
		}
		if granteeID.Valid {
			r.Grantee = &task.UserRef{ID: granteeID.String, Username: username.String, DisplayName: display.String}
		} else {
			r.Everyone = true
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteSessionShare 删一条本人创建的分享；不存在或不是本人的返回 false。
func (d *DB) DeleteSessionShare(ownerID, id string) (bool, error) {
	res, err := d.Exec(`DELETE FROM session_shares WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// OwnsTranscript 判断 userID 是否为该 transcript 行（内部行 id）的上传者。
// 分享必须是本人会话——不能用 GetTranscriptForUser（被授权人也能通过可见性检查）。
func (d *DB) OwnsTranscript(userID, transcriptRowID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM transcripts WHERE id = ? AND user_id = ? LIMIT 1`,
		transcriptRowID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// CountOwnedTranscriptsInFolder 数 userID 在该文件夹（cwd 精确匹配；空串 = 未归类）
// 上传的会话数。文件夹分享要求至少有一个，避免分享一个空目录。
func (d *DB) CountOwnedTranscriptsInFolder(userID, folder string) (int, error) {
	var n int
	var err error
	if folder == "" {
		err = d.QueryRow(`SELECT COUNT(*) FROM transcripts
			WHERE user_id = ? AND (cwd IS NULL OR cwd = '')`, userID).Scan(&n)
	} else {
		err = d.QueryRow(`SELECT COUNT(*) FROM transcripts
			WHERE user_id = ? AND cwd = ?`, userID, folder).Scan(&n)
	}
	return n, err
}

// ListUserDirectory 返回分享对象选择用的最小用户目录（id/username/displayName），
// 排除调用者自己，按用户名排序。
func (d *DB) ListUserDirectory(excludeID string) ([]task.UserRef, error) {
	rows, err := d.Query(`SELECT id, username, display_name FROM users
		WHERE id <> ? ORDER BY username`, excludeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.UserRef{}
	for rows.Next() {
		var u task.UserRef
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
