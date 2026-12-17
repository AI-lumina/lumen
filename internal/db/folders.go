package db

// FolderGroup 是会话按工作目录归类的读模型（会话页左侧项目栏）。
// Key 是过滤值（v1 与 Path 相同；未归类为空串），Sessions/Tokens 为全时间聚合，
// Mine 是其中当前用户上传的会话数（会话页据此只在「有我的会话」的文件夹显示分享入口），
// LastActivity 为该目录最近一条会话的 updated_at。
type FolderGroup struct {
	Key          string `json:"key"`
	Path         string `json:"path"`
	Sessions     int64  `json:"sessions"`
	Mine         int64  `json:"mine"`
	Tokens       int64  `json:"tokens"`
	LastActivity int64  `json:"lastActivity"`
}

// ListVisibleFolders 按 CanSee 谓词把可见会话按 cwd 分组，按最后活动倒序。
// NULL 与 ” 合并进「未归类」（Path/Key 均为空串）；分组表达式必须和过滤
// 条件一致，否则未归类会裂成两组。
func (d *DB) ListVisibleFolders(userID string) ([]FolderGroup, error) {
	// SELECT 里的 Mine 占位符排在 WHERE 之前，参数顺序必须先 userID 再 CanSeeArgs。
	args := append([]any{userID}, CanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
		SUM(CASE WHEN t.user_id = ? THEN 1 ELSE 0 END),
		COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
		FROM transcripts t
		WHERE `+TranscriptCanSeeSQL+`
		GROUP BY COALESCE(t.cwd,'')
		ORDER BY MAX(t.updated_at) DESC, folder ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderGroup{}
	for rows.Next() {
		var f FolderGroup
		if err := rows.Scan(&f.Path, &f.Sessions, &f.Mine, &f.Tokens, &f.LastActivity); err != nil {
			return nil, err
		}
		f.Key = f.Path
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListDeviceFolders 设备态按工作目录分组列出本设备未归属会话（t.device_id = ? AND t.user_id IS NULL），
// Mine 恒为 0。
func (d *DB) ListDeviceFolders(deviceID string) ([]FolderGroup, error) {
	rows, err := d.Query(`SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
		COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
		FROM transcripts t
		WHERE t.device_id = ? AND t.user_id IS NULL
		GROUP BY COALESCE(t.cwd,'')
		ORDER BY MAX(t.updated_at) DESC, folder ASC`, deviceID)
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
