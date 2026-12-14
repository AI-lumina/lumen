package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// handleProjectsList 列出我可见的项目。
func (s *Server) handleProjectsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListProjectsForUser(UserFrom(r).ID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"projects": rows})
}

// handleProjectCreate 建项目：任何登录用户都可以，创建者成为项目管理员。
// 项目不授予任何仓库可见性（D12 默认），所以放开创建不会暴露任何东西。
func (s *Server) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in task.ProjectUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	pr, err := s.DB.CreateProject(db.CreateProjectParams{
		Name: *in.Name, Description: strOf(in.Description), Goal: strOf(in.Goal), CreatedBy: user.ID})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, pr)
}

// handleProjectGet 取项目。不可见与不存在同一个 404。
func (s *Server) handleProjectGet(w http.ResponseWriter, r *http.Request) {
	pr, err := s.DB.GetProjectForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectUpdate 改项目的基本字段与「关联即同意」开关（项目管理员）。
func (s *Server) handleProjectUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in task.ProjectUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if _, err := s.DB.UpdateProjectFields(id, in, user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectArchive 归档项目，之后只读（项目管理员）。
func (s *Server) handleProjectArchive(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.ArchiveProject(id, user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleProjectDelete 删除项目。还有任务时返回 400 project_has_tasks——有历史的项目只能归档。
func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.DeleteProject(id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
