package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"lumen/internal/task"
)

// ErrConflict：唯一约束或等价的数据冲突（例如同一项目里的技能 slug 重复）。
var ErrConflict = errors.New("db: conflict")

func projectForWrite(q rowQuerier, userID, projectID string) error {
	var archived sql.NullInt64
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	err := q.QueryRow(`SELECT p.archived_at FROM projects p
		WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if archived.Valid {
		return ErrReadOnly
	}
	return nil
}

// ---- 计划 / Todo ----

type CreateTodoParams struct {
	ProjectID, CreatedBy string
	Fields               task.TodoUpdate
}

const todoCols = `t.id, t.project_id, t.title, t.description, t.status, t.priority, t.due_at,
	t.source_task_id, sk.title, t.created_by, cu.username, cu.display_name,
	t.created_at, t.updated_at, t.done_at`

const todoJoins = ` FROM project_todos t
	LEFT JOIN tasks sk ON sk.id = t.source_task_id
	LEFT JOIN users cu ON cu.id = t.created_by`

func scanTodo(sc func(...any) error) (*task.Todo, error) {
	var td task.Todo
	var sourceTaskID, sourceTaskTitle, creatorID, username, displayName sql.NullString
	if err := sc(&td.ID, &td.ProjectID, &td.Title, &td.Description, &td.Status, &td.Priority, &td.DueAt,
		&sourceTaskID, &sourceTaskTitle, &creatorID, &username, &displayName,
		&td.CreatedAt, &td.UpdatedAt, &td.DoneAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if sourceTaskID.Valid {
		td.SourceTaskID = &sourceTaskID.String
	}
	if sourceTaskTitle.Valid {
		td.SourceTaskTitle = &sourceTaskTitle.String
	}
	if creatorID.Valid {
		td.CreatedBy = &task.UserRef{ID: creatorID.String, Username: username.String, DisplayName: displayName.String}
	}
	return &td, nil
}

func (d *DB) listTodoAssignees(todoID string) ([]task.UserRef, error) {
	rows, err := d.Query(`SELECT u.id, u.username, u.display_name
		FROM project_todo_assignees a JOIN users u ON u.id = a.user_id
		WHERE a.todo_id = ? ORDER BY a.created_at, u.username`, todoID)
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

func (d *DB) GetTodoForUser(userID, projectID, todoID string) (*task.Todo, error) {
	if err := projectForWrite(d, userID, projectID); err != nil && !errors.Is(err, ErrReadOnly) {
		return nil, err
	}
	td, err := scanTodo(d.QueryRow(`SELECT `+todoCols+todoJoins+`
		WHERE t.project_id = ? AND t.id = ?`, projectID, todoID).Scan)
	if err != nil {
		return nil, err
	}
	if td.Assignees, err = d.listTodoAssignees(td.ID); err != nil {
		return nil, err
	}
	return td, nil
}

// ListTodosForUser 列出项目计划。项目已归档仍可读；不可见项目返回 ErrNotFound。
func (d *DB) ListTodosForUser(userID, projectID string) ([]task.Todo, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var one int
	err := d.QueryRow(`SELECT 1 FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+todoCols+todoJoins+`
		WHERE t.project_id = ?
		ORDER BY CASE t.status WHEN 'doing' THEN 0 WHEN 'blocked' THEN 1 WHEN 'pending' THEN 2
			WHEN 'done' THEN 3 ELSE 4 END,
			CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
			COALESCE(t.due_at, 9223372036854775807), t.created_at, t.id`, projectID)
	if err != nil {
		return nil, err
	}
	out := []task.Todo{}
	for rows.Next() {
		td, err := scanTodo(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		td.Assignees = []task.UserRef{}
		out = append(out, *td)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	// 单条批量查询加载本项目全部 todo 的处理人，彻底消除 N+1 查询与嵌套 rows 占用连接。
	arows, err := d.Query(`SELECT a.todo_id, u.id, u.username, u.display_name
		FROM project_todo_assignees a
		JOIN project_todos t ON t.id = a.todo_id
		JOIN users u ON u.id = a.user_id
		WHERE t.project_id = ?
		ORDER BY a.created_at, u.username`, projectID)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	byTodo := make(map[string][]task.UserRef, len(out))
	for arows.Next() {
		var todoID string
		var u task.UserRef
		if err := arows.Scan(&todoID, &u.ID, &u.Username, &u.DisplayName); err != nil {
			return nil, err
		}
		byTodo[todoID] = append(byTodo[todoID], u)
	}
	if err := arows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if list := byTodo[out[i].ID]; len(list) > 0 {
			out[i].Assignees = list
		}
	}
	return out, nil
}

func (d *DB) CreateTodo(p CreateTodoParams) (*task.Todo, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, p.CreatedBy, p.ProjectID); err != nil {
		return nil, err
	}
	f := p.Fields
	status := task.TodoPending
	if f.Status != nil {
		status = *f.Status
	}
	priority := task.PriorityNormal
	if f.Priority != nil {
		priority = *f.Priority
	}
	now := time.Now().UnixMilli()
	id := NewID()
	var sourceTask any
	if f.SourceTaskID != nil && strings.TrimSpace(*f.SourceTaskID) != "" {
		sourceTask = strings.TrimSpace(*f.SourceTaskID)
	}
	var due any
	if f.DueAt != nil && *f.DueAt > 0 {
		due = *f.DueAt
	}
	var doneAt any
	if status == task.TodoDone {
		doneAt = now
	}
	if _, err := tx.Exec(`INSERT INTO project_todos
		(id, project_id, title, description, status, priority, due_at, source_task_id,
		 created_by, created_at, updated_at, done_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, p.ProjectID, strOr(f.Title), strOr(f.Description), status, priority, due, sourceTask,
		p.CreatedBy, now, now, doneAt); err != nil {
		return nil, err
	}
	assigneeIDs := []string{}
	if f.AssigneeIDs != nil {
		assigneeIDs = normalizeIDs(*f.AssigneeIDs)
	}
	for _, uid := range assigneeIDs {
		if _, err := tx.Exec(`INSERT INTO project_todo_assignees (todo_id, user_id, created_at)
			VALUES (?,?,?)`, id, uid, now); err != nil {
			return nil, err
		}
	}
	if err := insertEvent(tx, p.ProjectID, nil, p.CreatedBy, "todo_created", map[string]any{
		"todo_id": id, "title": strOr(f.Title), "assignees": assigneeIDs,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTodoForUser(p.CreatedBy, p.ProjectID, id)
}

func (d *DB) UpdateTodoForUser(userID, projectID, todoID string, in task.TodoUpdate) (*task.Todo, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	var oldStatus task.TodoStatus
	var oldTitle string
	var oldDone sql.NullInt64
	err = tx.QueryRow(`SELECT status, title, done_at FROM project_todos
		WHERE project_id = ? AND id = ?`, projectID, todoID).Scan(&oldStatus, &oldTitle, &oldDone)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	set := []string{"updated_at = ?"}
	args := []any{now}
	fields := []string{}
	if in.Title != nil {
		set = append(set, "title = ?")
		args = append(args, *in.Title)
		fields = append(fields, "title")
	}
	if in.Description != nil {
		set = append(set, "description = ?")
		args = append(args, *in.Description)
		fields = append(fields, "description")
	}
	if in.Priority != nil {
		set = append(set, "priority = ?")
		args = append(args, *in.Priority)
		fields = append(fields, "priority")
	}
	if in.DueAt != nil {
		set = append(set, "due_at = ?")
		if *in.DueAt > 0 {
			args = append(args, *in.DueAt)
		} else {
			args = append(args, nil)
		}
		fields = append(fields, "dueAt")
	}
	if in.SourceTaskID != nil {
		set = append(set, "source_task_id = ?")
		if strings.TrimSpace(*in.SourceTaskID) != "" {
			args = append(args, strings.TrimSpace(*in.SourceTaskID))
		} else {
			args = append(args, nil)
		}
		fields = append(fields, "sourceTaskId")
	}
	if in.Status != nil {
		set = append(set, "status = ?")
		args = append(args, *in.Status)
		switch {
		case *in.Status == task.TodoDone && !oldDone.Valid:
			set = append(set, "done_at = ?")
			args = append(args, now)
		case *in.Status != task.TodoDone:
			set = append(set, "done_at = NULL")
		}
	}
	args = append(args, projectID, todoID)
	if _, err := tx.Exec(`UPDATE project_todos SET `+strings.Join(set, ", ")+`
		WHERE project_id = ? AND id = ?`, args...); err != nil {
		return nil, err
	}
	if in.AssigneeIDs != nil {
		if _, err := tx.Exec(`DELETE FROM project_todo_assignees WHERE todo_id = ?`, todoID); err != nil {
			return nil, err
		}
		ids := normalizeIDs(*in.AssigneeIDs)
		for _, uid := range ids {
			if _, err := tx.Exec(`INSERT INTO project_todo_assignees (todo_id, user_id, created_at)
				VALUES (?,?,?)`, todoID, uid, now); err != nil {
				return nil, err
			}
		}
		if err := insertEvent(tx, projectID, nil, userID, "todo_assignees_changed", map[string]any{
			"todo_id": todoID, "todo_title": oldTitle, "assignees": ids,
		}); err != nil {
			return nil, err
		}
	}
	if in.Status != nil && *in.Status != oldStatus {
		if err := insertEvent(tx, projectID, nil, userID, "todo_status_changed", map[string]any{
			"todo_id": todoID, "todo_title": oldTitle, "from": oldStatus, "to": *in.Status,
		}); err != nil {
			return nil, err
		}
	}
	if len(fields) > 0 {
		if err := insertEvent(tx, projectID, nil, userID, "todo_updated", map[string]any{
			"todo_id": todoID, "todo_title": oldTitle, "fields": fields,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTodoForUser(userID, projectID, todoID)
}

func (d *DB) DeleteTodoForUser(userID, projectID, todoID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return err
	}
	var title string
	err = tx.QueryRow(`SELECT title FROM project_todos WHERE project_id = ? AND id = ?`,
		projectID, todoID).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_todos WHERE project_id = ? AND id = ?`, projectID, todoID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, userID, "todo_deleted", map[string]any{
		"todo_id": todoID, "todo_title": title,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func normalizeIDs(ids []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ---- 资产 ----

const assetCols = `a.id, a.project_id, a.task_id, k.title, a.attachment_id, a.kind, a.name,
	a.description, a.path, a.url, a.media_type, a.size, a.sha256,
	a.created_by, u.username, u.display_name, a.created_at, a.updated_at`

func scanAsset(sc func(...any) error) (*task.Asset, error) {
	var a task.Asset
	var taskID, taskTitle, attachmentID, creatorID, username, displayName sql.NullString
	if err := sc(&a.ID, &a.ProjectID, &taskID, &taskTitle, &attachmentID, &a.Kind, &a.Name,
		&a.Description, &a.Path, &a.URL, &a.MediaType, &a.Size, &a.SHA256,
		&creatorID, &username, &displayName, &a.CreatedAt, &a.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if taskID.Valid {
		a.TaskID = &taskID.String
	}
	if taskTitle.Valid {
		a.TaskTitle = &taskTitle.String
	}
	if attachmentID.Valid {
		a.AttachmentID = &attachmentID.String
	}
	if creatorID.Valid {
		a.CreatedBy = &task.UserRef{ID: creatorID.String, Username: username.String, DisplayName: displayName.String}
	}
	return &a, nil
}

func (d *DB) ListAssetsForUser(userID, projectID string) ([]task.Asset, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var one int
	err := d.QueryRow(`SELECT 1 FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+assetCols+` FROM project_assets a
		LEFT JOIN tasks k ON k.id = a.task_id
		LEFT JOIN users u ON u.id = a.created_by
		WHERE a.project_id = ? ORDER BY a.created_at DESC, a.id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Asset{}
	for rows.Next() {
		a, err := scanAsset(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (d *DB) CreateAsset(userID, projectID string, in task.AssetUpdate) (*task.Asset, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	kind := task.AssetLink
	if in.Kind != nil {
		kind = *in.Kind
	}
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO project_assets
		(id, project_id, kind, name, description, path, url, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		id, projectID, kind, strOr(in.Name), strOr(in.Description), strOr(in.Path), strOr(in.URL),
		userID, now, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, nil, userID, "asset_added", map[string]any{
		"asset_id": id, "name": strOr(in.Name), "kind": kind,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getAssetForUser(userID, projectID, id)
}

func (d *DB) getAssetForUser(userID, projectID, assetID string) (*task.Asset, error) {
	if err := projectForWrite(d, userID, projectID); err != nil && !errors.Is(err, ErrReadOnly) {
		return nil, err
	}
	return scanAsset(d.QueryRow(`SELECT `+assetCols+` FROM project_assets a
		LEFT JOIN tasks k ON k.id = a.task_id
		LEFT JOIN users u ON u.id = a.created_by
		WHERE a.project_id = ? AND a.id = ?`, projectID, assetID).Scan)
}

func (d *DB) UpdateAssetForUser(userID, projectID, assetID string, in task.AssetUpdate) (*task.Asset, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	var oldName string
	var attachment sql.NullString
	err = tx.QueryRow(`SELECT name, attachment_id FROM project_assets
		WHERE project_id = ? AND id = ?`, projectID, assetID).Scan(&oldName, &attachment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if attachment.Valid && in.Kind != nil && *in.Kind != task.AssetFile {
		return nil, ErrConflict
	}
	set := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	fields := []string{}
	add := func(col string, v any, field string) {
		set = append(set, col+" = ?")
		args = append(args, v)
		fields = append(fields, field)
	}
	if in.Name != nil {
		add("name", *in.Name, "name")
	}
	if in.Description != nil {
		add("description", *in.Description, "description")
	}
	if in.Path != nil {
		add("path", *in.Path, "path")
	}
	if in.URL != nil {
		add("url", *in.URL, "url")
	}
	if in.Kind != nil {
		add("kind", *in.Kind, "kind")
	}
	args = append(args, projectID, assetID)
	if _, err := tx.Exec(`UPDATE project_assets SET `+strings.Join(set, ", ")+`
		WHERE project_id = ? AND id = ?`, args...); err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		if err := insertEvent(tx, projectID, nil, userID, "asset_updated", map[string]any{
			"asset_id": assetID, "name": oldName, "fields": fields,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getAssetForUser(userID, projectID, assetID)
}

func (d *DB) DeleteAssetForUser(userID, projectID, assetID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return err
	}
	var name string
	err = tx.QueryRow(`SELECT name FROM project_assets WHERE project_id = ? AND id = ?`,
		projectID, assetID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_assets WHERE project_id = ? AND id = ?`, projectID, assetID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, userID, "asset_deleted", map[string]any{
		"asset_id": assetID, "name": name,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- 专家 ----

const expertCols = `e.id, e.project_id, e.name, e.description, e.prompt, e.provider, e.source,
	e.version, e.runtime_alias, e.icon, e.enabled, e.created_by, u.username, u.display_name,
	e.created_at, e.updated_at`

func scanExpert(sc func(...any) error) (*task.Expert, error) {
	var e task.Expert
	var creatorID, username, displayName sql.NullString
	if err := sc(&e.ID, &e.ProjectID, &e.Name, &e.Description, &e.Prompt, &e.Provider, &e.Source,
		&e.Version, &e.RuntimeAlias, &e.Icon, &e.Enabled, &creatorID, &username, &displayName,
		&e.CreatedAt, &e.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if creatorID.Valid {
		e.CreatedBy = &task.UserRef{ID: creatorID.String, Username: username.String, DisplayName: displayName.String}
	}
	return &e, nil
}

func (d *DB) ListExpertsForUser(userID, projectID string) ([]task.Expert, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var one int
	err := d.QueryRow(`SELECT 1 FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+expertCols+` FROM project_experts e
		LEFT JOIN users u ON u.id = e.created_by
		WHERE e.project_id = ? ORDER BY e.enabled DESC, e.name, e.id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Expert{}
	for rows.Next() {
		e, err := scanExpert(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (d *DB) CreateExpert(userID, projectID string, in task.ExpertUpdate) (*task.Expert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	source := task.ExpertCustom
	if in.Source != nil {
		source = *in.Source
	}
	provider := "lumen"
	if in.Provider != nil {
		provider = *in.Provider
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if _, err := tx.Exec(`INSERT INTO project_experts
		(id, project_id, name, description, prompt, provider, source, version, runtime_alias,
		 icon, enabled, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, projectID, strOr(in.Name), strOr(in.Description), strOr(in.Prompt), provider, source,
		strOr(in.Version), strOr(in.RuntimeAlias), strOr(in.Icon), enabled, userID, now, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, nil, userID, "expert_added", map[string]any{
		"expert_id": id, "name": strOr(in.Name), "source": source,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getExpertForUser(userID, projectID, id)
}

func (d *DB) getExpertForUser(userID, projectID, expertID string) (*task.Expert, error) {
	if err := projectForWrite(d, userID, projectID); err != nil && !errors.Is(err, ErrReadOnly) {
		return nil, err
	}
	return scanExpert(d.QueryRow(`SELECT `+expertCols+` FROM project_experts e
		LEFT JOIN users u ON u.id = e.created_by
		WHERE e.project_id = ? AND e.id = ?`, projectID, expertID).Scan)
}

func (d *DB) UpdateExpertForUser(userID, projectID, expertID string, in task.ExpertUpdate) (*task.Expert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	var oldName string
	err = tx.QueryRow(`SELECT name FROM project_experts WHERE project_id = ? AND id = ?`,
		projectID, expertID).Scan(&oldName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	set := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	fields := []string{}
	add := func(col string, v any, field string) {
		set = append(set, col+" = ?")
		args = append(args, v)
		fields = append(fields, field)
	}
	if in.Name != nil {
		add("name", *in.Name, "name")
	}
	if in.Description != nil {
		add("description", *in.Description, "description")
	}
	if in.Prompt != nil {
		add("prompt", *in.Prompt, "prompt")
	}
	if in.Provider != nil {
		add("provider", *in.Provider, "provider")
	}
	if in.Source != nil {
		add("source", *in.Source, "source")
	}
	if in.Version != nil {
		add("version", *in.Version, "version")
	}
	if in.RuntimeAlias != nil {
		add("runtime_alias", *in.RuntimeAlias, "runtimeAlias")
	}
	if in.Icon != nil {
		add("icon", *in.Icon, "icon")
	}
	if in.Enabled != nil {
		add("enabled", *in.Enabled, "enabled")
	}
	args = append(args, projectID, expertID)
	if _, err := tx.Exec(`UPDATE project_experts SET `+strings.Join(set, ", ")+`
		WHERE project_id = ? AND id = ?`, args...); err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		if err := insertEvent(tx, projectID, nil, userID, "expert_updated", map[string]any{
			"expert_id": expertID, "name": oldName, "fields": fields,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getExpertForUser(userID, projectID, expertID)
}

func (d *DB) DeleteExpertForUser(userID, projectID, expertID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return err
	}
	var name string
	err = tx.QueryRow(`SELECT name FROM project_experts WHERE project_id = ? AND id = ?`,
		projectID, expertID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_experts WHERE project_id = ? AND id = ?`, projectID, expertID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, userID, "expert_removed", map[string]any{
		"expert_id": expertID, "name": name,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- 技能 ----

const skillCols = `s.id, s.project_id, s.name, s.slug, s.description, s.provider, s.source,
	s.version, s.icon, s.enabled, s.created_by, u.username, u.display_name, s.created_at, s.updated_at`

func scanSkill(sc func(...any) error) (*task.Skill, error) {
	var s task.Skill
	var creatorID, username, displayName sql.NullString
	if err := sc(&s.ID, &s.ProjectID, &s.Name, &s.Slug, &s.Description, &s.Provider, &s.Source,
		&s.Version, &s.Icon, &s.Enabled, &creatorID, &username, &displayName,
		&s.CreatedAt, &s.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if creatorID.Valid {
		s.CreatedBy = &task.UserRef{ID: creatorID.String, Username: username.String, DisplayName: displayName.String}
	}
	return &s, nil
}

func (d *DB) ListSkillsForUser(userID, projectID string) ([]task.Skill, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var one int
	err := d.QueryRow(`SELECT 1 FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+skillCols+` FROM project_skills s
		LEFT JOIN users u ON u.id = s.created_by
		WHERE s.project_id = ? ORDER BY s.enabled DESC, s.name, s.slug`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Skill{}
	for rows.Next() {
		s, err := scanSkill(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (d *DB) CreateSkill(userID, projectID string, in task.SkillUpdate) (*task.Skill, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	slug := task.NormalizeSlug(strOr(in.Slug))
	if slug == "" {
		slug = task.NormalizeSlug(strOr(in.Name))
	}
	var exists int
	err = tx.QueryRow(`SELECT 1 FROM project_skills WHERE project_id = ? AND slug = ?`,
		projectID, slug).Scan(&exists)
	if err == nil {
		return nil, ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	source := task.SkillProject
	if in.Source != nil {
		source = *in.Source
	}
	provider := "lumen"
	if in.Provider != nil {
		provider = *in.Provider
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if _, err := tx.Exec(`INSERT INTO project_skills
		(id, project_id, name, slug, description, provider, source, version, icon, enabled,
		 created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, projectID, strOr(in.Name), slug, strOr(in.Description), provider, source,
		strOr(in.Version), strOr(in.Icon), enabled, userID, now, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, nil, userID, "skill_added", map[string]any{
		"skill_id": id, "name": strOr(in.Name), "slug": slug, "source": source,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getSkillForUser(userID, projectID, id)
}

func (d *DB) getSkillForUser(userID, projectID, skillID string) (*task.Skill, error) {
	if err := projectForWrite(d, userID, projectID); err != nil && !errors.Is(err, ErrReadOnly) {
		return nil, err
	}
	return scanSkill(d.QueryRow(`SELECT `+skillCols+` FROM project_skills s
		LEFT JOIN users u ON u.id = s.created_by
		WHERE s.project_id = ? AND s.id = ?`, projectID, skillID).Scan)
}

func (d *DB) UpdateSkillForUser(userID, projectID, skillID string, in task.SkillUpdate) (*task.Skill, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return nil, err
	}
	var oldName, oldSlug string
	err = tx.QueryRow(`SELECT name, slug FROM project_skills WHERE project_id = ? AND id = ?`,
		projectID, skillID).Scan(&oldName, &oldSlug)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	slug := oldSlug
	if in.Slug != nil {
		slug = task.NormalizeSlug(*in.Slug)
	}
	if slug == "" {
		return nil, ErrConflict
	}
	if slug != oldSlug {
		var exists int
		err = tx.QueryRow(`SELECT 1 FROM project_skills WHERE project_id = ? AND slug = ? AND id <> ?`,
			projectID, slug, skillID).Scan(&exists)
		if err == nil {
			return nil, ErrConflict
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	set := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	fields := []string{}
	add := func(col string, v any, field string) {
		set = append(set, col+" = ?")
		args = append(args, v)
		fields = append(fields, field)
	}
	if in.Name != nil {
		add("name", *in.Name, "name")
	}
	if in.Slug != nil {
		add("slug", slug, "slug")
	}
	if in.Description != nil {
		add("description", *in.Description, "description")
	}
	if in.Provider != nil {
		add("provider", *in.Provider, "provider")
	}
	if in.Source != nil {
		add("source", *in.Source, "source")
	}
	if in.Version != nil {
		add("version", *in.Version, "version")
	}
	if in.Icon != nil {
		add("icon", *in.Icon, "icon")
	}
	if in.Enabled != nil {
		add("enabled", *in.Enabled, "enabled")
	}
	args = append(args, projectID, skillID)
	if _, err := tx.Exec(`UPDATE project_skills SET `+strings.Join(set, ", ")+`
		WHERE project_id = ? AND id = ?`, args...); err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		if err := insertEvent(tx, projectID, nil, userID, "skill_updated", map[string]any{
			"skill_id": skillID, "name": oldName, "fields": fields,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.getSkillForUser(userID, projectID, skillID)
}

func (d *DB) DeleteSkillForUser(userID, projectID, skillID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectForWrite(tx, userID, projectID); err != nil {
		return err
	}
	var name string
	err = tx.QueryRow(`SELECT name FROM project_skills WHERE project_id = ? AND id = ?`,
		projectID, skillID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_skills WHERE project_id = ? AND id = ?`, projectID, skillID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, userID, "skill_removed", map[string]any{
		"skill_id": skillID, "name": name,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- 任务参与人 ----

func (d *DB) ListTaskCollaborators(userID, taskID string) ([]task.TaskCollaborator, error) {
	if _, err := d.GetTaskForUser(userID, taskID); err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT c.task_id, c.user_id, u.username, u.display_name, c.role,
		c.added_by, au.username, au.display_name, c.created_at
		FROM task_collaborators c
		JOIN users u ON u.id = c.user_id
		LEFT JOIN users au ON au.id = c.added_by
		WHERE c.task_id = ? ORDER BY c.created_at, u.username`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.TaskCollaborator{}
	for rows.Next() {
		var c task.TaskCollaborator
		var addedBy, addedName, addedDisplay sql.NullString
		if err := rows.Scan(&c.TaskID, &c.User.ID, &c.User.Username, &c.User.DisplayName, &c.Role,
			&addedBy, &addedName, &addedDisplay, &c.CreatedAt); err != nil {
			return nil, err
		}
		if addedBy.Valid {
			c.AddedBy = &task.UserRef{ID: addedBy.String, Username: addedName.String, DisplayName: addedDisplay.String}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) SetTaskCollaborator(userID, taskID, targetUserID string, role task.CollaboratorRole) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return err
	}
	var one int
	err = tx.QueryRow(`SELECT 1 FROM project_members WHERE project_id = ? AND user_id = ?`,
		projectID, targetUserID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO task_collaborators (task_id, user_id, role, added_by, created_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(task_id, user_id) DO UPDATE SET role = excluded.role, added_by = excluded.added_by`,
		taskID, targetUserID, role, userID, now); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_collaborator_added", map[string]any{
		"user_id": targetUserID, "role": role,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) RemoveTaskCollaborator(userID, taskID, targetUserID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM task_collaborators WHERE task_id = ? AND user_id = ?`, taskID, targetUserID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_collaborator_removed", map[string]any{
		"user_id": targetUserID,
	}); err != nil {
		return err
	}
	return tx.Commit()
}
