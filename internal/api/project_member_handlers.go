package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
	"lumen/internal/transcript"
)

// handleMemberAdd 加成员；已是成员时改角色。body {"username": "...", "role": "member"}。
// 按用户名精确查找，不提供搜索接口。
func (s *Server) handleMemberAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Role == "" {
		in.Role = "member"
	}
	if !task.ValidRole(in.Role) {
		writeValidation(w, task.ValidationErrors{{Field: "role", Reason: "unknown role"}})
		return
	}
	target, err := s.DB.GetUserByLogin(strings.TrimSpace(in.Username))
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "unknown_user")
		return
	}
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	s.setMemberRole(w, user, id, target.ID, in.Role)
}

// handleMemberRole 改成员的角色：body {"role": "admin"}。
// 不是成员的返回 404——改角色不会顺手把人加进来。
func (s *Server) handleMemberRole(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	targetID := chi.URLParam(r, "userId")
	member, err := s.DB.ProjectHasMember(id, targetID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !member {
		writeErr(w, 404, "not_found")
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !task.ValidRole(in.Role) {
		writeValidation(w, task.ValidationErrors{{Field: "role", Reason: "unknown role"}})
		return
	}
	s.setMemberRole(w, user, id, targetID, in.Role)
}

// setMemberRole 写入角色并返回更新后的项目。
func (s *Server) setMemberRole(w http.ResponseWriter, actor *db.User, projectID, userID, role string) {
	if err := s.DB.SetProjectMember(projectID, userID, role, actor.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err := s.DB.GetProjectForUser(actor.ID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleMemberRemove 移除成员。移掉的是最后一名项目管理员时返回 400 last_admin。
func (s *Server) handleMemberRemove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.RemoveProjectMember(id, chi.URLParam(r, "userId"), user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleProjectRepoAdd 把仓库挂到项目上：body {"repo": "<remote URL 或 host/owner/repo>"}。
// 两种写法都归一成与 watcher 相同的小写 host/owner/repo——两边用同一个函数。
func (s *Server) handleProjectRepoAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in struct {
		Repo string `json:"repo"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	repo := transcript.NormalizeRepo(in.Repo)
	if repo == "" {
		writeValidation(w, task.ValidationErrors{{Field: "repo", Reason: "unrecognized remote"}})
		return
	}
	repoID, err := s.DB.EnsureRepo(repo)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if err := s.DB.AddProjectRepo(id, repoID, user.ID); err != nil {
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

// handleProjectRepoRemove 把仓库从项目上摘掉。
func (s *Server) handleProjectRepoRemove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.RemoveProjectRepo(id, chi.URLParam(r, "repoId"), user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
