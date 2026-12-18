package db

import (
	"database/sql"
	"errors"
)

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

// TranscriptCanSeeSQL 是会话可见性的唯一谓词（设计 §5.2）的 WHERE 片段，
// 作用于别名为 t 的 transcripts 表；占位符依次为 userID 六次（用 CanSeeArgs 展开）。
// 站点 admin 不受查看时间限制；普通用户的全部授权途径（本人 / repo_acl /「关联即同意」/
// 本人分享 / 部门负责人）都要求会话「最后活动」落在管理员设置的时间之后。
//
// 第六分支（多级部门设计 2026-12-18 §4）：部门负责人（department_managers）自动拥有所负责部门
// 及其全部子孙部门下成员会话与预归属未绑定设备会话的只读查看权。
const TranscriptCanSeeSQL = `(EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin')
	OR (t.updated_at >= COALESCE((SELECT CAST(value AS INTEGER) FROM app_meta
		    WHERE key = 'session_visibility_since_ms'), 0)
		AND (t.user_id = ?
			OR EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = ? AND a.repo_id = t.repo_id)
			OR EXISTS (SELECT 1 FROM task_sessions ts
				JOIN tasks k ON k.id = ts.task_id
				JOIN projects p ON p.id = k.project_id AND p.link_consent = 1
				JOIN project_members pm ON pm.project_id = p.id
				WHERE ts.transcript_id = t.id AND ts.removed_at IS NULL AND pm.user_id = ?)
			OR EXISTS (SELECT 1 FROM session_shares s
				WHERE s.owner_id = t.user_id
				  AND (s.grantee_id = ? OR s.grantee_id IS NULL)
				  AND ((s.scope = 'session' AND s.transcript_id = t.id)
					OR (s.scope = 'folder' AND s.folder = COALESCE(t.cwd, ''))))
			OR EXISTS (
				WITH RECURSIVE managed_depts(id) AS (
					SELECT dm.department_id FROM department_managers dm WHERE dm.user_id = ?
					UNION
					SELECT c.id FROM departments c JOIN managed_depts m ON c.parent_id = m.id
				)
				SELECT 1 FROM managed_depts md
				WHERE (t.user_id IS NOT NULL AND EXISTS (
						SELECT 1 FROM users tu WHERE tu.id = t.user_id AND tu.department_id = md.id
					))
					OR (t.user_id IS NULL AND t.device_id IS NOT NULL AND EXISTS (
						SELECT 1 FROM devices td WHERE td.id = t.device_id AND td.department_id = md.id
					))
			))))`

// CanSeeArgs 展开谓词占位符。
func CanSeeArgs(userID string) []any {
	return []any{userID, userID, userID, userID, userID, userID}
}

// CanSeeTranscript 判断 userID 能否看到行 ID 为 transcriptRowID 的 transcript。
func (d *DB) CanSeeTranscript(userID, transcriptRowID string) bool {
	var one int
	args := append([]any{transcriptRowID}, CanSeeArgs(userID)...)
	err := d.QueryRow(`SELECT 1 FROM transcripts t
		WHERE t.id = ? AND `+TranscriptCanSeeSQL+` LIMIT 1`, args...).Scan(&one)
	return err == nil
}

// CanSeeProject 按 ProjectCanSeeSQL 判断 userID 能否看到项目（成员，或站点 admin）。
func (d *DB) CanSeeProject(userID, projectID string) (bool, error) {
	var one int
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	err := d.QueryRow(`SELECT 1 FROM projects p
		WHERE p.id = ? AND `+ProjectCanSeeSQL+` LIMIT 1`, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ProjectCanSeeSQL 是项目维度的唯一可见性谓词（协作设计 §7.1），作用于别名为 p 的 projects 表。
// 项目成员 || 站点 admin（D22）。新增查询不得另写条件。
const ProjectCanSeeSQL = `(EXISTS (SELECT 1 FROM project_members pm
		WHERE pm.user_id = ? AND pm.project_id = p.id)
 OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin'))`

// ProjectCanSeeArgs 展开 ProjectCanSeeSQL 的占位符。
func ProjectCanSeeArgs(userID string) []any { return []any{userID, userID} }

// TaskCanSeeSQL 是任务维度的唯一可见性谓词：把任务（别名为 k 的 tasks 表）归到项目，
// 再套项目谓词。「谁能看项目」只在 ProjectCanSeeSQL 里定义一次。
const TaskCanSeeSQL = `EXISTS (SELECT 1 FROM projects p
	WHERE p.id = k.project_id AND ` + ProjectCanSeeSQL + `)`

// TaskCanSeeArgs 展开 TaskCanSeeSQL 的占位符。
func TaskCanSeeArgs(userID string) []any { return ProjectCanSeeArgs(userID) }

// taskAdminSQL 是「对任务有管理权」的条件，叠在 TaskCanSeeSQL 之上，不是另一条可见性谓词：
// 任务的创建者、所在项目的管理员、站点 admin。删任务、恢复任务、回收站可见性、删他人的评论
// 与附件、解除他人的关联都用它。
const taskAdminSQL = `(k.created_by = ?
 OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.user_id = ? AND pm.project_id = k.project_id AND pm.role = 'admin')
 OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin'))`

// taskAdminArgs 展开 taskAdminSQL 的占位符。
func taskAdminArgs(userID string) []any { return []any{userID, userID, userID} }

// ProjectRole 返回 userID 对项目的管理角色：项目管理员与站点 admin 都是 "admin"，普通成员
// "member"。ok 为 false 表示两者都不是（不是成员，或项目不存在）。站点 admin 的判定与项目
// 是否存在无关（不查 projects 表）；调用方必须已解析过项目（例如先过 GetProjectForUser）。
func (d *DB) ProjectRole(userID, projectID string) (role string, ok bool, err error) {
	var siteRole string
	err = d.QueryRow(`SELECT role FROM users WHERE id = ?`, userID).Scan(&siteRole)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if err == nil && siteRole == "admin" {
		return "admin", true, nil
	}
	var memberRole string
	err = d.QueryRow(`SELECT role FROM project_members WHERE user_id = ? AND project_id = ?`, userID, projectID).Scan(&memberRole)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return memberRole, true, nil
}
