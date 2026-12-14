package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"lumen/internal/auth"
	"lumen/internal/db"
)

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	user, err := s.DB.GetUserByLogin(in.Username)
	if err != nil || user.PasswordHash == nil || !auth.VerifyPassword(*user.PasswordHash, in.Password) {
		writeErr(w, 401, "invalid_credentials")
		return
	}
	token, err := auth.CreateSession(s.DB, user.ID, 30*24*time.Hour)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "lumen_session", Value: token, Path: "/",
		HttpOnly: true, MaxAge: 30 * 24 * 3600, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]any{"token": token, "user": publicUser(user)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// 吊销本次请求呈现的会话（Bearer = CLI / lumen_session cookie = 网页）。
	// M1 占位只清 cookie，token 仍有效到过期——退出登录必须真正吊销。
	token := bearerToken(r)
	if token == "" {
		if c, err := r.Cookie("lumen_session"); err == nil {
			token = c.Value
		}
	}
	if token != "" {
		if _, err := s.DB.Exec(`DELETE FROM sessions WHERE token_hash = ?`, auth.TokenHash(token)); err != nil {
			writeErr(w, 500, "internal")
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "lumen_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	// visibilitySince：管理员设置的查看时间下限（null = 未设置）。普通用户据此在
	// 会话页看到「为什么旧会话不见了」；管理员不受这个限制。
	ms, set, err := s.DB.GetSessionVisibilitySince()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	var since any
	if set {
		since = ms
	}
	writeJSON(w, 200, map[string]any{"user": publicUser(UserFrom(r)), "visibilitySince": since})
}

func (s *Server) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	dk, err := auth.IssueDeviceCode(s.DB, 10*time.Minute)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{
		"device_code": dk.DeviceCode, "user_code": dk.UserCode,
		"verification_uri": dk.VerificationURL, "interval": 5,
	})
}

func (s *Server) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	token, err := auth.PollDeviceToken(s.DB, in.DeviceCode)
	switch err {
	case nil:
		writeJSON(w, 200, map[string]any{"token": token})
	case auth.ErrDevicePending:
		writeJSON(w, 400, map[string]any{"error": "authorization_pending"})
	case auth.ErrDeviceDenied:
		writeJSON(w, 400, map[string]any{"error": "access_denied"})
	default:
		writeJSON(w, 400, map[string]any{"error": "expired_token"})
	}
}

// handleDeviceApprove / handleDeviceDeny 是 /device 页的批准与拒绝端点（requireAuth）。
// body: {"user_code":"XXXXXXXX"}；批准失败的未知/过期码统一 400 expired_token。

func (s *Server) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	code, ok := decodeUserCode(w, r)
	if !ok {
		return
	}
	if err := auth.ApproveDeviceCode(s.DB, UserFrom(r).ID, code); err != nil {
		if errors.Is(err, auth.ErrDeviceExpired) {
			writeErr(w, 400, "expired_token")
			return
		}
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeviceDeny(w http.ResponseWriter, r *http.Request) {
	code, ok := decodeUserCode(w, r)
	if !ok {
		return
	}
	if err := auth.DenyDeviceCode(s.DB, code); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// decodeUserCode 解析并规范化 user_code（去空白、转大写）；为空时直接写 400。
func decodeUserCode(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		UserCode string `json:"user_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return "", false
	}
	code := strings.ToUpper(strings.TrimSpace(in.UserCode))
	if code == "" {
		writeErr(w, 400, "bad_request")
		return "", false
	}
	return code, true
}

func publicUser(u *db.User) map[string]any {
	return map[string]any{"id": u.ID, "username": u.Username,
		"displayName": u.DisplayName, "email": u.Email, "role": u.Role}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// writeErr 统一错误响应：application/json + {"error":"..."}。
func writeErr(w http.ResponseWriter, code int, errCode string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": errCode})
}

// maxJSONBody 是 JSON 端点（login/device/commit-track）的请求体上限。
const maxJSONBody = 1 << 20
