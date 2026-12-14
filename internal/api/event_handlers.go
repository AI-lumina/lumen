package api

import (
	"net/http"
	"strconv"

	"lumen/internal/db"
)

// handleEventsList 列出我可见的动态，最新在前。
// query: project、task、scope=all|me、cursor、limit（1..100，缺省 30）。
func (s *Server) handleEventsList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	limit := 30
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeErr(w, 400, "bad_request")
			return
		}
		limit = n
	}
	scope := q.Get("scope")
	if scope != "" && scope != "all" && scope != "me" {
		writeErr(w, 400, "bad_request")
		return
	}
	events, next, err := s.DB.ListEvents(db.EventQuery{
		UserID: user.ID, ProjectID: q.Get("project"), TaskID: q.Get("task"),
		Scope: scope, Cursor: q.Get("cursor"), Limit: limit,
	})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"events": events, "nextCursor": next})
}
