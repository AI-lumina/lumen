package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// handleTaskSessions 列出任务的关联会话——只含调用者看得见的——与看不见的数量。
func (s *Server) handleTaskSessions(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if _, err := s.DB.GetTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	s.writeSessionList(w, user.ID, id)
}

// handleTaskSessionLink 手工关联：body {"transcriptId": "<transcripts 的行 id>"}。
// 只有会话的上传者本人、是任务所在项目的成员、且会话归属这个项目（上传者把会话所在的目录
// 关联到了项目）才能做；不满足时与「不存在」同一个 404。
func (s *Server) handleTaskSessionLink(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		TranscriptID string `json:"transcriptId"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if _, err := s.DB.GetTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	if _, err := s.DB.LinkSessionForUser(user.ID, id, in.TranscriptID); err != nil {
		writeCollabErr(w, err)
		return
	}
	s.writeSessionList(w, user.ID, id)
}

// handleTaskSessionUnlink 解除关联。写墓碑，不删行（db.UnlinkSessionForUser）。
func (s *Server) handleTaskSessionUnlink(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.UnlinkSessionForUser(user.ID, id, chi.URLParam(r, "transcriptId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) writeSessionList(w http.ResponseWriter, userID, taskID string) {
	sessions, hidden, err := s.DB.ListTaskSessionsForUser(userID, taskID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sessions": sessions, "hiddenSessions": hidden})
}
