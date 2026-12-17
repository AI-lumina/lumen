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
	DeviceReady  bool   `json:"deviceReady"`
	DeviceID     string `json:"deviceId,omitempty"`
	WatchRunning bool   `json:"watchRunning"`
}

func (c *Console) defaultHost() string {
	if c.opts.DefaultHost == nil {
		return ""
	}
	return strings.TrimSpace(c.opts.DefaultHost())
}

// normalizeHostForCompare 归一化两个服务器地址用于等值比较（去空白/尾斜杠、补全 scheme、
// 统一转小写；ValidateHost 已保证合法地址仅含 scheme://host[:port]）。
func normalizeHostForCompare(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if h, err := client.ValidateHost(raw); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(strings.TrimRight(raw, "/"))
}

// handleShellInfo GET /api/shell：壳信息。LoggedIn 只看凭据在不在（不打服务器）；
// 凭据是否还有效由界面经 /api/me 判断，两边口径一致。
func (c *Console) handleShellInfo(w http.ResponseWriter, _ *http.Request) {
	res := shellInfoResponse{Shell: true, DefaultHost: c.defaultHost(), WatchRunning: c.watcherRunning()}
	if c.opts.LoadAuth != nil {
		if host, token, err := c.opts.LoadAuth(); err == nil && host != "" && token != "" {
			res.Host, res.LoggedIn = host, true
		}
	}
	if res.Host == "" {
		res.Host = c.configuredHost()
	}
	if res.Host != "" && c.opts.LoadDeviceAuth != nil {
		if devID, devTok, err := c.opts.LoadDeviceAuth(res.Host); err == nil && devTok != "" {
			res.DeviceReady = true
			res.DeviceID = devID
		}
	}
	writeJSON(w, res)
}

type serverRequest struct {
	Host string `json:"host"`
}

// handleShellServer POST /api/shell/server {host}：未登录或本机设置页修改/保存服务器地址，
// 持久化 server.json，尽力完成免登录设备注册并按需重启/拉起后台 watcher。
// 已登录状态下禁止直接切换到另一台服务器（返回 409 already_logged_in），防止旧服务器令牌残留。
func (c *Console) handleShellServer(w http.ResponseWriter, r *http.Request) {
	var req serverRequest
	if !readBody(w, r, &req) {
		return
	}
	host, err := client.ValidateHost(req.Host)
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "bad_server_address", err.Error())
		return
	}
	host = strings.ToLower(host)
	if c.opts.LoadAuth != nil {
		if authedHost, authedTok, aErr := c.opts.LoadAuth(); aErr == nil && authedHost != "" && authedTok != "" {
			if normalizeHostForCompare(authedHost) != normalizeHostForCompare(host) {
				writeErrDetail(w, http.StatusConflict, "already_logged_in", "请先退出当前账号后再修改服务器地址")
				return
			}
		}
	}
	if c.opts.SaveServerHost == nil {
		writeErr(w, http.StatusInternalServerError, "not_configured")
		return
	}
	prevHost := normalizeHostForCompare(c.currentTargetHost())
	if err := c.opts.SaveServerHost(host); err != nil {
		writeErrDetail(w, http.StatusInternalServerError, "save_server_failed", err.Error())
		return
	}

	var deviceReady bool
	var deviceID string
	var enrollErrMsg string
	if c.opts.EnsureEnrolled != nil {
		eCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		id, tok, eErr := c.opts.EnsureEnrolled(eCtx, host)
		cancel()
		if eErr == nil && tok != "" {
			deviceReady = true
			deviceID = id
		} else if eErr != nil {
			log.Printf("lumen ui: 配置服务器 %s 后设备注册未完成：%v", host, eErr)
			enrollErrMsg = eErr.Error()
		}
	} else if c.opts.LoadDeviceAuth != nil {
		if id, tok, lErr := c.opts.LoadDeviceAuth(host); lErr == nil && tok != "" {
			deviceReady = true
			deviceID = id
		}
	}

	if prevHost != "" && prevHost != normalizeHostForCompare(host) && c.watcherRunning() && c.opts.StopWatcher != nil {
		if err := c.opts.StopWatcher(); err != nil {
			log.Printf("lumen ui: 切换服务器后停止旧 watcher 失败：%v", err)
		}
	}
	if c.opts.StartWatcher != nil {
		if err := c.opts.StartWatcher(); err != nil {
			log.Printf("lumen ui: 配置服务器后启动后台采集失败：%v", err)
		}
	}

	resp := map[string]any{
		"ok":          true,
		"host":        host,
		"deviceReady": deviceReady,
		"deviceId":    deviceID,
	}
	if enrollErrMsg != "" {
		resp["message"] = "已保存服务器地址，但设备注册暂未完成：" + enrollErrMsg
	}
	writeJSON(w, resp)
}

type loginRequest struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleShellLogin POST /api/shell/login {host?, username, password}：向服务器换
// token、绑定本机设备并落成本机凭据。host 省略时沿用当前目标服务器，再没有就用默认地址。
// 同服务器登录不重启 watcher，仅切换不同服务器时才停旧 watcher 后再启动。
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
	prevHost := normalizeHostForCompare(c.currentTargetHost())
	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = c.currentTargetHost()
	}
	host, err := client.ValidateHost(host)
	if err != nil {
		writeErrDetail(w, http.StatusBadRequest, "bad_server_address", err.Error())
		return
	}
	host = strings.ToLower(host)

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

	// 设备优先模式：确保本机已注册并将设备与未归属历史会话绑定到登录用户；
	// 遇旧服务端 404 或瞬时错误时降级记日志，不阻断用户登录本身。
	claimed := 0
	if c.opts.EnsureEnrolled != nil && c.opts.BindDevice != nil {
		bCtx, bCancel := context.WithTimeout(r.Context(), 10*time.Second)
		_, devTok, eErr := c.opts.EnsureEnrolled(bCtx, host)
		if eErr != nil {
			log.Printf("lumen ui: 登录后设备注册未完成（降级继续登录）：%v", eErr)
		} else if devTok != "" {
			n, bErr := c.opts.BindDevice(bCtx, host, token, devTok)
			if bErr != nil {
				log.Printf("lumen ui: 登录后设备绑定未完成（降级继续登录）：%v", bErr)
			} else {
				claimed = n
			}
		}
		bCancel()
	}

	if err := c.opts.SaveAuth(host, token); err != nil {
		writeErrDetail(w, http.StatusInternalServerError, "save_auth_failed", "登录成功但保存本机凭据失败："+err.Error())
		return
	}

	// Watcher 零重启策略：仅切换另一台不同服务器时先停旧 watcher，同服登录绝不停止 watcher。
	if prevHost != "" && prevHost != normalizeHostForCompare(host) && c.watcherRunning() && c.opts.StopWatcher != nil {
		if err := c.opts.StopWatcher(); err != nil {
			log.Printf("lumen ui: 切换服务器后停止旧 watcher 失败：%v", err)
		}
	}
	// 登录成功后拉起后台采集（已有同服实例时 ensureWatcher 自动跳过）；失败只记日志。
	if c.opts.StartWatcher != nil {
		if err := c.opts.StartWatcher(); err != nil {
			log.Printf("lumen ui: 登录成功，但后台采集启动失败：%v", err)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "host": host, "user": user, "claimedTranscripts": claimed})
}

// handleShellLogout POST /api/shell/logout：
//   - 设备优先模式（注入了 ClearUserToken）：不停止 watcher、不清采集指纹；尽力解绑设备、
//     吊销服务端用户会话，然后仅清除本机用户令牌（保留 server.json 与 device_token）。
//   - 兼容模式（未注入 ClearUserToken）：保持旧口径（先停采集 → 吊销 → ClearAuth → ClearLocalState）。
func (c *Console) handleShellLogout(w http.ResponseWriter, r *http.Request) {
	if c.opts.ClearUserToken != nil {
		if c.opts.LoadAuth != nil {
			host, token, err := c.opts.LoadAuth()
			if err == nil && host != "" && token != "" {
				if c.opts.LoadDeviceAuth != nil && c.opts.UnbindDevice != nil {
					if _, devTok, dErr := c.opts.LoadDeviceAuth(host); dErr == nil && devTok != "" {
						uCtx, uCancel := context.WithTimeout(context.Background(), 10*time.Second)
						if uErr := c.opts.UnbindDevice(uCtx, host, token, devTok); uErr != nil {
							log.Printf("lumen ui: 退出登录时解绑设备未完成（%v）；仍继续清除用户令牌。", uErr)
						}
						uCancel()
					}
				}
				if c.opts.Logout != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					logoutErr := c.opts.Logout(ctx, host, token)
					cancel()
					if logoutErr != nil {
						log.Printf("lumen ui: 服务端吊销未完成（%v）；仍继续清除用户令牌。", logoutErr)
					}
				}
				if err := c.opts.ClearUserToken(host); err != nil {
					writeErrDetail(w, http.StatusInternalServerError, "clear_auth_failed", err.Error())
					return
				}
			}
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}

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
