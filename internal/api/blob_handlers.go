package api

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

var blobSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// rowQuerier 同时被 *db.DB 与 *sql.Tx 满足，让同一可见性查询可用于事务内外。
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// blobVisible 判断 sha 是否关联到至少一条 userID 可见的 transcript
// （EXISTS(transcript_blobs JOIN transcripts 按 CanSee 谓词)）。
func blobVisible(q rowQuerier, userID, sha string) bool {
	var one int
	args := append([]any{sha}, db.CanSeeArgs(userID)...)
	err := q.QueryRow(`SELECT 1 FROM transcript_blobs tb
		JOIN transcripts t ON t.id = tb.transcript_id
		WHERE tb.sha256 = ? AND `+db.TranscriptCanSeeSQL+` LIMIT 1`, args...).Scan(&one)
	return err == nil
}

// handleBlobServe 服务 GET/HEAD /api/blobs/{sha}：
// 未知 sha → 404；存在但无可见关联 transcript → 403；可见 → 按存的 media_type 回源文件。
func (s *Server) handleBlobServe(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	sha := strings.ToLower(chi.URLParam(r, "sha"))
	if !blobSHARe.MatchString(sha) {
		writeErr(w, 404, "not_found")
		return
	}
	var mediaType string
	err := s.DB.QueryRow(`SELECT media_type FROM blobs WHERE sha256 = ?`, sha).Scan(&mediaType)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if !blobVisible(s.DB, user.ID, sha) {
		writeErr(w, 403, "forbidden")
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", sha))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer f.Close()
	if mediaType != "" {
		w.Header().Set("Content-Type", mediaType)
	}
	// ServeContent 自动处理 HEAD（只写头不写 body）与 Range/If-* 条件请求。
	http.ServeContent(w, r, sha, time.Time{}, f)
}
