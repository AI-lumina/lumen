// Package api 组装 chi 路由、认证中间件与业务 handlers。
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"lumen/internal/db"
)

// Server 是 API 层的唯一组装点。Rust…不，Go 版铁律：DB 是权威状态，handler 无本地缓存。
type Server struct {
	DB      *db.DB
	Secret  string
	BlobDir string
	router  chi.Router
}

func New(d *db.DB, secret string) *Server {
	s := &Server{DB: d, Secret: secret}
	s.router = chi.NewRouter()
	s.router.Use(middleware.RequestID, middleware.Recoverer, middleware.Logger)
	s.router.Use(securityHeaders)
	s.router.Route("/api", func(r chi.Router) {
		r.Post("/auth/password/login", s.handlePasswordLogin)
		r.Post("/auth/logout", s.handleLogout)
		r.Post("/device/code", s.handleDeviceCode)
		r.Post("/device/token", s.handleDeviceToken)
		r.Group(func(prot chi.Router) {
			prot.Use(s.requireAuth)
			prot.Get("/me", s.handleMe)
			prot.Post("/device/approve", s.handleDeviceApprove)
			prot.Post("/device/deny", s.handleDeviceDeny)
			prot.Get("/repos", s.handleListRepos)
			prot.Get("/transcripts", s.handleListTranscripts)
			prot.Get("/transcripts/{id}", s.handleGetTranscript)
			prot.Get("/stats/overview", s.handleStatsOverview)
			prot.Get("/blobs/{sha}", s.handleBlobServe)
			prot.Head("/blobs/{sha}", s.handleBlobServe)
			prot.Post("/ingest", s.handleIngest)
			prot.Post("/commit-track", s.handleCommitTrack)

			// Skill / MCP 分享（设计文档 2026-11-27-lumen-share-design.md §8）。
			// S2 发布：prepare、草稿确认、列表、详情、开关。静态段 /shares/catalog、
			// /shares/drafts 在 {kind} 参数段之前注册，详情路由内部再校验 kind 的合法值。
			prot.Get("/shares/catalog", s.handleShareCatalog)
			prot.Get("/shares/drafts", s.handleDraftsList)
			prot.Post("/shares/prepare", s.handleSharePrepare)
			prot.Get("/shares", s.handleSharesList)
			prot.Get("/shares/{kind}/{id}", s.handleShareDetail)
			prot.Put("/shares/{kind}/{id}", s.handleShareToggle)
			prot.Post("/shares/drafts/{id}/publish", s.handleDraftPublish)
			prot.Delete("/shares/drafts/{id}", s.handleDraftDiscard)

			// S3 安装面：建 install/uninstall 指令、前端轮询指令状态、版本定义
			// 与 SKILL.md 预览。都在 handleShareDetail 之后（versions 段比
			// {kind}/{id} 深一级，与既有带参路由不冲突）。
			prot.Post("/shares/{kind}/{id}/install", s.handleShareInstall)
			prot.Post("/shares/{kind}/{id}/uninstall", s.handleShareUninstall)
			prot.Get("/jobs/{id}", s.handleJobStatus)
			prot.Get("/shares/{kind}/{id}/versions/{v}", s.handleShareVersion)
			prot.Get("/shares/{kind}/{id}/versions/{v}/preview", s.handleShareVersionPreview)

			prot.Get("/devices", s.handleListMyDevices)
			prot.Put("/devices/{id}", s.handleUpdateDevice)
			prot.Delete("/devices/{id}", s.handleDeleteDevice)
			prot.Group(func(dev chi.Router) {
				dev.Use(s.requireBearer) // 设备端点只认 Bearer，网页的 cookie 不行
				dev.Post("/device/register", s.handleDeviceRegister)
				dev.Get("/device/jobs", s.handleDeviceJobs)
				dev.Post("/device/jobs/{id}/result", s.handleJobResult)
				dev.Put("/device/catalog", s.handleDeviceCatalog)
				dev.Post("/shares/drafts/{id}", s.handleDraftUpload)

				// S3 安装面（设备侧）：归档下载与安装状态全量上报。
				dev.Get("/shares/{kind}/{id}/versions/{v}/archive", s.handleDeviceArchive)
				dev.Put("/device/installs", s.handleDeviceInstalls)
			})
			prot.Group(func(admin chi.Router) {
				admin.Use(s.requireAdmin)
				admin.Get("/admin/users", s.handleAdminListUsers)
				admin.Post("/admin/users", s.handleAdminCreateUser)
				admin.Put("/admin/users/{id}/role", s.handleAdminSetRole)
				admin.Delete("/admin/transcripts/{id}", s.handleAdminDeleteTranscript)
				admin.Get("/admin/acl", s.handleAdminGetACL)
				admin.Put("/admin/acl", s.handleAdminPutACL)
				admin.Post("/admin/users/{id}/reset-password", s.handleAdminResetPassword)
				admin.Delete("/admin/users/{id}", s.handleAdminDeleteUser)
			})
		})
	})
	return s
}

// Router 返回组装好的根路由（chi.Router 实现 http.Handler）。
// 返回具体类型以便 main 调 RegisterStatic 挂载静态资源。
func (s *Server) Router() chi.Router { return s.router }

// securityHeaders 全局安全响应头：X-Content-Type-Options: nosniff 阻断 MIME 嗅探
// （blob 内容按存储的 media_type 回源，nosniff 是其内联渲染防线的一环）。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}
