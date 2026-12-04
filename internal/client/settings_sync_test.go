package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T6（stage-2）：settings 的 sync 字段——默认关、写读回一致、关闭后序列化里
// 不再出现 sync 键。走 useConfigDir（settings_test.go 的既有夹具），不碰真实配置。

func TestSettingsSyncRoundTrip(t *testing.T) {
	dir := useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.SyncEnabled() {
		t.Fatal("默认应未配置 sync")
	}
	s.Sync = &SyncSettings{Repo: "https://github.com/o/r.git", Ref: "dev"}
	if !s.SyncEnabled() {
		t.Fatal("配置后应生效")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s2.SyncEnabled() || s2.Sync.Repo != "https://github.com/o/r.git" || s2.Sync.Ref != "dev" {
		t.Fatalf("round trip = %+v", s2.Sync)
	}
	// 空 Repo 不算配置（SyncEnabled 的口径）
	s2.Sync = &SyncSettings{Repo: "  "}
	if s2.SyncEnabled() {
		t.Fatal("空 Repo 不应算已配置")
	}
	// 关闭后落盘不带 sync 键
	s2.Sync = nil
	if err := s2.Save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"sync"`) {
		t.Fatalf("关闭后 settings.json 不应含 sync：%s", b)
	}
}
