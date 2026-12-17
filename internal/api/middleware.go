package api

import (
	"context"
	"net/http"
	"strings"

	"lumen/internal/auth"
	"lumen/internal/db"
)

type ctxKey int

const (
	userKey ctxKey = 1
	// sessionHashKey 存当前 Bearer token 的哈希（auth.TokenHash）；旧版 CLI 设备按它定位。
	sessionHashKey ctxKey = 2
	// deviceKey 存设备态（device_token）校验通过后的设备记录。
	deviceKey ctxKey = 3
)

func sessionToken(r *http.Request) string {
	if token := bearerToken(r); token != "" {
		return token
	}
	if c, err := r.Cookie("lumen_session"); err == nil {
		return c.Value
	}
	return ""
}

// requireAuth 仅允许已登录用户会话（Bearer 或 lumen_session cookie）。
// 若请求携带有效设备令牌（Authorization: Bearer <deviceToken>），返回 401 user_login_required，
// 让客户端清晰区分「未登录但设备有效」与「凭据彻底失效」。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := sessionToken(r); token != "" {
			if user, err := auth.ValidateSession(s.DB, token); err == nil {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user)))
				return
			}
		}
		if bt := bearerToken(r); bt != "" {
			if dev, err := s.DB.DeviceByTokenHash(auth.TokenHash(bt)); err == nil && dev != nil {
				writeErr(w, 401, "user_login_required")
				return
			}
		}
		writeErr(w, 401, "unauthorized")
	})
}

// requireAuthOrDevice 双态认证中间件：优先校验用户会话（Bearer 或 lumen_session cookie），
// 未命中时再校验 Bearer 设备令牌（严禁认 Cookie）；命中分别注入 userKey 或 deviceKey。
func (s *Server) requireAuthOrDevice(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := sessionToken(r); token != "" {
			if user, err := auth.ValidateSession(s.DB, token); err == nil {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user)))
				return
			}
		}
		if bt := bearerToken(r); bt != "" {
			if dev, err := s.DB.DeviceByTokenHash(auth.TokenHash(bt)); err == nil && dev != nil {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey, dev)))
				return
			}
		}
		writeErr(w, 401, "unauthorized")
	})
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

// UserFrom 取 requireAuth / requireAuthOrDevice 注入的当前用户；未注入时返回 nil。
func UserFrom(r *http.Request) *db.User {
	u, _ := r.Context().Value(userKey).(*db.User)
	return u
}

// DeviceFrom 取 requireAuthOrDevice 注入的当前设备；未注入时返回 nil。
func DeviceFrom(r *http.Request) *db.Device {
	d, _ := r.Context().Value(deviceKey).(*db.Device)
	return d
}

// requireAdmin 需在 requireAuth 之后挂载（依赖注入的 user）。
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := UserFrom(r)
		if u == nil || u.Role != "admin" {
			writeErr(w, 403, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireBearer 是设备端点的门（设计文档 2026-11-27-lumen-share-design.md §6 &
// 2026-12-17-device-first-capture-design.md §3.1）：只认 Authorization: Bearer，不认 cookie。
// 需挂载在 requireAuth 或 requireAuthOrDevice 之后：设备态直接放行，用户态注入 sessionHashKey。
func (s *Server) requireBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		if DeviceFrom(r) != nil {
			next.ServeHTTP(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), sessionHashKey, auth.TokenHash(token))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SessionHashFrom 取 requireBearer 注入的 token 哈希；未注入时返回空串。
func SessionHashFrom(r *http.Request) string {
	h, _ := r.Context().Value(sessionHashKey).(string)
	return h
}
