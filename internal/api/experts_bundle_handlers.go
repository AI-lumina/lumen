package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/experts"
	"lumen/internal/task"
)

func (s *Server) expertBlobPath(sha string) string {
	return filepath.Join(s.BlobDir, "expert-blobs", strings.ToLower(sha))
}

// WriteExpertBlob 按 SHA256 内容寻址原子写入专家包或头像文件（已存在直接复用去重）。
func WriteExpertBlob(blobRoot string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	dir := filepath.Join(blobRoot, "expert-blobs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, sha)
	if _, err := os.Stat(dst); err == nil {
		return sha, nil
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		// 并发写同一 SHA 时另一方可能已先落盘
		_ = os.Remove(tmpName)
		if _, statErr := os.Stat(dst); statErr == nil {
			return sha, nil
		}
		return "", err
	}
	return sha, nil
}

func canSeeExpertBlob(user *db.User, meta *db.HubExpertBlobMeta) bool {
	if user.Role == "admin" {
		return true
	}
	if meta.Status == task.ExpertStatusPublished {
		return true
	}
	return meta.AuthorID == user.ID
}

// handleHubExpertUploadBundle 接收 multipart 上传的 .tar.gz 专家压缩包，解析元数据、头像与专属技能清单并入库。
func (s *Server) handleHubExpertUploadBundle(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	r.Body = http.MaxBytesReader(w, r.Body, experts.MaxBundleBytes+1<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeValidation(w, task.ValidationErrors{{Field: "file", Reason: "required"}})
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, experts.MaxBundleBytes+1))
	if err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if len(data) > experts.MaxBundleBytes {
		writeErr(w, 413, "too_large")
		return
	}

	parsed, err := experts.ParseBundle(data, hdr.Filename)
	if err != nil {
		writeValidation(w, task.ValidationErrors{{Field: "file", Reason: err.Error()}})
		return
	}

	// 可选覆写分类或名称
	if cat := strings.TrimSpace(r.FormValue("category")); cat != "" {
		parsed.Expert.Category = strings.ToLower(cat)
	}
	if name := strings.TrimSpace(r.FormValue("name")); name != "" {
		parsed.Expert.Name = name
	}

	submit := r.FormValue("submit") == "1" || strings.EqualFold(r.FormValue("submit"), "true")
	if submit && user.Role == "admin" {
		if _, isBuiltin := experts.FindBuiltin(parsed.Expert.Slug); isBuiltin {
			writeErr(w, 409, "conflict")
			return
		}
	}

	if _, err := WriteExpertBlob(s.BlobDir, data); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	avatarSHA := ""
	if len(parsed.AvatarBytes) > 0 {
		avatarSHA, err = WriteExpertBlob(s.BlobDir, parsed.AvatarBytes)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
	}

	created, err := s.DB.CreateHubExpertFromBundle(db.CreateHubExpertBundleParams{
		AuthorID:        user.ID,
		IsSiteAdmin:     user.Role == "admin",
		Submit:          submit,
		Expert:          parsed.Expert,
		AvatarSHA256:    avatarSHA,
		AvatarMediaType: parsed.AvatarMediaType,
	})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, created)
}

// handleHubExpertAvatar 返回专家包的真实头像图片（带 ETag / 强缓存）。
func (s *Server) handleHubExpertAvatar(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	meta, err := s.DB.GetHubExpertBlobMeta(chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !canSeeExpertBlob(user, meta) {
		writeErr(w, 404, "not_found")
		return
	}
	if meta.AvatarSHA256 == "" || !blobSHARe.MatchString(meta.AvatarSHA256) {
		writeErr(w, 404, "not_found")
		return
	}
	etag := `"` + meta.AvatarSHA256 + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := os.Open(s.expertBlobPath(meta.AvatarSHA256))
	if err != nil {
		writeErr(w, 404, "not_found")
		return
	}
	defer f.Close()
	mt := meta.AvatarMediaType
	if mt == "" || !blobInlineMediaTypes[mt] {
		// 非安全内联图片（例如 SVG）强制下载语义
		if mt != "" {
			w.Header().Set("Content-Type", mt)
		}
		w.Header().Set("Content-Disposition", "attachment")
	} else {
		w.Header().Set("Content-Type", mt)
	}
	http.ServeContent(w, r, meta.AvatarSHA256, time.Time{}, f)
}

// handleHubExpertBundleDownload 下载专家 .tar.gz 归档供客户端解压到独立隔离目录。
func (s *Server) handleHubExpertBundleDownload(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	meta, err := s.DB.GetHubExpertBlobMeta(chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !canSeeExpertBlob(user, meta) {
		writeErr(w, 404, "not_found")
		return
	}
	if meta.BundleSHA256 == "" || !blobSHARe.MatchString(meta.BundleSHA256) {
		writeErr(w, 404, "not_found")
		return
	}
	f, err := os.Open(s.expertBlobPath(meta.BundleSHA256))
	if err != nil {
		writeErr(w, 404, "not_found")
		return
	}
	defer f.Close()
	if meta.Status == task.ExpertStatusPublished {
		_ = s.DB.IncrementHubExpertUsage(meta.ID)
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("X-Content-SHA256", meta.BundleSHA256)
	w.Header().Set("Content-Disposition", `attachment; filename="`+meta.Slug+`.tar.gz"`)
	http.ServeContent(w, r, meta.Slug+".tar.gz", time.Time{}, f)
}

// handleHubExpertBundleFile 按相对路径安全读取专家包内的单个文本文件（rules/references/skills/agents）。
func (s *Server) handleHubExpertBundleFile(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		writeValidation(w, task.ValidationErrors{{Field: "path", Reason: "required"}})
		return
	}
	meta, err := s.DB.GetHubExpertBlobMeta(chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !canSeeExpertBlob(user, meta) {
		writeErr(w, 404, "not_found")
		return
	}
	if meta.BundleSHA256 == "" {
		writeErr(w, 404, "not_found")
		return
	}
	tgz, err := os.ReadFile(s.expertBlobPath(meta.BundleSHA256))
	if err != nil {
		writeErr(w, 404, "not_found")
		return
	}
	content, err := experts.ReadBundleFile(tgz, relPath)
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	writeJSON(w, 200, map[string]any{
		"path":    relPath,
		"content": string(content),
	})
}
