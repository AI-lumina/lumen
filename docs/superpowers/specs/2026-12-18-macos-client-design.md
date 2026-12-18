# lumen macOS 客户端设计

- 日期：2026-12-18
- 状态：设计已确认，待审阅落地
- 关联设计：`2026-12-05-lumen-desktop-shell-design.md`、`2026-12-17-lumen-self-update-design.md`、`2026-12-17-device-first-capture-design.md`

---

## 1. 目标与范围

为 `lumen` 补齐与 Windows 客户端功能对等的 **macOS 原生桌面客户端**：沿用“单二进制多入口（桌面壳 + 后台 watcher + 完整 CLI）+ 内嵌同一份 React 界面 + 本机回环代理 `uiconsole`”的架构，面向 Apple Silicon（`arm64`）与 Intel（`amd64`）提供单一 Universal `.app` 发行包。

### 覆盖范围
- **原生 `.app` 桌面应用（Wails v3）**：双击 `Lumen.app` 启动原生窗口与顶部状态栏图标，支持标准 macOS 应用菜单栏（含 Edit 复制粘贴快捷键与 `Cmd+Q` 优雅退出）、关闭窗口隐藏、点击 Dock 图标重新唤起，以及 `--browser` 降级模式。
- **Universal 胖二进制分发（`.zip`）**：通过 `lipo` 合并 `darwin/arm64` 与 `darwin/amd64` 为单一 `Lumen.app/Contents/MacOS/lumen`，打包为 `lumen-<ver>-darwin-universal.zip`（含 `Lumen.app`、`defaults.json`、`DEPLOY.md`）并做 ad-hoc 签名。
- **一键安装与开机自启（`lumen install`）**：免 `sudo` 落位到 `~/Applications/Lumen.app`（已位于 `/Applications/Lumen.app` 或 `~/Applications/Lumen.app` 时原位识别），创建 `~/.local/bin/lumen` 软链，刷新已安装 agent 的 MCP 路径，并注册用户级 LaunchAgent（`~/Library/LaunchAgents/com.lumen.watcher.plist`）。
- **客户端自更新（`internal/update`）**：支持识别 `lumen-<tag>-darwin-universal.zip` 并对 `.app` Bundle 执行整包解压、原子换位、报活启动与失败自动回滚（裸二进制模式继续沿用单文件替换）。
- **双渠道构建与交付**：提供本地 Mac 打包脚本 `scripts/release-macos.sh` 与 GitHub Actions 自动构建工作流 `.github/workflows/release-macos.yml`，并更新 `USAGE.md` 补充 macOS 安装与首次打开指引。

### 明确非目标（YAGNI）
- 不做 `.dmg` 拖拽镜像或 Homebrew Cask（`.zip` 同时承担人工分发与自更新资产）。
- 不接入 Apple Developer ID 正式签名与公证（Notarization），采用 ad-hoc 签名并在文档提供 Gatekeeper 放行指引（预留未来证书扩展位）。
- 不新增独立 Swift/AppKit 壳，不拆分 CLI 与 GUI 为两份二进制。
- 不修改服务端 API 或 React 前端业务页面（复用既有 `internal/webdist` 与 `internal/uiconsole`）。

---

## 2. 应用包结构与配置查找

### 2.1 发行包布局
`dist/lumen-<version>-darwin-universal.zip` 解压后包含：

```text
Lumen.app/
  Contents/
    Info.plist               # CFBundleIdentifier=com.lumen.desktop, LSMinimumSystemVersion=12.0, ATS 本地放行
    MacOS/
      lumen                  # arm64 + x86_64 Universal 二进制（-tags wails -ldflags "-s -w ..."）
    Resources/
      icon.icns              # 由 web/public/icon-512.png 在构建时通过 sips + iconutil 生成
      defaults.json          # 内置默认服务器地址（单独拖走 Lumen.app 也能生效）
defaults.json                # 外置默认服务器配置副本（与 Windows 发行包习惯一致）
DEPLOY.md
```

### 2.2 `Info.plist` 关键字段（`build/darwin/Info.plist.tmpl`）
- `CFBundleName` / `CFBundleDisplayName`：`Lumen`
- `CFBundleIdentifier`：`com.lumen.desktop`
- `CFBundleExecutable`：`lumen`
- `CFBundleIconFile`：`icon.icns`
- `CFBundlePackageType`：`APPL`
- `CFBundleShortVersionString`：规范化语义化版本（如 `0.3.0`，去除 `v` 前缀及非标准后缀以符合 macOS 规范）
- `CFBundleVersion`：完整构建版本字符串（`git describe` 输出）
- `LSMinimumSystemVersion`：`12.0`（与 Go 1.25+ 及 Wails v3 macOS 运行时要求一致）
- `NSHighResolutionCapable`：`true`
- `NSAppTransportSecurity`：`{ "NSAllowsLocalNetworking": true }`（确保 WKWebView 访问 `http://lumen-<hex>.localhost:<port>` 不被 ATS 拦截）

### 2.3 启动参数过滤（`cmd/lumen/main.go`）
macOS LaunchServices / Finder 启动 `.app` 时可能向 `os.Args` 注入 `-psn_0_<digits>`（Process Serial Number）。在 `main()` 解析全局参数和分发子命令前，抽离纯函数 `normalizeArgs(args []string) []string` 过滤掉所有 `-psn_` 前缀参数，确保双击 `Lumen.app` 稳定进入无参数桌面壳入口 `runNoArgs`。

### 2.4 `defaults.json` 查找优先级（`internal/client/defaults.go`）
保留既有逻辑并在末尾补充 `.app` Bundle 路径解析（通过纯函数 `defaultsCandidatePaths(configDir, exePath string) []string` 便于跨平台单测）：
1. 环境变量 `LUMEN_DEFAULT_HOST`；
2. 设备配置目录：`~/Library/Application Support/lumen/defaults.json`（或 `LUMEN_CONFIG_DIR`）；
3. 可执行文件同级目录：`<exeDir>/defaults.json`（兼容 Windows 与裸二进制）；
4. 若 `exePath` 位于 `<parent>/<Name>.app/Contents/MacOS/<bin>`：
   - `.app` 同级目录：`<parent>/defaults.json`（解压即用或修改外置配置优先命中）；
   - `.app` 内资源目录：`<parent>/<Name>.app/Contents/Resources/defaults.json`（仅拖走 `.app` 到 Applications 时兜底）。

---

## 3. Wails v3 桌面壳与浏览器模式 macOS 适配

### 3.1 平台选项与生命周期（`cmd/lumen/ui_present_wails.go` + `ui_wails_platform_*.go`）
将 Wails 平台特定配置拆为构建标签隔离的轻量辅文件（`ui_wails_platform_darwin.go`、`ui_wails_platform_windows.go`、`ui_wails_platform_other.go`），避免在 macOS 下污染 Windows 选项：

- **Options 构造**：
  - macOS 设置 `Mac: application.MacOptions{ ActivationPolicy: application.ActivationPolicyRegular, ApplicationShouldTerminateAfterLastWindowClosed: false }`；
  - Windows 设置 `Windows: application.WindowsOptions{ WebviewUserDataPath: filepath.Join(localAppData, "lumen", "webview2"), AdditionalBrowserArgs: debugBrowserArgs() }`（非 Windows 留空，杜绝 `LOCALAPPDATA` 为空时产生相对路径 `lumen/webview2`）。
- **macOS 标准应用菜单**：
  - 在 `darwin` 平台调用 `configureMacAppMenu(app, requestQuit)`：构建含应用菜单（About / Hide / Hide Others / Show All / Quit）、`EditMenu` 角色（Undo / Redo / Cut / Copy / Paste / Select All）与 `WindowMenu` 角色的标准菜单栏并调用 `app.Menu.SetApplicationMenu(menu)`。
  - Quit 项（`Cmd+Q`）显式触发 `requestQuit()`，确保经过统一的 `quitting` 状态机、本机 HTTP 停服与退出时顺手更新（`ui.InstallUpdateOnQuit()`）。
- **窗口关闭、Dock 重开与菜单栏图标**：
  - 点击关闭按钮（红叉）→ 既有 `events.Common.WindowClosing`（Wails 已映射 `Mac.WindowShouldClose`）取消关闭并 `win.Hide()`；
  - 点击 Dock 图标 → 在 `darwin` 上注册 `events.Mac.ApplicationShouldHandleReopen` 回调调用 `showMain()`；
  - 顶部状态栏图标（`SystemTray`）→ 挂载「打开主窗口 / 退出」菜单；仅在非 `darwin` 平台绑定 `tray.OnClick(showMain)`，macOS 上保持左键点击状态栏图标展开菜单的原生交互，不产生冲突。

### 3.2 浏览器降级模式（`cmd/lumen/cmd_ui.go`）
`appBrowserCandidates()` 按 `runtime.GOOS` 分支：
- `darwin` 依次探测 `/Applications` 与 `~/Applications` 下的 `Google Chrome.app/Contents/MacOS/Google Chrome`、`Microsoft Edge.app/Contents/MacOS/Microsoft Edge`、`Brave Browser.app/Contents/MacOS/Brave Browser`，以 `--app=<url>` 独立窗口打开；
- 均不存在时继续走既有 `open <url>` 打开系统默认浏览器。

---

## 4. 安装与开机自启（`lumen install`）

将 `cmd/lumen/cmd_install.go` 拆分为公共逻辑与平台实现：
- `cmd_install.go`：公共文件复制、`samePath`、目录拷贝辅助、`darwinInstallPlan` 与 `renderLaunchAgentPlist` 纯函数（全平台可测）；
- `cmd_install_windows.go`（`//go:build windows`）：保留现有 Windows 注册表逻辑；
- `cmd_install_darwin.go`（`//go:build darwin`）：macOS 安装与 LaunchAgent 集成；
- `cmd_install_other.go`（`//go:build !windows && !darwin`）：返回不支持平台提示。

### 4.1 macOS 安装决策与落位（幂等、无需 `sudo`）
1. **稳定路径判定**：
   - 若当前 `exe` 位于 `<bundle>.app/Contents/MacOS/<bin>`：
     - 若 `<bundle>.app` 已位于 `~/Applications/Lumen.app` 或 `/Applications/Lumen.app`（`samePath` 匹配），直接认定为稳定路径，跳过复制；
     - 否则整包复制 `<bundle>.app` 到 `~/Applications/Lumen.app`（先拷到同级临时目录 `Lumen.app.new-<pid>`，完成后原子替换，保留权限位与符号链接；完成后尽力执行 `xattr -dr com.apple.quarantine ~/Applications/Lumen.app`，失败不阻断）。
     - 稳定可执行文件为 `<stableApp>/Contents/MacOS/lumen`；同时在 `~/.local/bin/lumen` 创建或更新符号链接指向该文件（若 `PATH` 不含 `~/.local/bin`，打印加入 `~/.zshrc` 的一行提示）。
   - 若当前 `exe` 为裸二进制（非 `.app` 内运行）：
     - 自复制到 `~/.local/bin/lumen`（权限 `0755`），稳定可执行文件即为 `~/.local/bin/lumen`。
2. **默认配置跟随**：
   - 若配置目录 `~/Library/Application Support/lumen/defaults.json` 不存在，则按「`.app` 同级 `defaults.json` → `.app/Contents/Resources/defaults.json` → `exe` 同级 `defaults.json`」顺序读取首份存在文件并写入，绝不覆盖已有配置。
3. **MCP 路径刷新**：
   - 调用现有 `refreshInstalledMCPPaths(targetBin)`，将已安装 agent 的 lumen MCP 命令路径更新到稳定可执行路径。

### 4.2 LaunchAgent 开机自启
- **路径**：`~/Library/LaunchAgents/com.lumen.watcher.plist`
- **Label**：`com.lumen.watcher`
- **关键配置**：
  - `ProgramArguments`：`[targetBin, "watch", "--quiet"]`（不传 `--detach`，由 `launchd` 托管前台进程）
  - `RunAtLoad`：`true`
  - `KeepAlive`：`false`（与 Windows `HKCU Run` 保持一致：登录拉起一次，避免未配服务器时每 10 秒重启刷日志，也不与 `lumen logout` / `watcher.Stop()` 或自更新重启 watcher 冲突）
  - `ProcessType`：`Background`
  - `StandardOutPath` / `StandardErrorPath`：`<stateDir>/logs/watcher-launchd.log`（写 plist 前确保 `<stateDir>/logs` 目录已创建）
- **加载与启动**：
  - 写完 plist 后先执行 `launchctl bootout gui/<uid>/com.lumen.watcher`（忽略未加载错误），再执行 `launchctl bootstrap gui/<uid> <plistPath>` 注册用户级自启；
  - 若 `watcherRunning()` 为 true，提示“watcher 已在运行（开机自启配置已更新）”，因 `KeepAlive` 为 `false` 且 watcher 具有单例锁，不会产生多实例或重试循环；若未运行，则由 `RunAtLoad` 立即在后台拉起。

---

## 5. 客户端自更新（`internal/update`）

### 5.1 资产候选匹配（`internal/update/release.go`）
在 `assetCandidates(tag, goos, goarch)` 中为 `darwin` 增加 Universal 优先规则：
1. `lumen-<tag>-darwin-universal.zip`（当 `tag != ""`）
2. `lumen-<tag>-darwin-<goarch>.zip`（当 `tag != ""`，兼容单架构发版）
3. `lumen-darwin-<goarch>`（兼容裸二进制）

### 5.2 `.app` Bundle 整包暂存、替换与回滚
新增跨平台纯逻辑文件 `internal/update/bundle.go`（与对应测试 `bundle_test.go`），由 `StageBinaryFor`、`InstallBinaryAside`、`RelaunchBinary`、`RemoveOld`、`RemoveStaleStage` 按检测结果自动分流：

- **Bundle 检测**：`AppBundleRoot(exe string) (bundleRoot, relExe string, ok bool)` 判断 `exe` 是否形如 `<dir>/<Name>.app/Contents/MacOS/<bin>`（跨平台只做路径结构校验，在 Windows 上也能完整跑单测）。
- **暂存（`StageBinaryFor`）**：
  - 当 `goos == "darwin"` 且 `exe` 属于 `.app` Bundle 且下载资产为 `.zip` 时：
    - 校验 `<bundleParent>` 目录可写性（不可写时返回明确错误，如安装在只读 `/Applications` 时引导移至 `~/Applications` 或手工覆盖）；
    - 在 `<bundleParent>/.lumen-update/`（或同文件系统缓存目录）创建暂存目录 `<Name>.app.new`，从 zip 提取完整 `.app` 目录树（严格 `isSafeZipEntryPath` 与防 symlink 逃逸校验，限制总解压字节上限，保留文件模式与符号链接），校验暂存包内 `Contents/MacOS/<bin>` 为非空常规文件并确保 `0755` 权限；
    - 返回暂存 `.app` 目录路径作为 `staged`。
  - 裸二进制继续走既有 `extractExeFromZip` 单文件逻辑。
- **原子替换（`InstallBinaryAside`）**：
  - 当 `staged` 为目录且 `exe` 属于 `.app` Bundle（`bundleRoot`）时：
    - 校验 `<staged>/<relExe>` 非空常规文件；
    - 清理历史 `<bundleRoot>.old*`；
    - 将当前 `<bundleRoot>` `rename` 为 `<bundleRoot>.old`（冲突递增 `.old-2`…）；
    - 将 `<staged>` `rename` 为 `<bundleRoot>`；若换入失败立即将 `<bundleRoot>.old` 还原回 `<bundleRoot>`；
    - 返回 `old = <bundleRoot>.old`（使调用方自动进入 `startChecked` 报活与失败回滚路径）。
- **启动报活与回滚（`RelaunchBinary` / `putBack`）**：
  - `RelaunchBinary` 仍以 `exe`（`<bundleRoot>/Contents/MacOS/lumen`）拉起新进程并注入 `LUMEN_REPLACES` 与 `LUMEN_STARTED`（直接 exec Bundle 内可执行文件，macOS 自动关联 `.app` Bundle 且保证环境变量完整透传）；
  - `putBack` 识别 `old` 为 `.app` 目录时，将失败的新 `<bundleRoot>` 移走为 `.blocked*`（或移除）并将 `old` 原子移回 `<bundleRoot>`。
- **残留清理（`RemoveOld` / `RemoveStaleStage`）**：
  - 当 `exe` 属于 `.app` Bundle 时，同时清理 `<bundleParent>` 下的 `<Name>.app.old*`、`<Name>.app.blocked*` 以及残留暂存 `<Name>.app.new*`（使用 `os.RemoveAll` 清理目录）。
- **CLI 多副本提示（`cmd/lumen/cmd_update.go`）**：
  - `runtime.GOOS == "darwin"` 时检查 `~/Applications/Lumen.app/Contents/MacOS/lumen`，若存在且与当前 `exe` 不同路径则输出同步更新提示。

---

## 6. 构建脚本、GitHub Actions CI 与验证

### 6.1 本地 macOS 发布脚本（`scripts/release-macos.sh`）
- **用法**：`bash scripts/release-macos.sh [--no-verify] [--with-local]`
- **依赖**：macOS + Xcode Command Line Tools（`clang`、`lipo`、`codesign`、`sips`、`iconutil`）、Go、bun、zip、`shasum`。
- **执行阶段**：
  1. 校验运行平台为 Darwin 及版本号合法性；记录 `internal/webdist/dist/index.html` 干净态并注册 `trap cleanup EXIT` 还原。
  2. 门禁（未指定 `--no-verify`）：`go vet ./...`、`go vet -tags wails ./cmd/lumen`、`gofmt -l .`、`go test ./... -count=1`。
  3. 前端构建：`(cd web && bun install && bun run build && bun run test)`。
  4. 编译双架构客户端二进制（`-tags wails`，`-ldflags "-s -w ..."`，`CGO_ENABLED=1`，`MACOSX_DEPLOYMENT_TARGET=12.0`）：
     - `GOOS=darwin GOARCH=arm64`
     - `GOOS=darwin GOARCH=amd64`
     - `lipo -create` 合并为 Universal 二进制，并通过 `lipo -info` 断言含 `arm64` 与 `x86_64`。
  5. 组装 `Lumen.app`：渲染 `build/darwin/Info.plist.tmpl`、用 `sips` + `iconutil` 从 `web/public/icon-512.png` 生成 `icon.icns`、复制 `build/defaults-server.json` 到 `Lumen.app/Contents/Resources/defaults.json`。
  6. ad-hoc 签名并验签：`codesign --force --deep --sign - Lumen.app` + `codesign --verify --deep --strict Lumen.app`。
  7. 打包与校验和：使用 `zip -r -y` 打包 `Lumen.app`、`defaults.json`、`DEPLOY.md` 为 `dist/lumen-${VERSION}-darwin-universal.zip`，用 `shasum -a 256` 产出 `dist/lumen-${VERSION}-darwin.sha256`；开启 `--with-local` 时额外编 `lumen-server-darwin`（Universal）与 `defaults-local.json` 产出 `dist-local/lumen-${VERSION}-darwin-universal-local.zip`。

### 6.2 GitHub Actions 工作流（`.github/workflows/release-macos.yml`）
- **触发**：
  - `workflow_dispatch`（支持手动触发构建任意分支）
  - `push: tags: ['v*']`（发版 tag 自动构建）
- **Job（`runs-on: macos-latest`）**：
  1. `actions/checkout@v4`（`fetch-depth: 0` 确保 `git describe --tags` 正确）
  2. `actions/setup-go@v5`（`go-version-file: go.mod`）与 `oven-sh/setup-bun@v2`
  3. 运行 `bash scripts/release-macos.sh`
  4. 产物验收：解压 zip 到临时目录，验证 `shasum -a 256 -c`、`lipo -info`、`codesign --verify --deep --strict`、`./Lumen.app/Contents/MacOS/lumen --version`
  5. `actions/upload-artifact@v4` 上传 `dist/lumen-*-darwin-universal.zip` 与 `.sha256`
  6. 当事件为 `v*` tag 且存在对应 GitHub Release 时，可选通过 `gh release upload --clobber` 上传资产（未创建 Release 时不报错，仅保留 Artifact 供人工发布或合并 `lumen-${VERSION}.sha256`）。

### 6.3 文档更新（`USAGE.md`）
- 在快速开始与桌面客户端章节补充 macOS 客户端使用流程：下载 `lumen-<ver>-darwin-universal.zip` 解压 → 首次打开未公证应用的两种放行方式（终端 `xattr -dr com.apple.quarantine Lumen.app` 或「系统设置 → 隐私与安全性 → 仍要打开」）→ 运行 `lumen install` 注册 LaunchAgent 开机自启与 CLI 软链。

### 6.4 测试与验证矩阵
| 验证层 | 执行环境 | 覆盖内容 |
|---|---|---|
| Go 单元测试 | Windows / macOS 均可 | `-psn_*` 过滤、`defaults.json` 5 级查找、`darwin-universal.zip` 资产选择、`.app` Bundle 解压/原子换位/报活回滚/残留清理、LaunchAgent plist 渲染与 `lumen install` 路径决策 |
| Darwin 交叉编译检查 | Windows 即可 | `GOOS=darwin GOARCH=arm64` 与 `amd64` 下的 `go vet ./...`、`go build ./cmd/lumen`（验证非 Wails 的全部 darwin 编译单元无语法或类型错误） |
| Wails Universal 真机编译与打包 | GitHub Actions `macos-latest` 或本地 Mac | `-tags wails` CGO 双架构编译、`lipo -info`、`codesign --verify`、`--version` 冒烟、zip 解包与 sha256 核对 |
| 桌面端手工验收清单 | macOS 真机 | 双击 `Lumen.app` 启动窗口、`Cmd+C/V` 剪贴板、点红叉隐藏、点 Dock 唤起、菜单栏「打开主窗口/退出」、`lumen install` 生成 LaunchAgent 并重启生效、自更新端到端验证 |
