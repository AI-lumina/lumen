package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// decodeJSON 把请求体解到 v；失败时已写 400 bad_request，返回 false。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, 400, "bad_request")
		return false
	}
	return true
}

// writeValidation 写 400 validation_failed，detail 是 [{field, reason}]。
func writeValidation(w http.ResponseWriter, errs task.ValidationErrors) {
	writeJSON(w, 400, map[string]any{"error": "validation_failed", "detail": errs})
}

// writeCollabErr 把 db 层的哨兵错误映射成状态码；其余一律 500 internal。
func writeCollabErr(w http.ResponseWriter, err error) {
	code, errCode := 500, "internal"
	switch {
	case errors.Is(err, db.ErrNotFound), errors.Is(err, db.ErrTaskDeleted):
		code, errCode = 404, "not_found"
	case errors.Is(err, db.ErrForbidden):
		code, errCode = 403, "forbidden"
	case errors.Is(err, db.ErrBadCursor):
		code, errCode = 400, "bad_request"
	case errors.Is(err, db.ErrReadOnly):
		code, errCode = 403, "read_only"
	case errors.Is(err, db.ErrLastProjectAdmin):
		code, errCode = 400, "last_admin"
	case errors.Is(err, db.ErrProjectHasTasks):
		code, errCode = 400, "project_has_tasks"
	case errors.Is(err, db.ErrConflict):
		code, errCode = 409, "conflict"
	case errors.Is(err, db.ErrAttachmentLimit):
		code, errCode = 400, "attachment_limit"
	case errors.Is(err, db.ErrAttachmentTooLarge):
		code, errCode = 413, "body_too_large"
	default:
		// 兜底分支吃掉的错误原来只留下「internal」三个字，等于不可排障——记一条
		// 日志（2026-12-06 GUI 冒烟撞到一次无人能解释的 PATCH 500，靠它定位）。
		log.Printf("lumen-server: collab 500: %v", err)
	}
	writeErr(w, code, errCode)
}

// requireProjectAdmin 轻量校验调用者能管理项目：项目管理员或站点 admin，且项目未归档。
// 失败时已写好响应，返回 nil。
func (s *Server) requireProjectAdmin(w http.ResponseWriter, userID, projectID string) *task.Project {
	role, archived, err := s.DB.CheckProjectAccess(userID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return nil
	}
	if role != "admin" {
		writeErr(w, 403, "forbidden")
		return nil
	}
	if archived {
		writeErr(w, 403, "read_only")
		return nil
	}
	return &task.Project{ID: projectID, Role: role}
}

// taskIDParam 取路径里的任务 id；格式不对的直接 404，不进数据库。
func taskIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !task.ValidID(id) {
		writeErr(w, 404, "not_found")
		return "", false
	}
	return id, true
}

// strOf 返回指针指向的值，nil 时为空串。
func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
