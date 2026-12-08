// Package client 是 lumen 客户端（CLI/watcher）共用的本地设施：
// 服务端 API 调用、token 凭据存储（OS keyring）、allow/deny 设置。
package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RepoSetting 是单个 repo 在 settings.json 里的条目。
type RepoSetting struct {
	// Allowed 与 Mode 组合决定 IsAllowed 语义（denylist 下 false 即拒绝等）。
	Allowed bool `json:"allowed"`
	// Visibility 预留给服务端上传可见性覆盖（private/team/public）；空 = 默认。
	Visibility string `json:"visibility,omitempty"`
}

// Settings 是 ~/.config/lumen/settings.json 的内容（人类可编辑）。
// Mode 只有 "denylist"（默认，显式拒绝才屏蔽）与 "allowlist"（显式允许才上传）。
type Settings struct {
	Mode  string                 `json:"mode"`
	Repos map[string]RepoSetting `json:"repos"`
	// Share 是分享功能的开关。nil 表示还没有人改过它，按默认值来。
	Share *ShareSettings `json:"share,omitempty"`
	// Sync 是团队仓库对账（stage-2 设计 §3）的配置。nil 或 Repo 为空 = 关。
	Sync *SyncSettings `json:"sync,omitempty"`
	// Theme 是界面主题（桌面壳的跨启动记忆）："dark"（默认，空串同）或 "light"。
	// 壳不能依赖 localStorage（每次启动换 origin），所以落在 settings.json。
	Theme string `json:"theme,omitempty"`
}

// 主题的合法取值。空串 = 默认深色。
const (
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// UITheme 返回规范化后的界面主题：非 "light" 一律按深色（默认）。
func (s *Settings) UITheme() string {
	if s != nil && s.Theme == ThemeLight {
		return ThemeLight
	}
	return ThemeDark
}

// SyncSettings 是团队仓库对账的配置：守护进程从这个仓库拉取 skills / MCP
// 定义并对账（每 60s 一轮）。Ref 为空按 main 处理。
type SyncSettings struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref,omitempty"`
}

// SyncEnabled 报告团队仓库对账是否已配置。
func (s *Settings) SyncEnabled() bool {
	return s.Sync != nil && strings.TrimSpace(s.Sync.Repo) != ""
}

// ShareSettings 是分享功能在 settings.json 里的开关。
type ShareSettings struct {
	// Catalog 是清单上报的开关；nil 或 true 为开。清单只有元数据（设计文档 §7.2）。
	Catalog *bool `json:"catalog,omitempty"`
}

const (
	ModeDenylist  = "denylist"
	ModeAllowlist = "allowlist"
)

// configDir 是客户端配置根：环境变量 LUMEN_CONFIG_DIR 可覆盖（测试用），
// 否则 os.UserConfigDir()/lumen。
func configDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("LUMEN_CONFIG_DIR")); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve config dir: %w", err)
	}
	return filepath.Join(base, "lumen"), nil
}

// SettingsPath 返回 settings.json 的完整路径。
func SettingsPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "settings.json"), nil
}

// LoadSettings 读取 settings.json；文件不存在返回默认值（denylist、无条目）。
func LoadSettings() (*Settings, error) {
	s := &Settings{Mode: ModeDenylist, Repos: map[string]RepoSetting{}}
	path, err := SettingsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if s.Repos == nil {
		s.Repos = map[string]RepoSetting{}
	}
	return s, nil
}

// Save 把 settings 写回 settings.json（自动创建目录）。临时文件 + rename
// 原子替换：进程中断不会留下截断的 settings.json。
func (s *Settings) Save() error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "settings.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// IsAllowed 判断 repo 是否可上传：
// 显式条目永远以条目为准；无条目时 denylist 默认允许、allowlist 默认拒绝。
// mode 按大小写不敏感比较（手改 "Allowlist" 等变体仍识别为 allowlist，
// 不 fail-open 到 denylist 语义）；未知 mode 按 denylist 处理。
func (s *Settings) IsAllowed(repoID string) bool {
	if rs, ok := s.Repos[repoID]; ok {
		return rs.Allowed
	}
	return !strings.EqualFold(s.Mode, ModeAllowlist)
}

// CatalogEnabled 报告是否上报 skill 与 MCP 的清单。默认开启，与仓库采集的默认
// denylist 一致（设计文档 §2「清单上报」）。
func (s *Settings) CatalogEnabled() bool {
	return s.Share == nil || s.Share.Catalog == nil || *s.Share.Catalog
}

// SetCatalog 打开或关闭清单上报，并立即落盘。
func (s *Settings) SetCatalog(enabled bool) error {
	if s.Share == nil {
		s.Share = &ShareSettings{}
	}
	s.Share.Catalog = &enabled
	return s.Save()
}

// Allow 把 repo 标记为允许（upsert）并立即落盘。
func (s *Settings) Allow(repoID string) error { return s.set(repoID, true) }

// Deny 把 repo 标记为拒绝（upsert）并立即落盘。
func (s *Settings) Deny(repoID string) error { return s.set(repoID, false) }

func (s *Settings) set(repoID string, allowed bool) error {
	if s.Repos == nil {
		s.Repos = map[string]RepoSetting{}
	}
	rs := s.Repos[repoID]
	rs.Allowed = allowed
	s.Repos[repoID] = rs
	return s.Save()
}
