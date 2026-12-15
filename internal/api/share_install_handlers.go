// 安装侧端点（主设计 §8）。指令创建、指令状态、版本定义与 SKILL.md 预览在
// prot 组（cookie 或 Bearer）；归档下载与安装上报在 dev 组（只认 Bearer，§6）。
package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/share"
)

// maxInstallsBody 是一次安装上报的体量上限（200 条 × 每条几百字节，富余即可）。
const maxInstallsBody = 1 << 20

// handleShareInstall 建安装指令（POST /api/shares/{kind}/{id}/install）。
// body: {"deviceId": "..."}。
func (s *Server) handleShareInstall(w http.ResponseWriter, r *http.Request) {
	s.handleInstallJob(w, r, "install")
}

// handleShareUninstall 建卸载指令（POST /api/shares/{kind}/{id}/uninstall）。
func (s *Server) handleShareUninstall(w http.ResponseWriter, r *http.Request) {
	s.handleInstallJob(w, r, "uninstall")
}

// handleInstallJob 是两类指令的共同路径：设备必须属于当前用户、分享必须存在
// （install 还要求对 owner 可见——都在 DB 层以 ErrNotFound 表达，404 不泄露
// 存在性）；分享还没有已发布版本 → ErrBadRequest → 400。
func (s *Server) handleInstallJob(w http.ResponseWriter, r *http.Request, kind string) {
	user := UserFrom(r)
	shareKind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	if shareKind != share.KindSkill && shareKind != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DeviceID string `json:"deviceId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.DeviceID == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	var (
		jobID   string
		version int
		err     error
	)
	if kind == "install" {
		jobID, version, err = s.DB.CreateInstallJob(user.ID, in.DeviceID, id, shareKind)
	} else {
		jobID, err = s.DB.CreateUninstallJob(user.ID, in.DeviceID, id, shareKind)
	}
	if err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"jobId": jobID, "version": version})
}

// handleJobStatus 指令状态（GET /api/jobs/{id}，前端导入轮询用）。只有设备
// 所有者可读（§8）；别人的指令 404，不泄露存在性。
func (s *Server) handleJobStatus(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	job, err := s.DB.GetJob(chi.URLParam(r, "id"))
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if job.UserID != user.ID {
		writeErr(w, 404, "not_found")
		return
	}
	out := share.DeviceJobStatus{ID: job.ID, Kind: job.Kind, ShareID: job.ShareID, State: job.State}
	if job.Result != "" {
		var res share.JobResult
		if json.Unmarshal([]byte(job.Result), &res) == nil {
			out.Status, out.Detail = res.Status, res.Detail
		}
	}
	writeJSON(w, 200, out)
}

// handleShareVersion 版本定义（GET /api/shares/{kind}/{id}/versions/{v}）。
// 设备装 MCP 与网页确认框都从这里取。可见性经 GetShareRow（唯一谓词）。
func (s *Server) handleShareVersion(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if chi.URLParam(r, "kind") != share.KindSkill && chi.URLParam(r, "kind") != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	if _, err := s.DB.GetShareRow(user.ID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	// 仅本机可用按定义现算（与设备扫描同一个判定函数），不另存一列。
	localOnly := false
	if det.Kind == share.KindMCP {
		var spec share.MCPSpec
		if json.Unmarshal([]byte(det.Definition), &spec) == nil {
			localOnly = share.MCPLocalOnly(spec)
		}
	}
	writeJSON(w, 200, share.ShareVersion{
		Kind: det.Kind, Name: det.Name, Version: det.Version,
		ContentSHA: det.ContentSHA, ArchiveSHA: det.ArchiveSHA,
		Definition: det.Definition, Size: det.Size,
		Secrets:   decodeStringArray(det.Secrets),
		LocalOnly: localOnly,
	})
}

// handleShareVersionPreview 是 skill 版本的 SKILL.md 正文（网页确认框用，
// 主设计 §9）。服务端从 BlobDir 的归档里抽 SKILL.md——归档在发布时已经
// 过服务端深扫，这里没有新风险面。MCP 没有归档，404。
func (s *Server) handleShareVersionPreview(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if chi.URLParam(r, "kind") != share.KindSkill {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	if _, err := s.DB.GetShareRow(user.ID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if det.ArchiveSHA == "" {
		writeErr(w, 404, "not_found")
		return
	}
	etag := `"` + det.ArchiveSHA + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", det.ArchiveSHA))
	if err != nil {
		writeErr(w, 404, "not_found") // 文件没了（不应发生）按不存在处理
		return
	}
	defer f.Close()
	body, ok, err := share.ExtractArchiveFile(f, "SKILL.md")
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if !ok {
		writeErr(w, 404, "not_found")
		return
	}
	writeJSON(w, 200, map[string]any{"skillMd": string(body)})
}

// handleDeviceArchive 下载 skill 包（GET /api/shares/{kind}/{id}/versions/{v}/archive，
// dev 组：只认 Bearer）。上限 20MB（包在发布时就被 BuildArchive 限住，这里是
// 二道门）。blobs 表行问题（S2 验收 §8 待办 1）的裁决：**不补 blobs 行，按值
// 直接读 BlobDir/blobs/<archive_sha> 文件**——skill 包没有 media_type 语义、
// 永远是下载，不走 transcript 的可见性查询；此裁决记入验收记录。
func (s *Server) handleDeviceArchive(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	if chi.URLParam(r, "kind") != share.KindSkill {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	id := chi.URLParam(r, "id")
	// 可见性：唯一谓词，以设备所有者视角
	if _, err := s.DB.GetShareRow(dev.UserID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if det.ArchiveSHA == "" || !blobSHARe.MatchString(det.ArchiveSHA) {
		writeErr(w, 404, "not_found")
		return
	}
	etag := `"` + det.ArchiveSHA + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", det.ArchiveSHA))
	if err != nil {
		writeErr(w, 404, "not_found")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() > share.MaxArchiveBytes {
		writeErr(w, 413, "too_large")
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-SHA", det.ArchiveSHA)
	http.ServeContent(w, r, "archive.tar.gz", time.Time{}, f)
}

// handleDeviceInstalls 安装状态全量上报（PUT /api/device/installs，dev 组）。
// 行白名单校验在 API 层；未知 share_id 的行由 DB 层静默丢弃（分享被删而设备
// 未卸载时，上报不得给它建行）。
func (s *Server) handleDeviceInstalls(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxInstallsBody)
	var in []share.InstallReport
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if len(in) > 200 {
		writeErr(w, 400, "bad_request")
		return
	}
	for _, rep := range in {
		if rep.ShareID == "" || len(rep.ShareID) > 64 ||
			!share.ValidInstallState(rep.State) || rep.Version < 1 || len(rep.Detail) > 2000 {
			writeErr(w, 400, "bad_request")
			return
		}
		for _, a := range rep.Agents {
			if !slices.Contains(share.SupportedAgents, a) {
				writeErr(w, 400, "bad_request")
				return
			}
		}
	}
	if err := s.DB.ReplaceDeviceInstalls(dev.ID, in); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// decodeStringArray 解 secrets 的 JSON 数组原文；坏 JSON 返回空数组（库值
// 全部出自我们自己的写入，这里只是防御）。
func decodeStringArray(raw string) []string {
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []string{}
	}
	return out
}
