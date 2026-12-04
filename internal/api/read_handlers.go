package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

// handleListRepos 列出当前用户可见的仓库（存在至少一条可见 transcript）。
func (s *Server) handleListRepos(w http.ResponseWriter, r *http.Request) {
	repos, err := s.DB.ListVisibleRepos(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"repos": repos})
}

// handleListTranscripts 分页列出当前用户可见的 transcripts。
// query: repo（repo id，可选）、cursor（keyset 游标）、limit（1..100，默认 20）。
// mine（可选，值为 1 时只列本人上传的）。
func (s *Server) handleListTranscripts(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	var repoID *string
	if repo := q.Get("repo"); repo != "" {
		repoID = &repo
	}
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, 400, "bad_request")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	rows, err := s.DB.ListVisibleTranscripts(user.ID, repoID, q.Get("mine") == "1", q.Get("cursor"), limit)
	if errors.Is(err, db.ErrBadCursor) {
		writeErr(w, 400, "bad_request")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	next := ""
	if len(rows) == limit {
		next = db.TranscriptCursor(&rows[len(rows)-1])
	}
	writeJSON(w, 200, map[string]any{"transcripts": rows, "nextCursor": next})
}

// commitJSON 是详情页侧栏的 commit 视图。
type commitJSON struct {
	ID          string  `json:"id"`
	RepoPath    string  `json:"repoPath"`
	Sha         *string `json:"sha"`
	Title       *string `json:"title"`
	Branch      *string `json:"branch"`
	CommittedAt *int64  `json:"committedAt"`
}

// handleGetTranscript 返回行字段 + 落盘 transcript JSON 原文 + commits。
// 不可见与不存在统一 404（不泄露存在性）。
func (s *Server) handleGetTranscript(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	row, err := s.DB.GetTranscriptForUser(user.ID, id)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.BlobDir, "transcripts", row.UserID, row.ID+".json"))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	commits, err := s.listCommits(row.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, struct {
		*db.TranscriptRow
		Transcript json.RawMessage `json:"transcript"`
		Commits    []commitJSON    `json:"commits"`
	}{row, json.RawMessage(raw), commits})
}

func (s *Server) listCommits(transcriptRowID string) ([]commitJSON, error) {
	rows, err := s.DB.Query(`SELECT id, repo_path, sha, title, branch, committed_at
		FROM commits WHERE transcript_id = ? ORDER BY committed_at`, transcriptRowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []commitJSON{}
	for rows.Next() {
		var c commitJSON
		if err := rows.Scan(&c.ID, &c.RepoPath, &c.Sha, &c.Title, &c.Branch, &c.CommittedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
