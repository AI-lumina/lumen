package uiconsole

// 壳内登录 / 注销（设计 §3）。登录态只有一份：界面的登录态就是这台设备的登录态，
// 不另设「界面会话」——壳里登录 = `lumen login`，采集进程随之可用；退出 =
// `lumen logout`。

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"lumen/internal/client"
)

type shellInfoResponse struct {
	Shell        bool   `json:"shell"`
	Host         string `json:"host,omitempty"`
	DefaultHost  string `json:"defaultHost,omitempty"`
	LoggedIn     bool   `json:"loggedIn"`
	WatchRunning bool   `json:"watchRunning"`
}

func (c *Console) defaultHost() string {
	if c.opts.DefaultHost == nil {
		return ""
	}
	return strings.TrimSpace(c.opts.DefaultHost())
}

// handleShellInfo GET /api/shell：壳信息。LoggedIn 只看凭据在不在（不打服务器）；
// 凭据是否还有效由界面经 /api/me 判断，两边口径一致。
func (c *Console) handleShellInfo(w http.ResponseWriter, _ *http.Request) {
	host, token, err := c.opts.LoadAuth()
	res := shellInfoResponse{Shell: true, DefaultHost: c.defaultHost(), WatchRunning: c.watcherRunning()}
	if err == nil && host != "" && token != "" {
		res.Host, res.LoggedIn = host, true
	}
	writeJSON(w, res)
}

type loginRequest struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleShellLogin POST /api/shell/login {host?, username, password}：向服务器换
// token 并落成本机凭据。host 省略时沿用当前配置，再没有就用 defaults.json 的默认地址。
//
// 错误口径：地址形态不对 → 400 bad_server_address；服务器说凭据错 → 原样透传它的
// 状态码与 error 码（401 invalid_credentials）；连不上 → 502 server_unreachable。
// 响应里绝不回显 token——它只进 keyring。
func (c *Console) handleShellLogin(w http.ResponseWriter, r *http.Request) {
	if c.opts.Login == nil || c.opts.SaveAuth == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	var req loginRequest
	if !readBody(w, r, &req) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "username_password_required")
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		if cur, _, err := c.opts.LoadAuth(); err == nil && cur != "" {
			host = cur
		} else {
			host = c.defaultHost()
		}
	}
	host, err := client.ValidateHost(host)
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "bad_server_address", err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	token, user, err := c.opts.Login(ctx, host, username, req.Password)
	cancel()
	if err != nil {
		if status, code, ok := client.APIErrorStatus(err); ok {
			writeErr(w, status, code)
			return
		}
		writeErrDetail(w, http.StatusBadGateway, "server_unreachable", "连不上服务器 "+host+"："+err.Error())
		return
	}
	if err := c.opts.SaveAuth(host, token); err != nil {
		writeErrDetail(w, http.StatusInternalServerError, "save_auth_failed", "登录成功但保存本机凭据失败："+err.Error())
		return
	}
	// 登录成功后拉起后台采集（打开客户端时 cmd 层已经试过一次；未登录时那次会跳过）。
	// 失败不影响登录本身：界面照常可用，状态页会显示 watcher 未运行。
	if c.opts.StartWatcher != nil {
		if err := c.opts.StartWatcher(); err != nil {
			log.Printf("lumen ui: 登录成功，但后台采集启动失败：%v", err)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "host": host, "user": user})
}

// handleShellLogout POST /api/shell/logout：先停后台采集，再 = `lumen logout`——
// 吊销服务端会话（尽力而为）、清本机凭据、清采集指纹。watcher 内存里握着这份
// 凭据，不能边跑边清：通过注入的 StopWatcher（watcher.Stop）请它退出后再继续。
// 没有停止通道（测试 / 极老版本）时保持 409 watcher_running。
func (c *Console) handleShellLogout(w http.ResponseWriter, r *http.Request) {
	if c.watcherRunning() {
		if c.opts.StopWatcher == nil {
			writeErrDetail(w, http.StatusConflict, "watcher_running",
				"后台采集（watcher）正在运行，且没有停止通道：请先停止采集再退出登录")
			return
		}
		if err := c.opts.StopWatcher(); err != nil {
			writeErrDetail(w, http.StatusConflict, "watcher_running",
				"后台采集未能停止："+err.Error())
			return
		}
	}
	host, token, err := c.opts.LoadAuth()
	if err == nil && host != "" && token != "" {
		if c.opts.Logout != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			logoutErr := c.opts.Logout(ctx, host, token)
			cancel()
			if logoutErr != nil {
				// 服务器不可达 / 会话已失效：不阻塞本地清理，旧会话到服务端过期前自然失效
				log.Printf("lumen ui: 服务端吊销未完成（%v）；仍继续清除本机状态。", logoutErr)
			}
		}
		if c.opts.ClearAuth == nil {
			writeErr(w, http.StatusInternalServerError, "not_configured")
			return
		}
		if err := c.opts.ClearAuth(host); err != nil {
			writeErrDetail(w, http.StatusInternalServerError, "clear_auth_failed", err.Error())
			return
		}
		if c.opts.ClearLocalState != nil {
			if err := c.opts.ClearLocalState(); err != nil {
				writeErrDetail(w, http.StatusInternalServerError, "clear_local_state_failed", err.Error())
				return
			}
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// GET /api/ui-theme → {"theme":"dark"|"light"}；POST {"theme":…} 写进
// settings.json（跨启动记忆）。壳不能依赖 localStorage（每次启动换 origin），
// 设备本机的 settings.json 是界面偏好的正确落点；服务器网页没有这个端点，
// 界面自行降级为标签页内记忆。
func (c *Console) handleUITheme(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		settings, err := c.loadSettingsOr500(w)
		if err != nil {
			return
		}
		writeJSON(w, map[string]string{"theme": settings.UITheme()})
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Theme string `json:"theme"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if req.Theme != client.ThemeDark && req.Theme != client.ThemeLight {
		writeErrDetail(w, http.StatusBadRequest, "bad_theme", `theme 只能是 "dark" 或 "light"`)
		return
	}
	settings, err := c.loadSettingsOr500(w)
	if err != nil {
		return
	}
	settings.Theme = req.Theme
	if !c.saveSettings(w, settings) {
		return
	}
	writeJSON(w, map[string]string{"theme": req.Theme})
}

// loadSettingsOr500 读 settings.json；失败时已写好 500，返回 false。
func (c *Console) loadSettingsOr500(w http.ResponseWriter) (*client.Settings, error) {
	if c.opts.LoadSettings == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return nil, errors.New("uiconsole: LoadSettings 未注入")
	}
	settings, err := c.opts.LoadSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return nil, err
	}
	return settings, nil
}

// saveSettings 写回 settings.json；失败时已写好 500，返回 false。
func (c *Console) saveSettings(w http.ResponseWriter, settings *client.Settings) bool {
	if c.opts.SaveSettings == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return false
	}
	if err := c.opts.SaveSettings(settings); err != nil {
		writeErr(w, http.StatusInternalServerError, "写 settings.json 失败："+err.Error())
		return false
	}
	return true
}
