package api

import (
	"net/http"
)

// handleGetVisibilityWindow GET /api/admin/visibility-window：
// 当前查看时间下限（sinceMs，null = 未设置）与影响面（总会话数 / 该时间之后活跃的条数）。
func (s *Server) handleGetVisibilityWindow(w http.ResponseWriter, r *http.Request) {
	ms, set, err := s.DB.GetSessionVisibilitySince()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	window := int64(0)
	var since any
	if set {
		since = ms
		window = ms
	}
	total, visible, err := s.DB.CountTranscriptsForWindow(window)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{
		"sinceMs": since, "totalSessions": total, "visibleSessions": visible,
	})
}

// handleSetVisibilityWindow PUT /api/admin/visibility-window
// body {"sinceMs": <unix 毫秒>} 设置；{"sinceMs": null}（或缺失）清除 = 全部可见。
func (s *Server) handleSetVisibilityWindow(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SinceMs *int64 `json:"sinceMs"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.SinceMs != nil && *in.SinceMs < 0 {
		writeErr(w, 400, "bad_request")
		return
	}
	ms := int64(0)
	if in.SinceMs != nil {
		ms = *in.SinceMs
	}
	if err := s.DB.SetSessionVisibilitySince(ms); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
