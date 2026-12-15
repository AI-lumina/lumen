package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"lumen/internal/task"
)

var (
	// ErrLastProjectAdmin：要移除或降级的是最后一名项目管理员。
	ErrLastProjectAdmin = errors.New("db: last project admin")
	// ErrProjectHasTasks：还有任务的项目不能删除，只能归档。
	ErrProjectHasTasks = errors.New("db: project has tasks")
)

// ---- 项目 ----

const projectCols = `p.id, p.name, p.description, p.goal, p.link_consent, p.archived_at, p.created_at, p.updated_at`

type CreateProjectParams struct {
	Name, Description, Goal, CreatedBy string
}

// CreateProject 建项目，创建者成为项目管理员；两步在同一事务里。
func (d *DB) CreateProject(p CreateProjectParams) (*task.Project, error) {
	id := NewID()
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO projects (id, name, description, goal, link_consent, created_by, created_at, updated_at)
		VALUES (?,?,?,?,0,?,?,?)`, id, p.Name, p.Description, p.Goal, p.CreatedBy, now, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'admin',?)`,
		id, p.CreatedBy, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetProjectForUser(p.CreatedBy, id)
}

// CheckProjectAccess 轻量校验调用者对项目的可见性、有效角色与归档状态（单条 SQL），
// 供写接口权限校验替代全量 GetProjectForUser（避免 7+ 条含目录会话统计与 ACL 笛卡尔积的重查询）。
func (d *DB) CheckProjectAccess(userID, projectID string) (role string, archived bool, err error) {
	var arch sql.NullInt64
	var memberRole, userRole sql.NullString
	args := append([]any{userID, userID, projectID}, ProjectCanSeeArgs(userID)...)
	err = d.QueryRow(`SELECT p.archived_at, m.role, u.role
		FROM projects p
		LEFT JOIN project_members m ON m.project_id = p.id AND m.user_id = ?
		LEFT JOIN users u ON u.id = ?
		WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&arch, &memberRole, &userRole)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	if userRole.String == "admin" || memberRole.String == "admin" {
		role = "admin"
	} else if memberRole.Valid {
		role = memberRole.String
	}
	return role, arch.Valid, nil
}

// GetProjectForUser 按 ProjectCanSeeSQL 取项目；不可见与不存在均返回 ErrNotFound。
// 成员、仓库、状态计数总是带；acl_gaps 只给项目管理员与站点 admin。
func (d *DB) GetProjectForUser(userID, projectID string) (*task.Project, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var pr task.Project
	var archived sql.NullInt64
	err := d.QueryRow(`SELECT `+projectCols+` FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).
		Scan(&pr.ID, &pr.Name, &pr.Description, &pr.Goal, &pr.LinkConsent, &archived, &pr.CreatedAt, &pr.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if archived.Valid {
		pr.ArchivedAt = &archived.Int64
	}
	if pr.Role, _, err = d.ProjectRole(userID, projectID); err != nil {
		return nil, err
	}
	if pr.Members, err = d.listMembers(projectID); err != nil {
		return nil, err
	}
	if pr.Repos, err = d.listProjectRepos(projectID); err != nil {
		return nil, err
	}
	if pr.Folders, err = d.listProjectFolders(projectID); err != nil {
		return nil, err
	}
	if pr.Counts, err = d.taskCounts(projectID); err != nil {
		return nil, err
	}
	if pr.Role == "admin" {
		if pr.ACLGaps, err = d.listACLGaps(projectID); err != nil {
			return nil, err
		}
	}
	return &pr, nil
}

func (d *DB) listMembers(projectID string) ([]task.Member, error) {
	rows, err := d.Query(`SELECT u.id, u.username, u.display_name, m.role, m.created_at
		FROM project_members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = ? ORDER BY m.created_at, u.username`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Member{}
	for rows.Next() {
		var m task.Member
		if err := rows.Scan(&m.ID, &m.Username, &m.DisplayName, &m.Role, &m.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *DB) listProjectRepos(projectID string) ([]task.RepoRef, error) {
	rows, err := d.Query(`SELECT r.id, r.repo FROM project_repos pr JOIN repos r ON r.id = pr.repo_id
		WHERE pr.project_id = ? ORDER BY r.repo`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.RepoRef{}
	for rows.Next() {
		var r task.RepoRef
		if err := rows.Scan(&r.ID, &r.Repo); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// taskCounts 返回四个流转状态各有多少个未删除的任务。零也占位，前端直接取下标。
func (d *DB) taskCounts(projectID string) (map[task.Status]int, error) {
	counts := map[task.Status]int{task.StatusTodo: 0, task.StatusDoing: 0, task.StatusPaused: 0, task.StatusDone: 0}
	rows, err := d.Query(`SELECT status, COUNT(*) FROM tasks
		WHERE project_id = ? AND deleted_at IS NULL GROUP BY status`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		counts[task.Status(status)] = n
	}
	return counts, rows.Err()
}

// listACLGaps 列出每个成员 × 每个项目仓库有没有仓库 ACL（站点 admin 恒为有）。
// D12 默认下，没有 ACL 的成员看不到关联会话的内容——项目管理员得看见这个缺口（协作设计 §7.6）。
// 这是对事实的查询，不是授权判定：真正的判定永远在 TranscriptCanSeeSQL 里。
func (d *DB) listACLGaps(projectID string) ([]task.ACLGap, error) {
	rows, err := d.Query(`SELECT u.id, u.username, r.repo,
		EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = u.id AND a.repo_id = r.id) OR u.role = 'admin'
		FROM project_members m
		JOIN users u ON u.id = m.user_id
		JOIN project_repos pr ON pr.project_id = m.project_id
		JOIN repos r ON r.id = pr.repo_id
		WHERE m.project_id = ? ORDER BY u.username, r.repo`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.ACLGap{}
	for rows.Next() {
		var g task.ACLGap
		if err := rows.Scan(&g.UserID, &g.Username, &g.Repo, &g.HasACL); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ListProjectsForUser 列出我可见的项目（我参加的，加上站点 admin 能看的全部），带四个状态的计数。
// 已归档的排在后面。
func (d *DB) ListProjectsForUser(userID string) ([]task.ProjectSummary, error) {
	args := append([]any{userID, userID}, ProjectCanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT p.id, p.name, p.description, COALESCE(m.role, ''), u.role, p.archived_at, p.updated_at,
		COALESCE(c.todo, 0), COALESCE(c.doing, 0), COALESCE(c.paused, 0), COALESCE(c.done, 0)
		FROM projects p
		LEFT JOIN project_members m ON m.project_id = p.id AND m.user_id = ?
		LEFT JOIN users u ON u.id = ?
		LEFT JOIN (
			SELECT project_id,
				SUM(CASE WHEN status = 'todo' THEN 1 ELSE 0 END) AS todo,
				SUM(CASE WHEN status = 'doing' THEN 1 ELSE 0 END) AS doing,
				SUM(CASE WHEN status = 'paused' THEN 1 ELSE 0 END) AS paused,
				SUM(CASE WHEN status = 'done' THEN 1 ELSE 0 END) AS done
			FROM tasks WHERE deleted_at IS NULL GROUP BY project_id
		) c ON c.project_id = p.id
		WHERE `+ProjectCanSeeSQL+`
		ORDER BY p.archived_at IS NOT NULL, p.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.ProjectSummary{}
	for rows.Next() {
		var p task.ProjectSummary
		var role, siteRole sql.NullString
		var todo, doing, paused, done int
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &role, &siteRole, &p.ArchivedAt, &p.UpdatedAt,
			&todo, &doing, &paused, &done); err != nil {
			return nil, err
		}
		p.Role = role.String
		if p.Role == "" && siteRole.String == "admin" {
			p.Role = "site_admin" // 站点 admin 不是成员也看得到全部项目（D22）
		}
		p.Counts = map[task.Status]int{task.StatusTodo: todo, task.StatusDoing: doing,
			task.StatusPaused: paused, task.StatusDone: done}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateProjectFields 改项目的基本字段与「关联即同意」开关，返回改动过的字段名（nil 表示没有字段要改）。
// 调用前 handler 已确认调用者是项目管理员且项目未归档。
func (d *DB) UpdateProjectFields(projectID string, p task.ProjectUpdate, actorID string) ([]string, error) {
	set := "updated_at = ?"
	args := []any{time.Now().UnixMilli()}
	var fields []string
	add := func(col string, v any, field string) {
		set += ", " + col + " = ?"
		args = append(args, v)
		fields = append(fields, field)
	}
	if p.Name != nil {
		add("name", *p.Name, "name")
	}
	if p.Description != nil {
		add("description", *p.Description, "description")
	}
	if p.Goal != nil {
		add("goal", *p.Goal, "goal")
	}
	if p.LinkConsent != nil {
		add("link_consent", *p.LinkConsent, "linkConsent")
	}
	if len(fields) == 0 {
		return nil, nil
	}
	args = append(args, projectID)
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE projects SET `+set+` WHERE id = ?`, args...); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, nil, actorID, "project_updated", map[string]any{"fields": fields}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fields, nil
}

// ---- 成员 ----

// SetProjectMember 加成员；已是成员时改角色，角色没变则什么都不做。
// 把最后一名项目管理员降为成员时返回 ErrLastProjectAdmin。
func (d *DB) SetProjectMember(projectID, userID, role, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old sql.NullString
	err = tx.QueryRow(`SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old.Valid && old.String == role {
		return tx.Rollback()
	}
	if old.Valid && old.String == "admin" && role != "admin" {
		if err := guardLastProjectAdmin(tx, projectID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,?,?)
		ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`,
		projectID, userID, role, time.Now().UnixMilli()); err != nil {
		return err
	}
	kind := "project_member_added"
	if old.Valid {
		kind = "project_role_changed"
	}
	if err := insertEvent(tx, projectID, nil, actorID, kind, map[string]any{"user_id": userID, "role": role}); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveProjectMember 移除成员。不是成员返回 ErrNotFound；
// 移掉的是最后一名项目管理员返回 ErrLastProjectAdmin。
func (d *DB) RemoveProjectMember(projectID, userID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role sql.NullString
	err = tx.QueryRow(`SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role.String == "admin" {
		if err := guardLastProjectAdmin(tx, projectID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, actorID, "project_member_removed", map[string]any{"user_id": userID}); err != nil {
		return err
	}
	return tx.Commit()
}

// guardLastProjectAdmin 在事务里数项目管理员，只剩一名时返回 ErrLastProjectAdmin。
// 站点 admin 不受此限——那是项目之外的兜底。
func guardLastProjectAdmin(tx *sql.Tx, projectID string) error {
	var admins int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND role = 'admin'`,
		projectID).Scan(&admins); err != nil {
		return err
	}
	if admins <= 1 {
		return ErrLastProjectAdmin
	}
	return nil
}

// ---- 仓库 ----

// EnsureRepo 保证 repos 里有 repo 这一行，返回它的 id；已存在时不改动 last_activity。
// 今天的 repos 行只在 ingest 时由 upsertRepo 创建；项目先于会话存在时这一行还没有。
func (d *DB) EnsureRepo(repo string) (string, error) {
	if _, err := d.Exec(`INSERT INTO repos (id, repo, created_at) VALUES (?,?,?) ON CONFLICT(repo) DO NOTHING`,
		NewID(), repo, time.Now().UnixMilli()); err != nil {
		return "", err
	}
	var id string
	err := d.QueryRow(`SELECT id FROM repos WHERE repo = ?`, repo).Scan(&id)
	return id, err
}

// ProjectHasMember 判断用户是不是项目成员（不含只凭站点 admin 身份的人）。
func (d *DB) ProjectHasMember(projectID, userID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ProjectHasRepo 判断仓库是不是挂在项目上。
func (d *DB) ProjectHasRepo(projectID, repoID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM project_repos WHERE project_id = ? AND repo_id = ?`, projectID, repoID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddProjectRepo 把仓库挂到项目上；已经挂过则什么都不做。
func (d *DB) AddProjectRepo(projectID, repoID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO project_repos (project_id, repo_id) VALUES (?,?) ON CONFLICT DO NOTHING`, projectID, repoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertRepoEvent(tx, projectID, repoID, actorID, "project_repo_added"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveProjectRepo 把仓库从项目上摘掉；没挂过返回 ErrNotFound。任务上已填的仓库不受影响。
func (d *DB) RemoveProjectRepo(projectID, repoID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM project_repos WHERE project_id = ? AND repo_id = ?`, projectID, repoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := insertRepoEvent(tx, projectID, repoID, actorID, "project_repo_removed"); err != nil {
		return err
	}
	return tx.Commit()
}

func insertRepoEvent(tx *sql.Tx, projectID, repoID, actorID, kind string) error {
	var repo string
	if err := tx.QueryRow(`SELECT repo FROM repos WHERE id = ?`, repoID).Scan(&repo); err != nil {
		return err
	}
	return insertEvent(tx, projectID, nil, actorID, kind, map[string]any{"repo": repo})
}

// ---- 归档与删除 ----

// ArchiveProject 归档项目：之后只读。
func (d *DB) ArchiveProject(projectID, actorID string) error {
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE projects SET archived_at = ?, updated_at = ? WHERE id = ? AND archived_at IS NULL`,
		now, now, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertEvent(tx, projectID, nil, actorID, "project_updated",
			map[string]any{"fields": []string{"archivedAt"}}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteProject 删除没有任何任务的项目。调用前 handler 已确认项目可见、调用者是项目管理员。
// 还有任务（含回收站里的）时返回 ErrProjectHasTasks——有历史的项目只能归档。
func (d *DB) DeleteProject(projectID string) error {
	res, err := d.Exec(`DELETE FROM projects WHERE id = ? AND NOT EXISTS (SELECT 1 FROM tasks WHERE project_id = ?)`,
		projectID, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProjectHasTasks
	}
	return nil
}

// ---- 事件 ----

// insertEvent 在事务里写一行事件。taskID 为 nil 表示项目级事件；data 为 nil 时存 "{}"。
// 每次变更恰好写一行：动态只读 project_events 这一张表，评论事件只存评论的 id，不复制正文。
func insertEvent(tx *sql.Tx, projectID string, taskID *string, actorID, kind string, data any) error {
	raw := []byte("{}")
	var err error
	if data != nil {
		if raw, err = json.Marshal(data); err != nil {
			return err
		}
	}
	var actor any
	if actorID != "" {
		actor = actorID
	}
	_, err = tx.Exec(`INSERT INTO project_events (id, project_id, task_id, actor_id, kind, data, created_at)
		VALUES (?,?,?,?,?,?,?)`, NewID(), projectID, taskID, actor, kind, string(raw), time.Now().UnixMilli())
	return err
}

// EventQuery 是动态列表的查询条件。
type EventQuery struct {
	UserID    string
	ProjectID string // 空 = 我可见的全部项目
	TaskID    string // 非 nil 的 TaskID 优先于 Scope
	Scope     string // "all"（缺省）或 "me"：我负责的或我创建的任务上的事件
	Cursor    string
	Limit     int
}

const eventCols = `e.id, e.project_id, e.task_id, k.title, e.actor_id, u.username, u.display_name, e.kind, e.data, e.created_at, e.rowid`

// ListEvents 按项目谓词列出调用者可见的事件，(created_at,rowid) DESC keyset 分页，最新在前。
// 决胜键用 rowid 而不是 id：id 是随机 hex，同一毫秒内的一批事件（单事务常一次写多条）
// 顺序会抖；rowid 单调递增， tie 时保持插入顺序，界面与分页都稳定。
func (d *DB) ListEvents(q EventQuery) ([]task.Event, string, error) {
	if q.Limit <= 0 {
		q.Limit = 30
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	where := `EXISTS (SELECT 1 FROM projects p WHERE p.id = e.project_id AND ` + ProjectCanSeeSQL + `)`
	args := ProjectCanSeeArgs(q.UserID)
	if q.ProjectID != "" {
		where += ` AND e.project_id = ?`
		args = append(args, q.ProjectID)
	}
	if q.TaskID != "" {
		where += ` AND e.task_id = ?`
		args = append(args, q.TaskID)
	}
	if q.Scope == "me" {
		// “与我有关”覆盖两类：
		// 1. 我负责/创建的任务上的事件；
		// 2. 我负责/创建的计划项事件（task_id 为空，todo_id 在 data JSON 里）；
		// 项目级配置事件不因 actor 是本人就进入“与我有关”，避免变成“我的操作日志”。
		where += ` AND (
			e.task_id IN (SELECT k.id FROM tasks k WHERE k.assignee_id = ? OR k.created_by = ?)
			OR EXISTS (
				SELECT 1 FROM project_todos td
				WHERE td.id = json_extract(e.data, '$.todo_id')
				  AND (td.created_by = ? OR EXISTS (
					SELECT 1 FROM project_todo_assignees tda
					WHERE tda.todo_id = td.id AND tda.user_id = ?
				  ))
			)
		)`
		args = append(args, q.UserID, q.UserID, q.UserID, q.UserID)
	}
	if q.Cursor != "" {
		ms, ridStr, err := decodeTranscriptCursor(q.Cursor)
		if err != nil {
			return nil, "", err
		}
		rid, perr := strconv.ParseInt(ridStr, 10, 64)
		if perr != nil {
			return nil, "", ErrBadCursor
		}
		where += ` AND (e.created_at < ? OR (e.created_at = ? AND e.rowid < ?))`
		args = append(args, ms, ms, rid)
	}
	rows, err := d.Query(`SELECT `+eventCols+` FROM project_events e
		LEFT JOIN tasks k ON k.id = e.task_id
		LEFT JOIN users u ON u.id = e.actor_id
		WHERE `+where+` ORDER BY e.created_at DESC, e.rowid DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []task.Event{}
	lastRowid := int64(0)
	for rows.Next() {
		var e task.Event
		var taskID, taskTitle, actorID, username, displayName sql.NullString
		var data string
		var rowid int64
		if err := rows.Scan(&e.ID, &e.ProjectID, &taskID, &taskTitle, &actorID, &username, &displayName,
			&e.Kind, &data, &e.CreatedAt, &rowid); err != nil {
			return nil, "", err
		}
		lastRowid = rowid
		if taskID.Valid {
			e.TaskID = &taskID.String
		}
		if taskTitle.Valid {
			e.TaskTitle = &taskTitle.String
		}
		if actorID.Valid {
			e.Actor = &task.UserRef{ID: actorID.String, Username: username.String, DisplayName: displayName.String}
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) == q.Limit {
		last := out[len(out)-1]
		next = fmt.Sprintf("%d.%d", last.CreatedAt, lastRowid)
	}
	return out, next, nil
}
