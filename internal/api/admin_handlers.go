package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/auth"
	"lumen/internal/db"
)

// adminUserRow 是 admin 列表的用户视图（不含 password_hash 等敏感列）。
type adminUserRow struct {
	ID          string  `json:"id"`
	Username    string  `json:"username"`
	DisplayName string  `json:"displayName"`
	Email       *string `json:"email"`
	Role        string  `json:"role"`
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`SELECT id, username, display_name, email, role FROM users ORDER BY created_at`)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer rows.Close()
	users := []adminUserRow{}
	for rows.Next() {
		var u adminUserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"users": users})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username == "" || len(in.Password) < 8 {
		writeErr(w, 400, "bad_request")
		return
	}
	// 用户名唯一（idx_users_username）：预检查已存在 → 409。
	if existing, _ := s.DB.GetUserByLogin(in.Username); existing != nil {
		writeErr(w, 409, "conflict")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	u, err := s.DB.CreateUser(db.CreateUserParams{
		Username: in.Username, DisplayName: in.DisplayName, PasswordHash: &hash,
	})
	if err != nil {
		// 预检查与插入之间存在竞态窗口，UNIQUE 冲突仍会落到这里 → 409。
		writeErr(w, 409, "conflict")
		return
	}
	writeJSON(w, 200, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func (s *Server) handleAdminSetRole(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		(in.Role != "admin" && in.Role != "member") {
		writeErr(w, 400, "bad_request")
		return
	}
	if _, err := s.DB.GetUser(id); errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err := s.DB.SetUserRole(id, in.Role); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAdminDeleteTranscript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := s.DB.Exec(`DELETE FROM transcripts WHERE id = ?`, id)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, 404, "not_found")
		return
	}
	// M1 不清理磁盘 blob 文件（blob 引用计数未实现，跨 transcript 共享 sha）；
	// commits / transcript_blobs 随 FK 级联删除，blobs 行保留待后续 GC。
	writeJSON(w, 200, map[string]any{"ok": true})
}
