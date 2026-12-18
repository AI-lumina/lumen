package db

import (
	"database/sql"
	"sort"
)

// TranscriptScopeFilter 是会话列表、文件夹分组与概览统计共用的多维视角过滤条件。
type TranscriptScopeFilter struct {
	Scope         string  // "" | "all" | "mine" | "shared"
	DepartmentID  *string // 具体部门 ID（含全部子孙）或 UnassignedDepartmentSentinel
	OwnerUserID   *string // 精确按某成员 user_id 过滤
	OwnerDeviceID *string // 精确按某台未绑定设备 device_id 过滤（user_id IS NULL）
	ProjectID     *string // 按归属协作项目过滤
}

// AppendSQL 把视角条件拼接为 AND 片段（作用于别名为 t 的 transcripts 表）。
func (f TranscriptScopeFilter) AppendSQL(viewerUserID string) (string, []any) {
	var q string
	var args []any

	switch f.Scope {
	case "mine":
		q += ` AND t.user_id = ?`
		args = append(args, viewerUserID)
	case "shared":
		q += ` AND (t.user_id IS NULL OR t.user_id <> ?)`
		args = append(args, viewerUserID)
	}

	if f.OwnerUserID != nil && *f.OwnerUserID != "" {
		q += ` AND t.user_id = ?`
		args = append(args, *f.OwnerUserID)
	}

	if f.OwnerDeviceID != nil && *f.OwnerDeviceID != "" {
		q += ` AND t.user_id IS NULL AND t.device_id = ?`
		args = append(args, *f.OwnerDeviceID)
	}

	if f.ProjectID != nil && *f.ProjectID != "" {
		q += ` AND ` + projectFolderSQL
		args = append(args, *f.ProjectID)
	}

	if f.DepartmentID != nil && *f.DepartmentID != "" {
		if *f.DepartmentID == UnassignedDepartmentSentinel {
			q += ` AND ((t.user_id IS NOT NULL AND EXISTS (SELECT 1 FROM users tu WHERE tu.id = t.user_id AND tu.department_id IS NULL))
				OR (t.user_id IS NULL AND (t.device_id IS NULL OR EXISTS (SELECT 1 FROM devices td WHERE td.id = t.device_id AND td.department_id IS NULL))))`
		} else {
			q += ` AND EXISTS (
				WITH RECURSIVE sub_depts(id) AS (
					SELECT id FROM departments WHERE id = ?
					UNION ALL
					SELECT c.id FROM departments c JOIN sub_depts s ON c.parent_id = s.id
				)
				SELECT 1 FROM sub_depts sd
				WHERE (t.user_id IS NOT NULL AND EXISTS (SELECT 1 FROM users tu WHERE tu.id = t.user_id AND tu.department_id = sd.id))
					OR (t.user_id IS NULL AND t.device_id IS NOT NULL AND EXISTS (SELECT 1 FROM devices td WHERE td.id = t.device_id AND td.department_id = sd.id))
			)`
			args = append(args, *f.DepartmentID)
		}
	}

	return q, args
}

// ListVisibleFoldersScoped 按可见性与视角条件列出工作目录分组。
func (d *DB) ListVisibleFoldersScoped(userID string, filter TranscriptScopeFilter) ([]FolderGroup, error) {
	// SELECT 里的 Mine 占位符排在 WHERE 之前，参数顺序必须先 userID 再 CanSeeArgs 再 scope args。
	args := append([]any{userID}, CanSeeArgs(userID)...)
	extraSQL, extraArgs := filter.AppendSQL(userID)
	args = append(args, extraArgs...)

	rows, err := d.Query(`SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
		SUM(CASE WHEN t.user_id = ? THEN 1 ELSE 0 END),
		COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
		FROM transcripts t
		WHERE `+TranscriptCanSeeSQL+extraSQL+`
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

// ListVisibleTranscriptsScoped 按可见性与多维视角条件分页列出 transcripts。
func (d *DB) ListVisibleTranscriptsScoped(userID string, repoID, folder *string, filter TranscriptScopeFilter, cursor string, limit int) ([]TranscriptRow, error) {
	if limit <= 0 {
		limit = 20
	}
	q := `SELECT ` + transcriptCols + `, u.username, d.name
		FROM transcripts t
		LEFT JOIN users u ON u.id = t.user_id
		LEFT JOIN devices d ON d.id = t.device_id
		WHERE ` + TranscriptCanSeeSQL
	args := CanSeeArgs(userID)

	extraSQL, extraArgs := filter.AppendSQL(userID)
	q += extraSQL
	args = append(args, extraArgs...)

	if repoID != nil {
		q += ` AND t.repo_id = ?`
		args = append(args, *repoID)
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

// ---- GET /api/transcripts/scopes 读模型 ----

type ScopeDepartment struct {
	ID             string  `json:"id"`
	ParentID       *string `json:"parentId"`
	Name           string  `json:"name"`
	Path           string  `json:"path"`
	Depth          int     `json:"depth"`
	Sessions       int     `json:"sessions"`       // 含所有子部门汇总的可见会话数
	Members        int     `json:"members"`        // 含子部门可见活跃成员数
	UnboundDevices int     `json:"unboundDevices"` // 含子部门可见未绑定设备数
}

type ScopeUser struct {
	ID             string  `json:"id"`
	Username       string  `json:"username"`
	DisplayName    string  `json:"displayName"`
	DepartmentID   *string `json:"departmentId,omitempty"`
	DepartmentPath string  `json:"departmentPath,omitempty"`
	Sessions       int     `json:"sessions"`
	LastActivity   int64   `json:"lastActivity"`
}

type ScopeDevice struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Platform       string  `json:"platform"`
	DepartmentID   *string `json:"departmentId,omitempty"`
	DepartmentPath string  `json:"departmentPath,omitempty"`
	Sessions       int     `json:"sessions"`
	LastActivity   int64   `json:"lastActivity"`
}

type ScopeProject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Sessions int    `json:"sessions"`
}

type TranscriptScopes struct {
	MineSessions         int               `json:"mineSessions"`
	SharedSessions       int               `json:"sharedSessions"`
	TotalSessions        int               `json:"totalSessions"`
	UnassignedSessions   int               `json:"unassignedSessions"`
	ManagedDepartmentIDs []string          `json:"managedDepartmentIds"`
	Departments          []ScopeDepartment `json:"departments"`
	Users                []ScopeUser       `json:"users"`
	UnboundDevices       []ScopeDevice     `json:"unboundDevices"`
	Projects             []ScopeProject    `json:"projects"`
}

// ListTranscriptScopes 返回当前用户可见会话的归属维度汇总，供会话工作台视角切换器秒搜与下钻。
func (d *DB) ListTranscriptScopes(userID string) (*TranscriptScopes, error) {
	out := &TranscriptScopes{
		ManagedDepartmentIDs: []string{},
		Departments:          []ScopeDepartment{},
		Users:                []ScopeUser{},
		UnboundDevices:       []ScopeDevice{},
		Projects:             []ScopeProject{},
	}

	managed, err := d.ManagedDepartmentIDs(userID)
	if err != nil {
		return nil, err
	}
	out.ManagedDepartmentIDs = managed

	deptNodes, err := d.ListDepartments()
	if err != nil {
		return nil, err
	}
	deptPaths := make(map[string]string, len(deptNodes))
	for _, n := range deptNodes {
		deptPaths[n.ID] = n.Path
	}

	// 1. 可见成员会话汇总
	uRows, err := d.Query(`SELECT u.id, u.username, u.display_name, u.department_id,
		COUNT(*), COALESCE(MAX(t.updated_at), 0)
		FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE t.user_id IS NOT NULL AND `+TranscriptCanSeeSQL+`
		GROUP BY u.id
		ORDER BY MAX(t.updated_at) DESC, u.username ASC`, CanSeeArgs(userID)...)
	if err != nil {
		return nil, err
	}
	defer uRows.Close()

	directDeptSessions := make(map[string]int)
	directDeptMembers := make(map[string]int)
	directDeptDevices := make(map[string]int)

	for uRows.Next() {
		var u ScopeUser
		var deptID sql.NullString
		if err := uRows.Scan(&u.ID, &u.Username, &u.DisplayName, &deptID, &u.Sessions, &u.LastActivity); err != nil {
			return nil, err
		}
		if deptID.Valid && deptID.String != "" {
			v := deptID.String
			u.DepartmentID = &v
			u.DepartmentPath = deptPaths[v]
			directDeptSessions[v] += u.Sessions
			directDeptMembers[v]++
		} else {
			out.UnassignedSessions += u.Sessions
		}
		out.TotalSessions += u.Sessions
		if u.ID == userID {
			out.MineSessions += u.Sessions
		} else {
			out.SharedSessions += u.Sessions
		}
		out.Users = append(out.Users, u)
	}
	if err := uRows.Err(); err != nil {
		return nil, err
	}

	// 2. 可见未绑定设备会话汇总
	dRows, err := d.Query(`SELECT COALESCE(d.id, ''), COALESCE(d.name, '未知设备'), COALESCE(d.platform, ''),
		d.department_id, COUNT(*), COALESCE(MAX(t.updated_at), 0)
		FROM transcripts t
		LEFT JOIN devices d ON d.id = t.device_id
		WHERE t.user_id IS NULL AND `+TranscriptCanSeeSQL+`
		GROUP BY COALESCE(t.device_id, '')
		ORDER BY MAX(t.updated_at) DESC`, CanSeeArgs(userID)...)
	if err != nil {
		return nil, err
	}
	defer dRows.Close()

	for dRows.Next() {
		var dev ScopeDevice
		var deptID sql.NullString
		if err := dRows.Scan(&dev.ID, &dev.Name, &dev.Platform, &deptID, &dev.Sessions, &dev.LastActivity); err != nil {
			return nil, err
		}
		if deptID.Valid && deptID.String != "" {
			v := deptID.String
			dev.DepartmentID = &v
			dev.DepartmentPath = deptPaths[v]
			directDeptSessions[v] += dev.Sessions
			directDeptDevices[v]++
		} else {
			out.UnassignedSessions += dev.Sessions
		}
		out.TotalSessions += dev.Sessions
		out.SharedSessions += dev.Sessions
		if dev.ID != "" {
			out.UnboundDevices = append(out.UnboundDevices, dev)
		}
	}
	if err := dRows.Err(); err != nil {
		return nil, err
	}

	// 3. 按部门树自底向上汇总可见会话数/成员数/未绑定设备数
	if len(deptNodes) > 0 {
		children := make(map[string][]int)
		nodeIdx := make(map[string]int, len(deptNodes))
		for i, n := range deptNodes {
			nodeIdx[n.ID] = i
		}
		var rootIndices []int
		for i, n := range deptNodes {
			if n.ParentID == nil {
				rootIndices = append(rootIndices, i)
			} else if _, ok := nodeIdx[*n.ParentID]; ok {
				children[*n.ParentID] = append(children[*n.ParentID], i)
			} else {
				rootIndices = append(rootIndices, i)
			}
		}

		aggSessions := make([]int, len(deptNodes))
		aggMembers := make([]int, len(deptNodes))
		aggDevices := make([]int, len(deptNodes))
		var agg func(idx int) (int, int, int)
		agg = func(idx int) (int, int, int) {
			id := deptNodes[idx].ID
			s := directDeptSessions[id]
			m := directDeptMembers[id]
			dv := directDeptDevices[id]
			for _, ci := range children[id] {
				cs, cm, cd := agg(ci)
				s += cs
				m += cm
				dv += cd
			}
			aggSessions[idx] = s
			aggMembers[idx] = m
			aggDevices[idx] = dv
			return s, m, dv
		}
		for _, ri := range rootIndices {
			agg(ri)
		}

		// 管理员或负责人可见空部门结构以便浏览，非空部门全部保留。
		var role string
		_ = d.QueryRow(`SELECT role FROM users WHERE id = ?`, userID).Scan(&role)
		isAdmin := role == "admin"
		managedSet := make(map[string]struct{}, len(managed))
		for _, id := range managed {
			managedSet[id] = struct{}{}
		}
		for i, n := range deptNodes {
			_, isManaged := managedSet[n.ID]
			if !isAdmin && !isManaged && aggSessions[i] == 0 {
				continue
			}
			out.Departments = append(out.Departments, ScopeDepartment{
				ID:             n.ID,
				ParentID:       n.ParentID,
				Name:           n.Name,
				Path:           n.Path,
				Depth:          n.Depth,
				Sessions:       aggSessions[i],
				Members:        aggMembers[i],
				UnboundDevices: aggDevices[i],
			})
		}
	}

	// 4. 可见协作项目汇总
	pArgs := append(CanSeeArgs(userID), ProjectCanSeeArgs(userID)...)
	pRows, err := d.Query(`SELECT p.id, p.name, COUNT(t.id)
		FROM projects p
		LEFT JOIN project_folders pf ON pf.project_id = p.id
		LEFT JOIN transcripts t ON t.user_id = pf.user_id AND COALESCE(t.cwd, '') = pf.folder AND `+TranscriptCanSeeSQL+`
		WHERE p.archived_at IS NULL AND `+ProjectCanSeeSQL+`
		GROUP BY p.id
		ORDER BY COUNT(t.id) DESC, p.updated_at DESC`, pArgs...)
	if err != nil {
		return nil, err
	}
	defer pRows.Close()
	for pRows.Next() {
		var p ScopeProject
		if err := pRows.Scan(&p.ID, &p.Name, &p.Sessions); err != nil {
			return nil, err
		}
		out.Projects = append(out.Projects, p)
	}
	if err := pRows.Err(); err != nil {
		return nil, err
	}
	// 稳定排序项目：会话数倒序，名称升序
	sort.SliceStable(out.Projects, func(i, j int) bool {
		if out.Projects[i].Sessions != out.Projects[j].Sessions {
			return out.Projects[i].Sessions > out.Projects[j].Sessions
		}
		return out.Projects[i].Name < out.Projects[j].Name
	})

	return out, nil
}
