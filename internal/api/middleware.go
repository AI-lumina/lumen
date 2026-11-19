package api

import (
	"context"
	"net/http"
	"strings"

	"lumen/internal/auth"
	"lumen/internal/db"
)

type ctxKey int

const userKey ctxKey = 1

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
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		user, err := auth.ValidateSession(s.DB, token)
		if err != nil {
			http.Error(w, `{"error":"unauthorized"}`, 401)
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
			http.Error(w, `{"error":"forbidden"}`, 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}
