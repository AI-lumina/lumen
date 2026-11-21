// Command lumen-server 是 lumen 服务端入口：迁移数据库、（可选）种子管理员、监听 HTTP。
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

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
		log.Printf("!! users table empty: the NEXT successful login becomes the admin")
	}

	s := api.New(d, secret)
	s.BlobDir = *dataDir
	router := s.Router()
	api.RegisterStatic(router) // 嵌入的前端（/ 非 /api 路径；webdist 未构建时为占位页）
	log.Printf("lumen-server %s listening on %s (data: %s)", version.String(), *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, router))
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
