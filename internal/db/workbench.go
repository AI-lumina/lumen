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

// EnabledProjectExpert 带上项目名称的已启用项目专家，供全局专家目录与 MCP 合并使用。
type EnabledProjectExpert struct {
	task.Expert
	ProjectName string
}

// ListEnabledExpertsForUser 列出用户可见项目中已启用的专家。
// projectID 非空时限定该项目（不可见返回 ErrNotFound，已归档项目仍可读）；
// projectID 为空时列出全部可见的未归档项目里已启用的专家。
func (d *DB) ListEnabledExpertsForUser(userID, projectID string) ([]EnabledProjectExpert, error) {
	if projectID != "" {
		args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
		var one int
		err := d.QueryRow(`SELECT 1 FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		rows, err := d.Query(`SELECT `+expertCols+`, p.name FROM project_experts e
			JOIN projects p ON p.id = e.project_id
			LEFT JOIN users u ON u.id = e.created_by
			WHERE e.project_id = ? AND e.enabled = 1
			ORDER BY e.name, e.id`, projectID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanEnabledProjectExperts(rows)
	}
	args := ProjectCanSeeArgs(userID)
	rows, err := d.Query(`SELECT `+expertCols+`, p.name FROM project_experts e
		JOIN projects p ON p.id = e.project_id
		LEFT JOIN users u ON u.id = e.created_by
		WHERE p.archived_at IS NULL AND e.enabled = 1 AND `+ProjectCanSeeSQL+`
		ORDER BY p.updated_at DESC, e.name, e.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEnabledProjectExperts(rows)
}

func scanEnabledProjectExperts(rows *sql.Rows) ([]EnabledProjectExpert, error) {
	out := []EnabledProjectExpert{}
	for rows.Next() {
		var e task.Expert
		var creatorID, username, displayName sql.NullString
		var projectName string
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Name, &e.Description, &e.Prompt, &e.Provider, &e.Source,
			&e.Version, &e.RuntimeAlias, &e.Icon, &e.Enabled, &creatorID, &username, &displayName,
			&e.CreatedAt, &e.UpdatedAt, &projectName); err != nil {
			return nil, err
		}
		if creatorID.Valid {
			e.CreatedBy = &task.UserRef{ID: creatorID.String, Username: username.String, DisplayName: displayName.String}
		}
		out = append(out, EnabledProjectExpert{Expert: e, ProjectName: projectName})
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
