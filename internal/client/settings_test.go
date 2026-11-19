package client

import (
	"os"
	"path/filepath"
	"testing"
)

// useConfigDir 把配置目录指到临时目录（生产代码经 os.UserConfigDir()，
// 测试用 LUMEN_CONFIG_DIR 覆盖，避免碰真实用户配置）。
func useConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	return dir
}

func TestLoadSettingsDefaults(t *testing.T) {
	useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.Mode != "denylist" || len(s.Repos) != 0 {
		t.Fatalf("default settings = %+v, want denylist/empty", s)
	}
}

func TestSettingsIsAllowed(t *testing.T) {
	cases := []struct {
		name       string
		mode       string
		repos      map[string]RepoSetting
		repo       string
		wantAccess bool
	}{
		{"denylist-no-entry-default-allow", "denylist", nil, "github.com/o/r", true},
		{"denylist-explicit-deny", "denylist", map[string]RepoSetting{"github.com/o/r": {Allowed: false}}, "github.com/o/r", false},
		{"denylist-explicit-allow", "denylist", map[string]RepoSetting{"github.com/o/r": {Allowed: true}}, "github.com/o/r", true},
		{"allowlist-no-entry-default-deny", "allowlist", nil, "github.com/o/r", false},
		{"allowlist-explicit-allow", "allowlist", map[string]RepoSetting{"github.com/o/r": {Allowed: true}}, "github.com/o/r", true},
		{"allowlist-explicit-deny", "allowlist", map[string]RepoSetting{"github.com/o/r": {Allowed: false}}, "github.com/o/r", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Settings{Mode: tc.mode, Repos: tc.repos}
			if got := s.IsAllowed(tc.repo); got != tc.wantAccess {
				t.Fatalf("IsAllowed(%q) = %v, want %v", tc.repo, got, tc.wantAccess)
			}
		})
	}
}

func TestSettingsAllowDenyRoundtrip(t *testing.T) {
	dir := useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Deny("github.com/private/x"); err != nil {
		t.Fatal(err)
	}
	if err := s.Allow("github.com/o/public"); err != nil {
		t.Fatal(err)
	}

	// 落盘路径 = $LUMEN_CONFIG_DIR/settings.json
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatalf("settings.json not written: %v", err)
	}

	// 重新加载后语义生效：denylist 下显式 deny 拒绝、显式 allow 仍允许
	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.IsAllowed("github.com/private/x") {
		t.Fatal("deny entry lost after reload")
	}
	if !reloaded.IsAllowed("github.com/o/public") {
		t.Fatal("allow entry lost after reload")
	}

	// upsert：deny 再 allow 翻转同一条目
	if err := reloaded.Allow("github.com/private/x"); err != nil {
		t.Fatal(err)
	}
	again, _ := LoadSettings()
	if !again.IsAllowed("github.com/private/x") {
		t.Fatal("upsert did not flip deny to allow")
	}
	if len(again.Repos) != 2 {
		t.Fatalf("repos = %+v, want 2 entries (no duplicate)", again.Repos)
	}
}

// mode 大小写变体必须识别为 allowlist（手改配置不应 fail-open 到 denylist
// 语义）；未知 mode 按 denylist 处理，显式条目始终优先。
func TestSettingsModeVariants(t *testing.T) {
	cases := []struct {
		mode              string
		wantNoEntry       bool // 无条目时的 IsAllowed
		wantExplicitAllow bool
		wantExplicitDeny  bool
	}{
		{"denylist", true, true, false},
		{"allowlist", false, true, false},
		{"Allowlist", false, true, false},
		{"allowList", false, true, false},
		{"ALLOWLIST", false, true, false},
		{"weird-mode", true, true, false}, // 未知 → denylist 语义
		{"", true, true, false},
	}
	for _, tc := range cases {
		t.Run("mode="+tc.mode, func(t *testing.T) {
			s := &Settings{Mode: tc.mode, Repos: map[string]RepoSetting{}}
			if got := s.IsAllowed("github.com/o/r"); got != tc.wantNoEntry {
				t.Fatalf("no-entry IsAllowed = %v, want %v", got, tc.wantNoEntry)
			}
			s.Repos["github.com/o/r"] = RepoSetting{Allowed: true}
			if got := s.IsAllowed("github.com/o/r"); got != tc.wantExplicitAllow {
				t.Fatalf("explicit allow IsAllowed = %v, want %v", got, tc.wantExplicitAllow)
			}
			s.Repos["github.com/o/r"] = RepoSetting{Allowed: false}
			if got := s.IsAllowed("github.com/o/r"); got != tc.wantExplicitDeny {
				t.Fatalf("explicit deny IsAllowed = %v, want %v", got, tc.wantExplicitDeny)
			}
		})
	}
}

// Save 走临时文件 + rename：目录里除 settings.json 外不残留 *.tmp / *.new。
func TestSettingsSaveNoTempLeftovers(t *testing.T) {
	dir := useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Allow("github.com/o/r"); err != nil {
		t.Fatal(err)
	}
	if err := s.Deny("github.com/x/y"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "settings.json" {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.IsAllowed("github.com/o/r") != true || reloaded.IsAllowed("github.com/x/y") != false {
		t.Fatalf("roundtrip semantics broken: %+v", reloaded.Repos)
	}
}

func TestLoadSettingsBadJSONIsError(t *testing.T) {
	dir := useConfigDir(t)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSettings(); err == nil {
		t.Fatal("want error for malformed settings.json")
	}
}
