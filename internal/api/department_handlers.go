package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

func writeDeptErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrDeptNotFound), errors.Is(err, db.ErrNotFound):
		writeErr(w, 404, "not_found")
	case errors.Is(err, db.ErrDeptNameExists):
		writeErr(w, 409, "department_name_exists")
	case errors.Is(err, db.ErrDeptHasChildren):
		writeErr(w, 409, "department_has_children")
	case errors.Is(err, db.ErrDeptCycle):
		writeErr(w, 400, "department_cycle")
	case errors.Is(err, db.ErrDeptTooDeep):
		writeErr(w, 400, "department_too_deep")
	case errors.Is(err, db.ErrDeptBadName):
		writeErr(w, 400, "bad_request")
	default:
		writeErr(w, 500, "internal")
	}
}

// handleListDepartments GET /api/departments：所有已登录用户可读组织部门树与自己管辖的部门列表。
func (s *Server) handleListDepartments(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	nodes, err := s.DB.ListDepartments()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	managed, err := s.DB.ManagedDepartmentIDs(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{
		"departments":          nodes,
		"managedDepartmentIds": managed,
	})
}

// handleAdminCreateDepartment POST /api/admin/departments
func (s *Server) handleAdminCreateDepartment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		ParentID  *string `json:"parentId"`
		Name      string  `json:"name"`
		SortOrder int     `json:"sortOrder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	dep, err := s.DB.CreateDepartment(in.ParentID, in.Name, in.SortOrder)
	if err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"department": dep})
}

// handleAdminBatchCreateDepartments POST /api/admin/departments/batch-paths
func (s *Server) handleAdminBatchCreateDepartments(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Paths) == 0 || len(in.Paths) > 500 {
		writeErr(w, 400, "bad_request")
		return
	}
	created, nodes, err := s.DB.BatchCreateDepartmentPaths(in.Paths)
	if err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"created": created, "departments": nodes})
}

// handleAdminUpdateDepartment PATCH /api/admin/departments/{id}
func (s *Server) handleAdminUpdateDepartment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	var namePtr *string
	if v, ok := raw["name"]; ok {
		var sVal string
		if err := json.Unmarshal(v, &sVal); err != nil {
			writeErr(w, 400, "bad_request")
			return
		}
		namePtr = &sVal
	}
	var sortPtr *int
	if v, ok := raw["sortOrder"]; ok {
		var nVal int
		if err := json.Unmarshal(v, &nVal); err != nil {
			writeErr(w, 400, "bad_request")
			return
		}
		sortPtr = &nVal
	}
	var parentPtr *string
	setParent := false
	if v, ok := raw["parentId"]; ok {
		setParent = true
		if string(v) != "null" {
			var pVal string
			if err := json.Unmarshal(v, &pVal); err != nil {
				writeErr(w, 400, "bad_request")
				return
			}
			parentPtr = &pVal
		}
	}
	dep, err := s.DB.UpdateDepartment(id, namePtr, parentPtr, setParent, sortPtr)
	if err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"department": dep})
}

// handleAdminDeleteDepartment DELETE /api/admin/departments/{id}?reassignTo=...
func (s *Server) handleAdminDeleteDepartment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var reassign *string
	if r.URL.Query().Has("reassignTo") {
		v := r.URL.Query().Get("reassignTo")
		reassign = &v
	}
	if err := s.DB.DeleteDepartment(id, reassign); err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminSetDepartmentManagers PUT /api/admin/departments/{id}/managers
func (s *Server) handleAdminSetDepartmentManagers(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		UserIDs []string `json:"userIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := s.DB.SetDepartmentManagers(id, in.UserIDs); err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminSetUserDepartment PUT /api/admin/users/{id}/department
func (s *Server) handleAdminSetUserDepartment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DepartmentID *string `json:"departmentId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := s.DB.SetUserDepartment(id, in.DepartmentID); err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminBatchSetUsersDepartment POST /api/admin/users/batch-department
func (s *Server) handleAdminBatchSetUsersDepartment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		UserIDs      []string `json:"userIds"`
		DepartmentID *string  `json:"departmentId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.UserIDs) == 0 || len(in.UserIDs) > 1000 {
		writeErr(w, 400, "bad_request")
		return
	}
	updated, err := s.DB.BatchSetUsersDepartment(in.UserIDs, in.DepartmentID)
	if err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "updated": updated})
}

// handleAdminSetDeviceDepartment PUT /api/admin/devices/{id}/department
func (s *Server) handleAdminSetDeviceDepartment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DepartmentID *string `json:"departmentId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := s.DB.SetDeviceDepartment(id, in.DepartmentID); err != nil {
		writeDeptErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
