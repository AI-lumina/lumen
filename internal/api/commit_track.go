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
	user := UserFrom(r)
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
		http.Error(w, `{"error":"bad_request"}`, 400)
		return
	}
	var rowID string
	err := s.DB.QueryRow(`SELECT id FROM transcripts WHERE user_id=? AND transcript_id=?`,
		user.ID, in.TranscriptID).Scan(&rowID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, `{"error":"not_found"}`, 404)
		return
	} else if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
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
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
