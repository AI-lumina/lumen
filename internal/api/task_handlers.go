package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// handleTasksList 列出我可见的任务摘要。
// query: project、status、assignee=me、label、deleted=1（回收站）。
func (s *Server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	f := db.TaskFilter{UserID: user.ID, ProjectID: q.Get("project"), Label: q.Get("label"),
		Deleted: q.Get("deleted") == "1"}
	if v := q.Get("status"); v != "" {
		f.Status = task.Status(v)
		if !f.Status.Valid() {
			writeErr(w, 400, "bad_request")
			return
		}
	}
	if v := q.Get("assignee"); v != "" {
		if v != "me" {
			writeErr(w, 400, "bad_request")
			return
		}
		f.Assignee = user.ID
	}
	rows, err := s.DB.ListTasksForUser(f)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tasks": rows})
}

// handleTaskCreate 在项目里建任务：项目成员与站点 admin 都可以。
// 处理人必须是项目成员、仓库必须是项目仓库，否则 400 并指向对应字段。
func (s *Server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	var in task.TaskUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if pr.ArchivedAt != nil {
		writeErr(w, 403, "read_only")
		return
	}
	errs, err := s.checkTaskRefs(projectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	tk, err := s.DB.CreateTask(db.NewTask{ProjectID: projectID, CreatedBy: user.ID, Fields: in})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, tk)
}

// checkTaskRefs 校验被设置的处理人是项目成员、仓库是项目仓库。
func (s *Server) checkTaskRefs(projectID string, in task.TaskUpdate) (task.ValidationErrors, error) {
	var errs task.ValidationErrors
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		member, err := s.DB.ProjectHasMember(projectID, *in.AssigneeID)
		if err != nil {
			return nil, err
		}
		if !member {
			errs = append(errs, task.ValidationError{Field: "assigneeId", Reason: "not a project member"})
		}
	}
	if in.RepoID != nil && *in.RepoID != "" {
		has, err := s.DB.ProjectHasRepo(projectID, *in.RepoID)
		if err != nil {
			return nil, err
		}
		if !has {
			errs = append(errs, task.ValidationError{Field: "repoId", Reason: "not a project repo"})
		}
	}
	return errs, nil
}

// handleTaskGet 返回任务全文与它的评论、附件、关联会话、提交。
// 关联会话与提交里的每一条都过了会话谓词：任务可见不等于会话可见（D12）。
func (s *Server) handleTaskGet(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	tk, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	comments, err := s.DB.ListComments(id, 50)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	attachments, err := s.DB.ListAttachments(id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	sessions, hidden, err := s.DB.ListTaskSessionsForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	commits, err := s.listTaskCommits(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, struct {
		*task.Task
		Comments       []task.Comment     `json:"comments"`
		Attachments    []task.Attachment  `json:"attachments"`
		Sessions       []task.SessionLink `json:"sessions"`
		HiddenSessions int                `json:"hiddenSessions"`
		Commits        []commitJSON       `json:"commits"`
	}{tk, comments, attachments, sessions, hidden, commits})
}

// listTaskCommits 列出关联会话回读到的提交。每条提交都要过会话谓词——提交标题来自会话输出，
// 没有仓库 ACL 的项目成员不能借任务页看到（D12）。
func (s *Server) listTaskCommits(userID, taskID string) ([]commitJSON, error) {
	args := append([]any{taskID}, db.CanSeeArgs(userID)...)
	rows, err := s.DB.Query(`SELECT c.id, c.repo_path, c.sha, c.title, c.branch, c.committed_at
		FROM commits c
		JOIN task_sessions lnk ON lnk.transcript_id = c.transcript_id
		JOIN transcripts t ON t.id = c.transcript_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND `+db.TranscriptCanSeeSQL+`
		ORDER BY COALESCE(c.committed_at, c.created_at), c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []commitJSON{}
	for rows.Next() {
		var c commitJSON
		if err := rows.Scan(&c.ID, &c.RepoPath, &c.Sha, &c.Title, &c.Branch, &c.CommittedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// handleTaskUpdate 改任务：缺省的字段不改，空值清空。任何项目成员都可以改。
func (s *Server) handleTaskUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in task.TaskUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	old, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	errs, err := s.checkTaskRefs(old.ProjectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	tk, _, err := s.DB.UpdateTaskForUser(user.ID, id, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, tk)
}

// handleTaskDelete 把任务移进回收站；handleTaskRestore 取回来。创建者或项目管理员可以。
func (s *Server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTaskRestore(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.RestoreTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleTaskBrief 返回任务简报的文本。渲染只有 task.Brief 这一处，lumen mcp 以后也取同一个结果。
func (s *Server) handleTaskBrief(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	tk, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"brief": task.Brief(tk)})
}
