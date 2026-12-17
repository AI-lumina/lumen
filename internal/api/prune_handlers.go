package api

import (
	"encoding/json"
	"net/http"
	"strings"
)

// pruneRequest 是 POST /api/transcripts/prune 的请求体。
type pruneRequest struct {
	TranscriptIDs []string `json:"transcriptIds"`
}

// handlePruneTranscripts 按会话 id 删除当前用户自己的 transcript 行（只删本人；
// 管理员也不能替别人删）。用于清理历史误采的 Codex subagent 线程：这些行不是
// 用户会话，Codex 客户端的项目视图里也不显示。一次最多 1000 个。
func (s *Server) handlePruneTranscripts(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var req pruneRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.TranscriptIDs) == 0 {
		writeErr(w, 400, "bad_request")
		return
	}
	if len(req.TranscriptIDs) > 1000 {
		writeErr(w, 400, "too_many")
		return
	}
	seen := make(map[string]bool, len(req.TranscriptIDs))
	ids := make([]string, 0, len(req.TranscriptIDs))
	for _, id := range req.TranscriptIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeJSON(w, 200, map[string]any{"deleted": 0})
		return
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	args := make([]any, 0, len(ids)+1)
	args = append(args, user.ID)
	for _, id := range ids {
		args = append(args, id)
	}
	var rowIDs []string
	if s.BlobDir != "" {
		rows, err := s.DB.Query(`SELECT id FROM transcripts WHERE user_id=? AND transcript_id IN (`+placeholders+`)`, args...)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		for rows.Next() {
			var rid string
			if err := rows.Scan(&rid); err != nil {
				rows.Close()
				writeErr(w, 500, "internal")
				return
			}
			rowIDs = append(rowIDs, rid)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			writeErr(w, 500, "internal")
			return
		}
		rows.Close()
	}
	res, err := s.DB.Exec(`DELETE FROM transcripts WHERE user_id=? AND transcript_id IN (`+placeholders+`)`, args...)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	n, _ := res.RowsAffected()
	if s.BlobDir != "" && n > 0 {
		for _, rid := range rowIDs {
			s.removeTranscriptJSON(rid, user.ID)
		}
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}
