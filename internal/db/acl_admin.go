package db

// Grant 是 repo_acl 的一行授权（user ↔ repo 可见性）。
type Grant struct {
	UserID string
	RepoID string
}

// ListAllACL 返回全量矩阵（admin UI 用）。
func (d *DB) ListAllACL() ([]Grant, error) {
	rows, err := d.Query(`SELECT user_id, repo_id FROM repo_acl`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.UserID, &g.RepoID); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// SyncACL 全量矩阵替换：事务内 DELETE 全部 + 批量 INSERT（外键校验依赖 schema，
// 未知 user/repo 会以 FK 约束错误浮出）。重复的相同授权对去重后入库，避免主键冲突。
func (d *DB) SyncACL(grants []Grant) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM repo_acl`); err != nil {
		return err
	}
	seen := map[Grant]bool{}
	for _, g := range grants {
		if seen[g] {
			continue
		}
		seen[g] = true
		if _, err := tx.Exec(`INSERT INTO repo_acl (user_id, repo_id) VALUES (?,?)`, g.UserID, g.RepoID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
