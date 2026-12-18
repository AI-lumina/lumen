# lumen macOS 客户端实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为 `lumen` 补齐与 Windows 对等的 macOS 原生桌面客户端（Wails v3 Universal `.app`），涵盖桌面壳适配、安装自启（LaunchAgent）、`.app` 整包自更新、本地打包脚本、GitHub Actions 自动构建与使用文档。

**Architecture:** 复用既有 Go 核心（`watcher`、`uiconsole`、`client`、`agentcfg`、`hookcap`）与内嵌 React 界面（`internal/webdist`），通过 Go 构建标签隔离平台差异（`darwin`/`windows`/`other`），把所有 macOS 路径决策、LaunchAgent plist 渲染与 `.app` Bundle 整包更新拆为跨平台可测纯逻辑，最后通过 `scripts/release-macos.sh` 与 `.github/workflows/release-macos.yml` 产出 `arm64 + amd64` Universal `.zip` 并完成 ad-hoc 签名。

**Tech Stack:** Go 1.27, Wails v3 (`v3.0.0-beta.24`), macOS LaunchAgent (`launchctl`), `lipo` / `codesign` / `sips` / `iconutil`, GitHub Actions (`macos-latest`).

---

## 文件映射

| 文件 | 变更 | 职责 |
|---|---|---|
| `cmd/lumen/main.go` | Modify | 新增 `normalizeArgs` 过滤 macOS `-psn_*` 启动参数 |
| `cmd/lumen/main_test.go` | Create | 测试 `normalizeArgs` 参数过滤逻辑 |
| `internal/client/defaults.go` | Modify | 新增 `defaultsCandidatePaths`，支持 `.app` 同级与 `Contents/Resources/defaults.json` |
| `internal/client/defaults_test.go` | Modify | 补充 `.app` Bundle 下 `defaults.json` 优先级与回退单测 |
| `cmd/lumen/ui_wails_platform_darwin.go` | Create | macOS Wails 选项（`MacOptions`、App/Edit/Window 菜单栏、`Cmd+Q` 优雅退出、Dock 重开监听） |
| `cmd/lumen/ui_wails_platform_windows.go` | Create | Windows Wails 选项（`WebviewUserDataPath`、`debugBrowserArgs`、托盘点击唤起） |
| `cmd/lumen/ui_wails_platform_other.go` | Create | 其他平台 Wails 默认选项与托盘点击 |
| `cmd/lumen/ui_present_wails.go` | Modify | 接入平台钩子，移除写死的 Windows 路径与托盘假设 |
| `cmd/lumen/cmd_ui.go` | Modify | `appBrowserCandidatesFor` 补齐 macOS Chrome / Edge / Brave 候选路径 |
| `cmd/lumen/cmd_ui_test.go` | Create | 测试 macOS / Windows / 环境变量覆盖下的浏览器候选探测 |
| `cmd/lumen/cmd_install.go` | Modify | 保留公共复制工具 + 新增跨平台可测 `planDarwinInstall`、`renderLaunchAgentPlist`、`copyDirAtomic` |
| `cmd/lumen/cmd_install_windows.go` | Create | Windows 注册表自启安装实现（从原 `cmd_install.go` 迁移） |
| `cmd/lumen/cmd_install_darwin.go` | Create | macOS `.app` 落位、`~/.local/bin/lumen` 软链、`com.lumen.watcher.plist` 注册与 `launchctl` 集成 |
| `cmd/lumen/cmd_install_other.go` | Create | 非 Windows/macOS 平台提示 |
| `cmd/lumen/cmd_install_test.go` | Create | 单测 macOS 安装路径决策、plist 渲染、目录原子复制 |
| `internal/update/release.go` | Modify | `assetCandidates` 为 `darwin` 优先匹配 `lumen-<tag>-darwin-universal.zip` |
| `internal/update/release_test.go` | Modify | 单测 `darwin` 平台 Universal 优先与单架构回退匹配 |
| `internal/update/bundle.go` | Create | `.app` Bundle 检测、安全整包解压、原子换位、回滚、旧包与暂存清理 |
| `internal/update/bundle_test.go` | Create | 全套 `.app` Bundle 暂存、zip-slip 防护、换位、报活回滚与清理单测 |
| `internal/update/stage.go` | Modify | `StageBinaryFor` / `RemoveOld` / `RemoveStaleStage` 分流支持 `.app` Bundle |
| `internal/update/relaunch.go` | Modify | `InstallBinaryAside` / `putBack` 支持 `.app` Bundle 原子替换与失败还原 |
| `cmd/lumen/cmd_update.go` | Modify | 补充 `darwin` 下 `~/Applications/Lumen.app` 多副本提示 |
| `build/darwin/Info.plist.tmpl` | Create | macOS `.app` 元数据模板（Bundle ID、最低系统版本 12.0、ATS 本地网络放行） |
| `scripts/release-macos.sh` | Create | 本地 Mac Universal 构建、图标生成、ad-hoc 签名与 zip/sha256 打包脚本 |
| `.github/workflows/release-macos.yml` | Create | GitHub Actions `macos-latest` 自动构建与产物校验工作流 |
| `USAGE.md` | Modify | 补充 macOS 下载、首次打开 Gatekeeper 放行与 `lumen install` 说明 |

---

### Task 1: 启动参数 `-psn_*` 过滤与 `.app` `defaults.json` 路径查找

**Files:**
- Modify: `cmd/lumen/main.go`
- Create: `cmd/lumen/main_test.go`
- Modify: `internal/client/defaults.go`
- Modify: `internal/client/defaults_test.go`

- [ ] **Step 1: 为 `normalizeArgs` 编写失败测试 `cmd/lumen/main_test.go`**

```go
package main

import (
	"reflect"
	"testing"
)

func TestNormalizeArgsStripsMacOSPSN(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"empty", nil, nil},
		{"only psn", []string{"-psn_0_123456"}, nil},
		{"psn with host", []string{"-psn_0_98765", "--host", "https://lumen.example.com"}, []string{"--host", "https://lumen.example.com"}},
		{"normal subcommand", []string{"ui", "--browser"}, []string{"ui", "--browser"}},
	}
	for _, c := range cases {
		got := normalizeArgs(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: normalizeArgs(%v) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cmd/lumen -run TestNormalizeArgsStripsMacOSPSN -v`
Expected: FAIL (`undefined: normalizeArgs`)

- [ ] **Step 3: 在 `cmd/lumen/main.go` 实现 `normalizeArgs` 并在 `main()` 开头调用**

在 `cmd/lumen/main.go` 增加：
```go
// normalizeArgs 过滤 macOS LaunchServices / Finder 启动 .app 时注入的 -psn_* 参数，
// 避免无参数双击启动被误判为未知子命令。
func normalizeArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if strings.HasPrefix(a, "-psn_") {
			continue
		}
		out = append(out, a)
	}
	return out
}
```
并将 `args := os.Args[1:]` 改为 `args := normalizeArgs(os.Args[1:])`。

- [ ] **Step 4: 在 `internal/client/defaults_test.go` 补充 `.app` Bundle 路径查找测试**

测试顺序：`.app/Contents/Resources/defaults.json`（兜底）< `.app` 同级 `defaults.json`（外置覆盖）< `exe` 同级（兼容）< 设备配置目录 < `LUMEN_DEFAULT_HOST`。

- [ ] **Step 5: 在 `internal/client/defaults.go` 实现 `.app` 路径识别与候选取值**

新增纯函数 `macAppBundleRoot(exePath string) (string, bool)` 与 `defaultsCandidatePaths(cfgDir, exePath string) []string`，在 `DefaultServerURL()` 中按序遍历读取。

- [ ] **Step 6: 运行单测并提交**

Run: `go test ./cmd/lumen ./internal/client -run "TestNormalizeArgs|TestParseDefaults|TestDefaultServerURL" -v`
Expected: PASS

```bash
git add cmd/lumen/main.go cmd/lumen/main_test.go internal/client/defaults.go internal/client/defaults_test.go
git commit -m "feat(macos): 过滤 -psn_ 启动参数并支持 .app 内的 defaults.json 查找链"
```

---

### Task 2: Wails v3 桌面壳 macOS 适配与浏览器模式候选路径补齐

**Files:**
- Create: `cmd/lumen/ui_wails_platform_darwin.go`
- Create: `cmd/lumen/ui_wails_platform_windows.go`
- Create: `cmd/lumen/ui_wails_platform_other.go`
- Modify: `cmd/lumen/ui_present_wails.go`
- Modify: `cmd/lumen/cmd_ui.go`
- Create: `cmd/lumen/cmd_ui_test.go`

- [ ] **Step 1: 为浏览器候选路径编写失败测试 `cmd/lumen/cmd_ui_test.go`**

测试 `appBrowserCandidatesFor("darwin", "/Users/alice", getenv)` 返回 `/Applications` 与 `~/Applications` 下的 Chrome / Edge / Brave 路径，以及 `LUMEN_UI_BROWSER=default` 返回空、显式路径原样返回。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cmd/lumen -run TestAppBrowserCandidatesFor -v`
Expected: FAIL (`undefined: appBrowserCandidatesFor`)

- [ ] **Step 3: 更新 `cmd/lumen/cmd_ui.go` 抽离 `appBrowserCandidatesFor` 并补齐 `darwin` 路径**

`appBrowserCandidates()` 委托给 `appBrowserCandidatesFor(runtime.GOOS, home, os.Getenv)`。

- [ ] **Step 4: 新增 Wails 平台辅文件并更新 `cmd/lumen/ui_present_wails.go`**

定义 4 个平台钩子函数（均带 `//go:build wails` + 平台标签）：
- `applyPlatformAppOptions(opts *application.Options)`：
  - `darwin`: 设置 `Mac: application.MacOptions{ ActivationPolicy: application.ActivationPolicyRegular, ApplicationShouldTerminateAfterLastWindowClosed: false }`
  - `windows`: 当 `LOCALAPPDATA != ""` 时设置 `WebviewUserDataPath` 与 `AdditionalBrowserArgs: debugBrowserArgs()`
  - `other`: 空操作
- `configurePlatformApp(app *application.App, showMain, requestQuit func())`：
  - `darwin`: 构造含 App 菜单（About/Hide/HideOthers/ShowAll + 自定义 Quit 调 `requestQuit()`）、`EditMenu`、`WindowMenu` 的菜单栏并调用 `app.Menu.SetApplicationMenu(appMenu)`；注册 `events.Mac.ApplicationShouldHandleReopen` 调 `showMain()`。
  - `windows` / `other`: 空操作。
- `bindPlatformTrayClick(tray *application.SystemTray, showMain func())`：
  - `darwin`: 空操作（保持左键点击状态栏图标展开菜单的 macOS 原生行为）
  - `windows` / `other`: `tray.OnClick(func() { showMain() })`

- [ ] **Step 5: 验证 Windows `-tags wails` 编译检查与单测，并验证 `GOOS=darwin` 交叉检查**

Run:
- `go vet -tags wails ./cmd/lumen`
- `go test ./cmd/lumen -run TestAppBrowserCandidatesFor -v`
- `GOOS=darwin GOARCH=arm64 go vet ./cmd/lumen`
Expected: 全部 PASS

- [ ] **Step 6: 提交**

```bash
git add cmd/lumen/ui_present_wails.go cmd/lumen/ui_wails_platform_*.go cmd/lumen/cmd_ui.go cmd/lumen/cmd_ui_test.go
git commit -m "feat(macos): 适配 Wails v3 macOS 菜单栏、Dock 唤起与浏览器候选路径"
```

---

### Task 3: `lumen install` 的 macOS 实现（`.app` 落位 + CLI 软链 + LaunchAgent）

**Files:**
- Modify: `cmd/lumen/cmd_install.go`
- Create: `cmd/lumen/cmd_install_windows.go`
- Create: `cmd/lumen/cmd_install_darwin.go`
- Create: `cmd/lumen/cmd_install_other.go`
- Create: `cmd/lumen/cmd_install_test.go`

- [ ] **Step 1: 在 `cmd/lumen/cmd_install_test.go` 编写失败测试**

覆盖：
1. `planDarwinInstall`：
   - 从 `~/Downloads/Lumen.app/Contents/MacOS/lumen` 运行 → 目标 `.app` 为 `~/Applications/Lumen.app`（`copyBundle=true`），软链 `~/.local/bin/lumen` 指向 `~/Applications/Lumen.app/Contents/MacOS/lumen`；
   - 已从 `~/Applications/Lumen.app/Contents/MacOS/lumen` 或 `/Applications/Lumen.app/Contents/MacOS/lumen` 运行 → `copyBundle=false`，保持当前 `.app` 为稳定路径；
   - 从裸二进制 `/tmp/lumen` 运行 → `copyBundle=false`，单二进制目标 `~/.local/bin/lumen`。
2. `renderLaunchAgentPlist`：验证 XML 格式合法、`Label` 为 `com.lumen.watcher`、`ProgramArguments` 含 `watch` 与 `--quiet`、`RunAtLoad` 为 `true`、`KeepAlive` 为 `false`，并对含 `&`/`<` 的路径正确 XML 转义。
3. `copyDirAtomic`：复制嵌套目录、普通文件权限位、以及覆盖已有目标目录时原子替换且不残留临时目录。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./cmd/lumen -run "TestPlanDarwinInstall|TestRenderLaunchAgentPlist|TestCopyDirAtomic" -v`
Expected: FAIL

- [ ] **Step 3: 拆分 `cmd_install.go` 并实现 Windows / Darwin / Other 平台文件**

- `cmd_install.go`：公共 `samePath`、`copyFile`、`copyDirAtomic`、`darwinInstallPlan`、`planDarwinInstall`、`renderLaunchAgentPlist`、`findInstallDefaultsSource`。
- `cmd_install_windows.go`：原 Windows `cmdInstall` 实现（行为 100% 不变）。
- `cmd_install_darwin.go`：执行落位 → 清除隔离属性（`xattr -dr com.apple.quarantine`，容错）→ 复制缺失 `defaults.json` 到配置目录 → 创建/更新 `~/.local/bin/lumen` 软链 → `refreshInstalledMCPPaths` → 写 `~/Library/LaunchAgents/com.lumen.watcher.plist` → `launchctl bootout` + `launchctl bootstrap` → 打印 PATH 与状态提示。
- `cmd_install_other.go`：返回仅支持 Windows 与 macOS 的明确错误。

- [ ] **Step 4: 运行测试与 darwin 交叉检查并提交**

Run:
- `go test ./cmd/lumen -run "TestPlanDarwinInstall|TestRenderLaunchAgentPlist|TestCopyDirAtomic" -v`
- `GOOS=darwin GOARCH=arm64 go vet ./cmd/lumen`
- `GOOS=darwin GOARCH=amd64 go build -o NUL ./cmd/lumen`
Expected: 全部 PASS

```bash
git add cmd/lumen/cmd_install*.go
git commit -m "feat(macos): 实现 lumen install 支持 .app 落位、CLI 软链与 LaunchAgent 开机自启"
```

---

### Task 4: 客户端自更新支持 Universal `.app` 整包更新与回滚

**Files:**
- Modify: `internal/update/release.go`
- Modify: `internal/update/release_test.go`
- Create: `internal/update/bundle.go`
- Create: `internal/update/bundle_test.go`
- Modify: `internal/update/stage.go`
- Modify: `internal/update/relaunch.go`
- Modify: `cmd/lumen/cmd_update.go`

- [ ] **Step 1: 在 `internal/update/release_test.go` 补充 `darwin` 资产选择测试，并创建 `internal/update/bundle_test.go`**

测试覆盖：
1. `SelectAsset("darwin", "arm64")` 与 `SelectAsset("darwin", "amd64")` 均优先命中 `lumen-v0.4.0-darwin-universal.zip`，无 universal 时回退到 `lumen-v0.4.0-darwin-<arch>.zip`。
2. `AppBundleRoot` 正确解析 `<dir>/Lumen.app/Contents/MacOS/lumen`，拒绝普通路径或非 `Contents/MacOS` 路径。
3. `StageBinaryFor` 在 `goos=="darwin"` 且 `exe` 为 `.app/Contents/MacOS/lumen` 时，从 HTTP 假服务下载 zip 并完整解压出新版 `Lumen.app` 暂存目录；拒绝含 `../` zip-slip 或逃逸 symlink 的恶意压缩包。
4. `InstallBinaryAside` 对 `.app` 暂存目录执行原子移位（`Lumen.app` → `Lumen.app.old`，暂存 → `Lumen.app`），返回 `oldPath = Lumen.app.old`；模拟移入失败时自动把 `Lumen.app.old` 还原。
5. `RelaunchBinary` 启动新版本报活失败时，`putBack` 将失败新 `.app` 移走并将 `Lumen.app.old` 完整还原。
6. `RemoveOld` 与 `RemoveStaleStage` 递归清理 `Lumen.app.old*`、`Lumen.app.blocked*` 与残留暂存 `.app.new*`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/update -run "TestSelectAssetDarwin|TestAppBundle" -v`
Expected: FAIL

- [ ] **Step 3: 实现 `release.go`、`bundle.go`、`stage.go`、`relaunch.go` 与 `cmd/lumen/cmd_update.go`**

关键契约：
- `internal/update/release.go`：`assetCandidates` 在 `goos == "darwin"` 且 `tag != ""` 时优先加入 `lumen-<tag>-darwin-universal.zip`。
- `internal/update/bundle.go`：实现 `AppBundleRoot`、`extractAppBundleFromZip`（校验 zip 内包含单一顶层 `.app` 且含可执行目标文件、限制总解压上限、防 symlink 越界）、`stageAppBundlePath`、`installAppBundleAside`、`putBackAppBundle`、`removeOldBundle`、`removeStaleBundleStage`。
- `internal/update/stage.go`：在 `StageBinaryFor` 中检测 `goos == "darwin"` 且 `isAppBundle` 时走整包暂存；`RemoveOld` 与 `RemoveStaleStage` 在 `.app` 路径下调用目录级清理。
- `internal/update/relaunch.go`：`InstallBinaryAside` 检测 `staged` 为目录且 `exe` 属于 `.app` Bundle 时调用 `installAppBundleAside`；`putBack` 检测 `old` 为目录时调用 `putBackAppBundle`。
- `cmd/lumen/cmd_update.go`：在 `runtime.GOOS == "darwin"` 时检查 `~/Applications/Lumen.app/Contents/MacOS/lumen` 并输出多副本提示。

- [ ] **Step 4: 运行全量 `internal/update` 与 `cmd/lumen` 测试并提交**

Run: `go test ./internal/update ./cmd/lumen -count=1`
Expected: 全部 PASS

```bash
git add internal/update/release.go internal/update/release_test.go internal/update/bundle.go internal/update/bundle_test.go internal/update/stage.go internal/update/relaunch.go cmd/lumen/cmd_update.go
git commit -m "feat(update): 支持 macOS Universal .app 资产匹配与整包原子更新回滚"
```

---

### Task 5: macOS 构建模板、本地打包脚本、GitHub Actions 工作流与文档

**Files:**
- Create: `build/darwin/Info.plist.tmpl`
- Create: `scripts/release-macos.sh`
- Create: `.github/workflows/release-macos.yml`
- Modify: `USAGE.md`

- [ ] **Step 1: 创建 `build/darwin/Info.plist.tmpl`**

声明 `CFBundleName`、`CFBundleDisplayName`、`CFBundleIdentifier=com.lumen.desktop`、`CFBundleExecutable=lumen`、`CFBundleIconFile=icon.icns`、`CFBundlePackageType=APPL`、`CFBundleShortVersionString={{SHORT_VERSION}}`、`CFBundleVersion={{BUILD_VERSION}}`、`LSMinimumSystemVersion=12.0`、`NSHighResolutionCapable=true`、`NSAppTransportSecurity.NSAllowsLocalNetworking=true`。

- [ ] **Step 2: 创建 `scripts/release-macos.sh`**

支持 `--no-verify` 与 `--with-local`：
- Darwin 环境检查、版本号提取与 `SHORT_VERSION` 清洗、`PLACEHOLDER_CLEAN` + `trap cleanup EXIT` 保护；
- 门禁（`go vet ./...`、`go vet -tags wails ./cmd/lumen`、`gofmt -l .`、`go test ./... -count=1`）+ 前端构建（`bun install && bun run build && bun run test`）；
- 双架构编译 `darwin/arm64` 与 `darwin/amd64`（`CGO_ENABLED=1`、`MACOSX_DEPLOYMENT_TARGET=12.0`、`-tags wails -ldflags "-s -w ..."`）+ `lipo -create` + `lipo -info` 校验；
- `sips` + `iconutil` 从 `web/public/icon-512.png` 生成 `icon.icns`；渲染 `Info.plist`；拷入 `Resources/defaults.json`；
- `codesign --force --deep --sign -` 与 `codesign --verify --deep --strict`；
- `zip -r -y` 打包产出 `dist/lumen-${VERSION}-darwin-universal.zip` 与 `dist/lumen-${VERSION}-darwin.sha256`；`--with-local` 额外产出 `dist-local/lumen-${VERSION}-darwin-universal-local.zip`。

- [ ] **Step 3: 创建 `.github/workflows/release-macos.yml`**

配置 `workflow_dispatch` + `push: tags: ['v*']`，在 `macos-latest` 上安装 Go（`go-version-file: go.mod`）与 Bun，执行 `bash scripts/release-macos.sh`，执行解包/`shasum -a 256 -c`/`lipo -info`/`codesign --verify`/`--version` 校验，上传 Artifact，并在 tag 发布且存在对应 Release 时自动上传资产。

- [ ] **Step 4: 更新 `USAGE.md` 补充 macOS 下载、首次打开放行与 LaunchAgent 自启说明**

在引言、§2 角色与准备、§3 成员快速开始、§4 桌面客户端与 §13 常见问题补充 macOS `.app` 与 `xattr -dr com.apple.quarantine Lumen.app` 指引。

- [ ] **Step 5: 检查脚本语法并提交**

Run: `bash -n scripts/release-macos.sh`
Expected: 退出码 0，无语法错误

```bash
git add build/darwin/Info.plist.tmpl scripts/release-macos.sh .github/workflows/release-macos.yml USAGE.md
git commit -m "build(macos): 新增 Info.plist 模板、Universal 打包脚本、GitHub Actions CI 与使用文档"
```

---

### Task 6: 全量验证与收尾检查

- [ ] **Step 1: 运行格式化、静态检查与全量 Go 测试**

Run:
- `gofmt -l .`（输出必须为空）
- `go vet ./...`
- `go vet -tags wails ./cmd/lumen`
- `go test ./... -count=1`

- [ ] **Step 2: 运行 Darwin 交叉编译与检查**

Run:
- `GOOS=darwin GOARCH=arm64 go vet ./...`
- `GOOS=darwin GOARCH=amd64 go vet ./...`
- `GOOS=darwin GOARCH=arm64 go build -o <temp> ./cmd/lumen`
- `GOOS=darwin GOARCH=amd64 go build -o <temp> ./cmd/lumen`
（完后删除临时编译产物）

- [ ] **Step 3: 检查 `git status` 与分支提交历史**

Run: `git status --short; git log -n 10 --oneline`
Expected: 工作树干净，所有提交按功能清晰归档在 `feat/macos-client` 分支。
