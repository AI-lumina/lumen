package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

func (s *Server) projectForWrite(w http.ResponseWriter, userID, projectID string) *task.Project {
	role, archived, err := s.DB.CheckProjectAccess(userID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return nil
	}
	if archived {
		writeErr(w, 403, "read_only")
		return nil
	}
	return &task.Project{ID: projectID, Role: role}
}

func (s *Server) validateTodoRefs(userID, projectID string, in task.TodoUpdate) (task.ValidationErrors, *task.Task, error) {
	var errs task.ValidationErrors
	if in.AssigneeIDs != nil {
		for _, uid := range *in.AssigneeIDs {
			member, err := s.DB.ProjectHasMember(projectID, uid)
			if err != nil {
				return nil, nil, err
			}
			if !member {
				errs = append(errs, task.ValidationError{Field: "assigneeIds", Reason: "not a project member"})
			}
		}
	}
	if in.SourceTaskID != nil && strings.TrimSpace(*in.SourceTaskID) != "" {
		tk, err := s.DB.GetTaskForUser(userID, strings.TrimSpace(*in.SourceTaskID))
		if errors.Is(err, db.ErrNotFound) {
			errs = append(errs, task.ValidationError{Field: "sourceTaskId", Reason: "not a visible task"})
			return errs, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		if tk.ProjectID != projectID {
			errs = append(errs, task.ValidationError{Field: "sourceTaskId", Reason: "task belongs to another project"})
			return errs, nil, nil
		}
		return errs, tk, nil
	}
	return errs, nil, nil
}

func (s *Server) handleTodosList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListTodosForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"todos": rows})
}

func (s *Server) handleTodoCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	var in task.TodoUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if errs, _, err := s.validateTodoRefs(user.ID, projectID, in); err != nil {
		writeCollabErr(w, err)
		return
	} else if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	td, err := s.DB.CreateTodo(db.CreateTodoParams{ProjectID: projectID, CreatedBy: user.ID, Fields: in})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, td)
}

func (s *Server) handleTodoUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	var in task.TodoUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if errs, _, err := s.validateTodoRefs(user.ID, projectID, in); err != nil {
		writeCollabErr(w, err)
		return
	} else if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	td, err := s.DB.UpdateTodoForUser(user.ID, projectID, chi.URLParam(r, "todoId"), in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, td)
}

func (s *Server) handleTodoDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	if err := s.DB.DeleteTodoForUser(user.ID, projectID, chi.URLParam(r, "todoId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func validateAssetInput(in task.AssetUpdate) task.ValidationErrors {
	errs := in.Validate(true)
	if in.URL != nil && strings.TrimSpace(*in.URL) != "" {
		u, err := url.ParseRequestURI(strings.TrimSpace(*in.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "file") {
			errs = append(errs, task.ValidationError{Field: "url", Reason: "invalid URL"})
		}
	}
	if in.Kind != nil && *in.Kind == task.AssetLink &&
		(in.URL == nil || strings.TrimSpace(*in.URL) == "") {
		errs = append(errs, task.ValidationError{Field: "url", Reason: "required for link"})
	}
	if in.Kind != nil && *in.Kind != task.AssetLink &&
		(in.Path == nil || strings.TrimSpace(*in.Path) == "") &&
		(in.URL == nil || strings.TrimSpace(*in.URL) == "") {
		errs = append(errs, task.ValidationError{Field: "path", Reason: "path or URL required"})
	}
	return errs
}

func (s *Server) handleAssetsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListAssetsForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"assets": rows})
}

func (s *Server) handleAssetCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	var in task.AssetUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := validateAssetInput(in); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	a, err := s.DB.CreateAsset(user.ID, projectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, a)
}

func (s *Server) handleAssetUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	var in task.AssetUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	a, err := s.DB.UpdateAssetForUser(user.ID, projectID, chi.URLParam(r, "assetId"), in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) handleAssetDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.projectForWrite(w, user.ID, projectID) == nil {
		return
	}
	if err := s.DB.DeleteAssetForUser(user.ID, projectID, chi.URLParam(r, "assetId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleExpertsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListExpertsForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"experts": rows})
}

func (s *Server) handleExpertCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	var in task.ExpertUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	e, err := s.DB.CreateExpert(user.ID, projectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, e)
}

func (s *Server) handleExpertUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	var in task.ExpertUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	e, err := s.DB.UpdateExpertForUser(user.ID, projectID, chi.URLParam(r, "expertId"), in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, e)
}

func (s *Server) handleExpertDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	if err := s.DB.DeleteExpertForUser(user.ID, projectID, chi.URLParam(r, "expertId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSkillsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListSkillsForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"skills": rows})
}

func (s *Server) handleSkillCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	var in task.SkillUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	sk, err := s.DB.CreateSkill(user.ID, projectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, sk)
}

func (s *Server) handleSkillUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	var in task.SkillUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	sk, err := s.DB.UpdateSkillForUser(user.ID, projectID, chi.URLParam(r, "skillId"), in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, sk)
}

func (s *Server) handleSkillDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, projectID) == nil {
		return
	}
	if err := s.DB.DeleteSkillForUser(user.ID, projectID, chi.URLParam(r, "skillId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTaskCollaboratorsList(w http.ResponseWriter, r *http.Request) {
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	rows, err := s.DB.ListTaskCollaborators(UserFrom(r).ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"collaborators": rows})
}

func (s *Server) handleTaskCollaboratorSet(w http.ResponseWriter, r *http.Request) {
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		UserID string `json:"userId"`
		Role   string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Role == "" {
		in.Role = string(task.CollaboratorParticipant)
	}
	role := task.CollaboratorRole(in.Role)
	if !role.Valid() {
		writeValidation(w, task.ValidationErrors{{Field: "role", Reason: "unknown role"}})
		return
	}
	if strings.TrimSpace(in.UserID) == "" {
		writeValidation(w, task.ValidationErrors{{Field: "userId", Reason: "required"}})
		return
	}
	if err := s.DB.SetTaskCollaborator(UserFrom(r).ID, id, in.UserID, role); err != nil {
		writeCollabErr(w, err)
		return
	}
	rows, err := s.DB.ListTaskCollaborators(UserFrom(r).ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"collaborators": rows})
}

func (s *Server) handleTaskCollaboratorRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.RemoveTaskCollaborator(UserFrom(r).ID, id, chi.URLParam(r, "userId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
