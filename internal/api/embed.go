package api

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// webdistFS 是前端构建产物（web/ → vite build → internal/api/webdist）。
// 仓库里提交了占位 webdist/index.html 保证 go:embed 始终可编译；
// 正式部署流程：cd web && bun run build（emptyOutDir 会替换占位文件）再 go build。
//
//go:embed all:webdist
var webdistFS embed.FS

// RegisterStatic 把嵌入的前端挂在根路由：真实文件直出；
// 其余非 /api 路径 SPA fallback 到 index.html（前端路由接管）。
// 需在 /api 路由注册之后调用（chi 按模式特异性匹配，/api/* 优先于 /*）。
func RegisterStatic(r chi.Router) {
	sub, err := fs.Sub(webdistFS, "webdist")
	if err != nil {
		panic("api: webdist embed broken: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))
	static := func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(chi.URLParam(r, "*"), "/")
		if p == "" {
			p = "index.html"
		}
		if strings.HasPrefix(p, "api/") || strings.Contains(p, "..") {
			http.NotFound(w, r)
			return
		}
		if _, err := fs.Stat(sub, p); err != nil {
			// SPA fallback：未知路径回退 index.html（带 hash 的静态资源缺失时同样回首页）
			r.URL.Path = "/"
		} else {
			switch {
			case p == "index.html":
				w.Header().Set("Cache-Control", "no-cache")
			case strings.HasPrefix(p, "assets/"):
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
		}
		fileServer.ServeHTTP(w, r)
	}
	r.Get("/*", static)
	r.Head("/*", static)
}
