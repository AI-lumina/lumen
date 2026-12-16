package uiconsole

// 桌面客户端本机专家管理端点：
//   - GET  /api/local/experts            列出本机独立目录（<StateDir>/experts/）已安装的专家及专属技能
//   - POST /api/local/experts/import     直接导入本地 .tar.gz 专家压缩包到本机隔离目录（可选同时提交团队发布）
//   - POST /api/local/experts/install    从服务端下载专家包并解压安装到本机隔离目录
//   - POST /api/local/experts/uninstall  卸载本机专家及其专属技能（整目录移除，不碰全局 skills 目录）

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/client"
	"lumen/internal/experts"
	"lumen/internal/task"
)

func (c *Console) localExpertStore() *experts.LocalStore {
	return experts.NewLocalStore(filepath.Join(c.opts.StateDir, "experts"))
}

func (c *Console) handleLocalExpertsList(w http.ResponseWriter, _ *http.Request) {
	list, err := c.localExpertStore().List()
	if err != nil {
		writeErrDetail(w, http.StatusInternalServerError, "local_experts_failed", err.Error())
		return
	}
	writeJSON(w, map[string]any{"experts": list})
}

func (c *Console) handleLocalExpertImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, experts.MaxBundleBytes+1<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "missing_file", "请选择 .tar.gz 专家压缩包")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, experts.MaxBundleBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	if len(data) > experts.MaxBundleBytes {
		writeErrDetail(w, http.StatusRequestEntityTooLarge, "too_large", "专家压缩包超过 64 MiB 上限")
		return
	}

	installed, err := c.localExpertStore().InstallFromTarGz(data, hdr.Filename)
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "invalid_bundle", err.Error())
		return
	}

	// 可选：同步上传到团队服务端（草稿或提交管理员审核）
	publishMode := strings.ToLower(strings.TrimSpace(r.FormValue("publish")))
	var published *task.CatalogExpert
	var publishErr string
	if publishMode == "submit" || publishMode == "draft" || publishMode == "1" || publishMode == "true" {
		if c.opts.LoadAuth != nil {
			if host, token, err := c.opts.LoadAuth(); err == nil && host != "" && token != "" {
				ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				submit := publishMode != "draft"
				up, uerr := client.UploadExpertBundle(ctx, host, token, hdr.Filename, data, submit)
				cancel()
				if uerr != nil {
					publishErr = uerr.Error()
				} else {
					published = up
				}
			} else {
				publishErr = "本机尚未登录服务器，已仅完成本机导入"
			}
		}
	}

	writeJSON(w, map[string]any{
		"installed":  installed,
		"published":  published,
		"publishErr": publishErr,
	})
}

func (c *Console) handleLocalExpertInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ref  string `json:"ref"`
		Slug string `json:"slug"`
	}
	if !readBody(w, r, &req) {
		return
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = strings.TrimSpace(req.Slug)
	}
	if ref == "" {
		writeErrDetail(w, http.StatusBadRequest, "missing_ref", "缺少专家标识")
		return
	}
	if c.opts.LoadAuth == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	host, token, err := c.opts.LoadAuth()
	if err != nil || host == "" || token == "" {
		writeErrDetail(w, http.StatusUnauthorized, "unauthorized", "尚未登录，请先登录服务器")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	tgz, err := client.DownloadExpertBundle(ctx, host, token, ref)
	if err != nil {
		if status, code, ok := client.APIErrorStatus(err); ok {
			writeErr(w, status, code)
			return
		}
		writeErrDetail(w, http.StatusBadGateway, "download_failed", "下载专家包失败："+err.Error())
		return
	}
	installed, err := c.localExpertStore().InstallFromTarGz(tgz, ref+".tar.gz")
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "invalid_bundle", err.Error())
		return
	}
	writeJSON(w, map[string]any{"installed": installed})
}

func (c *Console) handleLocalExpertUninstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Slug string `json:"slug"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := c.localExpertStore().Uninstall(req.Slug); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found")
			return
		}
		writeErrDetail(w, http.StatusBadRequest, "uninstall_failed", err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
