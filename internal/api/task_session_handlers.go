package api

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/transcript"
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
// 只有会话的上传者本人、且是任务所在项目的成员才能做；不满足时与「不存在」同一个 404。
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

// handleTaskSessionUnlink 解除关联。写墓碑，不删行：标记不会把解除掉的关联再加回来（D25）。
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

// linkTaskMarkers 在 ingest 提交之后把会话里的任务标记落成关联（协作设计 §8.3）。
// 尽力而为：任何错误只记日志，不影响已经成功的 ingest——新子系统的问题不能让会话传不上来。
func (s *Server) linkTaskMarkers(userID, transcriptRowID string, msgs []transcript.Message) {
	ids := transcript.TaskMarkers(msgs)
	if len(ids) == 0 {
		return
	}
	linked, err := s.DB.LinkTaskMarkers(userID, transcriptRowID, ids)
	if err != nil {
		log.Printf("task markers: link %s by %s: %v", transcriptRowID, userID, err)
		return
	}
	if len(linked) > 0 {
		log.Printf("task markers: linked %s to %v", transcriptRowID, linked)
	}
}
