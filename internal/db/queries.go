package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"lumen/internal/task"
)

// ErrBadCursor 表示 keyset 游标格式非法。
var ErrBadCursor = errors.New("db: bad cursor")

// TranscriptRow 是 transcripts 表的读模型（列表/详情共用）。
// UserID 同时用于服务端定位落盘 JSON（BlobDir/transcripts/<userID>/<rowID>.json），
// 仅内部使用，不序列化到 wire（避免向观看者暴露 owner 内部 ID）。
type TranscriptRow struct {
	ID                string         `json:"id"`
	RepoID            *string        `json:"repoId"`
	UserID            string         `json:"-"`
	TranscriptID      string         `json:"transcriptId"`
	Source            string         `json:"source"`
	Sha256            string         `json:"sha256"`
	Model             *string        `json:"model"`
	Cwd               *string        `json:"cwd"`
	BlendedTokens     int64          `json:"blendedTokens"`
	CostUSD           float64        `json:"costUsd"`
	MessageCount      int            `json:"messageCount"`
	ToolCount         int            `json:"toolCount"`
	UserMsgCount      int            `json:"userMsgCount"`
	FilesChanged      int            `json:"filesChanged"`
	LinesAdded        int64          `json:"linesAdded"`
	LinesRemoved      int64          `json:"linesRemoved"`
	InputTokens       int64          `json:"inputTokens"`
	CachedInputTokens int64          `json:"cachedInputTokens"`
	OutputTokens      int64          `json:"outputTokens"`
	ReasoningTokens   int64          `json:"reasoningTokens"`
	TotalTokens       int64          `json:"totalTokens"`
	CreatedAt         int64          `json:"createdAt"`
	UpdatedAt         int64          `json:"updatedAt"`
	Username          string         `json:"username"`        // owner 用户名（JOIN 填充）
	Tasks             []task.TaskRef `json:"tasks,omitempty"` // 仅 project 过滤的列表：在本项目里已挂到的任务（handleListTranscripts 填充）
}

const transcriptCols = `t.id, t.repo_id, t.user_id, t.transcript_id, t.source, t.sha256,
	t.model, t.cwd, t.blended_tokens, t.cost_usd, t.message_count, t.tool_count, t.user_msg_count,
	t.files_changed, t.lines_added, t.lines_removed, t.input_tokens, t.cached_input_tokens,
	t.output_tokens, t.reasoning_tokens, t.total_tokens, t.created_at, t.updated_at`

// scanTranscriptRowWithUser 按 transcriptCols + u.username 的列序扫描一行。
func scanTranscriptRowWithUser(sc func(...any) error) (*TranscriptRow, error) {
	tr := &TranscriptRow{}
	err := sc(&tr.ID, &tr.RepoID, &tr.UserID, &tr.TranscriptID, &tr.Source, &tr.Sha256,
		&tr.Model, &tr.Cwd, &tr.BlendedTokens, &tr.CostUSD, &tr.MessageCount, &tr.ToolCount,
		&tr.UserMsgCount, &tr.FilesChanged, &tr.LinesAdded, &tr.LinesRemoved,
		&tr.InputTokens, &tr.CachedInputTokens, &tr.OutputTokens, &tr.ReasoningTokens,
		&tr.TotalTokens, &tr.CreatedAt, &tr.UpdatedAt, &tr.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return tr, err
}

// TranscriptCursor 编码 keyset 游标："<created_at 毫秒>.<rowID>"（ID 为 hex，不含 "."）。
func TranscriptCursor(row *TranscriptRow) string {
	return fmt.Sprintf("%d.%s", row.CreatedAt, row.ID)
}

func decodeTranscriptCursor(cursor string) (ms int64, id string, err error) {
	a, b, ok := strings.Cut(cursor, ".")
	if !ok || b == "" {
		return 0, "", ErrBadCursor
	}
	ms, err = strconv.ParseInt(a, 10, 64)
	if err != nil || ms < 0 {
		return 0, "", ErrBadCursor
	}
	return ms, b, nil
}

// ListVisibleTranscripts 按 CanSee 谓词列出 transcripts，(created_at,id) DESC keyset 分页。
// repoID 非 nil 时按 repo 过滤；folder 非 nil 时按 cwd 过滤（空串 = 未归类，即 NULL 或 ”）；
// projectID 非 nil 时只列归属该项目的会话（projectFolderSQL：上传者把会话所在的目录关联到了
// 项目）；mine 为 true 时只列本人上传的；cursor 为上一页返回的 TranscriptCursor（空串 = 第一页）；
// limit<=0 视为 20。谓词与 CanSeeTranscript 同构（acl.go 片段）。
func (d *DB) ListVisibleTranscripts(userID string, repoID, folder, projectID *string, mine bool, cursor string, limit int) ([]TranscriptRow, error) {
	if limit <= 0 {
		limit = 20
	}
	q := `SELECT ` + transcriptCols + `, u.username
		FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE ` + TranscriptCanSeeSQL
	args := CanSeeArgs(userID)
	if mine {
		q += ` AND t.user_id = ?`
		args = append(args, userID)
	}
	if repoID != nil {
		q += ` AND t.repo_id = ?`
		args = append(args, *repoID)
	}
	if projectID != nil {
		q += ` AND ` + projectFolderSQL
		args = append(args, *projectID)
	}
	if folder != nil {
		if *folder == "" {
			q += ` AND (t.cwd IS NULL OR t.cwd = '')`
		} else {
			q += ` AND t.cwd = ?`
			args = append(args, *folder)
		}
	}
	if cursor != "" {
		ms, id, err := decodeTranscriptCursor(cursor)
		if err != nil {
			return nil, err
		}
		q += ` AND (t.created_at < ? OR (t.created_at = ? AND t.id < ?))`
		args = append(args, ms, ms, id)
	}
	q += ` ORDER BY t.created_at DESC, t.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TranscriptRow{}
	for rows.Next() {
		tr, err := scanTranscriptRowWithUser(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *tr)
	}
	return out, rows.Err()
}

// GetTranscriptForUser 按 CanSee 谓词取单条 transcript；不可见/不存在均返回 ErrNotFound。
func (d *DB) GetTranscriptForUser(userID, rowID string) (*TranscriptRow, error) {
	args := append([]any{rowID}, CanSeeArgs(userID)...)
	row := d.QueryRow(`SELECT `+transcriptCols+`, u.username
		FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE t.id = ? AND `+TranscriptCanSeeSQL+` LIMIT 1`, args...)
	return scanTranscriptRowWithUser(row.Scan)
}

// RepoRow 是 repos 表的读模型。
type RepoRow struct {
	ID           string `json:"id"`
	Repo         string `json:"repo"`
	LastActivity *int64 `json:"lastActivity"`
	CreatedAt    int64  `json:"createdAt"`
}

// ListVisibleRepos 列出存在至少一条可见 transcript 的仓库（谓词同 CanSeeTranscript）。
func (d *DB) ListVisibleRepos(userID string) ([]RepoRow, error) {
	rows, err := d.Query(`SELECT r.id, r.repo, r.last_activity, r.created_at
		FROM repos r
		WHERE EXISTS (SELECT 1 FROM transcripts t
			WHERE t.repo_id = r.id AND `+TranscriptCanSeeSQL+`)
		ORDER BY r.last_activity DESC, r.created_at DESC`, CanSeeArgs(userID)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RepoRow{}
	for rows.Next() {
		var rp RepoRow
		if err := rows.Scan(&rp.ID, &rp.Repo, &rp.LastActivity, &rp.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rp)
	}
	return out, rows.Err()
}
