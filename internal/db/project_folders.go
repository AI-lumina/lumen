package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"lumen/internal/task"
)

// projectFolderSQL 是「会话归属项目」的唯一判定：上传者把这个会话所在的目录关联到了项目。
// 作用于别名为 t 的 transcripts 表，占位符是项目 id。项目会话列表与手工挂任务的资格都只看
// 这一处；归属本身不改变会话的可见性——那只在 TranscriptCanSeeSQL 里定义。
const projectFolderSQL = `EXISTS (SELECT 1 FROM project_folders pf
	WHERE pf.project_id = ? AND pf.user_id = t.user_id AND pf.folder = COALESCE(t.cwd, ''))`

// listProjectFolders 列出项目已关联的目录：谁的目录、目录是什么、这个人在该目录下有多少会话。
func (d *DB) listProjectFolders(projectID string) ([]task.ProjectFolder, error) {
	rows, err := d.Query(`SELECT pf.id, u.id, u.username, u.display_name, pf.folder,
		(SELECT COUNT(*) FROM transcripts t WHERE t.user_id = pf.user_id AND COALESCE(t.cwd, '') = pf.folder),
		pf.created_at
		FROM project_folders pf
		JOIN users u ON u.id = pf.user_id
		WHERE pf.project_id = ?
		ORDER BY pf.created_at, u.username, pf.folder`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.ProjectFolder{}
	for rows.Next() {
		var f task.ProjectFolder
		if err := rows.Scan(&f.ID, &f.User.ID, &f.User.Username, &f.User.DisplayName, &f.Folder,
			&f.Sessions, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// AddProjectFolder 把调用者的目录关联到项目；重复关联是空操作。
// 调用前 handler 已确认调用者是项目成员、项目未归档。不是成员的插入会被复合外键挡下
// （0010 迁移），成员被移出项目时关联随之删除。
func (d *DB) AddProjectFolder(projectID, userID, folder string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO project_folders (id, project_id, user_id, folder, created_at)
		VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`, NewID(), projectID, userID, folder, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertEvent(tx, projectID, nil, userID, "project_folder_added",
			map[string]any{"user_id": userID, "folder": folder}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveProjectFolder 解除调用者自己的目录关联；不是自己的（或不存在）返回 ErrNotFound。
// 已经挂到任务上的会话关联不受影响：那是上传者另外做的决定，只由 TA 自己解除。
func (d *DB) RemoveProjectFolder(projectID, userID, folderID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var folder string
	err = tx.QueryRow(`SELECT folder FROM project_folders
		WHERE id = ? AND project_id = ? AND user_id = ?`, folderID, projectID, userID).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_folders WHERE id = ?`, folderID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, userID, "project_folder_removed",
		map[string]any{"user_id": userID, "folder": folder}); err != nil {
		return err
	}
	return tx.Commit()
}

// TaskLinksInProject 返回这批会话在项目里已挂到的任务，按会话行 id 分组（组内按关联时间）。
// 调用方已确认观看者看得到项目：项目里的任务对成员本来就可见，这里不再按人过滤。
func (d *DB) TaskLinksInProject(projectID string, transcriptIDs []string) (map[string][]task.TaskRef, error) {
	out := map[string][]task.TaskRef{}
	if len(transcriptIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(transcriptIDs)+1)
	args = append(args, projectID)
	for _, id := range transcriptIDs {
		args = append(args, id)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(transcriptIDs)), ",")
	rows, err := d.Query(`SELECT ts.transcript_id, k.id, k.title, k.status
		FROM task_sessions ts
		JOIN tasks k ON k.id = ts.task_id
		WHERE k.project_id = ? AND k.deleted_at IS NULL AND ts.removed_at IS NULL
		  AND ts.transcript_id IN (`+placeholders+`)
		ORDER BY ts.created_at, k.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var transcriptID string
		var ref task.TaskRef
		if err := rows.Scan(&transcriptID, &ref.ID, &ref.Title, &ref.Status); err != nil {
			return nil, err
		}
		out[transcriptID] = append(out[transcriptID], ref)
	}
	return out, rows.Err()
}

// TranscriptTasks 是会话侧「关联任务」要的全部状态（GET /api/transcripts/{id}/tasks）。
type TranscriptTasks struct {
	// Owned：调用者是上传者。只有 TA 能改这条会话挂到了哪些任务。
	Owned bool `json:"owned"`
	// Tasks：当前关联、且调用者看得到的任务（任务没进回收站，所在项目对调用者可见）。
	Tasks []task.TranscriptTask `json:"tasks"`
	// Projects：Owned 时才有——会话归属的（未归档）项目与它底下可挂的任务。
	Projects []task.ProjectTaskCandidates `json:"projects"`
}

// TranscriptTasks 取会话的任务关联状态。不可见与不存在都返回 ErrNotFound：不是上传者的人
// 必须本来就看得到这条会话，否则连「它挂没挂任务」都不告诉。
func (d *DB) TranscriptTasks(userID, transcriptRowID string) (*TranscriptTasks, error) {
	var owned bool
	var folder string
	err := d.QueryRow(`SELECT t.user_id = ?, COALESCE(t.cwd, '') FROM transcripts t WHERE t.id = ?`,
		userID, transcriptRowID).Scan(&owned, &folder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !owned && !d.CanSeeTranscript(userID, transcriptRowID) {
		return nil, ErrNotFound
	}
	out := &TranscriptTasks{Owned: owned, Tasks: []task.TranscriptTask{}, Projects: []task.ProjectTaskCandidates{}}

	// 只列调用者看得到的任务（ProjectCanSeeSQL）：看得到这条会话，不代表能多看到一个任务。
	args := []any{transcriptRowID}
	args = append(args, ProjectCanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT k.id, k.title, k.status, k.project_id, p.name, ts.how, ts.created_at
		FROM task_sessions ts
		JOIN tasks k ON k.id = ts.task_id
		JOIN projects p ON p.id = k.project_id
		WHERE ts.transcript_id = ? AND ts.removed_at IS NULL AND k.deleted_at IS NULL
		  AND `+ProjectCanSeeSQL+`
		ORDER BY ts.created_at DESC, k.id`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var l task.TranscriptTask
		if err := rows.Scan(&l.ID, &l.Title, &l.Status, &l.ProjectID, &l.ProjectName, &l.How, &l.LinkedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out.Tasks = append(out.Tasks, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if !owned {
		return out, nil
	}

	// 可挂的任务 = 会话归属的每个未归档项目底下的任务。目录关联要求成员身份（复合外键），
	// 所以这些项目里的任务对上传者一定可见。
	rows, err = d.Query(`SELECT p.id, p.name FROM project_folders pf
		JOIN projects p ON p.id = pf.project_id AND p.archived_at IS NULL
		WHERE pf.user_id = ? AND pf.folder = ?
		ORDER BY p.name, p.id`, userID, folder)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p task.ProjectTaskCandidates
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			rows.Close()
			return nil, err
		}
		p.Tasks = []task.TaskRef{}
		out.Projects = append(out.Projects, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(out.Projects) == 0 {
		return out, nil
	}
	index := make(map[string]int, len(out.Projects))
	args = make([]any, 0, len(out.Projects))
	for i, p := range out.Projects {
		index[p.ID] = i
		args = append(args, p.ID)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(out.Projects)), ",")
	rows, err = d.Query(`SELECT id, title, status, project_id FROM tasks
		WHERE deleted_at IS NULL AND project_id IN (`+placeholders+`)
		ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref task.TaskRef
		var projectID string
		if err := rows.Scan(&ref.ID, &ref.Title, &ref.Status, &projectID); err != nil {
			return nil, err
		}
		if i, ok := index[projectID]; ok {
			out.Projects[i].Tasks = append(out.Projects[i].Tasks, ref)
		}
	}
	return out, rows.Err()
}
