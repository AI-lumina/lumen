package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/task"
)

// handleCommentAdd 给任务加评论：body {"body": "..."}。任何项目成员都可以。
func (s *Server) handleCommentAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := task.ValidateComment(in.Body); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	c, err := s.DB.AddComment(user.ID, id, in.Body)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, c)
}

// handleCommentEdit 改评论正文：作者，或对该任务有管理权的人。
func (s *Server) handleCommentEdit(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := task.ValidateComment(in.Body); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if err := s.DB.EditCommentForUser(user.ID, chi.URLParam(r, "id"), in.Body); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleCommentDelete 删评论：作者，或对该任务有管理权的人。
func (s *Server) handleCommentDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := s.DB.DeleteCommentForUser(user.ID, chi.URLParam(r, "id")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
