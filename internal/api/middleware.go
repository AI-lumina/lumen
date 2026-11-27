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
	// sessionHashKey 存当前 Bearer token 的哈希（auth.TokenHash）；设备按它定位。
	sessionHashKey ctxKey = 2
)

// requireAuth 从 Bearer 头或 lumen_session cookie 取 token 校验会话。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			if c, err := r.Cookie("lumen_session"); err == nil {
				token = c.Value
			}
		}
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		user, err := auth.ValidateSession(s.DB, token)
		if err != nil {
			writeErr(w, 401, "unauthorized")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user)))
	})
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

// UserFrom 取 requireAuth 注入的当前用户。
func UserFrom(r *http.Request) *db.User {
	return r.Context().Value(userKey).(*db.User)
}

// requireAdmin 需在 requireAuth 之后挂载（依赖注入的 user）。
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFrom(r).Role != "admin" {
			writeErr(w, 403, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireBearer 是设备端点的门（设计文档 2026-11-27-lumen-share-design.md §6）：
// 只认 Authorization: Bearer，不认 cookie。网页的会话靠 cookie，永远不会被登记
// 成设备，也不能替设备取指令。需在 requireAuth 之后挂载。
func (s *Server) requireBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		ctx := context.WithValue(r.Context(), sessionHashKey, auth.TokenHash(token))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SessionHashFrom 取 requireBearer 注入的 token 哈希。
func SessionHashFrom(r *http.Request) string {
	return r.Context().Value(sessionHashKey).(string)
}
