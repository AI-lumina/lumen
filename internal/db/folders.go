package db

// FolderGroup 是会话按工作目录归类的读模型（会话页左侧项目栏）。
// Key 是过滤值（v1 与 Path 相同；未归类为空串），Sessions/Tokens 为全时间聚合，
// LastActivity 为该目录最近一条会话的 updated_at。
type FolderGroup struct {
	Key          string `json:"key"`
	Path         string `json:"path"`
	Sessions     int64  `json:"sessions"`
	Tokens       int64  `json:"tokens"`
	LastActivity int64  `json:"lastActivity"`
}

// ListVisibleFolders 按 CanSee 谓词把可见会话按 cwd 分组，按最后活动倒序。
// NULL 与 ” 合并进「未归类」（Path/Key 均为空串）；分组表达式必须和过滤
// 条件一致，否则未归类会裂成两组。
func (d *DB) ListVisibleFolders(userID string) ([]FolderGroup, error) {
	rows, err := d.Query(`SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
		COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
		FROM transcripts t
		WHERE `+TranscriptCanSeeSQL+`
		GROUP BY COALESCE(t.cwd,'')
		ORDER BY MAX(t.updated_at) DESC, folder ASC`, CanSeeArgs(userID)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderGroup{}
	for rows.Next() {
		var f FolderGroup
		if err := rows.Scan(&f.Path, &f.Sessions, &f.Tokens, &f.LastActivity); err != nil {
			return nil, err
		}
		f.Key = f.Path
		out = append(out, f)
	}
	return out, rows.Err()
}
