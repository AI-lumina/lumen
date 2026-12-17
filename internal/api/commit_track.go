package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"lumen/internal/db"
)

func (s *Server) handleCommitTrack(w http.ResponseWriter, r *http.Request) {
	ownerUserID, deviceID := s.resolveCaptureOwner(r)
	if ownerUserID == nil && deviceID == nil {
		writeErr(w, 401, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		TranscriptID string `json:"transcript_id"`
		RepoPath     string `json:"repo_path"`
		Timestamp    string `json:"timestamp"`
		CommitSha    string `json:"commit_sha"`
		CommitTitle  string `json:"commit_title"`
		Branch       string `json:"branch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		in.TranscriptID == "" || in.RepoPath == "" || in.Timestamp == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	var rowID string
	var err error
	if ownerUserID != nil {
		err = s.DB.QueryRow(`SELECT id FROM transcripts WHERE user_id=? AND transcript_id=?`,
			*ownerUserID, in.TranscriptID).Scan(&rowID)
	} else {
		err = s.DB.QueryRow(`SELECT id FROM transcripts WHERE device_id=? AND user_id IS NULL AND transcript_id=?`,
			*deviceID, in.TranscriptID).Scan(&rowID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "not_found")
		return
	} else if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	ts, err := time.Parse(time.RFC3339, in.Timestamp)
	if err != nil {
		ts = time.Now()
	}
	_, err = s.DB.Exec(`INSERT INTO commits (id, transcript_id, repo_path, sha, title, branch, committed_at, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		db.NewID(), rowID, in.RepoPath, in.CommitSha, in.CommitTitle, in.Branch,
		ts.UnixMilli(), time.Now().UnixMilli())
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
