package db

// GrantRepoAccess 授予用户对 repo 的可见性（repo_acl）；重复授权幂等。
func (d *DB) GrantRepoAccess(userID, repoID string) error {
	_, err := d.Exec(`INSERT INTO repo_acl (user_id, repo_id) VALUES (?,?)
		ON CONFLICT DO NOTHING`, userID, repoID)
	return err
}

func (d *DB) RevokeRepoAccess(userID, repoID string) error {
	_, err := d.Exec(`DELETE FROM repo_acl WHERE user_id=? AND repo_id=?`, userID, repoID)
	return err
}

// TranscriptCanSeeSQL 是全系统唯一的可见性谓词（设计 §5.2）的 WHERE 片段，
// 作用于别名为 t 的 transcripts 表；占位符依次为 userID 三次（用 CanSeeArgs 展开）。
// 本人 || admin || repo_acl 命中。列表/详情/blob 关联校验共用，避免谓词漂移。
const TranscriptCanSeeSQL = `(t.user_id = ?
	OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin')
	OR EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = ? AND a.repo_id = t.repo_id))`

// CanSeeArgs 展开谓词占位符。
func CanSeeArgs(userID string) []any { return []any{userID, userID, userID} }

// CanSeeTranscript 判断 userID 能否看到行 ID 为 transcriptRowID 的 transcript。
func (d *DB) CanSeeTranscript(userID, transcriptRowID string) bool {
	var one int
	args := append([]any{transcriptRowID}, CanSeeArgs(userID)...)
	err := d.QueryRow(`SELECT 1 FROM transcripts t
		WHERE t.id = ? AND `+TranscriptCanSeeSQL+` LIMIT 1`, args...).Scan(&one)
	return err == nil
}
