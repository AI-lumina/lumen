// Command lumen-server 是 lumen 服务端入口：迁移数据库、（可选）种子管理员、监听 HTTP。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"lumen/internal/api"
	"lumen/internal/auth"
	"lumen/internal/db"
	"lumen/internal/experts"
	"lumen/internal/version"
)

func main() {
	addr := flag.String("addr", envOr("LUMEN_ADDR", "0.0.0.0:3000"), "listen address")
	dataDir := flag.String("data", envOr("LUMEN_DATA", "./data"), "data directory (lumen.db + blobs/)")
	seedAdmin := flag.String("seed-admin", "", "create a user as username:password, print its role, and exit")
	importExperts := flag.String("import-experts", "", "import .tar.gz expert bundles from a directory as published team experts and exit")
	importOnly := flag.String("import-only", "", "comma-separated slugs or filenames to filter -import-experts")
	importCat := flag.String("import-category", "", "comma-separated categories (e.g. product,engineering) to filter -import-experts")
	flag.Parse()

	if *seedAdmin != "" {
		if err := seedAdminUser(*dataDir, *seedAdmin); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *importExperts != "" {
		if err := importExpertBundles(*dataDir, *importExperts, *importOnly, *importCat); err != nil {
			log.Fatal(err)
		}
		return
	}

	secret := os.Getenv("LUMEN_SECRET")
	if secret == "" {
		log.Fatal("LUMEN_SECRET is required (openssl rand -hex 32)")
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		log.Fatal(err)
	}
	d, err := db.Open(filepath.Join(*dataDir, "lumen.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer d.Close()

	var userCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		log.Fatal(err)
	}
	if userCount == 0 {
		// 没有自助注册：空库必须先 -seed-admin 建出第一个管理员，否则没人能登录。
		log.Printf("!! users table empty: run -seed-admin user:pass before exposing the server (no self-signup)")
	}

	s := api.New(d, secret)
	s.BlobDir = *dataDir
	// 历史会话时间回填：早期 ingest 把 created_at/updated_at 写成了入库时刻。
	// 要逐份读 transcript JSON，放后台跑，不阻塞监听；app_meta 标记保证只跑一次。
	go func() {
		if _, err := s.RepairTranscriptTimes(); err != nil {
			log.Printf("transcript times repair: %v", err)
		}
		// 统计页的两个派生列（压缩次数、活跃日期）也是逐份读 JSON，接在时间回填之后跑，
		// 同样带完成标记。回填跑完之前，统计页的活跃天数与压缩数字偏小。
		if _, err := s.RepairTranscriptDerived(); err != nil {
			log.Printf("transcript derived repair: %v", err)
		}
		// agent 工作时长那一列（趋势图）同理；回填跑完之前，趋势图里的工作时间偏小。
		if _, err := s.RepairTranscriptAgentTime(); err != nil {
			log.Printf("transcript agent time repair: %v", err)
		}
	}()
	router := s.Router()
	api.RegisterStatic(router) // 嵌入的前端（/ 非 /api 路径；webdist 未构建时为占位页）
	log.Printf("lumen-server %s listening on %s (data: %s)", version.String(), *addr, *dataDir)

	// 优雅关闭：SIGINT/SIGTERM 触发，10s 内未排空的连接强制退出。
	// 不设 WriteTimeout 以兼容 25s 长轮询与大文件流式下载；补齐读头与空闲超时防连接堆积。
	srv := &http.Server{
		Addr:              *addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("lumen-server: %v", err)
		}
	}()

	<-ctx.Done()
	stop() // 恢复默认信号处理：再次收到信号可立即强退
	log.Println("lumen-server shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("lumen-server shutdown: %v", err)
	}
	log.Println("lumen-server stopped")
}

// seedAdminUser 是 M1 bootstrap 路径：hash 密码后建用户并退出，不启动服务。
// users 表为空时 CreateUser 自动授予 admin 角色。
func seedAdminUser(dataDir, spec string) error {
	username, password, ok := strings.Cut(spec, ":")
	if !ok || username == "" || password == "" {
		return fmt.Errorf("-seed-admin must be username:password, got %q", spec)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	d, err := db.Open(filepath.Join(dataDir, "lumen.db"))
	if err != nil {
		return err
	}
	defer d.Close()
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	u, err := d.CreateUser(db.CreateUserParams{
		Username: username, DisplayName: username, PasswordHash: &hash,
	})
	if err != nil {
		return err
	}
	log.Printf("seeded user %q role=%s", u.Username, u.Role)
	return nil
}

// importExpertBundles 批量把目录里的 .tar.gz 专家包导入服务端数据库并发布（归档与头像落盘到 data/expert-blobs/）。
func importExpertBundles(dataDir, srcDir, onlySpec, catSpec string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	d, err := db.Open(filepath.Join(dataDir, "lumen.db"))
	if err != nil {
		return err
	}
	defer d.Close()

	var adminID string
	if err := d.QueryRow(`SELECT id FROM users WHERE role = 'admin' ORDER BY created_at LIMIT 1`).Scan(&adminID); err != nil {
		return fmt.Errorf("未找到管理员账号，请先执行 -seed-admin 初始化管理员：%w", err)
	}

	onlySet := map[string]bool{}
	for _, s := range strings.Split(onlySpec, ",") {
		s = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, ".tar.gz")))
		if s != "" {
			onlySet[s] = true
		}
	}
	catSet := map[string]bool{}
	for _, s := range strings.Split(catSpec, ",") {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			catSet[s] = true
		}
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	imported, skipped, failed := 0, 0, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".tar.gz") {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(e.Name(), ".tar.gz"))
		if len(onlySet) > 0 && !onlySet[stem] {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			log.Printf("skip %s: %v", e.Name(), err)
			failed++
			continue
		}
		parsed, err := experts.ParseBundle(data, e.Name())
		if err != nil {
			log.Printf("skip %s: %v", e.Name(), err)
			failed++
			continue
		}
		if len(onlySet) > 0 && !onlySet[stem] && !onlySet[strings.ToLower(parsed.Expert.Slug)] {
			continue
		}
		if len(catSet) > 0 && !catSet[strings.ToLower(parsed.Expert.Category)] {
			skipped++
			continue
		}
		if _, err := api.WriteExpertBlob(dataDir, data); err != nil {
			log.Printf("blob %s: %v", e.Name(), err)
			failed++
			continue
		}
		avatarSHA := ""
		if len(parsed.AvatarBytes) > 0 {
			avatarSHA, err = api.WriteExpertBlob(dataDir, parsed.AvatarBytes)
			if err != nil {
				log.Printf("avatar %s: %v", e.Name(), err)
				failed++
				continue
			}
		}
		if _, err := d.CreateHubExpertFromBundle(db.CreateHubExpertBundleParams{
			AuthorID:        adminID,
			IsSiteAdmin:     true,
			Submit:          true,
			OverwriteBySlug: true,
			Expert:          parsed.Expert,
			AvatarSHA256:    avatarSHA,
			AvatarMediaType: parsed.AvatarMediaType,
		}); err != nil {
			log.Printf("db %s: %v", e.Name(), err)
			failed++
			continue
		}
		imported++
	}
	log.Printf("import-experts done: imported=%d skipped=%d failed=%d", imported, skipped, failed)
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
