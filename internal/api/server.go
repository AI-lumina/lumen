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
	s.router.Use(compressResponses)
	s.router.Route("/api", func(r chi.Router) {
		r.Post("/auth/password/login", s.handlePasswordLogin)
		r.Post("/auth/logout", s.handleLogout)
		r.Post("/device/code", s.handleDeviceCode)
		r.Post("/device/token", s.handleDeviceToken)
		r.Post("/device/enroll", s.handleDeviceEnroll)
		r.Group(func(dual chi.Router) {
			dual.Use(s.requireAuthOrDevice)
			dual.Get("/device/ping", s.handleDevicePing)
			dual.Post("/device/unbind", s.handleDeviceUnbind)
			// 只读业务接口（设备态严格隔离至本设备未归属数据）
			dual.Get("/repos", s.handleListRepos)
			dual.Get("/transcripts", s.handleListTranscripts)
			dual.Get("/transcripts/folders", s.handleListFolders)
			dual.Get("/transcripts/scopes", s.handleListTranscriptScopes)
			dual.Get("/transcripts/{id}", s.handleGetTranscript)
			dual.Get("/stats/overview", s.handleStatsOverview)
			// 统计页（AI 使用观察）：一页汇总 + 两个下钻列表。
			dual.Get("/stats/usage", s.handleUsageOverview)
			dual.Get("/stats/usage/sessions", s.handleUsageSessions)
			dual.Get("/stats/usage/tasks", s.handleUsageTasks)
			// 采集与 Blob 接口
			dual.Get("/blobs/{sha}", s.handleBlobServe)
			dual.Head("/blobs/{sha}", s.handleBlobServe)
			dual.Post("/blobs/exists", s.handleBlobExists)
			dual.Post("/ingest", s.handleIngest)
			dual.Post("/commit-track", s.handleCommitTrack)
			// 设备 Bearer 组（兼容持久 device_token 与旧 CLI session Bearer）
			dual.Group(func(dev chi.Router) {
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
		})
		r.Group(func(prot chi.Router) {
			prot.Use(s.requireAuth)
			prot.Get("/me", s.handleMe)
			prot.Get("/agents", s.handleAgents)
			prot.Post("/device/approve", s.handleDeviceApprove)
			prot.Post("/device/deny", s.handleDeviceDeny)
			prot.Post("/device/bind", s.handleDeviceBind)
			prot.Post("/transcripts/prune", s.handlePruneTranscripts)
			// 会话侧「关联任务」：已挂的任务 + 可挑选的项目与任务。
			prot.Get("/transcripts/{id}/tasks", s.handleTranscriptTasks)
			// 普通成员分享自己的会话：单会话/整文件夹，指定成员/全体成员。
			// 与技能资源库的 /api/shares 分开命名，避免两套「分享」混淆。
			prot.Get("/users/directory", s.handleUserDirectory)
			prot.Get("/departments", s.handleListDepartments)
			prot.Get("/session-shares", s.handleListSessionShares)
			prot.Post("/session-shares", s.handleCreateSessionShare)
			prot.Delete("/session-shares/{id}", s.handleDeleteSessionShare)
			// 协作：项目（设计文档 2026-12-03-lumen-collaboration-design.md §11）。
			prot.Get("/projects", s.handleProjectsList)
			prot.Post("/projects", s.handleProjectCreate)
			prot.Get("/projects/{id}", s.handleProjectGet)
			prot.Patch("/projects/{id}", s.handleProjectUpdate)
			prot.Post("/projects/{id}/archive", s.handleProjectArchive)
			prot.Delete("/projects/{id}", s.handleProjectDelete)
			// 协作：项目的成员与仓库。
			prot.Post("/projects/{id}/members", s.handleMemberAdd)
			prot.Patch("/projects/{id}/members/{userId}", s.handleMemberRole)
			prot.Delete("/projects/{id}/members/{userId}", s.handleMemberRemove)
			prot.Post("/projects/{id}/repos", s.handleProjectRepoAdd)
			prot.Delete("/projects/{id}/repos/{repoId}", s.handleProjectRepoRemove)
			// 项目的目录关联：成员把自己的工作目录关联到项目，目录下的会话归属项目。
			prot.Post("/projects/{id}/folders", s.handleProjectFolderAdd)
			prot.Delete("/projects/{id}/folders/{folderId}", s.handleProjectFolderRemove)
			// 团队工作台：资产、专家、技能。
			// 全局专家库：内置专家 + 审核通过的团队专家全员可用；成员可创建或上传 .tar.gz 专家包并提交发布，管理员审核。
			prot.Get("/experts", s.handleCatalogExpertsList)
			prot.Post("/experts", s.handleHubExpertCreate)
			prot.Post("/experts/upload-bundle", s.handleHubExpertUploadBundle)
			prot.Get("/experts/{slug}", s.handleCatalogExpertGet)
			prot.Get("/experts/{id}/avatar", s.handleHubExpertAvatar)
			prot.Get("/experts/{id}/bundle", s.handleHubExpertBundleDownload)
			prot.Get("/experts/{id}/files", s.handleHubExpertBundleFile)
			prot.Patch("/experts/{id}", s.handleHubExpertUpdate)
			prot.Delete("/experts/{id}", s.handleHubExpertDelete)
			prot.Post("/experts/{id}/submit", s.handleHubExpertSubmit)
			prot.Post("/experts/{id}/withdraw", s.handleHubExpertWithdraw)
			prot.Get("/projects/{id}/assets", s.handleAssetsList)
			prot.Post("/projects/{id}/assets", s.handleAssetCreate)
			prot.Patch("/projects/{id}/assets/{assetId}", s.handleAssetUpdate)
			prot.Delete("/projects/{id}/assets/{assetId}", s.handleAssetDelete)
			prot.Get("/projects/{id}/experts", s.handleExpertsList)
			prot.Post("/projects/{id}/experts", s.handleExpertCreate)
			prot.Patch("/projects/{id}/experts/{expertId}", s.handleExpertUpdate)
			prot.Delete("/projects/{id}/experts/{expertId}", s.handleExpertDelete)
			prot.Get("/projects/{id}/skills", s.handleSkillsList)
			prot.Post("/projects/{id}/skills", s.handleSkillCreate)
			prot.Patch("/projects/{id}/skills/{skillId}", s.handleSkillUpdate)
			prot.Delete("/projects/{id}/skills/{skillId}", s.handleSkillDelete)
			// 协作：任务与简报。
			prot.Get("/tasks", s.handleTasksList)
			prot.Post("/projects/{id}/tasks", s.handleTaskCreate)
			prot.Get("/tasks/{id}", s.handleTaskGet)
			prot.Patch("/tasks/{id}", s.handleTaskUpdate)
			prot.Delete("/tasks/{id}", s.handleTaskDelete)
			prot.Post("/tasks/{id}/restore", s.handleTaskRestore)
			prot.Get("/tasks/{id}/brief", s.handleTaskBrief)
			// 协作：评论与动态。
			prot.Post("/tasks/{id}/comments", s.handleCommentAdd)
			prot.Patch("/comments/{id}", s.handleCommentEdit)
			prot.Delete("/comments/{id}", s.handleCommentDelete)
			prot.Get("/events", s.handleEventsList)
			// 协作：附件。
			prot.Post("/tasks/{id}/attachments", s.handleAttachmentUpload)
			prot.Get("/attachments/{id}", s.handleAttachmentDownload)
			prot.Delete("/attachments/{id}", s.handleAttachmentDelete)
			// 协作：任务的关联会话。
			prot.Get("/tasks/{id}/sessions", s.handleTaskSessions)
			prot.Post("/tasks/{id}/sessions", s.handleTaskSessionLink)
			prot.Delete("/tasks/{id}/sessions/{transcriptId}", s.handleTaskSessionUnlink)
			// 协作任务：显式参与人（不改变项目级任务可见性）。
			prot.Get("/tasks/{id}/collaborators", s.handleTaskCollaboratorsList)
			prot.Post("/tasks/{id}/collaborators", s.handleTaskCollaboratorSet)
			prot.Delete("/tasks/{id}/collaborators/{userId}", s.handleTaskCollaboratorRemove)

			// Skill 分享（设计文档 2026-11-27-lumen-share-design.md §8）。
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
				dev.Use(s.requireBearer) // 老 CLI 用户态专用设备接管端点
				dev.Get("/device/similar", s.handleDeviceSimilar)
				dev.Post("/device/takeover", s.handleDeviceTakeover)
			})
			prot.Group(func(admin chi.Router) {
				admin.Use(s.requireAdmin)
				admin.Get("/admin/users", s.handleAdminListUsers)
				admin.Post("/admin/users", s.handleAdminCreateUser)
				admin.Put("/admin/users/{id}/role", s.handleAdminSetRole)
				admin.Put("/admin/users/{id}/department", s.handleAdminSetUserDepartment)
				admin.Post("/admin/users/batch-department", s.handleAdminBatchSetUsersDepartment)
				admin.Post("/admin/departments", s.handleAdminCreateDepartment)
				admin.Post("/admin/departments/batch-paths", s.handleAdminBatchCreateDepartments)
				admin.Patch("/admin/departments/{id}", s.handleAdminUpdateDepartment)
				admin.Delete("/admin/departments/{id}", s.handleAdminDeleteDepartment)
				admin.Put("/admin/departments/{id}/managers", s.handleAdminSetDepartmentManagers)
				admin.Delete("/admin/transcripts/{id}", s.handleAdminDeleteTranscript)
				admin.Get("/admin/acl", s.handleAdminGetACL)
				admin.Put("/admin/acl", s.handleAdminPutACL)
				// 查看时间下限：设置后普通用户只看得到该时间之后活跃的会话。
				admin.Get("/admin/visibility-window", s.handleGetVisibilityWindow)
				admin.Put("/admin/visibility-window", s.handleSetVisibilityWindow)
				admin.Post("/admin/users/{id}/reset-password", s.handleAdminResetPassword)
				admin.Delete("/admin/users/{id}", s.handleAdminDeleteUser)
				admin.Get("/admin/devices", s.handleAdminListDevices)
				admin.Put("/admin/devices/{id}/department", s.handleAdminSetDeviceDepartment)
				admin.Get("/admin/devices/{id}/online", s.handleAdminDeviceOnline)
				admin.Post("/admin/experts/{id}/approve", s.handleAdminExpertApprove)
				admin.Post("/admin/experts/{id}/reject", s.handleAdminExpertReject)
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
