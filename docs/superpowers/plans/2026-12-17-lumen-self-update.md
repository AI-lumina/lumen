# lumen 客户端自更新实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 `lumen` 客户端实现基于 GitHub Releases 的完整自更新体系（核心更新引擎 + Windows/WebView2 安全替换与双进程重启 + 桌面壳后台状态机与 React UI + `lumen update` CLI）。

**Architecture:** 新建独立的 `internal/update` 包封装版本比较、GitHub Releases 发现（API + 302 兜底）、断点续传/镜像/代理/SHA-256 校验/zip 安全提取、Windows 挂起态试启动/杀软退避/原子换入/报活回滚与前驱进程（含 WebView2）退出等待；`internal/uiconsole` 托管后台检查下载状态机与 5 个 `/api/update*` 本机端点；`cmd/lumen` 接入前驱等待、CLI 子命令及 UI+Watcher 双进程协同重启；`web/` 在 `inShell` 形态下增加顶栏胶囊、确认弹窗与「本机」版本卡片。

**Tech Stack:** Go 1.27 标准库、`golang.org/x/sys/windows`（已在 `go.mod`）、Wails v3（`-tags wails`）、React 19 + TypeScript + TanStack Query + Tailwind v4 + `react-markdown`、`bun test`。

**Spec:** `docs/superpowers/specs/2026-12-17-lumen-self-update-design.md`

---

## 文件结构总览

| 路径 | 操作 | 职责 |
| --- | --- | --- |
| `internal/client/settings.go` | 修改 | 扩展 `UpdateSettings` 及规范化访问方法 |
| `internal/client/settings_update_test.go` | 新建 | `UpdateSettings` 默认值、持久化与兼容旧配置单测 |
| `internal/update/version.go` | 新建 | `Released`、`Newer`、SemVer 2.0 解析比较 |
| `internal/update/network.go` | 新建 | 镜像前缀与代理校验/上下文透传/凭据脱敏/自定义 Transport |
| `internal/update/state.go` | 新建 | `update-blocked.json` 与 `update-dismissed.json` 原子读写 |
| `internal/update/release.go` | 新建 | GitHub Releases API + 302 回退 + `.sha256`/`SHA256SUMS` 解析 + 资产匹配 |
| `internal/update/download.go` | 新建 | 断点续传、30s 卡死超时、退避重试、镜像降级、SHA-256 校验、zip 提取 |
| `internal/update/stage.go` | 新建 | 隐藏暂存目录、同卷探测、`.old` 与过期暂存清理、`Replaced` 探测 |
| `internal/update/install_windows.go` / `install_other.go` | 新建 | 隐藏属性、挂起态试启动、杀软锁退避、`InstallBinaryAside` 与失败还原 |
| `internal/update/relaunch.go` | 新建 | `RelaunchBinary`、`startChecked` 报活校验、失败自动 `putBack` 回滚 |
| `internal/update/predecessor_windows.go` / `predecessor_other.go` | 新建 | `AwaitPredecessor`（报活 + 等旧进程与 `msedgewebview2.exe` 退出 + 死锁兜底） |
| `internal/update/*_test.go` | 新建 | `version/network/state/release/download/install/relaunch` 全量单测 |
| `internal/uiconsole/console.go` | 修改 | 扩展 `Opts` 注册 `/api/update*` 端点与 `LocalAPIPaths()`、生命周期挂接 |
| `internal/uiconsole/update.go` | 新建 | 后台更新器状态机、定时节拍、5 个本机端点、`InstallOnQuit` |
| `internal/uiconsole/update_test.go` | 新建 | 状态机、设置校验、外部替换、未登录访问、重启回滚单测 |
| `cmd/lumen/main.go` | 修改 | 启动最先 `AwaitPredecessor()` + 清理残余；注册 `update` 命令 |
| `cmd/lumen/cmd_update.go` | 新建 | `lumen update [check\|auto\|mirror\|proxy]`、进度条与 watcher 重启 |
| `cmd/lumen/cmd_update_test.go` | 新建 | CLI 参数解析、配置读写与更新联动单测 |
| `cmd/lumen/cmd_ui.go` | 修改 | 向 `uiconsole.Opts` 注入更新/重启回调与 `InstallOnQuit` |
| `cmd/lumen/ui_present_wails.go` / `ui_present_browser.go` | 修改 | Wails 托盘 Tooltip 联动与退出/重启钩子接通 |
| `web/src/lib/update.ts` | 新建 | 更新状态类型、API 封装、纯函数格式化与展示判断 |
| `web/src/components/UpdateBanner.tsx` | 新建 | 顶栏更新胶囊与确认/详情弹窗（仅 `inShell`） |
| `web/src/components/TopNav.tsx` | 修改 | 顶栏右侧挂载 `UpdateBanner` |
| `web/src/pages/Local.tsx` | 修改 | 新增「版本与更新」卡片与更新设置表单 |
| `web/test/update.test.ts` | 新建 | 前端更新纯逻辑与接口契约测试 |

---

### Task 1: 扩展客户端配置 `UpdateSettings`

**Files:**
- Modify: `lumen/internal/client/settings.go:22-66`
- Test: `lumen/internal/client/settings_update_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `lumen/internal/client/settings_update_test.go`：

```go
package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateSettingsDefaultsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)

	s, err := LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if !s.UpdateAutoCheck() {
		t.Fatal("default UpdateAutoCheck should be true")
	}
	if !s.UpdateAutoDownload() {
		t.Fatal("default UpdateAutoDownload should be true")
	}
	if got := s.UpdateEveryMinutes(); got != DefaultUpdateEveryMinutes {
		t.Fatalf("default UpdateEveryMinutes = %d, want %d", got, DefaultUpdateEveryMinutes)
	}

	off := false
	s.Update = &UpdateSettings{
		AutoCheck:    &off,
		AutoDownload: &off,
		EveryMinutes: 60,
		Mirror:       "https://ghfast.top/",
		Proxy:        "http://127.0.0.1:7890",
	}
	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.UpdateAutoCheck() || reloaded.UpdateAutoDownload() {
		t.Fatalf("expected autoCheck/autoDownload false after reload: %+v", reloaded.Update)
	}
	if reloaded.UpdateEveryMinutes() != 60 {
		t.Fatalf("everyMinutes = %d, want 60", reloaded.UpdateEveryMinutes())
	}
	if reloaded.UpdateMirror() != "https://ghfast.top/" || reloaded.UpdateProxy() != "http://127.0.0.1:7890" {
		t.Fatalf("mirror/proxy mismatch: %+v", reloaded.Update)
	}
}

func TestUpdateSettingsInvalidEveryFallsBack(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"mode":"denylist","update":{"everyMinutes":999}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if got := s.UpdateEveryMinutes(); got != DefaultUpdateEveryMinutes {
		t.Fatalf("invalid everyMinutes should fall back to %d, got %d", DefaultUpdateEveryMinutes, got)
	}
	if !ValidUpdateEvery(30) || !ValidUpdateEvery(60) || !ValidUpdateEvery(360) || !ValidUpdateEvery(1440) || ValidUpdateEvery(15) {
		t.Fatal("ValidUpdateEvery mismatch")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/client -run TestUpdateSettings -v`（在 `lumen/` 目录）
Expected: FAIL（`UpdateSettings` / `UpdateAutoCheck` 等未定义）。

- [ ] **Step 3: 实现 `UpdateSettings` 扩展**

在 `lumen/internal/client/settings.go` 的 `Settings` 结构体中新增字段，并补充类型与辅助方法：

```go
	// Update 是客户端自更新配置（nil 表示全走默认：自动检查、自动下载、每 6h）。
	Update *UpdateSettings `json:"update,omitempty"`
```

并在文件合适位置追加：

```go
// DefaultUpdateEveryMinutes 是默认的自动检查周期（6 小时）。
const DefaultUpdateEveryMinutes = 360

// UpdateSettings 是 settings.json 中的客户端自更新配置。
type UpdateSettings struct {
	AutoCheck    *bool  `json:"autoCheck,omitempty"`
	AutoDownload *bool  `json:"autoDownload,omitempty"`
	EveryMinutes int    `json:"everyMinutes,omitempty"`
	Mirror       string `json:"mirror,omitempty"`
	Proxy        string `json:"proxy,omitempty"`
}

// ValidUpdateEvery 报告检查周期（分钟）是否为允许的四档之一。
func ValidUpdateEvery(minutes int) bool {
	switch minutes {
	case 30, 60, 360, 1440:
		return true
	}
	return false
}

// UpdateAutoCheck 报告是否开启自动检查更新（默认 true）。
func (s *Settings) UpdateAutoCheck() bool {
	return s == nil || s.Update == nil || s.Update.AutoCheck == nil || *s.Update.AutoCheck
}

// UpdateAutoDownload 报告发现新版本后是否自动后台下载（默认 true）。
func (s *Settings) UpdateAutoDownload() bool {
	return s == nil || s.Update == nil || s.Update.AutoDownload == nil || *s.Update.AutoDownload
}

// UpdateEveryMinutes 返回规范化后的检查间隔（分钟），缺省或非法回退 360。
func (s *Settings) UpdateEveryMinutes() int {
	if s != nil && s.Update != nil && ValidUpdateEvery(s.Update.EveryMinutes) {
		return s.Update.EveryMinutes
	}
	return DefaultUpdateEveryMinutes
}

// UpdateMirror 返回去空白后的 GitHub 镜像前缀。
func (s *Settings) UpdateMirror() string {
	if s == nil || s.Update == nil {
		return ""
	}
	return strings.TrimSpace(s.Update.Mirror)
}

// UpdateProxy 返回去空白后的更新代理地址（可为 "direct"）。
func (s *Settings) UpdateProxy() string {
	if s == nil || s.Update == nil {
		return ""
	}
	return strings.TrimSpace(s.Update.Proxy)
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/client -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/client/settings.go internal/client/settings_update_test.go
git -C lumen commit -m "feat(client): settings.json 扩展自更新配置 UpdateSettings"
```

---

### Task 2: `internal/update` 基础层（版本比较、网络镜像/代理、本机状态文件）

**Files:**
- Create: `lumen/internal/update/version.go`
- Create: `lumen/internal/update/network.go`
- Create: `lumen/internal/update/state.go`
- Test: `lumen/internal/update/version_test.go`
- Test: `lumen/internal/update/network_test.go`
- Test: `lumen/internal/update/state_test.go`

- [ ] **Step 1: 编写三个基础测试文件**

创建 `lumen/internal/update/version_test.go`：

```go
package update

import "testing"

func TestReleased(t *testing.T) {
	cases := []struct {
		v    string
		want bool
	}{
		{"v0.2.0", true},
		{"0.2.0", true},
		{"v0.3.0-beta.1", true},
		{"v0.2.0+build.1", true},
		{"dev", false},
		{"", false},
		{"v0.2.0-dirty", false},
		{"v0.2.0-3-g0bcb2cc", false},
		{"v0.2.0-3-g0bcb2cc-dirty", false},
		{"0bcb2cc-dirty", false},
	}
	for _, tc := range cases {
		if got := Released(tc.v); got != tc.want {
			t.Errorf("Released(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}
}

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.1", "v0.2.0", true},
		{"0.3.0", "v0.2.9", true},
		{"1.0.0", "0.9.9", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.2.0", "v0.2.1", false},
		{"v0.2.0", "v0.2.0-beta.1", true},
		{"v0.2.0-beta.10", "v0.2.0-beta.2", true},
		{"v0.2.0-beta.1", "v0.2.0-alpha.9", true},
		{"v0.2.0-beta.1", "v0.2.0", false},
		{"v0.2.0", "dev", false},
		{"dev", "v0.2.0", false},
	}
	for _, tc := range cases {
		if got := Newer(tc.a, tc.b); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
```

创建 `lumen/internal/update/network_test.go`：

```go
package update

import (
	"context"
	"strings"
	"testing"
)

func TestCheckMirrorAndMirrored(t *testing.T) {
	if err := CheckMirror("https://ghfast.top/"); err != nil {
		t.Fatalf("CheckMirror valid: %v", err)
	}
	if err := CheckMirror("ftp://bad.example"); err == nil {
		t.Fatal("expected ftp mirror rejected")
	}
	if err := CheckMirrorURL("http://insecure.example"); err == nil {
		t.Fatal("expected http mirror rejected by CheckMirrorURL")
	}
	if err := CheckMirrorURL("https://ghfast.top"); err != nil {
		t.Fatalf("CheckMirrorURL valid https: %v", err)
	}

	raw := "https://github.com/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0-win64.zip"
	if got := mirrored("https://ghfast.top", raw); got != "https://ghfast.top/"+raw {
		t.Fatalf("mirrored = %q", got)
	}
	local := "http://127.0.0.1:8080/file.zip"
	if got := mirrored("https://ghfast.top", local); got != local {
		t.Fatalf("non-github url should not be mirrored, got %q", got)
	}
}

func TestCheckProxyAndRedact(t *testing.T) {
	for _, ok := range []string{"direct", "http://127.0.0.1:7890", "https://proxy.example:8443", "socks5://127.0.0.1:1080", "socks5h://user:pass@127.0.0.1:1080"} {
		if err := CheckProxy(ok); err != nil {
			t.Errorf("CheckProxy(%q) unexpected err: %v", ok, err)
		}
	}
	err := CheckProxy("ftp://alice:secret123@proxy.example:21")
	if err == nil {
		t.Fatal("expected ftp proxy rejected")
	}
	if strings.Contains(err.Error(), "secret123") {
		t.Fatalf("proxy error leaked password: %v", err)
	}
	ctx := WithMirror(WithProxy(context.Background(), "http://127.0.0.1:7890"), "https://ghfast.top/")
	if MirrorOfContext(ctx) != "https://ghfast.top/" {
		t.Fatalf("MirrorOfContext = %q", MirrorOfContext(ctx))
	}
	if ProxyOfContext(ctx) != "http://127.0.0.1:7890" {
		t.Fatalf("ProxyOfContext = %q", ProxyOfContext(ctx))
	}
}
```

创建 `lumen/internal/update/state_test.go`：

```go
package update

import (
	"errors"
	"testing"
	"time"
)

func TestBlockedStateLifecycle(t *testing.T) {
	dir := t.TempDir()
	NoteBlocked(dir, "0.3.0", &BlockedError{Err: errors.New("policy blocked")})

	b := ReadBlocked(dir, "0.2.0")
	if b == nil || b.Version != "0.3.0" {
		t.Fatalf("ReadBlocked(0.2.0) = %+v, want 0.3.0", b)
	}
	// 当运行版本赶上或超过 0.3.0，自动清除记录
	if got := ReadBlocked(dir, "0.3.0"); got != nil {
		t.Fatalf("ReadBlocked(0.3.0) should clear and return nil, got %+v", got)
	}
	if got := ReadBlocked(dir, "0.2.0"); got != nil {
		t.Fatalf("blocked file should have been removed, got %+v", got)
	}
}

func TestDismissedStateWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)

	if err := NoteDismissed(dir, "0.3.0", now); err != nil {
		t.Fatalf("NoteDismissed: %v", err)
	}
	if !IsDismissed(dir, "0.3.0", now.Add(23*time.Hour)) {
		t.Fatal("should still be dismissed within 24h for same version")
	}
	if IsDismissed(dir, "0.3.0", now.Add(25*time.Hour)) {
		t.Fatal("should expire after 24h")
	}
	if IsDismissed(dir, "0.3.1", now.Add(1*time.Hour)) {
		t.Fatal("newer version should not be dismissed by older dismiss record")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/update -v`
Expected: FAIL（package/文件尚未创建）。

- [ ] **Step 3: 实现 `version.go`、`network.go`、`state.go`**

创建 `lumen/internal/update/version.go`：

```go
package update

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

var describeRe = regexp.MustCompile(`^\d+-g[0-9a-f]+`)

type semver struct {
	n   [3]int
	pre string
}

// Released 报告 v 是否为正式/预发布版本号（排除 dev、dirty 与 git describe 后缀）。
func Released(v string) bool {
	s := parseSemver(v)
	return s != nil && !describeRe.MatchString(s.pre) && !strings.Contains(s.pre, "dirty")
}

// NormalizeVersion 去掉首尾空白与前缀 v，便于统一展示与比对。
func NormalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

// Newer 报告语义化版本 a 是否严格新于 b。
func Newer(a, b string) bool {
	x, y := parseSemver(a), parseSemver(b)
	if x == nil || y == nil {
		return false
	}
	for i := range 3 {
		if x.n[i] != y.n[i] {
			return x.n[i] > y.n[i]
		}
	}
	return comparePre(x.pre, y.pre) > 0
}

func parseSemver(v string) *semver {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil
	}
	var s semver
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		s.n[i] = n
	}
	s.pre = pre
	return &s
}

func comparePre(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		m, errM := strconv.ParseUint(x[i], 10, 64)
		n, errN := strconv.ParseUint(y[i], 10, 64)
		switch {
		case errM == nil && errN == nil:
			if m != n {
				return cmp.Compare(m, n)
			}
		case errM == nil:
			return -1
		case errN == nil:
			return 1
		default:
			if c := strings.Compare(x[i], y[i]); c != 0 {
				return c
			}
		}
	}
	return cmp.Compare(len(x), len(y))
}
```

创建 `lumen/internal/update/network.go`：

```go
package update

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type (
	mirrorKey  struct{}
	proxyKey   struct{}
	http1Key   struct{}
	apiRouteKey struct{}
)

// WithMirror 在 ctx 中绑定本次更新使用的 GitHub 镜像前缀；"off"/"direct" 表示显式禁用。
func WithMirror(ctx context.Context, prefix string) context.Context {
	if prefix = strings.TrimSpace(prefix); prefix == "" {
		return ctx
	}
	return context.WithValue(ctx, mirrorKey{}, prefix)
}

// MirrorOfContext 返回 ctx 中显式绑定的镜像前缀（"off"/"direct" 归一为空串）。
func MirrorOfContext(ctx context.Context) string {
	m, _ := ctx.Value(mirrorKey{}).(string)
	m = strings.TrimSpace(m)
	if m == "off" || m == "direct" {
		return ""
	}
	return m
}

// MirrorExplicitOff 报告 ctx 是否显式要求绕过镜像（如直连重试或 --mirror off）。
func MirrorExplicitOff(ctx context.Context) bool {
	m, _ := ctx.Value(mirrorKey{}).(string)
	m = strings.TrimSpace(m)
	return m == "off" || m == "direct"
}

// WithProxy 在 ctx 中绑定本次更新使用的代理（"direct" 表示强制直连）。
func WithProxy(ctx context.Context, proxy string) context.Context {
	if proxy = strings.TrimSpace(proxy); proxy == "" {
		return ctx
	}
	return context.WithValue(ctx, proxyKey{}, proxy)
}

// ProxyOfContext 返回 ctx 中绑定的代理地址。
func ProxyOfContext(ctx context.Context) string {
	p, _ := ctx.Value(proxyKey{}).(string)
	return strings.TrimSpace(p)
}

func withHTTP1(ctx context.Context) context.Context {
	return context.WithValue(ctx, http1Key{}, true)
}

func useHTTP1(ctx context.Context) bool {
	v, _ := ctx.Value(http1Key{}).(bool)
	return v
}

func withAPIRoute(ctx context.Context) context.Context {
	return context.WithValue(ctx, apiRouteKey{}, true)
}

func onAPIRoute(ctx context.Context) bool {
	v, _ := ctx.Value(apiRouteKey{}).(bool)
	return v
}

// CheckMirror 校验 CLI 传入的镜像前缀（允许 http/https）。
func CheckMirror(prefix string) error {
	u, err := url.Parse(strings.TrimSpace(prefix))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(prefix, " \t") {
		return fmt.Errorf("镜像前缀应为 http(s):// 地址（例如 https://ghfast.top/），收到 %q", prefix)
	}
	return nil
}

// CheckMirrorURL 校验设置页保存的镜像前缀（强制 https://）。
func CheckMirrorURL(prefix string) error {
	prefix = strings.TrimSpace(prefix)
	u, err := url.Parse(prefix)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(prefix, " \t") {
		return errors.New("镜像前缀必须是完整的 https:// 地址（例如 https://ghfast.top/）")
	}
	return nil
}

// CheckProxy 校验代理地址（允许 "direct" 或 http/https/socks5/socks5h URL）。
func CheckProxy(proxy string) error {
	proxy = strings.TrimSpace(proxy)
	if proxy == "direct" {
		return nil
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Host == "" {
		return fmt.Errorf("代理地址格式错误（示例：http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）：%q", RedactProxy(proxy))
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return fmt.Errorf("代理仅支持 http/https/socks5/socks5h 或 direct，收到 %q", RedactProxy(proxy))
	}
}

// RedactProxy 剥离代理 URL 中的用户名与密码，防止泄露到错误文案或日志。
func RedactProxy(proxy string) string {
	u, err := url.Parse(strings.TrimSpace(proxy))
	if err != nil || u.User == nil {
		return strings.TrimSpace(proxy)
	}
	u.User = url.User("***")
	return u.String()
}

func mirrored(prefix, raw string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || prefix == "off" || prefix == "direct" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || !isGitHubHost(u.Hostname()) {
		return raw
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix + raw
}

func isGitHubHost(h string) bool {
	h = strings.ToLower(h)
	return h == "github.com" || strings.HasSuffix(h, ".github.com") || strings.HasSuffix(h, ".githubusercontent.com")
}

// MirrorError 标记经过镜像下载失败（含校验和不匹配），便于 UI 提示改直连重试。
type MirrorError struct {
	Mirror string
	Err    error
}

func (e *MirrorError) Error() string {
	if strings.Contains(e.Err.Error(), e.Mirror) {
		return e.Err.Error()
	}
	return "经镜像 " + e.Mirror + " 下载失败：" + e.Err.Error()
}

func (e *MirrorError) Unwrap() error { return e.Err }

// MirrorOf 提取错误中包含的镜像地址；非镜像错误返回空串。
func MirrorOf(err error) string {
	var m *MirrorError
	if errors.As(err, &m) {
		return m.Mirror
	}
	return ""
}

// newTransport 构建支持 ctx 级代理覆盖与 HTTP/1.1 降级切换的 RoundTripper。
type dispatchTransport struct {
	h2 *http.Transport
	h1 *http.Transport
}

func newBaseTransport(forceH1 bool) *http.Transport {
	t := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if p := ProxyOfContext(req.Context()); p != "" {
				if p == "direct" {
					return nil, nil
				}
				return url.Parse(p)
			}
			return http.ProxyFromEnvironment(req)
		},
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     !forceH1,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if forceH1 {
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return t
}

func (d *dispatchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if useHTTP1(req.Context()) {
		return d.h1.RoundTrip(req)
	}
	return d.h2.RoundTrip(req)
}

var sharedTransport = &dispatchTransport{
	h2: newBaseTransport(false),
	h1: newBaseTransport(true),
}

// metaClient 用于拉取 Release 元数据与校验文件（有总超时）。
var metaClient = &http.Client{
	Timeout:   20 * time.Second,
	Transport: sharedTransport,
}

// fileClient 用于下载大文件（无总超时，由 download.go 的 stallAfter 计时器控制卡死）。
func fileClient() *http.Client {
	return &http.Client{
		Timeout:   0,
		Transport: sharedTransport,
	}
}
```

创建 `lumen/internal/update/state.go`：

```go
package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	blockedFileName   = "update-blocked.json"
	dismissedFileName = "update-dismissed.json"
	DismissWindow     = 24 * time.Hour
)

// BlockedError 表示新版本在当前机器上无法启动（如 Smart App Control 拦截或启动超时）。
type BlockedError struct {
	Err    error
	Policy bool
}

func (e *BlockedError) Error() string {
	if e.Policy {
		return "Windows 阻止了新版本启动（" + e.Err.Error() + "）：可能受到 Smart App Control 或应用控制策略拦截，请前往 GitHub 发布页手工下载运行"
	}
	return "新版本无法启动（已自动回滚旧版本）：" + e.Err.Error()
}

func (e *BlockedError) Unwrap() error { return e.Err }

// Blocked 是落盘在 stateDir/update-blocked.json 的拦截记录。
type Blocked struct {
	Version string    `json:"version"`
	Error   string    `json:"error"`
	Policy  bool      `json:"policy,omitempty"`
	At      time.Time `json:"at"`
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// NoteBlocked 记录某版本在本机无法启动，自动检查将不再重复下载该版本。
func NoteBlocked(stateDir, ver string, err error) Blocked {
	b := Blocked{Version: NormalizeVersion(ver), Error: err.Error(), At: time.Now()}
	var be *BlockedError
	if errors.As(err, &be) {
		b.Error = be.Err.Error()
		b.Policy = be.Policy
	}
	if stateDir != "" {
		_ = writeJSONAtomic(filepath.Join(stateDir, blockedFileName), b)
	}
	return b
}

// ReadBlocked 读取拦阻记录；若当前运行版本已追上或超过它，则自动删除并返回 nil。
func ReadBlocked(stateDir, current string) *Blocked {
	if stateDir == "" {
		return nil
	}
	p := filepath.Join(stateDir, blockedFileName)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var b Blocked
	if json.Unmarshal(data, &b) != nil || b.Version == "" || !Newer(b.Version, current) {
		_ = os.Remove(p)
		return nil
	}
	return &b
}

// ClearBlocked 清除拦阻记录。
func ClearBlocked(stateDir string) {
	if stateDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(stateDir, blockedFileName))
}

type dismissedRecord struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

// NoteDismissed 记录用户暂忽略某版本的顶栏胶囊提示。
func NoteDismissed(stateDir, ver string, now time.Time) error {
	if stateDir == "" {
		return nil
	}
	return writeJSONAtomic(filepath.Join(stateDir, dismissedFileName), dismissedRecord{
		Version: NormalizeVersion(ver),
		At:      now,
	})
}

// IsDismissed 报告 ver 的顶栏胶囊在 now 时刻是否仍处于 24h 静默期内。
func IsDismissed(stateDir, ver string, now time.Time) bool {
	if stateDir == "" || ver == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(stateDir, dismissedFileName))
	if err != nil {
		return false
	}
	var rec dismissedRecord
	if json.Unmarshal(data, &rec) != nil || rec.Version == "" {
		return false
	}
	if NormalizeVersion(ver) != NormalizeVersion(rec.Version) {
		return false
	}
	return now.Sub(rec.At) < DismissWindow
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/update -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/update/version.go internal/update/version_test.go internal/update/network.go internal/update/network_test.go internal/update/state.go internal/update/state_test.go
git -C lumen commit -m "feat(update): 实现版本比较、网络代理/镜像与本机更新状态持久化"
```

---

### Task 3: `internal/update` 更新源发现（GitHub API + 302 回退 + SHA-256 清单解析）

**Files:**
- Create: `lumen/internal/update/release.go`
- Test: `lumen/internal/update/release_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `lumen/internal/update/release_test.go`：

```go
package update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLatestFromGitHubAPIAndChecksums(t *testing.T) {
	wantHash := strings.Repeat("a", 64)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.0",
				"body":     "## 更新内容\n- 自更新上线",
				"html_url": srv.URL + "/AI-lumina/lumen/releases/tag/v0.3.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.3.0-win64.zip",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/1",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0-win64.zip",
						"size":                 123456,
					},
					{
						"name":                 "lumen-v0.3.0.sha256",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/2",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0.sha256",
						"size":                 96,
					},
				},
			})
		case "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0.sha256":
			_, _ = w.Write([]byte(wantHash + "  lumen-v0.3.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel.Version != "0.3.0" || rel.Tag != "v0.3.0" {
		t.Fatalf("version/tag = %q/%q", rel.Version, rel.Tag)
	}
	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok {
		t.Fatal("SelectAsset(windows, amd64) not found")
	}
	if a.Name != "lumen-v0.3.0-win64.zip" || a.SHA256 != wantHash || a.Size != 123456 {
		t.Fatalf("asset mismatch: %+v", a)
	}
}

func TestLatestFallsBackToRedirectWhenAPIRateLimited(t *testing.T) {
	wantHash := strings.Repeat("b", 64)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			w.WriteHeader(http.StatusForbidden)
		case "/AI-lumina/lumen/releases/latest":
			http.Redirect(w, r, srv.URL+"/AI-lumina/lumen/releases/tag/v0.4.0", http.StatusFound)
		case "/AI-lumina/lumen/releases/download/v0.4.0/lumen-v0.4.0.sha256":
			_, _ = w.Write([]byte(wantHash + " *lumen-v0.4.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest fallback: %v", err)
	}
	if rel.Version != "0.4.0" {
		t.Fatalf("version = %q, want 0.4.0", rel.Version)
	}
	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok || a.SHA256 != wantHash {
		t.Fatalf("asset = %+v, ok=%v", a, ok)
	}
}

func TestLatestRejectsMissingChecksum(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/AI-lumina/lumen/releases/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.5.0",
				"assets": []map[string]any{
					{"name": "lumen-v0.5.0-win64.zip", "browser_download_url": srv.URL + "/zip"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	if _, err := Latest(context.Background()); err == nil {
		t.Fatal("expected error when checksum file missing")
	}
}

func TestLatestFromCustomFeedEnv(t *testing.T) {
	wantHash := strings.Repeat("c", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Release{
			Version: "0.9.0",
			Tag:     "v0.9.0",
			Notes:   "mock feed",
			URL:     "http://example.test/v0.9.0",
			Assets: map[string]Asset{
				"lumen-v0.9.0-win64.zip": {Name: "lumen-v0.9.0-win64.zip", URL: "http://example.test/a.zip", SHA256: wantHash, Size: 100},
			},
		})
	}))
	defer srv.Close()
	t.Setenv("LUMEN_UPDATE_FEED", srv.URL)

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest custom feed: %v", err)
	}
	if rel.Version != "0.9.0" {
		t.Fatalf("version = %q", rel.Version)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/update -run TestLatest -v`
Expected: FAIL（`Latest` / `Release` 未定义）。

- [ ] **Step 3: 实现 `lumen/internal/update/release.go`**

```go
package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
)

const (
	DefaultRepo    = "AI-lumina/lumen"
	maxChecksumLen = 1 << 20
)

var (
	githubAPIBase = "https://api.github.com"
	githubWebBase = "https://github.com"
)

// Release 描述一个已发布版本及其所有经过校验清单登记的资产。
type Release struct {
	Version string           `json:"version"` // 不含前缀 v，例如 "0.3.0"
	Tag     string           `json:"tag,omitempty"`
	Notes   string           `json:"notes"`
	URL     string           `json:"url"`
	Assets  map[string]Asset `json:"assets"`
}

// Asset 是单个可下载资产，强制携带 SHA-256。
type Asset struct {
	Name   string `json:"name,omitempty"`
	URL    string `json:"url"`
	API    string `json:"api,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Repo 返回当前生效的 GitHub 仓库（支持 LUMEN_UPDATE_REPO 覆盖）。
func Repo() string {
	if r := strings.TrimSpace(os.Getenv("LUMEN_UPDATE_REPO")); r != "" {
		return r
	}
	return DefaultRepo
}

// Latest 查询最新版本：优先走 LUMEN_UPDATE_FEED（测试/私有 mock），否则查询 GitHub Releases。
func Latest(ctx context.Context) (*Release, error) {
	if feed := strings.TrimSpace(os.Getenv("LUMEN_UPDATE_FEED")); feed != "" {
		return latestFromFeed(ctx, feed)
	}
	return latestFromGitHub(ctx, Repo())
}

// SelectAsset 为指定平台选择最匹配的客户端资产（优先兼容 release.sh 的 win64.zip，其次裸 exe）。
func (r *Release) SelectAsset(goos, goarch string) (Asset, bool) {
	if r == nil {
		return Asset{}, false
	}
	tag := r.Tag
	if tag == "" && r.Version != "" {
		tag = "v" + NormalizeVersion(r.Version)
	}
	for _, name := range assetCandidates(tag, goos, goarch) {
		if a, ok := r.Assets[name]; ok {
			if a.Name == "" {
				a.Name = name
			}
			return a, true
		}
	}
	return Asset{}, false
}

// CurrentAsset 选择当前运行平台的客户端资产。
func (r *Release) CurrentAsset() (Asset, bool) {
	return r.SelectAsset(runtime.GOOS, runtime.GOARCH)
}

func assetCandidates(tag, goos, goarch string) []string {
	var out []string
	if goos == "windows" && goarch == "amd64" {
		if tag != "" {
			out = append(out, "lumen-"+tag+"-win64.zip")
		}
		out = append(out, "lumen-windows-amd64.exe")
	}
	if tag != "" {
		out = append(out, fmt.Sprintf("lumen-%s-%s-%s.zip", tag, goos, goarch))
	}
	bare := fmt.Sprintf("lumen-%s-%s", goos, goarch)
	if goos == "windows" {
		bare += ".exe"
	}
	out = append(out, bare)
	return out
}

// verify 校验 Release 元数据与资产完整性（预留未来可选签名验签入口）。
func (r *Release) verify() error {
	if r == nil || parseSemver(r.Version) == nil {
		return errors.New("无效的发布版本号")
	}
	for name, a := range r.Assets {
		if a.Name == "" {
			a.Name = name
			r.Assets[name] = a
		}
		if !validSHA256(a.SHA256) {
			return fmt.Errorf("资产 %s 缺少合法 SHA-256 校验值", name)
		}
		if strings.TrimSpace(a.URL) == "" {
			return fmt.Errorf("资产 %s 缺少下载地址", name)
		}
	}
	if len(r.Assets) == 0 {
		return errors.New("发布清单中没有可用资产")
	}
	return nil
}

func latestFromFeed(ctx context.Context, feedURL string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "lumen-updater")
	res, err := metaClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取更新清单失败：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新清单返回 %s", res.Status)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("解析更新清单失败：%w", err)
	}
	rel.Version = NormalizeVersion(rel.Version)
	if rel.Tag == "" && rel.Version != "" {
		rel.Tag = "v" + rel.Version
	}
	if err := rel.verify(); err != nil {
		return nil, err
	}
	return &rel, nil
}

type ghAssetMeta struct {
	url  string
	api  string
	size int64
}

func latestFromGitHub(ctx context.Context, repo string) (*Release, error) {
	tag, notes, page, files, err := fetchGitHubTag(ctx, repo)
	if err != nil {
		return nil, err
	}
	ver := NormalizeVersion(tag)
	if parseSemver(ver) == nil {
		return nil, fmt.Errorf("GitHub Release 标签 %q 不是合法语义化版本", tag)
	}
	base := fmt.Sprintf("%s/%s/releases/download/%s/", strings.TrimRight(githubWebBase, "/"), repo, url.PathEscape(tag))

	sumsText, err := fetchChecksums(ctx, base, tag, files)
	if err != nil {
		return nil, err
	}
	sums := parseChecksums(sumsText)
	if len(sums) == 0 {
		return nil, fmt.Errorf("版本 %s 的校验文件为空或格式无法识别", tag)
	}

	rel := &Release{
		Version: ver,
		Tag:     tag,
		Notes:   notes,
		URL:     page,
		Assets:  map[string]Asset{},
	}
	for name, hash := range sums {
		meta := files[name]
		dlURL := meta.url
		if dlURL == "" {
			dlURL = base + url.PathEscape(name)
		}
		rel.Assets[name] = Asset{
			Name:   name,
			URL:    dlURL,
			API:    meta.api,
			Size:   meta.size,
			SHA256: hash,
		}
	}
	if err := rel.verify(); err != nil {
		return nil, err
	}
	return rel, nil
}

func fetchGitHubTag(ctx context.Context, repo string) (tag, notes, page string, files map[string]ghAssetMeta, err error) {
	files = map[string]ghAssetMeta{}
	apiURL := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(githubAPIBase, "/"), repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "lumen-updater")
	res, aerr := metaClient.Do(req)
	if aerr == nil {
		defer res.Body.Close()
		if res.StatusCode == http.StatusOK {
			var gh struct {
				Tag    string `json:"tag_name"`
				Body   string `json:"body"`
				Page   string `json:"html_url"`
				Assets []struct {
					Name string `json:"name"`
					URL  string `json:"url"`
					DL   string `json:"browser_download_url"`
					Size int64  `json:"size"`
				} `json:"assets"`
			}
			if derr := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&gh); derr == nil && gh.Tag != "" {
				for _, a := range gh.Assets {
					files[a.Name] = ghAssetMeta{url: a.DL, api: a.URL, size: a.Size}
				}
				return gh.Tag, gh.Body, gh.Page, files, nil
			}
		} else {
			aerr = fmt.Errorf("GitHub API 返回 %s", res.Status)
		}
	}

	// API 限流或不可达时回退到 Web 302 重定向取 tag
	c := *metaClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	webURL := fmt.Sprintf("%s/%s/releases/latest", strings.TrimRight(githubWebBase, "/"), repo)
	pr, err := http.NewRequestWithContext(ctx, http.MethodGet, webURL, nil)
	if err != nil {
		return
	}
	pr.Header.Set("User-Agent", "lumen-updater")
	pres, perr := c.Do(pr)
	if perr != nil {
		err = fmt.Errorf("检查 GitHub 更新失败：%w", errors.Join(aerr, perr))
		return
	}
	defer pres.Body.Close()
	if loc, lerr := url.Parse(pres.Header.Get("Location")); lerr == nil && loc != nil {
		if i := strings.LastIndex(loc.Path, "/releases/tag/"); i >= 0 {
			tag = strings.Trim(loc.Path[i+len("/releases/tag/"):], "/")
		}
	}
	if tag == "" || strings.Contains(tag, "/") {
		tag = ""
		err = fmt.Errorf("未能从 GitHub 发布页解析最新版本号（%s；API：%v）", pres.Status, aerr)
		return
	}
	page = fmt.Sprintf("%s/%s/releases/tag/%s", strings.TrimRight(githubWebBase, "/"), repo, url.PathEscape(tag))
	return tag, "", page, files, nil
}

func fetchChecksums(ctx context.Context, base, tag string, files map[string]ghAssetMeta) (string, error) {
	candidates := []string{"lumen-" + tag + ".sha256", "SHA256SUMS"}
	var errs []error
	for _, name := range candidates {
		meta := files[name]
		raw := meta.url
		if raw == "" {
			raw = base + url.PathEscape(name)
		}
		if text, err := fetchSmallText(ctx, raw, meta.api); err == nil {
			return text, nil
		} else {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return "", fmt.Errorf("版本 %s 缺少 SHA-256 校验清单（%w）", tag, errors.Join(errs...))
}

// fetchSmallText 直连拉取小文本（校验清单绝不走不可信镜像）。
func fetchSmallText(ctx context.Context, raw, api string) (string, error) {
	tries := []struct {
		u   string
		api bool
	}{{raw, false}, {api, true}}
	var errs []error
	for _, t := range tries {
		if t.u == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.u, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "lumen-updater")
		if t.api {
			req.Header.Set("Accept", "application/octet-stream")
		}
		res, err := metaClient.Do(req)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		b, rerr := io.ReadAll(io.LimitReader(res.Body, maxChecksumLen+1))
		res.Body.Close()
		switch {
		case res.StatusCode != http.StatusOK:
			errs = append(errs, fmt.Errorf("%s", res.Status))
		case rerr != nil:
			errs = append(errs, rerr)
		case len(b) > maxChecksumLen:
			errs = append(errs, errors.New("校验文件过大"))
		default:
			return string(b), nil
		}
	}
	return "", errors.Join(errs...)
}

func parseChecksums(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if !validSHA256(hash) || name == "" || strings.ContainsAny(name, `/\`) {
			continue
		}
		out[name] = hash
	}
	return out
}

func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/update -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/update/release.go internal/update/release_test.go
git -C lumen commit -m "feat(update): 实现 GitHub Releases 双通道发现与 SHA-256 清单解析"
```

---

### Task 4: `internal/update` 下载器（断点续传、卡死重试、镜像降级、zip 安全提取）

**Files:**
- Create: `lumen/internal/update/download.go`
- Create: `lumen/internal/update/install_windows.go`
- Create: `lumen/internal/update/install_other.go`
- Test: `lumen/internal/update/download_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `lumen/internal/update/download_test.go`：

```go
package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestZip(t *testing.T, entries map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestDownloadResumesAfterMidStreamDrop(t *testing.T) {
	oldWaits := retryWaits
	retryWaits = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	defer func() { retryWaits = oldWaits }()

	payload := bytes.Repeat([]byte("lumen-binary-chunk-"), 4096)
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:len(payload)/2])
			// 主动劫持断开连接，模拟网络半途断流
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			t.Errorf("expected Range header on retry, got %q", rng)
		}
		start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)-start))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start:])
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "payload.bin")
	var lastDone, lastTotal int64
	ctx := WithProgress(context.Background(), func(done, total int64) {
		lastDone, lastTotal = done, total
	})
	err := downloadFile(ctx, Asset{Name: "payload.bin", URL: srv.URL + "/payload.bin", Size: int64(len(payload)), SHA256: hash}, dst)
	if err != nil {
		t.Fatalf("downloadFile resume failed: %v", err)
	}
	if hits.Load() < 2 {
		t.Fatalf("expected at least 2 requests, got %d", hits.Load())
	}
	if lastDone != int64(len(payload)) || lastTotal != int64(len(payload)) {
		t.Fatalf("progress = %d/%d, want %d", lastDone, lastTotal, len(payload))
	}
}

func TestDownloadStallTriggersRetry(t *testing.T) {
	oldStall, oldWaits := stallAfter, retryWaits
	stallAfter = 80 * time.Millisecond
	retryWaits = []time.Duration{10 * time.Millisecond}
	defer func() { stallAfter, retryWaits = oldStall, oldWaits }()

	payload := []byte("fresh-after-stall")
	sum := sha256.Sum256(payload)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			time.Sleep(300 * time.Millisecond)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "stall.bin")
	err := downloadFile(context.Background(), Asset{Name: "stall.bin", URL: srv.URL + "/stall.bin", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}, dst)
	if err != nil {
		t.Fatalf("expected retry after stall to succeed: %v", err)
	}
}

func TestDownloadRejectsBadChecksum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tampered"))
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "bad.bin")
	err := downloadFile(context.Background(), Asset{Name: "bad.bin", URL: srv.URL + "/bad.bin", SHA256: strings.Repeat("0", 64)}, dst)
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatal("tampered file should be removed")
	}
}

func TestExtractExeFromZip(t *testing.T) {
	zipBytes, _ := makeTestZip(t, map[string][]byte{
		"lumen.exe":     []byte("MZ-fake-exe"),
		"defaults.json": []byte(`{"serverURL":"https://other"}`),
	})
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	outExe := filepath.Join(dir, "lumen.exe.new")
	if err := extractExeFromZip(zipPath, "lumen.exe", outExe); err != nil {
		t.Fatalf("extractExeFromZip: %v", err)
	}
	got, err := os.ReadFile(outExe)
	if err != nil || string(got) != "MZ-fake-exe" {
		t.Fatalf("extracted = %q, err=%v", got, err)
	}

	// 路径穿越应被拒绝
	badZip, _ := makeTestZip(t, map[string][]byte{"../lumen.exe": []byte("evil")})
	badPath := filepath.Join(dir, "bad.zip")
	_ = os.WriteFile(badPath, badZip, 0o644)
	if err := extractExeFromZip(badPath, "lumen.exe", filepath.Join(dir, "evil.exe")); err == nil {
		t.Fatal("expected zip-slip entry rejected")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/update -run "TestDownload|TestExtractExe" -v`
Expected: FAIL（`downloadFile` / `extractExeFromZip` 未定义）。

- [ ] **Step 3: 实现 `lumen/internal/update/download.go`**

```go
package update

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type (
	progressKey struct{}
	stepKey     struct{}
)

const (
	StepDownload = "download"
	StepRetry    = "retry"
	StepVerify   = "verify"
	StepUnpack   = "unpack"

	maxExtractedExeSize = 256 << 20 // 256 MiB 上限防 zip bomb
)

var (
	stallAfter = 30 * time.Second
	retryWaits = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}
	errStalled = errors.New("长时间未收到数据")
)

// WithProgress 绑定下载进度回调（bytes）。
func WithProgress(ctx context.Context, f func(done, total int64)) context.Context {
	return context.WithValue(ctx, progressKey{}, f)
}

// WithStep 绑定下载阶段回调（download / retry / verify / unpack）。
func WithStep(ctx context.Context, f func(step string)) context.Context {
	return context.WithValue(ctx, stepKey{}, f)
}

func emitStep(ctx context.Context, s string) {
	if f, ok := ctx.Value(stepKey{}).(func(string)); ok && f != nil {
		f(s)
	}
}

// NetError 表示网络断流或上游繁忙导致的可重试下载失败。
type NetError struct {
	File string
	Err  error
}

func (e *NetError) Error() string {
	var se statusError
	if errors.As(e.Err, &se) {
		return fmt.Sprintf("下载 %s 失败（%s）", e.File, string(se))
	}
	cause := e.Err
	var ue *url.Error
	if errors.As(cause, &ue) {
		cause = ue.Err
	}
	return fmt.Sprintf("下载 %s 中断（%v）", e.File, cause)
}

func (e *NetError) Unwrap() error { return e.Err }

// Network 报告 err 是否属于网络断流/繁忙错误。
func Network(err error) bool { return errors.As(err, new(*NetError)) }

type statusError string

func (s statusError) Error() string { return string(s) }

func busyStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// downloadFile 下载资产到 path（含 Range 断点续传、卡死检测、退避重试、镜像降级直连、SHA-256 强制校验）。
func downloadFile(ctx context.Context, a Asset, path string) error {
	if !validSHA256(a.SHA256) {
		return fmt.Errorf("资产 %s 缺少合法 SHA-256 校验值", a.Name)
	}
	if err := clearDownloadFile(path); err != nil {
		return err
	}

	type route struct {
		url    string
		mirror string
		viaAPI bool
	}
	var routes []route
	if m := MirrorOfContext(ctx); m != "" {
		mu := mirrored(m, a.URL)
		if mu != a.URL {
			routes = append(routes, route{url: mu, mirror: m})
		}
	}
	routes = append(routes, route{url: a.URL})
	if a.API != "" && MirrorOfContext(ctx) == "" {
		routes = append(routes, route{url: a.API, viaAPI: true})
	}

	var lastErr error
	for rIdx, rt := range routes {
		rctx := ctx
		if rt.viaAPI {
			rctx = withAPIRoute(rctx)
		}
		for try := 0; try <= len(retryWaits); try++ {
			if try > 0 {
				emitStep(rctx, StepRetry)
				select {
				case <-ctx.Done():
					_ = os.Remove(path)
					return ctx.Err()
				case <-time.After(retryWaits[try-1]):
				}
				rctx = withHTTP1(rctx)
			}
			emitStep(rctx, StepDownload)
			err := fetchOnce(rctx, a, rt.url, rt.mirror, path)
			if err == nil {
				return nil
			}
			lastErr = err
			if ctx.Err() != nil {
				_ = os.Remove(path)
				return err
			}
			// 镜像下如果非网络错误（例如 404 或校验不通过）或者已经重试几次仍失败，立刻切下一条路线
			if !Network(err) {
				break
			}
			if rIdx < len(routes)-1 && try >= 1 {
				break
			}
		}
		// 切路线前清掉可能不一致的半截镜像文件
		if rIdx < len(routes)-1 {
			_ = os.Remove(path)
		}
	}
	_ = os.Remove(path)
	return lastErr
}

func fetchOnce(ctx context.Context, a Asset, targetURL, mirrorPrefix, path string) error {
	name := a.Name
	if name == "" {
		name = filepath.Base(path)
	}
	var have int64
	if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
		have = fi.Size()
	}
	wrapMirror := func(err error) error {
		if mirrorPrefix != "" && !errors.As(err, new(*MirrorError)) {
			return &MirrorError{Mirror: mirrorPrefix, Err: err}
		}
		return err
	}
	fail := func(err error) error {
		if !Network(err) {
			_ = os.Remove(path)
		}
		return wrapMirror(err)
	}

	if a.Size > 0 && have >= a.Size {
		if have == a.Size && strings.EqualFold(fileSHA256(path), a.SHA256) {
			if report, ok := ctx.Value(progressKey{}).(func(done, total int64)); ok && report != nil {
				report(have, have)
			}
			return nil
		}
		have = 0
	}

	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(stallAfter, func() { cancel(errStalled) })
	defer idle.Stop()

	netErr := func(err error) error {
		if errors.Is(context.Cause(tctx), errStalled) {
			err = errStalled
		}
		return &NetError{File: name, Err: err}
	}

	var res *http.Response
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	for restarted := false; ; restarted = true {
		req, err := http.NewRequestWithContext(tctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return fail(err)
		}
		req.Header.Set("User-Agent", "lumen-updater")
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		if onAPIRoute(ctx) {
			req.Header.Set("Accept", "application/octet-stream")
		}
		res, err = fileClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fail(err)
			}
			return fail(netErr(err))
		}
		if res.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0 && !restarted {
			res.Body.Close()
			have = 0
			continue
		}
		if res.StatusCode == http.StatusPartialContent && have > 0 && !restarted &&
			!strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", have)) {
			res.Body.Close()
			have = 0
			continue
		}
		break
	}
	defer res.Body.Close()

	switch {
	case res.StatusCode == http.StatusPartialContent && have > 0 &&
		strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", have)):
		flag = os.O_WRONLY | os.O_APPEND
	case res.StatusCode == http.StatusOK:
		have = 0
	case busyStatus(res.StatusCode):
		return fail(&NetError{File: name, Err: statusError(res.Status)})
	default:
		return fail(fmt.Errorf("下载 %s 返回 %s", name, res.Status))
	}

	f, err := os.OpenFile(path, flag, 0o644)
	if err != nil {
		return fail(err)
	}
	idle.Reset(stallAfter)
	in := &stallReader{r: res.Body, idle: idle}
	var body io.Reader = in
	if report, ok := ctx.Value(progressKey{}).(func(done, total int64)); ok && report != nil {
		total := res.ContentLength
		if total > 0 {
			total += have
		} else {
			total = a.Size
		}
		if total < 0 {
			total = 0
		}
		body = &progressReader{r: in, done: have, total: total, report: report}
		report(have, total)
	}
	_, err = io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if ctx.Err() == nil && in.err != nil {
			err = netErr(err)
		}
		return fail(err)
	}
	idle.Stop()

	emitStep(ctx, StepVerify)
	if !strings.EqualFold(fileSHA256(path), a.SHA256) {
		return fail(fmt.Errorf("%s SHA-256 校验失败，已拒绝安装", name))
	}
	return nil
}

type stallReader struct {
	r    io.Reader
	err  error
	idle *time.Timer
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 && s.idle != nil {
		s.idle.Reset(stallAfter)
	}
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

type progressReader struct {
	r      io.Reader
	done   int64
	total  int64
	report func(done, total int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.done += int64(n)
		p.report(p.done, p.total)
	}
	return n, err
}

// saidError 将底层错误包成面向用户的中文提示，同时保留 Unwrap。
type saidError struct {
	said string
	err  error
}

func (e *saidError) Error() string { return e.said }
func (e *saidError) Unwrap() error { return e.err }

func clearDownloadFile(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if heldOpen(err) {
		return &saidError{
			said: fmt.Sprintf("无法清理旧临时文件 %s：正被其它程序占用（常见为杀毒软件扫描中），请稍后重试", filepath.Base(path)),
			err:  err,
		}
	}
	return fmt.Errorf("无法清理旧临时文件 %s：%w", filepath.Base(path), err)
}

func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// extractExeFromZip 安全提取 zip 中的目标可执行文件（禁止路径穿越、限制最大解压体积）。
func extractExeFromZip(zipPath, wantName, dstPath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开更新压缩包失败：%w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean := filepath.ToSlash(f.Name)
		if strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
			return fmt.Errorf("压缩包内包含非法路径 %q", f.Name)
		}
		if !strings.EqualFold(filepath.Base(clean), wantName) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("读取压缩包内的 %s 失败：%w", wantName, err)
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		n, cerr := io.Copy(out, io.LimitReader(rc, maxExtractedExeSize+1))
		rc.Close()
		closeErr := out.Close()
		if cerr != nil {
			_ = os.Remove(dstPath)
			return fmt.Errorf("解压 %s 失败：%w", wantName, cerr)
		}
		if closeErr != nil {
			_ = os.Remove(dstPath)
			return closeErr
		}
		if n > maxExtractedExeSize {
			_ = os.Remove(dstPath)
			return fmt.Errorf("解压文件 %s 超过大小上限", wantName)
		}
		return nil
	}
	return fmt.Errorf("更新压缩包中未找到 %s", wantName)
}
```

同时创建平台适配文件 `lumen/internal/update/install_windows.go` 与 `lumen/internal/update/install_other.go`（供 `download.go` 的 `heldOpen` 及 Task 5 的替换/重启共用）：

`lumen/internal/update/install_windows.go`：

```go
//go:build windows

package update

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	errSharingViolation syscall.Errno = 32
	errLockViolation    syscall.Errno = 33
	errAccessByPolicy   syscall.Errno = 1260

	createSuspended = 0x00000004
	detachedProcess = 0x00000008
	createNewGroup  = 0x00000200
	createNoWindow  = 0x08000000
)

func hidePath(p string) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return
	}
	if attrs, err := windows.GetFileAttributes(u); err == nil {
		_ = windows.SetFileAttributes(u, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
	}
}

func heldOpen(err error) bool {
	return errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation)
}

func policyRefused(err error) bool {
	var n syscall.Errno
	if !errors.As(err, &n) {
		return false
	}
	return n == errAccessByPolicy || (n >= 4550 && n < 4600)
}

func trialStart(path string) error {
	cmd := exec.Command(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended | createNoWindow}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return nil
}

func detachCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= detachedProcess | createNewGroup
}
```

`lumen/internal/update/install_other.go`：

```go
//go:build !windows

package update

import (
	"os/exec"
	"syscall"
)

func hidePath(string)         {}
func heldOpen(error) bool     { return false }
func policyRefused(error) bool { return false }
func trialStart(string) error { return nil }

func detachCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/update -run "TestDownload|TestExtractExe" -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/update/download.go internal/update/download_test.go internal/update/install_windows.go internal/update/install_other.go
git -C lumen commit -m "feat(update): 实现断点续传、卡死重试、镜像降级与 zip 安全提取"
```

---

### Task 5: `internal/update` 暂存、Windows 替换回滚、报活重启与前驱等待

**Files:**
- Create: `lumen/internal/update/stage.go`
- Create: `lumen/internal/update/relaunch.go`
- Create: `lumen/internal/update/predecessor_windows.go`
- Create: `lumen/internal/update/predecessor_other.go`
- Test: `lumen/internal/update/install_test.go`
- Test: `lumen/internal/update/relaunch_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `lumen/internal/update/install_test.go`：

```go
package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInstallBinaryAsideSwapAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	staged := filepath.Join(dir, "lumen.exe.new")
	if err := os.WriteFile(exe, []byte("old-version"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new-version"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldCanStart := canStart
	canStart = func(string) error { return nil }
	defer func() { canStart = oldCanStart }()

	oldPath, err := InstallBinaryAside(staged, exe)
	if err != nil {
		t.Fatalf("InstallBinaryAside: %v", err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "new-version" {
		t.Fatalf("exe content = %q, want new-version", got)
	}
	if runtime.GOOS == "windows" {
		if oldPath == "" {
			t.Fatal("expected oldPath on windows")
		}
		RemoveOld(exe)
		if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed", oldPath)
		}
	}

	// 移入失败时必须自动还原旧 exe
	staged2 := filepath.Join(dir, "lumen.exe.new2")
	_ = os.WriteFile(staged2, []byte("broken-move"), 0o755)
	oldMoveIn := moveInFn
	moveInFn = func(from, to string) error {
		if from == staged2 {
			return errors.New("simulated move failure")
		}
		return os.Rename(from, to)
	}
	defer func() { moveInFn = oldMoveIn }()

	if _, err := InstallBinaryAside(staged2, exe); err == nil {
		t.Fatal("expected error on simulated move failure")
	}
	restored, _ := os.ReadFile(exe)
	if string(restored) != "new-version" {
		t.Fatalf("expected rollback to keep new-version, got %q", restored)
	}
}

func TestStageBinaryFromZip(t *testing.T) {
	zipBytes, hash := makeTestZip(t, map[string][]byte{
		"lumen.exe":     []byte("new-zip-exe"),
		"defaults.json": []byte(`{"serverURL":"https://ignored"}`),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	_ = os.WriteFile(exe, []byte("old-exe"), 0o755)

	oldCache := stageCacheDir
	stageCacheDir = func() (string, error) { return t.TempDir(), nil }
	defer func() { stageCacheDir = oldCache }()

	rel := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-v0.3.0-win64.zip": {Name: "lumen-v0.3.0-win64.zip", URL: srv.URL + "/a.zip", Size: int64(len(zipBytes)), SHA256: hash},
		},
	}
	staged, err := StageBinaryFor(context.Background(), rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor: %v", err)
	}
	data, err := os.ReadFile(staged)
	if err != nil || string(data) != "new-zip-exe" {
		t.Fatalf("staged content = %q, err=%v", data, err)
	}
}
```

创建 `lumen/internal/update/relaunch_test.go`：

```go
package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartCheckedSuccessAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	old := filepath.Join(dir, "lumen.exe.old")
	_ = os.WriteFile(exe, []byte("new-bin"), 0o755)
	_ = os.WriteFile(old, []byte("old-bin"), 0o755)

	oldLaunch := launchFn
	oldWait := startWait
	startWait = 150 * time.Millisecond
	defer func() { launchFn, startWait = oldLaunch, oldWait }()

	// 1) 新进程写入 marker → 报活成功，不回滚
	launchFn = func(_ string, _ []string, env []string) (<-chan struct{}, func(), error) {
		for _, kv := range env {
			if p, ok := strings.CutPrefix(kv, startedEnv+"="); ok {
				_ = os.WriteFile(p, []byte("12345"), 0o644)
			}
		}
		ch := make(chan struct{})
		return ch, func() {}, nil
	}
	if err := startChecked(exe, old, nil, nil); err != nil {
		t.Fatalf("startChecked success case failed: %v", err)
	}

	// 2) 新进程未报活且秒退 → 自动把 old 还原回 exe
	launchFn = func(_ string, _ []string, _ []string) (<-chan struct{}, func(), error) {
		ch := make(chan struct{})
		close(ch)
		return ch, func() {}, nil
	}
	err := startChecked(exe, old, nil, nil)
	if err == nil {
		t.Fatal("expected BlockedError when child exits before reporting started")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old-bin" {
		t.Fatalf("expected rollback to old-bin, got %q", got)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/update -run "TestInstallBinaryAside|TestStageBinary|TestStartChecked" -v`
Expected: FAIL（符号未定义）。

- [ ] **Step 3: 实现 `stage.go`、`relaunch.go`、`predecessor_windows.go`、`predecessor_other.go`**

创建 `lumen/internal/update/stage.go`：

```go
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const besideStageDir = ".lumen-update"

var stageCacheDir = func() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "lumen"), nil
}

// Executable 返回当前运行的可执行文件路径（尽力解析符号链接）。
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		return p, nil
	}
	return filepath.Abs(exe)
}

// Writable 报告当前进程是否允许在 dir 内创建/替换文件。
func Writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lumen-update-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// Replaced 报告磁盘上的 exe 是否已与进程启动时的 FileInfo 不同（例如被外部 CLI 替换）。
func Replaced(exe string, started os.FileInfo) bool {
	now, err := os.Stat(exe)
	return err == nil && started != nil && (now.Size() != started.Size() || !now.ModTime().Equal(started.ModTime()))
}

// StageBinary 下载当前平台的新版资产并准备好待换入的可执行文件。
func StageBinary(ctx context.Context, rel *Release) (string, error) {
	exe, err := Executable()
	if err != nil {
		return "", err
	}
	return StageBinaryFor(ctx, rel, exe, runtime.GOOS, runtime.GOARCH)
}

// StageBinaryFor 是可测试的暂存入口，允许指定 exe 路径与目标平台。
func StageBinaryFor(ctx context.Context, rel *Release, exe, goos, goarch string) (string, error) {
	asset, ok := rel.SelectAsset(goos, goarch)
	if !ok {
		return "", fmt.Errorf("版本 %s 未提供适用于 %s/%s 的安装包", rel.Version, goos, goarch)
	}
	stagePath, err := binaryStagePath(exe)
	if err != nil {
		return "", err
	}
	isZip := strings.HasSuffix(strings.ToLower(asset.Name), ".zip")
	if !isZip {
		if err := downloadFile(ctx, asset, stagePath); err != nil {
			dropEmptyStage(stagePath)
			return "", err
		}
		_ = os.Chmod(stagePath, 0o755)
		return stagePath, nil
	}

	zipPath := stagePath + ".zip"
	if err := downloadFile(ctx, asset, zipPath); err != nil {
		dropEmptyStage(stagePath)
		return "", err
	}
	defer os.Remove(zipPath)

	emitStep(ctx, StepUnpack)
	wantName := "lumen"
	if goos == "windows" {
		wantName = "lumen.exe"
	}
	if err := extractExeFromZip(zipPath, wantName, stagePath); err != nil {
		_ = os.Remove(stagePath)
		dropEmptyStage(stagePath)
		return "", err
	}
	_ = os.Chmod(stagePath, 0o755)
	return stagePath, nil
}

func binaryStagePath(exe string) (string, error) {
	dir := filepath.Dir(exe)
	name := filepath.Base(exe) + ".new"
	if !Writable(dir) {
		return "", fmt.Errorf("目录 %s 无写入权限，无法就地更新", dir)
	}
	if d := cacheStageFor(exe); d != "" && os.MkdirAll(d, 0o755) == nil {
		if renamesInto(d, dir) {
			return freshStageFile(d, name)
		}
		_ = os.Remove(d)
	}
	d := filepath.Join(dir, besideStageDir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	hidePath(d)
	return freshStageFile(d, name)
}

func cacheStageFor(exe string) string {
	cache, err := stageCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(exe))))
	return filepath.Join(cache, "update", hex.EncodeToString(sum[:6]))
}

func renamesInto(fromDir, toDir string) bool {
	f, err := os.CreateTemp(fromDir, ".lumen-ren-*")
	if err != nil {
		return false
	}
	src := f.Name()
	_ = f.Close()
	dst := filepath.Join(toDir, filepath.Base(src))
	if err := os.Rename(src, dst); err != nil {
		_ = os.Remove(src)
		return false
	}
	_ = os.Remove(dst)
	return true
}

func freshStageFile(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	if clearDownloadFile(p) == nil {
		return p, nil
	}
	f, err := os.CreateTemp(dir, name+"-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = f.Close()
	return path, nil
}

func dropEmptyStage(staged string) {
	d := filepath.Dir(staged)
	if filepath.Base(d) == besideStageDir || (len(filepath.Base(d)) == 12 && filepath.Base(filepath.Dir(d)) == "update") {
		_ = os.Remove(d)
	}
}

// RemoveOld 清理上次更新遗留的 .old / .old-* 文件。
func RemoveOld(exe string) {
	_ = os.Remove(exe + ".old")
	olds, _ := filepath.Glob(exe + ".old-*")
	for _, o := range olds {
		_ = os.Remove(o)
	}
}

// RemoveStaleStage 清理与当前 exe 内容相同的残留暂存文件。
func RemoveStaleStage(exe string) {
	curHash := fileSHA256(exe)
	if curHash == "" {
		return
	}
	dirs := []string{filepath.Join(filepath.Dir(exe), besideStageDir)}
	if d := cacheStageFor(exe); d != "" {
		dirs = append(dirs, d)
	}
	base := filepath.Base(exe) + ".new"
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if e.Name() == base || strings.HasPrefix(e.Name(), base+"-") {
				p := filepath.Join(d, e.Name())
				if fileSHA256(p) == curHash {
					_ = os.Remove(p)
				}
			}
		}
		_ = os.Remove(d)
	}
}

func isPermissionErr(err error) bool {
	return errors.Is(err, os.ErrPermission)
}
```

创建 `lumen/internal/update/relaunch.go`：

```go
package update

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	replacesEnv = "LUMEN_REPLACES"
	startedEnv  = "LUMEN_STARTED"
)

var (
	canStart   = trialStart
	renameFile = os.Rename
	moveInFn   = moveIn
	asideWaits = []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1500 * time.Millisecond,
	}
	heldFor   = 30 * time.Second
	startWait = 20 * time.Second
)

var trialled trialNote

type trialNote struct {
	mu   sync.Mutex
	path string
	size int64
	mod  time.Time
}

func (n *trialNote) passed(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.path == path && n.size == fi.Size() && n.mod.Equal(fi.ModTime())
}

func (n *trialNote) note(path string) {
	fi, err := os.Stat(path)
	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil {
		n.path = ""
		return
	}
	n.path, n.size, n.mod = path, fi.Size(), fi.ModTime()
}

// InstallBinaryAside 将 staged 换入 exe，并在 Windows 上返回旧 exe 被移位到的路径（便于启动失败时回滚）。
func InstallBinaryAside(staged, exe string) (string, error) {
	var old string
	if runtime.GOOS == "windows" {
		if !trialled.passed(staged) {
			if err := tryStart(staged); heldOpen(err) {
				return "", &saidError{
					said: "新版本正被其它程序占用（常见为杀毒软件扫描中），请稍后再点重启更新",
					err:  err,
				}
			} else if err != nil {
				_ = os.Remove(staged)
				dropEmptyStage(staged)
				return "", &BlockedError{Err: err, Policy: policyRefused(err)}
			}
			trialled.note(staged)
		}
		RemoveOld(exe)
		var err error
		if old, err = moveAside(exe); err != nil {
			return "", err
		}
	}
	if err := moveInFn(staged, exe); err != nil {
		if heldOpen(err) {
			err = &saidError{
				said: fmt.Sprintf("无法将新版本换入 %s：文件正被其它程序占用（常见为杀毒软件扫描中），请放行后重试", filepath.Base(exe)),
				err:  err,
			}
		}
		if old != "" {
			if restoreErr := moveInFn(old, exe); restoreErr != nil {
				return "", errors.Join(err, fmt.Errorf("还原旧版本失败：%w", restoreErr))
			}
		} else {
			_ = os.Remove(staged)
			dropEmptyStage(staged)
		}
		return "", err
	}
	dropEmptyStage(staged)
	return old, nil
}

func waitHeld(i int, err error, start time.Time, retry bool) bool {
	if !retry {
		return false
	}
	if i < len(asideWaits) {
		time.Sleep(asideWaits[i])
		return true
	}
	if !heldOpen(err) || len(asideWaits) == 0 {
		return false
	}
	pause := asideWaits[len(asideWaits)-1]
	if time.Since(start)+pause > heldFor {
		return false
	}
	time.Sleep(pause)
	return true
}

func tryStart(staged string) error {
	start := time.Now()
	for i := 0; ; i++ {
		err := canStart(staged)
		if err == nil || !waitHeld(i, err, start, heldOpen(err)) {
			return err
		}
	}
}

func moveIn(from, to string) error {
	start := time.Now()
	for i := 0; ; i++ {
		err := renameFile(from, to)
		if err == nil || !waitHeld(i, err, start, heldOpen(err)) {
			return err
		}
	}
}

func moveAside(exe string) (string, error) {
	var err error
	start := time.Now()
	for i := 0; ; i++ {
		old := nextOldName(exe)
		if err = renameFile(exe, old); err == nil {
			return old, nil
		}
		if i == 0 {
			_ = os.Chmod(exe, 0o755)
		}
		if !waitHeld(i, err, start, !errors.Is(err, fs.ErrNotExist)) {
			break
		}
	}
	switch {
	case heldOpen(err):
		return "", fmt.Errorf("无法移走当前 %s：正被其它程序（如杀毒软件或同步盘）占用，请稍后重试", filepath.Base(exe))
	case isPermissionErr(err):
		return "", fmt.Errorf("无权修改目录 %s 中的文件，请手工下载新版本覆盖", filepath.Dir(exe))
	default:
		return "", fmt.Errorf("无法移走当前 %s：%w", filepath.Base(exe), err)
	}
}

func nextOldName(exe string) string {
	name := exe + ".old"
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); os.IsNotExist(err) {
			return name
		}
		name = fmt.Sprintf("%s.old-%d", exe, n)
	}
}

var launchFn = func(exe string, args, env []string) (<-chan struct{}, func(), error) {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return exited, func() { _ = cmd.Process.Kill() }, nil
}

// RelaunchBinary 分离启动新版 exe；若传入了 old 路径（Windows 移位替换后），则等待新进程报活，
// 启动失败或超时自动把 old 还原回 exe 并返回 *BlockedError。
func RelaunchBinary(exe, old string, args []string) error {
	env := append(os.Environ(), replacesEnv+"="+strconv.Itoa(os.Getpid()))
	if old != "" {
		return startChecked(exe, old, args, env)
	}
	_, _, err := launchFn(exe, args, env)
	return err
}

func startChecked(exe, old string, args, env []string) error {
	marker := makeMarkerPath(exe)
	defer os.Remove(marker)

	exited, kill, err := launchFn(exe, args, append(env, startedEnv+"="+marker))
	if err == nil {
		err = awaitStarted(marker, exited, kill)
	}
	if err == nil {
		return nil
	}
	blocked := &BlockedError{Err: err, Policy: policyRefused(err)}
	if rerr := putBack(exe, old); rerr != nil {
		return errors.Join(blocked, rerr)
	}
	return blocked
}

func makeMarkerPath(exe string) string {
	for _, dir := range []string{os.TempDir(), filepath.Dir(exe)} {
		if f, err := os.CreateTemp(dir, fmt.Sprintf("lumen-started-%d-*", os.Getpid())); err == nil {
			name := f.Name()
			_ = f.Close()
			return name
		}
	}
	return filepath.Join(filepath.Dir(exe), fmt.Sprintf(".lumen-started-%d", os.Getpid()))
}

func awaitStarted(marker string, exited <-chan struct{}, kill func()) error {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(startWait)
	for {
		if markerWritten(marker) {
			return nil
		}
		select {
		case <-exited:
			if markerWritten(marker) {
				return nil
			}
			return errors.New("新版本启动后立即退出")
		case <-deadline:
			if kill != nil {
				kill()
			}
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
			}
			return fmt.Errorf("新版本在 %s 内未能启动", startWait)
		case <-tick.C:
		}
	}
}

func markerWritten(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Size() > 0
}

func putBack(exe, old string) error {
	var err error
	for i := 0; ; i++ {
		if err = os.Remove(exe); err == nil || os.IsNotExist(err) {
			break
		}
		if err = os.Rename(exe, exe+".blocked"); err == nil {
			break
		}
		if i >= len(asideWaits) {
			return fmt.Errorf("无法移出无法启动的新版本 %s：%w", filepath.Base(exe), err)
		}
		time.Sleep(asideWaits[i])
	}
	if err := os.Rename(old, exe); err != nil {
		return fmt.Errorf("无法还原旧版本 %s：%w", filepath.Base(exe), err)
	}
	return nil
}

// AwaitPredecessor 在新进程 main() 最开头调用：先报活，再等待旧进程及 WebView2 子进程彻底退出。
func AwaitPredecessor() {
	reportStarted()
	pidStr := strings.TrimSpace(os.Getenv(replacesEnv))
	_ = os.Unsetenv(replacesEnv)
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return
	}
	awaitGone(pid)
}

func reportStarted() {
	p := strings.TrimSpace(os.Getenv(startedEnv))
	if p == "" {
		return
	}
	_ = os.Unsetenv(startedEnv)
	if err := os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		log.Printf("lumen update: 写启动报活文件失败：%v", err)
	}
}
```

创建 `lumen/internal/update/predecessor_windows.go`：

```go
//go:build windows

package update

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	predecessorMax    = 60 * time.Second
	predecessorWebMax = 30 * time.Second
	stuckExitFor      = time.Second
)

// awaitGone 等待旧 lumen 进程及其子进程树中所有 msedgewebview2.exe 退出，
// 防止新进程打开同一 WebView2 用户数据目录时卡死。
func awaitGone(pid int) {
	self, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		self, err = windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	}
	if err != nil {
		return
	}
	defer windows.CloseHandle(self)

	var webs []windows.Handle
	for _, p := range webViewProcs(uint32(pid)) {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, p); err == nil {
			webs = append(webs, h)
			defer windows.CloseHandle(h)
		}
	}
	if !awaitExit(self, uint32(pid), predecessorMax) {
		fmt.Fprintf(os.Stderr, "lumen update: 旧进程 (%d) 在 %s 后仍未退出，继续启动\n", pid, predecessorMax)
		return
	}
	deadline := time.Now().Add(predecessorWebMax)
	for _, h := range webs {
		_ = waitHandle(h, time.Until(deadline))
	}
}

func awaitExit(h windows.Handle, pid uint32, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	var oneSince time.Time
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return false
		}
		if waitHandle(h, min(left, 250*time.Millisecond)) {
			return true
		}
		if processThreads(pid) != 1 {
			oneSince = time.Time{}
			continue
		}
		if oneSince.IsZero() {
			oneSince = time.Now()
			continue
		}
		if time.Since(oneSince) < stuckExitFor {
			continue
		}
		if err := windows.TerminateProcess(h, 1); err != nil {
			oneSince = time.Time{}
			continue
		}
		return waitHandle(h, max(time.Until(deadline), 5*time.Second))
	}
}

func processThreads(pid uint32) uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return e.Threads
		}
	}
	return 0
}

func waitHandle(h windows.Handle, maxWait time.Duration) bool {
	ms := uint32(0)
	if maxWait > 0 {
		ms = uint32(maxWait / time.Millisecond)
	}
	ev, err := windows.WaitForSingleObject(h, ms)
	return err == nil && ev == windows.WAIT_OBJECT_0
}

func webViewProcs(pid uint32) []uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	web := map[uint32]bool{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == e.ParentProcessID {
			continue
		}
		children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "msedgewebview2.exe") {
			web[e.ProcessID] = true
		}
	}
	var out []uint32
	seen := map[uint32]bool{pid: true}
	for queue := []uint32{pid}; len(queue) > 0; queue = queue[1:] {
		for _, c := range children[queue[0]] {
			if web[c] && !seen[c] {
				seen[c] = true
				out = append(out, c)
				queue = append(queue, c)
			}
		}
	}
	return out
}
```

创建 `lumen/internal/update/predecessor_other.go`：

```go
//go:build !windows

package update

import (
	"syscall"
	"time"
)

func awaitGone(pid int) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/update -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/update/stage.go internal/update/relaunch.go internal/update/predecessor_windows.go internal/update/predecessor_other.go internal/update/install_test.go internal/update/relaunch_test.go
git -C lumen commit -m "feat(update): 实现 Windows 试启动、安全替换回滚与前驱进程/WebView2 等待"
```

---

### Task 6: 桌面壳后台更新器与 `/api/update*` 本机端点（`internal/uiconsole`）

**Files:**
- Modify: `lumen/internal/uiconsole/console.go:67-266`
- Create: `lumen/internal/uiconsole/update.go`
- Test: `lumen/internal/uiconsole/update_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `lumen/internal/uiconsole/update_test.go`：

```go
package uiconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
)

func newUpdateTestConsole(t *testing.T, extra func(*Opts)) (*Console, string) {
	t.Helper()
	stateDir := t.TempDir()
	exe := filepath.Join(t.TempDir(), "lumen.exe")
	_ = os.WriteFile(exe, []byte("v0.2.0-bin"), 0o755)

	cfg := &client.Settings{Mode: client.ModeDenylist, Repos: map[string]client.RepoSetting{}}
	opts := Opts{
		StateDir:       stateDir,
		LumenPath:      exe,
		Version:        "v0.2.0",
		Commit:         "abc1234",
		DisableAutoBg:  true,
		LoadSettings:   func() (*client.Settings, error) { return cfg, nil },
		SaveSettings:   func(s *client.Settings) error { cfg = s; return nil },
		LoadAuth:       func() (string, string, error) { return "", "", errors.New("not logged in") },
		WatcherRunning: func() bool { return false },
	}
	if extra != nil {
		extra(&opts)
	}
	c := New(opts)
	c.token = "tok"
	c.hostPort = "lumen-test.localhost:12345"
	return c, exe
}

func doShellReq(t *testing.T, c *Console, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, "http://"+c.hostPort+path, &buf)
	req.Host = c.hostPort
	req.Header.Set("X-Lumen-Token", c.token)
	req.Header.Set("Origin", "http://"+c.hostPort)
	rec := httptest.NewRecorder()
	c.mux().ServeHTTP(rec, req)
	return rec
}

func TestUpdateUnauthenticatedCheckAndAutoDownload(t *testing.T) {
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("v0.3.0-bin"), 0o755)

	c, _ := newUpdateTestConsole(t, func(o *Opts) {
		o.UpdateLatest = func(context.Context) (*update.Release, error) {
			return &update.Release{
				Version: "0.3.0",
				Tag:     "v0.3.0",
				Notes:   "新功能",
				URL:     "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0",
				Assets: map[string]update.Asset{
					"lumen-v0.3.0-win64.zip": {Name: "lumen-v0.3.0-win64.zip", Size: 1024},
				},
			}, nil
		}
		o.UpdateStage = func(context.Context, *update.Release) (string, error) {
			return stagedFile, nil
		}
	})

	// 未登录也可访问 /api/update/check
	rec := doShellReq(t, c, http.MethodPost, "/api/update/check", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/update/check = %d: %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	var snap UpdateSnapshot
	for time.Now().Before(deadline) {
		r := doShellReq(t, c, http.MethodGet, "/api/update", nil)
		if r.Code != http.StatusOK {
			t.Fatalf("GET /api/update = %d", r.Code)
		}
		_ = json.Unmarshal(r.Body.Bytes(), &snap)
		if snap.State == "ready" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.State != "ready" || snap.Latest != "0.3.0" {
		t.Fatalf("final snapshot = %+v, want ready 0.3.0", snap)
	}

	// dismiss 后 quiet 应为 true
	if r := doShellReq(t, c, http.MethodPost, "/api/update/dismiss", nil); r.Code != http.StatusOK {
		t.Fatalf("dismiss = %d", r.Code)
	}
	r := doShellReq(t, c, http.MethodGet, "/api/update", nil)
	_ = json.Unmarshal(r.Body.Bytes(), &snap)
	if !snap.Quiet {
		t.Fatal("expected quiet=true after dismiss")
	}
}

func TestUpdateSettingsValidation(t *testing.T) {
	c, _ := newUpdateTestConsole(t, nil)

	// 非法周期
	r := doShellReq(t, c, http.MethodPost, "/api/update/settings", map[string]any{
		"autoCheck": true, "autoDownload": true, "everyMinutes": 15,
	})
	if r.Code != http.StatusBadRequest {
		t.Fatalf("bad everyMinutes status = %d, want 400", r.Code)
	}
	// 非 https 镜像
	r = doShellReq(t, c, http.MethodPost, "/api/update/settings", map[string]any{
		"autoCheck": true, "autoDownload": true, "everyMinutes": 60, "mirror": "http://bad.example/",
	})
	if r.Code != http.StatusBadRequest {
		t.Fatalf("bad mirror status = %d, want 400", r.Code)
	}
	// 合法保存
	r = doShellReq(t, c, http.MethodPost, "/api/update/settings", map[string]any{
		"autoCheck": true, "autoDownload": false, "everyMinutes": 60,
		"mirror": "https://ghfast.top/", "proxy": "http://127.0.0.1:7890",
	})
	if r.Code != http.StatusOK {
		t.Fatalf("valid settings status = %d: %s", r.Code, r.Body.String())
	}
}

func TestUpdateRestartFlowAndRollback(t *testing.T) {
	staged := filepath.Join(t.TempDir(), "staged.exe")
	_ = os.WriteFile(staged, []byte("new"), 0o755)

	var stopped, started, relaunched, quitCalled atomic.Int32
	c, _ := newUpdateTestConsole(t, func(o *Opts) {
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error { stopped.Add(1); return nil }
		o.StartWatcher = func() error { started.Add(1); return nil }
		o.UpdateInstall = func(string, string) (string, error) { return "old.exe", nil }
		o.UpdateRelaunch = func(string, string) error { relaunched.Add(1); return nil }
		o.QuitForUpdate = func() { quitCalled.Add(1) }
	})
	c.updater.mu.Lock()
	c.updater.state = "ready"
	c.updater.staged = staged
	c.updater.latest = &update.Release{Version: "0.3.0"}
	c.updater.mu.Unlock()

	rec := doShellReq(t, c, http.MethodPost, "/api/update/restart", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("restart = %d: %s", rec.Code, rec.Body.String())
	}
	time.Sleep(250 * time.Millisecond)
	if stopped.Load() != 1 || relaunched.Load() != 1 || quitCalled.Load() != 1 {
		t.Fatalf("counts stopped=%d relaunched=%d quit=%d", stopped.Load(), relaunched.Load(), quitCalled.Load())
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/uiconsole -run TestUpdate -v`
Expected: FAIL（`Opts` 字段和 `UpdateSnapshot` 未定义）。

- [ ] **Step 3: 扩展 `internal/uiconsole/console.go` 并创建 `internal/uiconsole/update.go`**

1. 修改 `lumen/internal/uiconsole/console.go`：
   - 在 `Opts` 中增加自更新字段：
     ```go
     // ── 客户端自更新 ──
     Version        string                                                  // 当前运行版本（默认 version.Version）
     Commit         string                                                  // 当前提交短哈希（默认 version.Commit）
     DisableAutoBg  bool                                                    // 测试禁用后台自动检查协程
     UpdateLatest   func(context.Context) (*update.Release, error)          // nil = update.Latest
     UpdateStage    func(context.Context, *update.Release) (string, error)  // nil = update.StageBinary
     UpdateInstall  func(staged, exe string) (string, error)                // nil = update.InstallBinaryAside
     UpdateRelaunch func(exe, old string) error                             // nil = 由 cmd 层注入重启自身
     QuitForUpdate  func()                                                  // 重启拉起新进程后关闭当前壳
     OnUpdateReady  func(version string)                                    // 新版本就绪时通知托盘更新 Tooltip
     ```
   - 在 `Console` 结构体增加 `updater *shellUpdater`，在 `New()` 中初始化 `c.updater = newShellUpdater(c)`，在 `c.local` 和 `LocalAPIPaths()` 中登记 5 条路径：
     ```go
     "/api/update":          {http.MethodGet, c.handleUpdateStatus},
     "/api/update/check":    {http.MethodPost, c.handleUpdateCheck},
     "/api/update/restart":  {http.MethodPost, c.handleUpdateRestart},
     "/api/update/dismiss":  {http.MethodPost, c.handleUpdateDismiss},
     "/api/update/settings": {http.MethodPost, c.handleUpdateSettings},
     ```
   - 在 `Start(ctx)` 中启动 `c.updater.start(ctx)`，并公开 `func (c *Console) InstallUpdateOnQuit()` 给退出收尾调用。

2. 创建 `lumen/internal/uiconsole/update.go`：

```go
package uiconsole

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
	"lumen/internal/version"
)

const (
	updateInitialDelay = 5 * time.Second
	updateRetryAfter   = 30 * time.Minute
	updateRestartDelay = 150 * time.Millisecond
)

type updateSettingsView struct {
	AutoCheck    bool   `json:"autoCheck"`
	AutoDownload bool   `json:"autoDownload"`
	EveryMinutes int    `json:"everyMinutes"`
	Mirror       string `json:"mirror"`
	Proxy        string `json:"proxy"`
}

// UpdateSnapshot 是 GET /api/update 返回的完整状态快照。
type UpdateSnapshot struct {
	State              string             `json:"state"`
	Current            string             `json:"current"`
	Commit             string             `json:"commit,omitempty"`
	Latest             string             `json:"latest,omitempty"`
	Notes              string             `json:"notes,omitempty"`
	URL                string             `json:"url,omitempty"`
	Size               int64              `json:"size,omitempty"`
	Done               int64              `json:"done,omitempty"`
	Total              int64              `json:"total,omitempty"`
	Step               string             `json:"step,omitempty"`
	Speed              int64              `json:"speed,omitempty"`
	Stuck              string             `json:"stuck,omitempty"`
	StuckDir           string             `json:"stuckDir,omitempty"`
	Error              string             `json:"error,omitempty"`
	Retry              bool               `json:"retry,omitempty"`
	Network            bool               `json:"network,omitempty"`
	Mirror             string             `json:"mirror,omitempty"`
	Quiet              bool               `json:"quiet,omitempty"`
	Restarting         bool               `json:"restarting,omitempty"`
	ReplacedExternally bool               `json:"replacedExternally,omitempty"`
	Blocked            *update.Blocked    `json:"blocked,omitempty"`
	CheckedAt          int64              `json:"checkedAt,omitempty"`
	Settings           updateSettingsView `json:"settings"`
}

type speedMark struct {
	at   time.Time
	done int64
}

type shellUpdater struct {
	c *Console

	mu                 sync.Mutex
	state              string
	latest             *update.Release
	staged             string
	done               int64
	total              int64
	step               string
	marks              []speedMark
	errMsg             string
	retry              bool
	network            bool
	mirror             string
	stuck              string
	stuckDir           string
	blocked            *update.Blocked
	checkedAt          time.Time
	restarting         bool
	installed          bool
	replacedExternally bool
	selfInfo           os.FileInfo
}

func newShellUpdater(c *Console) *shellUpdater {
	u := &shellUpdater{c: c, state: "idle"}
	if c.opts.LumenPath != "" {
		u.selfInfo, _ = os.Stat(c.opts.LumenPath)
		dir := filepath.Dir(c.opts.LumenPath)
		if !update.Writable(dir) {
			u.stuck = "not-writable"
			u.stuckDir = dir
		}
	}
	u.blocked = update.ReadBlocked(c.opts.StateDir, u.currentVersion())
	return u
}

func (u *shellUpdater) currentVersion() string {
	if strings.TrimSpace(u.c.opts.Version) != "" {
		return u.c.opts.Version
	}
	return version.Version
}

func (u *shellUpdater) currentCommit() string {
	if strings.TrimSpace(u.c.opts.Commit) != "" {
		return u.c.opts.Commit
	}
	return version.Commit
}

func (u *shellUpdater) start(ctx context.Context) {
	if u.c.opts.DisableAutoBg {
		return
	}
	go func() {
		timer := time.NewTimer(updateInitialDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			u.bgTick(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (u *shellUpdater) bgTick(ctx context.Context) {
	if u.checkReplacedLocked() {
		return
	}
	s := u.loadSettingsView()
	now := u.c.opts.Now()

	u.mu.Lock()
	st, last, retry := u.state, u.checkedAt, u.retry
	u.mu.Unlock()

	if st == "checking" || st == "downloading" || st == "ready" || st == "restarting" {
		return
	}
	due := s.AutoCheck && (last.IsZero() || now.Sub(last) >= time.Duration(s.EveryMinutes)*time.Minute)
	fetchDue := s.AutoCheck && s.AutoDownload && ((st == "found") || (st == "error" && retry && now.Sub(last) >= updateRetryAfter))
	if due || fetchDue {
		u.triggerCheck(ctx, false, false, true)
	}
}

func (u *shellUpdater) checkReplacedLocked() bool {
	if u.c.opts.LumenPath == "" || u.selfInfo == nil {
		return false
	}
	if !update.Replaced(u.c.opts.LumenPath, u.selfInfo) {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.installed {
		return true
	}
	wasReady := u.state == "ready"
	u.state = "ready"
	u.replacedExternally = true
	u.staged = ""
	u.errMsg = ""
	if !wasReady && u.c.opts.OnUpdateReady != nil {
		ver := ""
		if u.latest != nil {
			ver = u.latest.Version
		}
		go u.c.opts.OnUpdateReady(ver)
	}
	return true
}

func (u *shellUpdater) loadSettingsView() updateSettingsView {
	var s *client.Settings
	if u.c.opts.LoadSettings != nil {
		s, _ = u.c.opts.LoadSettings()
	}
	return updateSettingsView{
		AutoCheck:    s.UpdateAutoCheck(),
		AutoDownload: s.UpdateAutoDownload(),
		EveryMinutes: s.UpdateEveryMinutes(),
		Mirror:       s.UpdateMirror(),
		Proxy:        s.UpdateProxy(),
	}
}

func (u *shellUpdater) triggerCheck(parent context.Context, forceDownload, direct, byClock bool) {
	u.mu.Lock()
	if u.state == "checking" || u.state == "downloading" || u.restarting {
		u.mu.Unlock()
		return
	}
	u.state = "checking"
	u.errMsg, u.retry, u.network, u.mirror = "", false, false, ""
	u.mu.Unlock()

	go u.runCheck(parent, forceDownload, direct, byClock)
}

func (u *shellUpdater) runCheck(parent context.Context, forceDownload, direct, byClock bool) {
	s := u.loadSettingsView()
	ctx := parent
	if ctx == nil {
		ctx = context.Background()
	}
	if s.Proxy != "" {
		ctx = update.WithProxy(ctx, s.Proxy)
	}
	if direct {
		ctx = update.WithMirror(ctx, "off")
	} else if s.Mirror != "" {
		ctx = update.WithMirror(ctx, s.Mirror)
	}

	latestFn := u.c.opts.UpdateLatest
	if latestFn == nil {
		latestFn = update.Latest
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rel, err := latestFn(cctx)
	cancel()

	now := u.c.opts.Now()
	cur := u.currentVersion()

	u.mu.Lock()
	u.checkedAt = now
	if err != nil {
		u.state = "error"
		u.errMsg = err.Error()
		u.retry = true
		u.network = update.Network(err)
		u.mirror = update.MirrorOf(err)
		u.mu.Unlock()
		return
	}
	u.latest = rel

	if !update.Released(cur) {
		u.state = "available"
		u.stuck = "source"
		u.mu.Unlock()
		return
	}
	if !update.Newer(rel.Version, cur) {
		u.state = "latest"
		u.mu.Unlock()
		return
	}
	if u.stuck == "not-writable" {
		u.state = "available"
		u.mu.Unlock()
		return
	}
	if b := update.ReadBlocked(u.c.opts.StateDir, cur); b != nil && b.Version == rel.Version && byClock {
		u.blocked = b
		u.state = "blocked"
		u.errMsg = b.Error
		u.mu.Unlock()
		return
	}
	if !forceDownload && !s.AutoDownload {
		u.state = "found"
		u.mu.Unlock()
		return
	}
	u.state = "downloading"
	u.done, u.total, u.step, u.staged, u.marks = 0, 0, update.StepDownload, "", nil
	u.mu.Unlock()

	dctx := update.WithProgress(ctx, func(done, total int64) {
		u.mu.Lock()
		u.done, u.total = done, total
		u.marks = appendSpeedMark(u.marks, done, time.Now())
		u.mu.Unlock()
	})
	dctx = update.WithStep(dctx, func(step string) {
		u.mu.Lock()
		u.step = step
		u.mu.Unlock()
	})

	stageFn := u.c.opts.UpdateStage
	if stageFn == nil {
		stageFn = update.StageBinary
	}
	staged, err := stageFn(dctx, rel)

	u.mu.Lock()
	if err != nil {
		u.state = "error"
		u.errMsg = err.Error()
		u.retry = true
		u.network = update.Network(err)
		u.mirror = update.MirrorOf(err)
		u.mu.Unlock()
		return
	}
	u.state = "ready"
	u.staged = staged
	u.errMsg = ""
	onReady := u.c.opts.OnUpdateReady
	u.mu.Unlock()

	if onReady != nil {
		go onReady(rel.Version)
	}
}

func appendSpeedMark(marks []speedMark, done int64, now time.Time) []speedMark {
	marks = append(marks, speedMark{at: now, done: done})
	cutoff := now.Add(-4 * time.Second)
	i := 0
	for i < len(marks)-1 && marks[i].at.Before(cutoff) {
		i++
	}
	return marks[i:]
}

func calcSpeed(marks []speedMark, done int64, now time.Time) int64 {
	if len(marks) < 2 {
		return 0
	}
	dt := now.Sub(marks[0].at).Seconds()
	if dt < 0.25 {
		return 0
	}
	delta := done - marks[0].done
	if delta <= 0 {
		return 0
	}
	return int64(float64(delta) / dt)
}

func (u *shellUpdater) snapshot() UpdateSnapshot {
	u.checkReplacedLocked()
	s := u.loadSettingsView()
	now := u.c.opts.Now()

	u.mu.Lock()
	defer u.mu.Unlock()

	snap := UpdateSnapshot{
		State:              u.state,
		Current:            u.currentVersion(),
		Commit:             u.currentCommit(),
		Stuck:              u.stuck,
		StuckDir:           u.stuckDir,
		Error:              u.errMsg,
		Retry:              u.retry,
		Network:            u.network,
		Mirror:             u.mirror,
		Restarting:         u.restarting,
		ReplacedExternally: u.replacedExternally,
		Blocked:            u.blocked,
		Settings:           s,
	}
	if !u.checkedAt.IsZero() {
		snap.CheckedAt = u.checkedAt.UnixMilli()
	}
	if u.latest != nil {
		snap.Latest = u.latest.Version
		snap.Notes = u.latest.Notes
		snap.URL = u.latest.URL
		if a, ok := u.latest.SelectAsset(runtime.GOOS, runtime.GOARCH); ok {
			snap.Size = a.Size
		}
	}
	if u.state == "downloading" {
		snap.Done = u.done
		snap.Total = u.total
		snap.Step = u.step
		if u.step == update.StepDownload {
			snap.Speed = calcSpeed(u.marks, u.done, time.Now())
		}
	}
	if snap.Latest != "" && (snap.State == "ready" || snap.State == "found" || snap.State == "available") {
		snap.Quiet = update.IsDismissed(u.c.opts.StateDir, snap.Latest, now)
	}
	return snap
}

// InstallUpdateOnQuit 在退出桌面壳时把已下载就绪的新版静默换入（不重拉窗口，失败不阻塞退出）。
func (c *Console) InstallUpdateOnQuit() {
	if c.updater == nil {
		return
	}
	u := c.updater
	u.mu.Lock()
	if u.installed || u.replacedExternally || u.staged == "" || u.c.opts.LumenPath == "" {
		u.mu.Unlock()
		return
	}
	staged := u.staged
	exe := u.c.opts.LumenPath
	u.mu.Unlock()

	installFn := u.c.opts.UpdateInstall
	if installFn == nil {
		installFn = update.InstallBinaryAside
	}
	if _, err := installFn(staged, exe); err != nil {
		log.Printf("lumen ui: 退出时顺手替换更新失败（已忽略，下次可重试）：%v", err)
		return
	}
	u.mu.Lock()
	u.staged = ""
	u.installed = true
	u.mu.Unlock()
}

// ─── HTTP Handlers ──────────────────────────────────────────────────────────

func (c *Console) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Download bool `json:"download"`
		Direct   bool `json:"direct"`
	}
	if r.ContentLength > 0 {
		if !readBody(w, r, &req) {
			return
		}
	}
	c.updater.triggerCheck(context.Background(), req.Download, req.Direct, false)
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateDismiss(w http.ResponseWriter, _ *http.Request) {
	u := c.updater
	u.mu.Lock()
	ver := ""
	if u.latest != nil {
		ver = u.latest.Version
	}
	u.mu.Unlock()
	if ver != "" {
		if err := update.NoteDismissed(c.opts.StateDir, ver, c.opts.Now()); err != nil {
			writeErrDetail(w, http.StatusInternalServerError, "dismiss_failed", err.Error())
			return
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (c *Console) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoCheck    bool   `json:"autoCheck"`
		AutoDownload bool   `json:"autoDownload"`
		EveryMinutes int    `json:"everyMinutes"`
		Mirror       string `json:"mirror"`
		Proxy        string `json:"proxy"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !client.ValidUpdateEvery(req.EveryMinutes) {
		writeErrDetail(w, http.StatusBadRequest, "bad_every_minutes", "检查周期仅支持 30 / 60 / 360 / 1440 分钟")
		return
	}
	mirror := strings.TrimSpace(req.Mirror)
	if mirror != "" {
		if err := update.CheckMirrorURL(mirror); err != nil {
			writeErrDetail(w, http.StatusBadRequest, "bad_mirror", err.Error())
			return
		}
	}
	proxy := strings.TrimSpace(req.Proxy)
	if proxy != "" {
		if err := update.CheckProxy(proxy); err != nil {
			writeErrDetail(w, http.StatusBadRequest, "bad_proxy", err.Error())
			return
		}
	}

	settings, err := c.loadSettingsOr500(w)
	if err != nil {
		return
	}
	ac, ad := req.AutoCheck, req.AutoDownload
	settings.Update = &client.UpdateSettings{
		AutoCheck:    &ac,
		AutoDownload: &ad,
		EveryMinutes: req.EveryMinutes,
		Mirror:       mirror,
		Proxy:        proxy,
	}
	if !c.saveSettings(w, settings) {
		return
	}
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateRestart(w http.ResponseWriter, _ *http.Request) {
	u := c.updater
	u.checkReplacedLocked()

	u.mu.Lock()
	if u.restarting {
		u.mu.Unlock()
		writeErrDetail(w, http.StatusConflict, "restarting", "正在重启更新中，请稍候")
		return
	}
	if u.state != "ready" {
		u.mu.Unlock()
		writeErrDetail(w, http.StatusConflict, "not_ready", "当前没有已就绪的更新")
		return
	}
	staged := u.staged
	replaced := u.replacedExternally
	exe := c.opts.LumenPath
	ver := ""
	if u.latest != nil {
		ver = u.latest.Version
	}
	u.restarting = true
	u.mu.Unlock()

	fail := func(code int, errCode string, err error, restartWatcher bool) {
		if restartWatcher && c.opts.StartWatcher != nil {
			_ = c.opts.StartWatcher()
		}
		u.mu.Lock()
		u.restarting = false
		var be *update.BlockedError
		if errors.As(err, &be) && ver != "" {
			b := update.NoteBlocked(c.opts.StateDir, ver, err)
			u.blocked = &b
			u.state = "blocked"
			u.staged = ""
		}
		u.errMsg = err.Error()
		u.mu.Unlock()
		writeErrDetail(w, code, errCode, err.Error())
	}

	// 1) 优雅停止旧后台采集
	watcherWasRunning := c.watcherRunning()
	if watcherWasRunning && c.opts.StopWatcher != nil {
		if err := c.opts.StopWatcher(); err != nil {
			fail(http.StatusInternalServerError, "stop_watcher_failed", errors.New("停止旧后台采集失败："+err.Error()), false)
			return
		}
	}

	// 2) 若尚未被外部 CLI 替换，执行原地替换
	var oldPath string
	if !replaced {
		installFn := c.opts.UpdateInstall
		if installFn == nil {
			installFn = update.InstallBinaryAside
		}
		var err error
		oldPath, err = installFn(staged, exe)
		if err != nil {
			fail(http.StatusInternalServerError, "install_failed", err, watcherWasRunning)
			return
		}
		u.mu.Lock()
		u.staged = ""
		u.installed = true
		u.mu.Unlock()
	}

	// 3) 拉起新进程并等待报活（失败则由 RelaunchBinary 自动回滚 oldPath）
	relaunchFn := c.opts.UpdateRelaunch
	if relaunchFn == nil {
		relaunchFn = func(exePath, old string) error {
			return update.RelaunchBinary(exePath, old, []string{"ui", "--detach-child"})
		}
	}
	if err := relaunchFn(exe, oldPath); err != nil {
		u.mu.Lock()
		u.installed = false
		u.mu.Unlock()
		fail(http.StatusInternalServerError, "relaunch_failed", err, watcherWasRunning)
		return
	}

	writeJSON(w, map[string]bool{"ok": true})
	if c.opts.QuitForUpdate != nil {
		go func() {
			time.Sleep(updateRestartDelay)
			c.opts.QuitForUpdate()
		}()
	}
}
```

- [ ] **Step 4: 运行测试及路由守护测试**

Run: `go test ./internal/uiconsole ./internal/api -v`
Expected: PASS（`TestShellLocalPathsDoNotShadowServerRoutes` 与新增 `TestUpdate*` 全绿）。

- [ ] **Step 5: 提交**

```bash
git -C lumen add internal/uiconsole/console.go internal/uiconsole/update.go internal/uiconsole/update_test.go
git -C lumen commit -m "feat(uiconsole): 新增桌面壳后台更新状态机与 /api/update* 本机端点"
```

---

### Task 7: CLI `lumen update` 与桌面壳入口/托盘接入（`cmd/lumen`）

**Files:**
- Modify: `lumen/cmd/lumen/main.go:32-112`
- Create: `lumen/cmd/lumen/cmd_update.go`
- Test: `lumen/cmd/lumen/cmd_update_test.go`
- Modify: `lumen/cmd/lumen/cmd_ui.go:97-177`
- Modify: `lumen/cmd/lumen/ui_present_wails.go:72-157`
- Modify: `lumen/cmd/lumen/ui_present_browser.go:17-20`

- [ ] **Step 1: 编写 CLI 失败测试**

创建 `lumen/cmd/lumen/cmd_update_test.go`：

```go
package main

import (
	"context"
	"strings"
	"testing"

	"lumen/internal/client"
	"lumen/internal/update"
)

func TestCmdUpdateAutoMirrorProxySettings(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())

	if err := cmdUpdate([]string{"auto", "off", "notify", "1h"}); err != nil {
		t.Fatalf("update auto: %v", err)
	}
	if err := cmdUpdate([]string{"mirror", "https://ghfast.top/"}); err != nil {
		t.Fatalf("update mirror: %v", err)
	}
	if err := cmdUpdate([]string{"proxy", "http://127.0.0.1:7890"}); err != nil {
		t.Fatalf("update proxy: %v", err)
	}

	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.UpdateAutoCheck() || s.UpdateAutoDownload() || s.UpdateEveryMinutes() != 60 {
		t.Fatalf("unexpected auto settings: %+v", s.Update)
	}
	if s.UpdateMirror() != "https://ghfast.top/" || s.UpdateProxy() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected mirror/proxy: %+v", s.Update)
	}

	if err := cmdUpdate([]string{"mirror", "off"}); err != nil {
		t.Fatalf("mirror off: %v", err)
	}
	if err := cmdUpdate([]string{"proxy", "off"}); err != nil {
		t.Fatalf("proxy off: %v", err)
	}
	s, _ = client.LoadSettings()
	if s.UpdateMirror() != "" || s.UpdateProxy() != "" {
		t.Fatalf("expected mirror/proxy cleared: %+v", s.Update)
	}
}

func TestCmdUpdateCheckRefusesReplaceOnDevBuild(t *testing.T) {
	oldLatest := updateLatestFn
	oldVer := currentVersionFn
	updateLatestFn = func(context.Context) (*update.Release, error) {
		return &update.Release{Version: "0.9.0", Tag: "v0.9.0", URL: "https://github.com/AI-lumina/lumen/releases/tag/v0.9.0"}, nil
	}
	currentVersionFn = func() string { return "dev" }
	defer func() { updateLatestFn, currentVersionFn = oldLatest, oldVer }()

	if err := cmdUpdate([]string{"check"}); err != nil {
		t.Fatalf("update check on dev should succeed: %v", err)
	}
	err := cmdUpdate(nil)
	if err == nil || !strings.Contains(err.Error(), "源码构建") {
		t.Fatalf("expected dev build refusal error, got %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cmd/lumen -run TestCmdUpdate -v`
Expected: FAIL（`cmdUpdate` 未定义）。

- [ ] **Step 3: 实现 `cmd_update.go` 并更新 `main.go`、`cmd_ui.go`、`ui_present_wails.go`**

1. 创建 `lumen/cmd/lumen/cmd_update.go`：

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
	"lumen/internal/version"
	"lumen/internal/watcher"
)

var (
	updateLatestFn   = update.Latest
	updateStageFn    = update.StageBinary
	updateInstallFn  = update.InstallBinaryAside
	currentVersionFn = func() string { return version.Version }
)

var cliEveryMap = map[string]int{
	"30m": 30,
	"1h":  60,
	"6h":  360,
	"24h": 1440,
}

func cmdUpdate(args []string) error {
	rest, proxyFlag, mirrorFlag, err := parseUpdateFlags(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		switch rest[0] {
		case "auto":
			return cmdUpdateAuto(rest[1:])
		case "mirror":
			return cmdUpdateMirror(rest[1:])
		case "proxy":
			return cmdUpdateProxy(rest[1:])
		case "check":
			if len(rest) > 1 {
				return errors.New("用法：lumen update [check] [--mirror <prefix|off>] [--proxy <url|direct>]")
			}
		default:
			return fmt.Errorf("未知子命令 %q\n用法：lumen update [check|auto|mirror|proxy] [--mirror <prefix|off>] [--proxy <url|direct>]", rest[0])
		}
	}
	checkOnly := len(rest) == 1 && rest[0] == "check"

	s, _ := client.LoadSettings()
	ctx := context.Background()
	if proxyFlag != "" {
		ctx = update.WithProxy(ctx, proxyFlag)
	} else if p := s.UpdateProxy(); p != "" {
		ctx = update.WithProxy(ctx, p)
	}
	if mirrorFlag != "" {
		ctx = update.WithMirror(ctx, mirrorFlag)
	} else if m := s.UpdateMirror(); m != "" {
		ctx = update.WithMirror(ctx, m)
	}

	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rel, err := updateLatestFn(cctx)
	cancel()
	if err != nil {
		return err
	}

	cur := currentVersionFn()
	if !update.Released(cur) {
		fmt.Printf("当前为源码构建 %s；最新发布版本为 v%s（%s）\n", cur, rel.Version, rel.URL)
		if checkOnly {
			return nil
		}
		return errors.New("当前为源码构建版本，不执行自动覆盖；请重新编译或从 GitHub Releases 手工下载")
	}
	if !update.Newer(rel.Version, cur) {
		fmt.Printf("lumen %s 已是最新版本。\n", cur)
		return nil
	}

	fmt.Printf("发现新版本 v%s（当前 %s）· %s\n", rel.Version, cur, rel.URL)
	if checkOnly {
		return nil
	}

	exe, err := update.Executable()
	if err != nil {
		return err
	}
	if !update.Writable(filepath.Dir(exe)) {
		return fmt.Errorf("目录 %s 无写入权限，请从 %s 手工下载覆盖", filepath.Dir(exe), rel.URL)
	}

	tty := isTTY(os.Stdout)
	lastStep := ""
	pctx := update.WithStep(ctx, func(step string) {
		if step == lastStep {
			return
		}
		lastStep = step
		if tty {
			fmt.Print("\r\033[K")
		}
		switch step {
		case update.StepRetry:
			fmt.Println("  连接中断，准备重试…")
		case update.StepVerify:
			fmt.Println("  正在校验 SHA-256…")
		case update.StepUnpack:
			fmt.Println("  正在解包…")
		}
	})
	pctx = update.WithProgress(pctx, func(done, total int64) {
		if !tty {
			return
		}
		if total > 0 {
			pct := float64(done) * 100 / float64(total)
			fmt.Printf("\r  正在下载… %.1f%% (%.1f / %.1f MB)", pct, float64(done)/(1<<20), float64(total)/(1<<20))
		} else {
			fmt.Printf("\r  正在下载… %.1f MB", float64(done)/(1<<20))
		}
	})

	staged, err := updateStageFn(pctx, rel)
	if tty {
		fmt.Println()
	}
	if err != nil {
		return err
	}
	if _, err := updateInstallFn(staged, exe); err != nil {
		return err
	}
	fmt.Printf("已更新 %s 到 v%s。\n", exe, rel.Version)

	// 若后台采集正在运行，优雅停止并用新 exe 重拉
	if watcherRunning() {
		fmt.Println("检测到后台采集正在运行，正在重启到新版本…")
		if err := watcher.Stop(20 * time.Second); err != nil {
			fmt.Fprintf(os.Stderr, "lumen: 停止旧后台采集失败：%v（请稍后重启采集）\n", err)
		} else {
			cmd := exec.Command(exe, "watch", "--quiet", "--detach-child")
			cmd.SysProcAttr = detachSysProcAttr()
			if err := cmd.Start(); err != nil {
				fmt.Fprintf(os.Stderr, "lumen: 拉起新版后台采集失败：%v\n", err)
			} else {
				go func() { _ = cmd.Wait() }()
				fmt.Println("已重启后台采集到新版本。")
			}
		}
	}

	// 检查与 lumen install 固定路径是否不一致
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			installed := filepath.Join(local, "Programs", "lumen", "lumen.exe")
			if _, err := os.Stat(installed); err == nil && !samePath(exe, installed) {
				fmt.Printf("提示：开机自启安装路径 %s 与本次更新路径不同；如需同步自启副本，请运行新版的 `lumen install`。\n", installed)
			}
		}
	}
	fmt.Println("如果桌面窗口（lumen ui）正在运行，请在界面点击「重启更新」或从托盘重启以生效。")
	return nil
}

func parseUpdateFlags(args []string) (rest []string, proxy, mirror string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasEq := strings.Cut(a, "=")
		if name != "--proxy" && name != "--mirror" {
			rest = append(rest, a)
			continue
		}
		if !hasEq {
			if i+1 >= len(args) {
				return nil, "", "", fmt.Errorf("%s 缺少参数值", name)
			}
			i++
			val = args[i]
		}
		if name == "--proxy" {
			if val != "off" {
				if err := update.CheckProxy(val); err != nil {
					return nil, "", "", err
				}
			}
			proxy = val
		} else {
			if val != "off" && val != "direct" {
				if err := update.CheckMirror(val); err != nil {
					return nil, "", "", err
				}
			}
			mirror = val
		}
	}
	return rest, proxy, mirror, nil
}

func cmdUpdateAuto(args []string) error {
	s, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		if s.Update == nil {
			s.Update = &client.UpdateSettings{}
		}
		for _, a := range args {
			switch a {
			case "on", "off":
				v := a == "on"
				s.Update.AutoCheck = &v
			case "download", "notify":
				v := a == "download"
				s.Update.AutoDownload = &v
			default:
				mins, ok := cliEveryMap[a]
				if !ok {
					return fmt.Errorf("无效参数 %q（支持：on | off | download | notify | 30m | 1h | 6h | 24h）", a)
				}
				s.Update.EveryMinutes = mins
			}
		}
		if err := s.Save(); err != nil {
			return err
		}
	}
	every := "6h"
	for label, mins := range cliEveryMap {
		if mins == s.UpdateEveryMinutes() {
			every = label
		}
	}
	mode := "自动下载"
	if !s.UpdateAutoDownload() {
		mode = "仅通知"
	}
	if s.UpdateAutoCheck() {
		fmt.Printf("自动更新：开启（每 %s 检查，发现后%s）\n", every, mode)
	} else {
		fmt.Printf("自动更新：关闭（手动检查：`lumen update check`）\n")
	}
	return nil
}

func cmdUpdateMirror(args []string) error {
	if len(args) > 1 {
		return errors.New("用法：lumen update mirror [<prefix>|off]")
	}
	s, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) == 1 {
		if s.Update == nil {
			s.Update = &client.UpdateSettings{}
		}
		val := strings.TrimSpace(args[0])
		if val == "off" || val == "none" || val == "" {
			s.Update.Mirror = ""
		} else {
			if err := update.CheckMirror(val); err != nil {
				return err
			}
			s.Update.Mirror = val
		}
		if err := s.Save(); err != nil {
			return err
		}
	}
	if m := s.UpdateMirror(); m == "" {
		fmt.Println("GitHub 下载镜像：未配置（直连 GitHub）")
	} else {
		fmt.Printf("GitHub 下载镜像：%s（校验仍强制对照 GitHub SHA-256）\n", m)
	}
	return nil
}

func cmdUpdateProxy(args []string) error {
	if len(args) > 1 {
		return errors.New("用法：lumen update proxy [<url>|direct|off]")
	}
	s, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) == 1 {
		if s.Update == nil {
			s.Update = &client.UpdateSettings{}
		}
		val := strings.TrimSpace(args[0])
		if val == "off" || val == "none" || val == "" {
			s.Update.Proxy = ""
		} else {
			if err := update.CheckProxy(val); err != nil {
				return err
			}
			s.Update.Proxy = val
		}
		if err := s.Save(); err != nil {
			return err
		}
	}
	if p := s.UpdateProxy(); p == "" {
		fmt.Println("更新代理：跟随系统环境变量")
	} else {
		fmt.Printf("更新代理：%s\n", update.RedactProxy(p))
	}
	return nil
}
```

2. 修改 `lumen/cmd/lumen/main.go`：
   - 在 `commands` map 中新增 `"update": cmdUpdate`，在未知命令用法提示中追加 `update` 帮助行；
   - 在 `main()` 最开头添加：
     ```go
     // 若由上一版本重启拉起，先报活并等待旧进程及其 WebView2 子进程彻底退出。
     update.AwaitPredecessor()
     if exe, err := update.Executable(); err == nil {
         update.RemoveOld(exe)
         update.RemoveStaleStage(exe)
     }
     ```
3. 修改 `lumen/cmd/lumen/cmd_ui.go`、`ui_present_wails.go`、`ui_present_browser.go`：
   - 在 `cmdUi` 的 `opts` 中填充 `Version: version.Version`、`Commit: version.Commit`、`UpdateRelaunch`（若 `*browser` 为真传 `[]string{"ui", "--browser"}`，否则传 `[]string{"ui", "--detach-child"}`）；
   - 在 `ui_present_wails.go` 中接通 `opts.QuitForUpdate = quit`、`opts.OnUpdateReady = func(ver string) { tray.SetTooltip("lumen（新版本 v" + ver + " 已就绪）") }`，且在 `app.Run()` 结束后调用 `ui.InstallUpdateOnQuit()`；
   - 在 `ui_present_browser.go` / `runBrowserConsole` 中接通 `opts.QuitForUpdate = cancel` 与退出后 `ui.InstallUpdateOnQuit()`。

- [ ] **Step 4: 运行全量 Go 测试与 `-tags wails` 静态检查**

Run: `go vet ./...` 与 `go vet -tags wails ./cmd/lumen` 与 `go test ./cmd/lumen ./internal/update ./internal/uiconsole ./internal/api -v`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git -C lumen add cmd/lumen/main.go cmd/lumen/cmd_update.go cmd/lumen/cmd_update_test.go cmd/lumen/cmd_ui.go cmd/lumen/ui_present_wails.go cmd/lumen/ui_present_browser.go
git -C lumen commit -m "feat(cli,ui): 接入 lumen update 子命令、前驱等待与桌面壳双进程更新重启"
```

---

### Task 8: 前端更新胶囊、确认弹窗与「本机」版本卡片（`web/`）

**Files:**
- Create: `lumen/web/src/lib/update.ts`
- Create: `lumen/web/src/components/UpdateBanner.tsx`
- Modify: `lumen/web/src/components/TopNav.tsx`
- Modify: `lumen/web/src/pages/Local.tsx`
- Test: `lumen/web/test/update.test.ts`

- [ ] **Step 1: 编写前端失败测试**

创建 `lumen/web/test/update.test.ts`：

```ts
import { expect, test } from "bun:test";
import {
  formatBytes,
  formatStep,
  pollIntervalMs,
  shouldShowPill,
  type UpdateSnapshot,
} from "../src/lib/update";

const base: UpdateSnapshot = {
  state: "latest",
  current: "v0.2.0",
  settings: { autoCheck: true, autoDownload: true, everyMinutes: 360, mirror: "", proxy: "" },
};

test("更新胶囊显示与轮询节奏规则", () => {
  expect(shouldShowPill(base)).toBe(false);
  expect(shouldShowPill({ ...base, state: "ready", latest: "0.3.0", quiet: false })).toBe(true);
  expect(shouldShowPill({ ...base, state: "ready", latest: "0.3.0", quiet: true })).toBe(false);
  expect(shouldShowPill({ ...base, state: "downloading", latest: "0.3.0", quiet: true })).toBe(true);

  expect(pollIntervalMs("latest")).toBe(60_000);
  expect(pollIntervalMs("checking")).toBe(1_000);
  expect(pollIntervalMs("downloading")).toBe(1_000);
});

test("体积与阶段文案格式化", () => {
  expect(formatBytes(0)).toBe("0 B");
  expect(formatBytes(1024 * 1024 * 12.5)).toBe("12.5 MB");
  expect(formatStep("download")).toBe("正在下载");
  expect(formatStep("retry")).toBe("连接中断，等待重试");
  expect(formatStep("verify")).toBe("正在校验 SHA-256");
  expect(formatStep("unpack")).toBe("正在解包");
});
```

- [ ] **Step 2: 运行前端测试确认失败**

Run: `bun test test/update.test.ts`（在 `lumen/web` 目录）
Expected: FAIL（`../src/lib/update` 不存在）。

- [ ] **Step 3: 实现 `web/src/lib/update.ts`、`UpdateBanner.tsx` 并接入 `TopNav.tsx` 与 `Local.tsx`**

1. 创建 `lumen/web/src/lib/update.ts`：

```ts
import { api, apiPost } from "../api";

export type UpdateState =
  | "idle"
  | "checking"
  | "latest"
  | "found"
  | "downloading"
  | "ready"
  | "available"
  | "blocked"
  | "error";

export interface UpdateSettings {
  autoCheck: boolean;
  autoDownload: boolean;
  everyMinutes: number;
  mirror: string;
  proxy: string;
}

export interface UpdateBlocked {
  version: string;
  error: string;
  policy?: boolean;
  at: string;
}

export interface UpdateSnapshot {
  state: UpdateState;
  current: string;
  commit?: string;
  latest?: string;
  notes?: string;
  url?: string;
  size?: number;
  done?: number;
  total?: number;
  step?: string;
  speed?: number;
  stuck?: string;
  stuckDir?: string;
  error?: string;
  retry?: boolean;
  network?: boolean;
  mirror?: string;
  quiet?: boolean;
  restarting?: boolean;
  replacedExternally?: boolean;
  blocked?: UpdateBlocked | null;
  checkedAt?: number;
  settings: UpdateSettings;
}

export const UPDATE_QUERY_KEY = ["local", "update"] as const;

export function fetchUpdate(): Promise<UpdateSnapshot> {
  return api<UpdateSnapshot>("/api/update");
}

export function triggerUpdateCheck(opts?: { download?: boolean; direct?: boolean }): Promise<UpdateSnapshot> {
  return apiPost<UpdateSnapshot>("/api/update/check", opts ?? {});
}

export function triggerUpdateRestart(): Promise<{ ok: boolean }> {
  return apiPost<{ ok: boolean }>("/api/update/restart");
}

export function dismissUpdatePill(): Promise<{ ok: boolean }> {
  return apiPost<{ ok: boolean }>("/api/update/dismiss");
}

export function saveUpdateSettings(settings: UpdateSettings): Promise<UpdateSnapshot> {
  return apiPost<UpdateSnapshot>("/api/update/settings", settings);
}

export function shouldShowPill(s?: UpdateSnapshot): boolean {
  if (!s) return false;
  if (s.state === "downloading") return true;
  if (s.quiet) return false;
  return s.state === "ready" || s.state === "found" || s.state === "available";
}

export function pollIntervalMs(state?: UpdateState, restarting?: boolean): number {
  if (restarting || state === "checking" || state === "downloading") return 1_000;
  return 60_000;
}

export function formatBytes(n: number): string {
  if (!n || n <= 0) return "0 B";
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  if (n >= 1024) return `${(n / 1024).toFixed(0)} KB`;
  return `${n} B`;
}

export function formatStep(step?: string): string {
  switch (step) {
    case "retry":
      return "连接中断，等待重试";
    case "verify":
      return "正在校验 SHA-256";
    case "unpack":
      return "正在解包";
    default:
      return "正在下载";
  }
}

export function downloadPercent(done?: number, total?: number): number {
  if (!total || total <= 0 || !done || done <= 0) return 0;
  return Math.min(100, Math.round((done / total) * 100));
}
```

2. 创建 `lumen/web/src/components/UpdateBanner.tsx`：
   - 仅在 `inShell` 渲染，使用 `useQuery({ queryKey: UPDATE_QUERY_KEY, queryFn: fetchUpdate, refetchInterval: (q) => pollIntervalMs(q.state.data?.state, q.state.data?.restarting) })`；
   - 满足 `shouldShowPill(data)` 时渲染紧凑胶囊按钮（`ready` 亮翡翠绿边框提示「重启更新 vX.Y.Z」，`found/available` 提示「发现 vX.Y.Z」，`downloading` 显示百分比）；
   - 点击胶囊弹出居中模态框：显示版本对比、Markdown 格式 Release Notes（复用 `react-markdown` + `remark-gfm`）、进度条（下载中）、错误提示，以及对应主按钮（「立即重启更新」/「下载更新」/「打开 GitHub 发布页」）与「24 小时内不再提示」按钮；
   - 点击「立即重启更新」后调用 `triggerUpdateRestart()` 并展示「正在重启到 vX.Y.Z，请稍候…」。
3. 修改 `lumen/web/src/components/TopNav.tsx`：在顶栏右侧主题切换按钮左侧插入 `{inShell && <UpdateBanner />}`。
4. 修改 `lumen/web/src/pages/Local.tsx`：在 `<StatusSection />` 之后新增 `<UpdateSection />` 卡片：
   - 展示当前版本 + commit、状态徽标、上次检查时间、操作按钮（检查更新 / 下载更新 / 立即重启更新 / 重试 / 镜像失败时提供「改直连 GitHub 重试」）；
   - 下载进度条、阶段文案与速率；
   - 可展开的 Release Notes 与 GitHub 发布页链接；
   - 可折叠的「更新设置」表单（自动检查、自动下载、检查周期下拉 30m/1h/6h/24h、GitHub 镜像前缀、更新代理），保存走 `saveUpdateSettings` 并提示保存结果或校验错误。

- [ ] **Step 4: 运行前端测试与构建**

Run: `bun run test` 与 `bun run build`（在 `lumen/web` 目录）
Expected: PASS（`tsc --noEmit`、`vite build`、`bun test` 全绿）。

- [ ] **Step 5: 提交**

```bash
git -C lumen add web/src/lib/update.ts web/src/components/UpdateBanner.tsx web/src/components/TopNav.tsx web/src/pages/Local.tsx web/test/update.test.ts
git -C lumen commit -m "feat(web): 新增桌面壳顶栏更新胶囊、确认弹窗与本机版本更新卡片"
```

---

### Task 9: 全量回归验证与本地 Mock Release 端到端验收

**Files:**
- Test: `lumen/internal/update/e2e_test.go`（本地 mock HTTP Release 服务 + 真实子进程报活与回滚端到端验证）

- [ ] **Step 1: 编写本地 Mock Release 端到端测试**

创建 `lumen/internal/update/e2e_test.go`：起一个本地 `httptest.Server` 托管带真实 SHA-256 的 mock zip Release，设置 `LUMEN_UPDATE_FEED`，完整跑通 `Latest()` → `Newer()` → `StageBinaryFor()`（下载 + SHA-256 校验 + zip 解包）→ `InstallBinaryAside()`（移位替换 + 校验新文件内容）→ `RemoveOld()` 全链路。

```go
package update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestEndToEndMockFeedDownloadExtractAndSwap(t *testing.T) {
	newExeBytes := []byte("MZ-lumen-v0.3.0-payload")
	zipBytes, hash := makeTestZip(t, map[string][]byte{
		"lumen.exe":     newExeBytes,
		"defaults.json": []byte(`{"serverURL":"https://do-not-overwrite"}`),
	})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(Release{
				Version: "0.3.0",
				Tag:     "v0.3.0",
				Notes:   "- E2E mock release",
				URL:     srv.URL + "/releases/v0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {
						Name:   "lumen-v0.3.0-win64.zip",
						URL:    srv.URL + "/download/lumen-v0.3.0-win64.zip",
						Size:   int64(len(zipBytes)),
						SHA256: hash,
					},
				},
			})
		case "/download/lumen-v0.3.0-win64.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("LUMEN_UPDATE_FEED", srv.URL+"/feed")
	oldCanStart := canStart
	canStart = func(string) error { return nil }
	defer func() { canStart = oldCanStart }()

	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	defaults := filepath.Join(dir, "defaults.json")
	_ = os.WriteFile(exe, []byte("MZ-lumen-v0.2.0-old"), 0o755)
	_ = os.WriteFile(defaults, []byte(`{"serverURL":"https://keep-mine"}`), 0o644)

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if !Newer(rel.Version, "v0.2.0") {
		t.Fatalf("expected %s newer than v0.2.0", rel.Version)
	}
	staged, err := StageBinaryFor(context.Background(), rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor: %v", err)
	}
	if _, err := InstallBinaryAside(staged, exe); err != nil {
		t.Fatalf("InstallBinaryAside: %v", err)
	}
	gotExe, _ := os.ReadFile(exe)
	if string(gotExe) != string(newExeBytes) {
		t.Fatalf("exe after swap = %q, want %q", gotExe, newExeBytes)
	}
	gotDefaults, _ := os.ReadFile(defaults)
	if string(gotDefaults) != `{"serverURL":"https://keep-mine"}` {
		t.Fatalf("defaults.json should never be overwritten, got %q", gotDefaults)
	}
	RemoveOld(exe)
}
```

- [ ] **Step 2: 运行全量质量门禁（Go + Wails + Web）**

依次执行（在 `lumen/` 目录）：
1. `gofmt -l .`（期望输出为空）
2. `go vet ./...`
3. `go vet -tags wails ./cmd/lumen`
4. `go test ./... -count=1`
5. `(cd web && bun run test && bun run build)`
6. `git checkout -- internal/webdist/dist/index.html`（还原 web build 改动的占位页，遵循 `release.sh` 纪律，不把编译产物提交进 git）

- [ ] **Step 3: 提交端到端测试**

```bash
git -C lumen add internal/update/e2e_test.go
git -C lumen commit -m "test(update): 新增本地 mock 更新源端到端验收测试"
```
