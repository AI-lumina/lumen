package db

import (
	"database/sql"
	"errors"
	"time"

	"lumen/internal/task"
)

var (
	// ErrAttachmentLimit：单个任务的附件数量到顶了。
	ErrAttachmentLimit = errors.New("db: too many attachments")
	// ErrAttachmentTooLarge：加上这个文件会超过单个任务的附件总量。
	ErrAttachmentTooLarge = errors.New("db: attachments total too large")
)

type NewAttachment struct {
	TaskID, SHA256, Name, MediaType string
	Size                            int64
	UploaderID                      string
}

// AddAttachment 记一个附件：blobs 行按内容寻址幂等，附件行与事件在同一事务里。
// 任务不可写时返回 taskProjectForWrite 的哨兵；数量或总量超限返回 ErrAttachmentLimit /
// ErrAttachmentTooLarge。文件本身由调用方先落到 BlobDir/blobs/<sha>。
func (d *DB) AddAttachment(a NewAttachment) (*task.Attachment, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, a.UploaderID, a.TaskID)
	if err != nil {
		return nil, err
	}
	var count int
	var total int64
	if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM task_attachments WHERE task_id = ?`,
		a.TaskID).Scan(&count, &total); err != nil {
		return nil, err
	}
	if count >= task.MaxAttachments {
		return nil, ErrAttachmentLimit
	}
	if total+a.Size > task.MaxAttachmentTotal {
		return nil, ErrAttachmentTooLarge
	}
	if _, err := tx.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)
		ON CONFLICT(sha256) DO NOTHING`, a.SHA256, a.MediaType, a.Size, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO task_attachments (id, task_id, sha256, name, media_type, size, uploader_id, created_at)
		VALUES (?,?,?,?,?,?,?,?)`, id, a.TaskID, a.SHA256, a.Name, a.MediaType, a.Size, a.UploaderID, now); err != nil {
		return nil, err
	}
	// 任务附件同时进入项目资产索引：一个文件只有一份存储与一条任务附件记录，
	// 项目 Assets 视图通过 project_assets 聚合它。删除附件时由 FK 级联收起索引行。
	if _, err := tx.Exec(`INSERT INTO project_assets
		(id, project_id, task_id, attachment_id, kind, name, description, path, url,
		 media_type, size, sha256, created_by, created_at, updated_at)
		VALUES (?,?,?,?, 'file', ?, '', '', '', ?, ?, ?, ?, ?, ?)`,
		"asset-"+id, projectID, a.TaskID, id, a.Name, a.MediaType, a.Size, a.SHA256,
		a.UploaderID, now, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, &a.TaskID, a.UploaderID, "task_attachment",
		map[string]any{"attachment_id": id, "name": a.Name}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	uploader, err := d.GetUser(a.UploaderID)
	if err != nil {
		return nil, err
	}
	return &task.Attachment{ID: id, TaskID: a.TaskID, SHA256: a.SHA256, Name: a.Name, MediaType: a.MediaType,
		Size: a.Size, Uploader: userRef(uploader), CreatedAt: now}, nil
}

const attachmentCols = `a.id, a.task_id, a.sha256, a.name, a.media_type, a.size, a.uploader_id, u.username, u.display_name, a.created_at`

func scanAttachment(sc func(...any) error) (*task.Attachment, error) {
	att := &task.Attachment{}
	var uploaderID, username, displayName sql.NullString
	if err := sc(&att.ID, &att.TaskID, &att.SHA256, &att.Name, &att.MediaType, &att.Size,
		&uploaderID, &username, &displayName, &att.CreatedAt); err != nil {
		return nil, err
	}
	if uploaderID.Valid {
		att.Uploader = &task.UserRef{ID: uploaderID.String, Username: username.String, DisplayName: displayName.String}
	}
	return att, nil
}

// ListAttachments 列出任务的附件，新的在前。不带可见性判定——调用前 handler 已确认调用者能看见任务。
func (d *DB) ListAttachments(taskID string) ([]task.Attachment, error) {
	rows, err := d.Query(`SELECT `+attachmentCols+` FROM task_attachments a
		LEFT JOIN users u ON u.id = a.uploader_id
		WHERE a.task_id = ? ORDER BY a.created_at DESC, a.id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Attachment{}
	for rows.Next() {
		att, err := scanAttachment(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *att)
	}
	return out, rows.Err()
}

// GetAttachmentForUser 按 TaskCanSeeSQL 取一个附件；回收站里的任务视同没有。
func (d *DB) GetAttachmentForUser(userID, attachmentID string) (*task.Attachment, error) {
	args := append([]any{attachmentID}, TaskCanSeeArgs(userID)...)
	att, err := scanAttachment(d.QueryRow(`SELECT `+attachmentCols+` FROM task_attachments a
		JOIN tasks k ON k.id = a.task_id
		LEFT JOIN users u ON u.id = a.uploader_id
		WHERE a.id = ? AND k.deleted_at IS NULL AND `+TaskCanSeeSQL, args...).Scan)
	if err != nil && err.Error() == sql.ErrNoRows.Error() {
		return nil, ErrNotFound
	}
	return att, err
}

// DeleteAttachmentForUser 删一个附件：上传者，或对该任务有管理权的人。
// 只删关联行，blob 文件保留——与 transcript blob 的现状一致，不做回收。
func (d *DB) DeleteAttachmentForUser(userID, attachmentID string) error {
	args := append([]any{attachmentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`DELETE FROM task_attachments WHERE id = ? AND (uploader_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_attachments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
