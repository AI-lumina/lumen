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

// CanSeeTranscript 是全系统唯一的可见性谓词（设计 §5.2）：
// 本人 || admin || repo_acl 命中。
func (d *DB) CanSeeTranscript(userID, transcriptRowID string) bool {
	var one int
	err := d.QueryRow(`
		SELECT 1 FROM transcripts t
		JOIN users u ON u.id = ?
		WHERE t.id = ? AND (
			t.user_id = ? OR u.role = 'admin'
			OR EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = ? AND a.repo_id = t.repo_id)
		) LIMIT 1`, userID, transcriptRowID, userID, userID).Scan(&one)
	return err == nil
}
