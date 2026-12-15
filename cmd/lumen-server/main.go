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
	"lumen/internal/version"
)

func main() {
	addr := flag.String("addr", envOr("LUMEN_ADDR", "0.0.0.0:3000"), "listen address")
	dataDir := flag.String("data", envOr("LUMEN_DATA", "./data"), "data directory (lumen.db + blobs/)")
	seedAdmin := flag.String("seed-admin", "", "create a user as username:password, print its role, and exit")
	flag.Parse()

	if *seedAdmin != "" {
		if err := seedAdminUser(*dataDir, *seedAdmin); err != nil {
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

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
