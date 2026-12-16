package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"lumen/internal/task"
)

const hubExpertCols = `e.id, e.slug, e.name, e.subtitle, e.expert_type, e.category, e.tags, e.description,
	e.vibe, e.emoji, e.color, e.icon, e.avatar_sha256, e.avatar_media_type,
	e.quick_prompts, e.team_members, e.bundle_sha256, e.bundle_size, e.bundle_manifest,
	e.skills, e.prompt, e.status, e.review_note,
	e.reviewed_by, ru.username, ru.display_name, e.reviewed_at, e.usage_count,
	e.author_id, au.username, au.display_name, e.created_at, e.updated_at`

const hubExpertJoins = ` FROM experts e
	LEFT JOIN users au ON au.id = e.author_id
	LEFT JOIN users ru ON ru.id = e.reviewed_by`

func scanHubExpert(sc func(...any) error) (*task.CatalogExpert, error) {
	var ex task.CatalogExpert
	var tagsJSON, skillsJSON, quickJSON, teamJSON, manifestJSON string
	var avatarMedia string
	var reviewerID, reviewerUser, reviewerDisplay sql.NullString
	var reviewedAt sql.NullInt64
	var authorID, authorUser, authorDisplay sql.NullString

	if err := sc(
		&ex.ID, &ex.Slug, &ex.Name, &ex.Subtitle, &ex.ExpertType, &ex.Category, &tagsJSON, &ex.Description,
		&ex.Vibe, &ex.Emoji, &ex.Color, &ex.Icon, &ex.AvatarSHA256, &avatarMedia,
		&quickJSON, &teamJSON, &ex.BundleSHA256, &ex.BundleSize, &manifestJSON,
		&skillsJSON, &ex.Prompt, &ex.Status, &ex.ReviewNote,
		&reviewerID, &reviewerUser, &reviewerDisplay, &reviewedAt, &ex.UsageCount,
		&authorID, &authorUser, &authorDisplay, &ex.CreatedAt, &ex.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	ex.Source = task.ExpertMarketplace
	ex.Provider = "lumen"
	if ex.ExpertType == "" {
		ex.ExpertType = "agent"
	}
	ex.Tags = decodeStringSlice(tagsJSON)
	ex.Skills = decodeStringSlice(skillsJSON)
	ex.QuickPrompts = decodeStringSlice(quickJSON)
	if strings.TrimSpace(teamJSON) != "" && teamJSON != "[]" {
		var members []task.ExpertTeamMember
		if err := json.Unmarshal([]byte(teamJSON), &members); err == nil && len(members) > 0 {
			ex.TeamMembers = members
		}
	}
	if strings.TrimSpace(manifestJSON) != "" && manifestJSON != "{}" {
		var m task.ExpertBundleManifest
		if err := json.Unmarshal([]byte(manifestJSON), &m); err == nil && (m.FileCount > 0 || len(m.Skills) > 0 || len(m.Agents) > 0) {
			if m.Skills == nil {
				m.Skills = []task.ExpertSkillInfo{}
			}
			if m.Rules == nil {
				m.Rules = []string{}
			}
			if m.References == nil {
				m.References = []string{}
			}
			if m.Agents == nil {
				m.Agents = []string{}
			}
			ex.Bundle = &m
		}
	}
	if ex.AvatarSHA256 != "" && ex.Icon == "" {
		ex.Icon = "/api/experts/" + ex.ID + "/avatar"
	}
	if reviewerID.Valid {
		ex.ReviewedBy = &task.UserRef{ID: reviewerID.String, Username: reviewerUser.String, DisplayName: reviewerDisplay.String}
	}
	if reviewedAt.Valid {
		v := reviewedAt.Int64
		ex.ReviewedAt = &v
	}
	if authorID.Valid {
		ex.Author = &task.UserRef{ID: authorID.String, Username: authorUser.String, DisplayName: authorDisplay.String}
	}
	return &ex, nil
}

func decodeStringSlice(raw string) []string {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		return []string{}
	}
	return out
}

func encodeStringSlice(items []string) string {
	clean := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		clean = append(clean, s)
	}
	b, _ := json.Marshal(clean)
	return string(b)
}

func cleanCategory(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "general"
	}
	return s
}

func resolveExpertSlug(rawSlug, name, id string) string {
	if s := task.NormalizeExpertSlug(rawSlug); s != "" {
		return s
	}
	if s := task.NormalizeExpertSlug(name); s != "" {
		return s
	}
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return "expert-" + short
}

// HubExpertQuery 描述全局专家表查询条件。
type HubExpertQuery struct {
	Status   task.ExpertPublishStatus
	AuthorID string
}

// ListHubExperts 按状态或作者列出专家，默认按更新时间倒序。
func (d *DB) ListHubExperts(q HubExpertQuery) ([]task.CatalogExpert, error) {
	where := []string{"1=1"}
	args := []any{}
	if q.Status != "" {
		where = append(where, "e.status = ?")
		args = append(args, q.Status)
	}
	if q.AuthorID != "" {
		where = append(where, "e.author_id = ?")
		args = append(args, q.AuthorID)
	}
	rows, err := d.Query(`SELECT `+hubExpertCols+hubExpertJoins+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY e.updated_at DESC, e.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.CatalogExpert{}
	for rows.Next() {
		ex, err := scanHubExpert(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *ex)
	}
	return out, rows.Err()
}

// GetHubExpertByID 按主键读取全局专家。
func (d *DB) GetHubExpertByID(id string) (*task.CatalogExpert, error) {
	return scanHubExpert(d.QueryRow(`SELECT `+hubExpertCols+hubExpertJoins+`
		WHERE e.id = ?`, id).Scan)
}

// HubExpertBlobMeta 返回专家头像与压缩包归档的 SHA256 与可见性信息。
type HubExpertBlobMeta struct {
	ID              string
	Slug            string
	AuthorID        string
	Status          task.ExpertPublishStatus
	AvatarSHA256    string
	AvatarMediaType string
	BundleSHA256    string
	BundleSize      int64
}

func (d *DB) GetHubExpertBlobMeta(idOrSlug string) (*HubExpertBlobMeta, error) {
	var m HubExpertBlobMeta
	err := d.QueryRow(`SELECT id, slug, author_id, status, avatar_sha256, avatar_media_type, bundle_sha256, bundle_size
		FROM experts WHERE id = ? OR LOWER(slug) = LOWER(?)
		ORDER BY CASE status WHEN 'published' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, updated_at DESC
		LIMIT 1`, idOrSlug, idOrSlug).Scan(
		&m.ID, &m.Slug, &m.AuthorID, &m.Status, &m.AvatarSHA256, &m.AvatarMediaType, &m.BundleSHA256, &m.BundleSize,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// FindHubExpertForUser 按 id / slug / 名称查找调用者可见的全局专家。
func (d *DB) FindHubExpertForUser(userID string, isSiteAdmin bool, ref string) (*task.CatalogExpert, error) {
	q := strings.TrimSpace(ref)
	if q == "" {
		return nil, ErrNotFound
	}
	qNorm := task.NormalizeExpertSlug(q)
	matchCond := `(e.id = ? OR LOWER(e.slug) = LOWER(?) OR LOWER(e.name) = LOWER(?))`
	args := []any{q, q, q}
	if qNorm != "" && !strings.EqualFold(qNorm, q) {
		matchCond = `(e.id = ? OR LOWER(e.slug) = LOWER(?) OR LOWER(e.slug) = ? OR LOWER(e.name) = LOWER(?))`
		args = []any{q, q, qNorm, q}
	}
	visCond := `(e.status = 'published' OR e.author_id = ?)`
	if isSiteAdmin {
		visCond = `1=1`
	} else {
		args = append(args, userID)
	}
	row := d.QueryRow(`SELECT `+hubExpertCols+hubExpertJoins+`
		WHERE `+matchCond+` AND `+visCond+`
		ORDER BY CASE e.status WHEN 'published' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, e.updated_at DESC
		LIMIT 1`, args...)
	return scanHubExpert(row.Scan)
}

func checkPublishedSlugConflict(tx *sql.Tx, slug, excludeID string) error {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM experts WHERE status = 'published' AND LOWER(slug) = LOWER(?) AND id <> ? LIMIT 1`,
		slug, excludeID).Scan(&one)
	if err == nil {
		return ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// CreateHubExpert 创建个人/团队专家（表单方式）。
func (d *DB) CreateHubExpert(authorID string, isSiteAdmin bool, in task.HubExpertUpdate) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	id := NewID()
	now := time.Now().UnixMilli()
	name := strings.TrimSpace(strOr(in.Name))
	slug := resolveExpertSlug(strOr(in.Slug), name, id)
	status := task.ExpertStatusDraft
	var reviewedBy any
	var reviewedAt any
	if in.Submit != nil && *in.Submit {
		if isSiteAdmin {
			if err := checkPublishedSlugConflict(tx, slug, id); err != nil {
				return nil, err
			}
			status = task.ExpertStatusPublished
			reviewedBy = authorID
			reviewedAt = now
		} else {
			status = task.ExpertStatusPending
		}
	}

	tags := []string{}
	if in.Tags != nil {
		tags = *in.Tags
	}
	skills := []string{}
	if in.Skills != nil {
		skills = *in.Skills
	}

	if _, err := tx.Exec(`INSERT INTO experts
		(id, slug, name, subtitle, expert_type, category, tags, description, vibe, emoji, color, icon,
		 avatar_sha256, avatar_media_type, quick_prompts, team_members, bundle_sha256, bundle_size, bundle_manifest,
		 skills, prompt, status, review_note, reviewed_by, reviewed_at, usage_count,
		 author_id, created_at, updated_at)
		VALUES (?,?,?,?,'agent',?,?,?,?,?,?,?,'','','[]','[]','',0,'{}',?,?,?,'',?,?,0,?,?,?)`,
		id, slug, name, strings.TrimSpace(strOr(in.Subtitle)), cleanCategory(strOr(in.Category)),
		encodeStringSlice(tags), strings.TrimSpace(strOr(in.Description)), strings.TrimSpace(strOr(in.Vibe)),
		strings.TrimSpace(strOr(in.Emoji)), strings.TrimSpace(strOr(in.Color)), strings.TrimSpace(strOr(in.Icon)),
		encodeStringSlice(skills), strOr(in.Prompt), status, reviewedBy, reviewedAt,
		authorID, now, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// CreateHubExpertBundleParams 是由 .tar.gz 专家包导入数据库的参数。
type CreateHubExpertBundleParams struct {
	AuthorID        string
	IsSiteAdmin     bool
	Submit          bool
	OverwriteBySlug bool // 仅服务端 -import-experts 批量导入时启用：同 slug 已发布条目更新覆盖
	Expert          task.CatalogExpert
	AvatarSHA256    string
	AvatarMediaType string
}

// CreateHubExpertFromBundle 将解析好的 .tar.gz 专家包入库（含头像与归档 SHA256、团队成员、快捷开场白与专属技能清单）。
func (d *DB) CreateHubExpertFromBundle(p CreateHubExpertBundleParams) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := time.Now().UnixMilli()
	ex := p.Expert
	id := NewID()
	slug := resolveExpertSlug(ex.Slug, ex.Name, id)
	expertType := ex.ExpertType
	if expertType != "team" {
		expertType = "agent"
	}

	quickJSON := encodeStringSlice(ex.QuickPrompts)
	teamBytes, _ := json.Marshal(ex.TeamMembers)
	if len(ex.TeamMembers) == 0 {
		teamBytes = []byte("[]")
	}
	manifestBytes := []byte("{}")
	if ex.Bundle != nil {
		if b, err := json.Marshal(ex.Bundle); err == nil {
			manifestBytes = b
		}
	}

	if p.OverwriteBySlug {
		var existingID string
		err := tx.QueryRow(`SELECT id FROM experts WHERE LOWER(slug) = LOWER(?) LIMIT 1`, slug).Scan(&existingID)
		if err == nil && existingID != "" {
			if _, err := tx.Exec(`UPDATE experts SET
				name = ?, subtitle = ?, expert_type = ?, category = ?, tags = ?, description = ?,
				vibe = ?, emoji = ?, color = ?, avatar_sha256 = ?, avatar_media_type = ?,
				quick_prompts = ?, team_members = ?, bundle_sha256 = ?, bundle_size = ?, bundle_manifest = ?,
				skills = ?, prompt = ?, status = 'published', review_note = '',
				reviewed_by = ?, reviewed_at = ?, updated_at = ?
				WHERE id = ?`,
				ex.Name, ex.Subtitle, expertType, cleanCategory(ex.Category), encodeStringSlice(ex.Tags),
				ex.Description, ex.Vibe, ex.Emoji, ex.Color, p.AvatarSHA256, p.AvatarMediaType,
				quickJSON, string(teamBytes), ex.BundleSHA256, ex.BundleSize, string(manifestBytes),
				encodeStringSlice(ex.Skills), ex.Prompt, p.AuthorID, now, now, existingID); err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return d.GetHubExpertByID(existingID)
		}
	}

	status := task.ExpertStatusDraft
	var reviewedBy any
	var reviewedAt any
	if p.Submit {
		if p.IsSiteAdmin {
			if err := checkPublishedSlugConflict(tx, slug, id); err != nil {
				return nil, err
			}
			status = task.ExpertStatusPublished
			reviewedBy = p.AuthorID
			reviewedAt = now
		} else {
			status = task.ExpertStatusPending
		}
	}

	if _, err := tx.Exec(`INSERT INTO experts
		(id, slug, name, subtitle, expert_type, category, tags, description, vibe, emoji, color, icon,
		 avatar_sha256, avatar_media_type, quick_prompts, team_members, bundle_sha256, bundle_size, bundle_manifest,
		 skills, prompt, status, review_note, reviewed_by, reviewed_at, usage_count,
		 author_id, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,'',?,?,?,?,?,?,?,?,?,?,'',?,?,0,?,?,?)`,
		id, slug, ex.Name, ex.Subtitle, expertType, cleanCategory(ex.Category), encodeStringSlice(ex.Tags),
		ex.Description, ex.Vibe, ex.Emoji, ex.Color,
		p.AvatarSHA256, p.AvatarMediaType, quickJSON, string(teamBytes), ex.BundleSHA256, ex.BundleSize, string(manifestBytes),
		encodeStringSlice(ex.Skills), ex.Prompt, status, reviewedBy, reviewedAt,
		p.AuthorID, now, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// UpdateHubExpert 编辑专家（仅作者本人或站点管理员）。
func (d *DB) UpdateHubExpert(userID string, isSiteAdmin bool, id string, in task.HubExpertUpdate) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var authorID, oldSlug, oldName string
	var oldStatus task.ExpertPublishStatus
	err = tx.QueryRow(`SELECT author_id, slug, name, status FROM experts WHERE id = ?`, id).
		Scan(&authorID, &oldSlug, &oldName, &oldStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if authorID != userID && !isSiteAdmin {
		return nil, ErrForbidden
	}

	now := time.Now().UnixMilli()
	set := []string{"updated_at = ?"}
	args := []any{now}

	newName := oldName
	if in.Name != nil {
		newName = strings.TrimSpace(*in.Name)
		set = append(set, "name = ?")
		args = append(args, newName)
	}
	newSlug := oldSlug
	if in.Slug != nil {
		newSlug = resolveExpertSlug(*in.Slug, newName, id)
		set = append(set, "slug = ?")
		args = append(args, newSlug)
	}
	if in.Subtitle != nil {
		set = append(set, "subtitle = ?")
		args = append(args, strings.TrimSpace(*in.Subtitle))
	}
	if in.Category != nil {
		set = append(set, "category = ?")
		args = append(args, cleanCategory(*in.Category))
	}
	if in.Tags != nil {
		set = append(set, "tags = ?")
		args = append(args, encodeStringSlice(*in.Tags))
	}
	if in.Description != nil {
		set = append(set, "description = ?")
		args = append(args, strings.TrimSpace(*in.Description))
	}
	if in.Vibe != nil {
		set = append(set, "vibe = ?")
		args = append(args, strings.TrimSpace(*in.Vibe))
	}
	if in.Emoji != nil {
		set = append(set, "emoji = ?")
		args = append(args, strings.TrimSpace(*in.Emoji))
	}
	if in.Color != nil {
		set = append(set, "color = ?")
		args = append(args, strings.TrimSpace(*in.Color))
	}
	if in.Icon != nil {
		set = append(set, "icon = ?")
		args = append(args, strings.TrimSpace(*in.Icon))
	}
	if in.Skills != nil {
		set = append(set, "skills = ?")
		args = append(args, encodeStringSlice(*in.Skills))
	}
	if in.Prompt != nil {
		set = append(set, "prompt = ?")
		args = append(args, *in.Prompt)
	}

	nextStatus := oldStatus
	if in.Submit != nil && *in.Submit {
		if isSiteAdmin {
			nextStatus = task.ExpertStatusPublished
		} else {
			nextStatus = task.ExpertStatusPending
		}
	} else if !isSiteAdmin && oldStatus == task.ExpertStatusPublished {
		nextStatus = task.ExpertStatusPending
	}

	if nextStatus == task.ExpertStatusPublished {
		if err := checkPublishedSlugConflict(tx, newSlug, id); err != nil {
			return nil, err
		}
	}
	if nextStatus != oldStatus {
		set = append(set, "status = ?", "review_note = ?")
		args = append(args, nextStatus, "")
		if nextStatus == task.ExpertStatusPublished && isSiteAdmin {
			set = append(set, "reviewed_by = ?", "reviewed_at = ?")
			args = append(args, userID, now)
		}
	}

	args = append(args, id)
	if _, err := tx.Exec(`UPDATE experts SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// SubmitHubExpert 提交专家发布审核。
func (d *DB) SubmitHubExpert(userID string, isSiteAdmin bool, id string) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var authorID, slug string
	err = tx.QueryRow(`SELECT author_id, slug FROM experts WHERE id = ?`, id).Scan(&authorID, &slug)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if authorID != userID && !isSiteAdmin {
		return nil, ErrForbidden
	}

	now := time.Now().UnixMilli()
	if isSiteAdmin {
		if err := checkPublishedSlugConflict(tx, slug, id); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE experts SET status = 'published', review_note = '',
			reviewed_by = ?, reviewed_at = ?, updated_at = ? WHERE id = ?`,
			userID, now, now, id); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.Exec(`UPDATE experts SET status = 'pending', review_note = '',
			updated_at = ? WHERE id = ?`, now, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// WithdrawHubExpert 撤回待审核专家为草稿。
func (d *DB) WithdrawHubExpert(userID string, isSiteAdmin bool, id string) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var authorID string
	err = tx.QueryRow(`SELECT author_id FROM experts WHERE id = ?`, id).Scan(&authorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if authorID != userID && !isSiteAdmin {
		return nil, ErrForbidden
	}

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE experts SET status = 'draft', updated_at = ? WHERE id = ?`, now, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// ApproveHubExpert 管理员审核通过专家。
func (d *DB) ApproveHubExpert(reviewerID, id, note string) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var slug string
	err = tx.QueryRow(`SELECT slug FROM experts WHERE id = ?`, id).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := checkPublishedSlugConflict(tx, slug, id); err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE experts SET status = 'published', review_note = ?,
		reviewed_by = ?, reviewed_at = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(note), reviewerID, now, now, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// RejectHubExpert 管理员驳回专家申请。
func (d *DB) RejectHubExpert(reviewerID, id, note string) (*task.CatalogExpert, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var one int
	err = tx.QueryRow(`SELECT 1 FROM experts WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE experts SET status = 'rejected', review_note = ?,
		reviewed_by = ?, reviewed_at = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(note), reviewerID, now, now, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetHubExpertByID(id)
}

// DeleteHubExpert 删除专家（仅作者或站点管理员）。
func (d *DB) DeleteHubExpert(userID string, isSiteAdmin bool, id string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var authorID string
	err = tx.QueryRow(`SELECT author_id FROM experts WHERE id = ?`, id).Scan(&authorID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if authorID != userID && !isSiteAdmin {
		return ErrForbidden
	}
	if _, err := tx.Exec(`DELETE FROM experts WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// IncrementHubExpertUsage 记录专家被调用/选用次数。
func (d *DB) IncrementHubExpertUsage(id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, err := d.Exec(`UPDATE experts SET usage_count = usage_count + 1 WHERE id = ?`, id)
	return err
}

// CountPendingHubExperts 返回当前待审核专家数。
func (d *DB) CountPendingHubExperts() (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(*) FROM experts WHERE status = 'pending'`).Scan(&n)
	return n, err
}
