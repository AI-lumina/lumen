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
	"lumen/internal/transcript"
)

var blobSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// handleBlobExists 服务 POST /api/blobs/exists：批量问「这些 blob 你有吗、我看得见
// 吗」。判定与逐个 HEAD /api/blobs/<sha> 返回 200 完全一致——blobs 行存在且有可见
// transcript 关联（transcript_blobs 对 blobs 有外键，所以「有可见关联」已蕴含前者）。
// 客户端上传前用它取代逐个 HEAD：图片多的会话少跑几十轮往返。可见性仍只经
// TranscriptCanSeeSQL 这一个谓词。
func (s *Server) handleBlobExists(w http.ResponseWriter, r *http.Request) {
	var req transcript.BlobExistsRequest
	if !decodeJSON(w, r, &req) || len(req.Shas) > transcript.BlobExistsMaxShas {
		writeErr(w, 400, "bad_request")
		return
	}
	dev := DeviceFrom(r)
	user := UserFrom(r)
	seen := make(map[string]bool, len(req.Shas))
	shas := make([]string, 0, len(req.Shas))
	for _, sha := range req.Shas {
		sha = strings.ToLower(sha)
		if !blobSHARe.MatchString(sha) {
			writeErr(w, 400, "bad_request")
			return
		}
		if !seen[sha] {
			seen[sha] = true
			shas = append(shas, sha)
		}
	}
	out := transcript.BlobExistsResponse{Existing: []string{}}
	if len(shas) == 0 {
		writeJSON(w, 200, out)
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(shas)), ",")
	args := make([]any, 0, len(shas)+5)
	for _, sha := range shas {
		args = append(args, sha)
	}
	var query string
	if dev != nil && dev.UserID == "" {
		// 未绑定设备态：仅查本设备未归属会话关联的 blob，严禁跨设备/跨用户探测。
		args = append(args, dev.ID)
		query = `SELECT DISTINCT tb.sha256 FROM transcript_blobs tb
			JOIN transcripts t ON t.id = tb.transcript_id
			WHERE tb.sha256 IN (` + placeholders + `) AND t.device_id = ? AND t.user_id IS NULL`
	} else {
		// 用户态，或已绑定设备跑 watcher 上传去重查询（与 handleIngest 的 checkBlobRefs 口径一致）。
		var uid string
		if dev != nil {
			uid = dev.UserID
		} else if user != nil {
			uid = user.ID
		} else {
			writeErr(w, 401, "unauthorized")
			return
		}
		args = append(args, db.CanSeeArgs(uid)...)
		query = `SELECT DISTINCT tb.sha256 FROM transcript_blobs tb
			JOIN transcripts t ON t.id = tb.transcript_id
			WHERE tb.sha256 IN (` + placeholders + `) AND ` + db.TranscriptCanSeeSQL
	}
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		out.Existing = append(out.Existing, sha)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}

// blobInlineMediaTypes 是允许原样存储并内联回放的 media_type 白名单。
// 其余一律收敛为 application/octet-stream（下载语义）：text/html 等可执行类型
// 在 API 同源下内联渲染会构成存储型 XSS（media_type 由客户端 Content-Type 可控）。
var blobInlineMediaTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
	"text/plain": true,
}

// normalizeBlobMediaType 收敛客户端声明的 Content-Type：小写化、剥参数、白名单外
// 强制 application/octet-stream。存储与服务回放共用同一策略。
func normalizeBlobMediaType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if blobInlineMediaTypes[ct] {
		return ct
	}
	return "application/octet-stream"
}

// rowQuerier 同时被 *db.DB 与 *sql.Tx 满足，让同一可见性查询可用于事务内外。
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// storeBlobBytes 把字节按内容寻址落到 BlobDir/blobs/<sha>。transcript 的 blob
// （ingest）与 skill 的包（share 草稿，archive_sha 同时是 blobs 主键，主设计 §5）
// 共用同一目录与同一写法。
func (s *Server) storeBlobBytes(sha string, data []byte) error {
	dir := filepath.Join(s.BlobDir, "blobs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, sha), data, 0o644)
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

// blobVisibleForDevice 判断 sha 是否关联到至少一条该设备未归属（user_id IS NULL）的 transcript。
// 无论设备当前是否已绑定用户，通过 device_token 读 blob 均严禁泄露已归属用户的图片。
func blobVisibleForDevice(q rowQuerier, deviceID, sha string) bool {
	var one int
	err := q.QueryRow(`SELECT 1 FROM transcript_blobs tb
		JOIN transcripts t ON t.id = tb.transcript_id
		WHERE tb.sha256 = ? AND t.device_id = ? AND t.user_id IS NULL LIMIT 1`, sha, deviceID).Scan(&one)
	return err == nil
}

// handleBlobServe 服务 GET/HEAD /api/blobs/{sha}：
// 未知 sha → 404；存在但无可见关联 transcript → 403；可见 → 按存的 media_type 回源文件。
func (s *Server) handleBlobServe(w http.ResponseWriter, r *http.Request) {
	dev := DeviceFrom(r)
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
	var visible bool
	if dev != nil {
		visible = blobVisibleForDevice(s.DB, dev.ID, sha)
	} else if user != nil {
		visible = blobVisible(s.DB, user.ID, sha)
	}
	if !visible {
		writeErr(w, 403, "forbidden")
		return
	}
	etag := `"` + sha + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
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
	// 白名单外交付下载语义。不按 image/* 前缀放行，避免 image/svg+xml 之类可执行
	// XML 绕过（白名单外的 image 类型同样强制下载）；旧存储行可能是白名单收紧前的值。
	if !blobInlineMediaTypes[mediaType] {
		w.Header().Set("Content-Disposition", "attachment")
	}
	// ServeContent 自动处理 HEAD（只写头不写 body）与 Range/If-* 条件请求。
	http.ServeContent(w, r, sha, time.Time{}, f)
}

// etagMatches 检查 If-None-Match 请求头是否命中当前 ETag（支持逗号分隔列表与弱比较）。
func etagMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	if strings.TrimSpace(header) == "*" {
		return true
	}
	norm := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == etag || strings.TrimPrefix(p, "W/") == norm {
			return true
		}
	}
	return false
}
