package uiconsole

import (
	"errors"
	"net/http"

	"lumen/internal/pull"
)

// ─── 会话同步到本地（设计 2026-12-10-session-pull-design.md §6）────────────────
// 实现不在壳里：Opts.PullPreview / PullCodex 由 cmd 层接上 internal/pull（与
// `lumen pull` 同一条实现链）。这里只管登录态、参数与错误码到 HTTP 状态的映射。

// handlePullPreview：GET /api/pull/preview?transcriptId=<会话行 id> —— 这条会话
// 能不能同步、建议写到哪个目录、以前同步过没有。
func (c *Console) handlePullPreview(w http.ResponseWriter, r *http.Request) {
	host, token, ok := c.pullAuth(w)
	if !ok {
		return
	}
	if c.opts.PullPreview == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	pv, err := c.opts.PullPreview(r.Context(), host, token, r.URL.Query().Get("transcriptId"))
	if err != nil {
		writePullError(w, err)
		return
	}
	writeJSON(w, pv)
}

// handlePull：POST /api/pull {transcriptId, cwd}。串行化：同步账本是整读整写的
// 一个文件，壳里同时来两个同步会互相覆盖。
func (c *Console) handlePull(w http.ResponseWriter, r *http.Request) {
	host, token, ok := c.pullAuth(w)
	if !ok {
		return
	}
	if c.opts.PullCodex == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	var req struct {
		TranscriptID string `json:"transcriptId"`
		Cwd          string `json:"cwd"`
	}
	if !readBody(w, r, &req) {
		return
	}
	c.pullMu.Lock()
	defer c.pullMu.Unlock()
	res, err := c.opts.PullCodex(r.Context(), host, token, req.TranscriptID, req.Cwd)
	if err != nil {
		writePullError(w, err)
		return
	}
	writeJSON(w, res)
}

// pullAuth 取登录态；没有就按 401 答（界面的请求层会带用户去登录）。
func (c *Console) pullAuth(w http.ResponseWriter) (host, token string, ok bool) {
	host, token, err := c.opts.LoadAuth()
	if err != nil || host == "" {
		writeErr(w, http.StatusUnauthorized, "not_logged_in")
		return "", "", false
	}
	return host, token, true
}

// writePullError：pull.Error 带着状态码、错误码与人话，原样变成应答；别的错误是壳
// 这一层的意外。
func writePullError(w http.ResponseWriter, err error) {
	var pe *pull.Error
	if errors.As(err, &pe) {
		writeErrDetail(w, pe.Status, pe.Code, pe.Message)
		return
	}
	writeErrDetail(w, http.StatusInternalServerError, pull.CodeInternal, "同步失败："+err.Error())
}
