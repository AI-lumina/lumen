package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/auth"
	"lumen/internal/db"
)

// adminUserRow 是 admin 列表的用户视图（不含 password_hash 等敏感列）。
type adminUserRow struct {
	ID             string  `json:"id"`
	Username       string  `json:"username"`
	DisplayName    string  `json:"displayName"`
	Email          *string `json:"email"`
	Role           string  `json:"role"`
	DepartmentID   *string `json:"departmentId,omitempty"`
	DepartmentPath string  `json:"departmentPath,omitempty"`
	CreatedAt      int64   `json:"createdAt"` // unix 毫秒
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	deptPaths, err := s.DB.DepartmentPathMap()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	rows, err := s.DB.Query(`SELECT id, username, display_name, email, role, department_id, created_at FROM users ORDER BY created_at`)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer rows.Close()
	users := []adminUserRow{}
	for rows.Next() {
		var u adminUserRow
		var deptID sql.NullString
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &deptID, &u.CreatedAt); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if deptID.Valid && deptID.String != "" {
			v := deptID.String
			u.DepartmentID = &v
			u.DepartmentPath = deptPaths[v]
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
		Username     string  `json:"username"`
		Password     string  `json:"password"`
		DisplayName  string  `json:"displayName"`
		DepartmentID *string `json:"departmentId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username == "" || len(in.Password) < 8 {
		writeErr(w, 400, "bad_request")
		return
	}
	if in.DepartmentID != nil && strings.TrimSpace(*in.DepartmentID) != "" {
		if _, err := s.DB.GetDepartment(strings.TrimSpace(*in.DepartmentID)); err != nil {
			writeDeptErr(w, err)
			return
		}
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
	if in.DepartmentID != nil && strings.TrimSpace(*in.DepartmentID) != "" {
		if err := s.DB.SetUserDepartment(u.ID, in.DepartmentID); err != nil {
			writeDeptErr(w, err)
			return
		}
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
	// 唯一 admin 降级为 member 会让系统失去全部 admin（bootstrap 不可恢复）——拒绝。
	if in.Role == "member" {
		target, err := s.DB.GetUser(id)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if target.Role == "admin" {
			n, err := s.DB.CountAdmins()
			if err != nil {
				writeErr(w, 500, "internal")
				return
			}
			if n <= 1 {
				writeErr(w, 400, "last_admin")
				return
			}
		}
	}
	if err := s.DB.SetUserRole(id, in.Role); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAdminDeleteTranscript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var userID sql.NullString
	err := s.DB.QueryRow(`SELECT user_id FROM transcripts WHERE id = ?`, id).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	res, err := s.DB.Exec(`DELETE FROM transcripts WHERE id = ?`, id)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, 404, "not_found")
		return
	}
	if s.BlobDir != "" {
		s.removeTranscriptJSON(id, userID.String)
	}
	// M1 不清理磁盘 blob 文件（blob 引用计数未实现，跨 transcript 共享 sha）；
	// commits / transcript_blobs 随 FK 级联删除，blobs 行保留待后续 GC。
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- ACL 矩阵（admin UI 全量读写）----

type aclUserRow struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type aclRepoRow struct {
	ID           string `json:"id"`
	Repo         string `json:"repo"`
	LastActivity *int64 `json:"lastActivity"`
}

func (s *Server) scanACLUsers() ([]aclUserRow, error) {
	rows, err := s.DB.Query(`SELECT id, username, role FROM users ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aclUserRow{}
	for rows.Next() {
		var u aclUserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.Role); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Server) scanACLRepos() ([]aclRepoRow, error) {
	rows, err := s.DB.Query(`SELECT id, repo, last_activity FROM repos ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aclRepoRow{}
	for rows.Next() {
		var rp aclRepoRow
		if err := rows.Scan(&rp.ID, &rp.Repo, &rp.LastActivity); err != nil {
			return nil, err
		}
		out = append(out, rp)
	}
	return out, rows.Err()
}

// handleAdminGetACL 返回全量矩阵：{"users":[{id,username,role}],"repos":[{id,repo,lastActivity}],"grants":[[uid,rid],...]}。
func (s *Server) handleAdminGetACL(w http.ResponseWriter, r *http.Request) {
	grants, err := s.DB.ListAllACL()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	users, err := s.scanACLUsers()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	repos, err := s.scanACLRepos()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	gs := make([][]string, 0, len(grants))
	for _, g := range grants {
		gs = append(gs, []string{g.UserID, g.RepoID})
	}
	writeJSON(w, 200, map[string]any{"users": users, "repos": repos, "grants": gs})
}

// handleAdminPutACL 全量替换矩阵：body {"grants":[["<uid>","<rid>"],...]}。
// 先批量校验 uid/rid 都在库（任一缺失 → 400 unknown_ref 报第一个违规者），再 SyncACL。
func (s *Server) handleAdminPutACL(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Grants [][]string `json:"grants"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	grants := make([]db.Grant, 0, len(in.Grants))
	seen := map[db.Grant]bool{}
	userIDs := []string{}
	repoIDs := []string{}
	userSet := map[string]bool{}
	repoSet := map[string]bool{}
	for _, pair := range in.Grants {
		if len(pair) != 2 || pair[0] == "" || pair[1] == "" {
			writeErr(w, 400, "bad_request")
			return
		}
		g := db.Grant{UserID: pair[0], RepoID: pair[1]}
		if seen[g] {
			continue
		}
		seen[g] = true
		grants = append(grants, g)
		if !userSet[g.UserID] {
			userSet[g.UserID] = true
			userIDs = append(userIDs, g.UserID)
		}
		if !repoSet[g.RepoID] {
			repoSet[g.RepoID] = true
			repoIDs = append(repoIDs, g.RepoID)
		}
	}
	users, err := s.existingIDs("users", userIDs)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	repos, err := s.existingIDs("repos", repoIDs)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	for _, g := range grants { // 按提交顺序报第一个违规者
		if !users[g.UserID] {
			writeJSON(w, 400, map[string]string{"error": "unknown_ref", "detail": "user:" + g.UserID})
			return
		}
		if !repos[g.RepoID] {
			writeJSON(w, 400, map[string]string{"error": "unknown_ref", "detail": "repo:" + g.RepoID})
			return
		}
	}
	if err := s.DB.SyncACL(grants); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// existingIDs 返回 table 中实际存在的 id 集合（table 只来自固定字面量，非用户输入）。
func (s *Server) existingIDs(table string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.DB.Query(`SELECT id FROM `+table+` WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ---- 用户管理：重置密码 / 删除用户 ----

// handleAdminResetPassword admin 直接设置目标用户密码（≥8 位；未知 id → 404），
// 成功后吊销该用户全部会话。
func (s *Server) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Password) < 8 {
		writeErr(w, 400, "bad_request")
		return
	}
	if _, err := s.DB.GetUser(id); errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	} else if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if err := s.DB.UpdatePassword(id, hash); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 密码被 admin 重置 → 吊销该用户全部会话（旧 token 立即失效）
	if _, err := s.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, id); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminDeleteUser 删除用户：自删 → 400 cannot_delete_self；目标为 admin 且
// 仅剩一名 admin → 400 last_admin；未知 id → 404。sessions/repo_acl 由 FK 级联清理。
func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if UserFrom(r).ID == id {
		writeErr(w, 400, "cannot_delete_self")
		return
	}
	target, err := s.DB.GetUser(id)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if target.Role == "admin" {
		n, err := s.DB.CountAdmins()
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if n <= 1 {
			writeErr(w, 400, "last_admin")
			return
		}
	}
	if err := s.DB.DeleteUser(id); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
