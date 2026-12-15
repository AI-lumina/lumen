package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/redact"
	"lumen/internal/task"
)

// maxAttachmentBody 是上传请求体的上限：单个文件的上限再加 multipart 的开销。
const maxAttachmentBody = task.MaxAttachmentBytes + (1 << 20)

// handleAttachmentUpload 上传一个附件（multipart，文件字段名 file）。
//
// 闸门与 lumen mcp 的 task_attach 是同一份实现 redact.CheckAttachment（协作设计 §10.3）：
// 任务正文是别人写的，agent 会照着执行，所以不能靠模型判断什么该上传。
// 展示名优先取表单字段 name（网页上传用），否则取 multipart 的文件名；两种都经过清理。
func (s *Server) handleAttachmentUpload(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBody)
	file, header, err := r.FormFile("file")
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, 413, "body_too_large")
			return
		}
		writeErr(w, 400, "bad_multipart")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, task.MaxAttachmentBytes+1))
	if err != nil {
		writeErr(w, 400, "bad_multipart")
		return
	}
	if len(data) > task.MaxAttachmentBytes {
		writeErr(w, 413, "body_too_large")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = header.Filename
	}
	name = task.CleanFileName(name)
	if rej := redact.CheckAttachment(name, data); rej != nil {
		writeJSON(w, 400, map[string]any{"error": "attachment_rejected", "detail": rej})
		return
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	// 文件先落盘再写库：写库失败时留下一个没有引用的 blob 文件，无害；反过来会出现有记录没文件。
	if err := s.storeBlobBytes(sha, data); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	att, err := s.DB.AddAttachment(db.NewAttachment{
		TaskID: id, SHA256: sha, Name: name,
		MediaType:  normalizeBlobMediaType(header.Header.Get("Content-Type")),
		Size:       int64(len(data)),
		UploaderID: user.ID,
	})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, att)
}

// handleAttachmentDownload 按任务的可见性放行。附件不走 transcript_blobs，所以不看 blob 的
// 会话可见性。响应头与 handleBlobServe 同一套策略：白名单内的图片内联，其余强制下载。
func (s *Server) handleAttachmentDownload(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	att, err := s.DB.GetAttachmentForUser(user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	etag := `"` + att.SHA256 + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", att.SHA256))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", att.MediaType)
	disposition := "attachment"
	if blobInlineMediaTypes[att.MediaType] && strings.HasPrefix(att.MediaType, "image/") {
		disposition = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": att.Name}))
	// ServeContent 自动处理 HEAD 与 Range / If-* 条件请求。
	http.ServeContent(w, r, att.Name, time.Time{}, f)
}

// handleAttachmentDelete 删一个附件：上传者，或对该任务有管理权的人。
func (s *Server) handleAttachmentDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := s.DB.DeleteAttachmentForUser(user.ID, chi.URLParam(r, "id")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
