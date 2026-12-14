# `lumen ui` 桌面窗口（Wails v3）验收记录

> **2026-12-05 注记**：本文记录的是「桌面窗口 + 原生 JS 精简控制台」那一版。此后 `lumen ui` 升级成完整的桌面客户端（同一份 React 界面 + 本机代理 + 壳内登录；窗口导航到本机界面服务的入口 URL，不再经 Wails 资产管线挂 Handler），现行验收见 `2026-12-05-desktop-shell-acceptance.md`。本文的双形态构建矩阵与托盘部分仍然有效。

2026-12-04。任务：给 `lumen ui` 加真正的桌面窗口——Wails v3 做"壳"，加载
`internal/uiconsole` 现有的本机控制台 Handler（真窗口 + 系统托盘）。参考实现
magpie（`github.com/yetone/magpie`，同作者、同 Wails 版本、真实产品验证）；
只读参考学 API 用法，不 import 不复制文件。

## 1. 实施要点

- **Wails 版本**：`github.com/wailsapp/wails/v3 v3.0.0-beta.24`——与 magpie
  `go.mod` 逐字相同（API 已被它验证）。模块路径与版本从 magpie 抄，用法以
  magpie 源码为准。
- **核心机制**（magpie `internal/gui/app.go` 同款）：`application.New(
  application.Options{Assets: application.AssetOptions{Handler: …}})` 直接挂
  自有 net/http Handler，不用 Wails 的 binding 生成器。lumen 的 Handler 是
  `uiconsole.New(opts).Handler()`。
- **`internal/uiconsole`**：`Run` 的 mux 抽成 `mux()`，新公开
  `Handler() http.Handler`（同一张路由表：页面 + /assets/app.js + /api/*）；
  新 `Opts.AllowNoToken`——窗口模式资产经 Wails webview 内部管线送达，不经
  TCP、无跨源，令牌校验整体跳过；浏览器模式（`Run`）令牌行为一字未动。
  `authorized` 加了一道空令牌闸：没走 `Run` 的 `Handler`（令牌为空串）永远
  不通过——空串对空串的常数时间比较会相等，不挡等于全网放行。
- **tag 隔离**（模仿 magpie 的 `!nogui` 思路，方向相反：GUI 是加法）：
  - `cmd/lumen/ui_present_wails.go`（`//go:build wails`）：`presentUI` =
    Wails 窗口 + 托盘；`--browser` 绕过窗口走浏览器模式。
  - `cmd/lumen/ui_present_browser.go`（`//go:build !wails`）：`presentUI` =
    现行为（`Run` + openBrowserConsole，Edge/Chrome --app 逻辑原样保留）。
  - `cmd/lumen/cmd_ui.go` 只组装 Opts + 解析 flags（`--addr` / `--no-open` /
    `--browser` 都在共享 flagset，两形态都认识），呈现交给 `presentUI`；
    浏览器共同路径抽成 `runBrowserConsole`（两形态各走各的 presentUI，
    `--browser` 时 wails 版落到同一函数）。
- **窗口**：`app.Window.NewWithOptions(WebviewWindowOptions{Name: "main",
  Title: "lumen 控制台", Width: 1000, Height: 720, Center: true})`；无 URL
  选项 = 加载资产根路径 `/`，即控制台页面。关闭窗口 = 退出 ui 进程（Wails
  Windows 默认 quit-on-last-window-closed，正是任务要的语义；watcher 是另一
  进程不受影响）。终端里 Ctrl+C 经 `signal.NotifyContext` 的 ctx → goroutine
  `app.Quit()`（从别的 goroutine 调 Quit 是 magpie 验证过的用法）。
- **托盘**：`app.SystemTray.New()` + `SetIcon`（embed 的 `cmd/lumen/
  lumen-tray.png`，内容复制自 `web/public/icon-192.png`）+ `SetTooltip` +
  `SetMenu`（打开主窗口 / 退出）+ `OnClick`（左键显示主窗口；窗口 Show/
  Focus 照 magpie 包 `application.InvokeSync`）。
- **WebView2 用户数据目录**：显式设到 `%LOCALAPPDATA%\lumen\webview2`——
  Wails 的默认目录是所有 wails 应用共用的（magpie 显式自设是同一个原因，
  避免与其它 wails 应用的 WebView2 会话互锁）。
- **发行脚本**：`scripts/release.sh` win64 客户端写死 `-tags wails`
  （Windows 客户端必然带窗口；纯 Go，CGO_ENABLED=0 不受影响）；可选
  go-winres 步骤——本机有就 `go-winres make --in build/windows/winres.json
  --out cmd/lumen/rsrc --arch amd64`（.syso 落在主包目录才会被 go build 吃掉，
  只包住客户端构建，服务端不带资源图标），没有就打印安装提示跳过。新增
  `build/windows/winres.json`（图标 `../../web/public/icon-512.png`，路径按
  go-winres 语义相对 json 所在目录解析，PNG 自动转 ico 缩多尺寸）。linux64
  服务端不变（GUI 代码只在 cmd/lumen 且有 tag 隔离，服务端二进制不含它）。

## 2. 双形态构建矩阵（实测）

| 构建 | 命令 | 结果 |
|---|---|---|
| 无 tag build | `go build ./...` | ok |
| 无 tag vet | `go vet ./...` | ok |
| 无 tag deps | `go list -deps ./cmd/lumen \| grep -c wails` | 0 |
| 无 tag test | `go test ./... -count=1` | 21 个测试包全 ok，0 失败 |
| wails build | `CGO_ENABLED=0 go build -tags wails ./cmd/lumen` | ok（30.5MB exe） |
| wails vet | `go vet -tags wails ./cmd/lumen/` | ok |
| wails test | `go test -tags wails ./... -count=1` | 21 个测试包全 ok，0 失败 |

无 tag 的 `go list -deps` 为 0：wails 只出现在 `ui_present_wails.go`
（`//go:build wails`），默认构建根本不编译它。go.mod 的变化最小：wails 一条
direct require + 四条 indirect（adrg/xdg、coder/websocket、go-ole、
mattn/go-colorable）。

## 3. 测试清单

- `TestTokenMasking`（既有）：Run 的令牌 404 掩蔽，行为未动，全绿。
- `TestHandlerAllowNoToken`（新增）：`Handler()` + AllowNoToken=true，httptest
  起服务、不带任何令牌——页面 / 资产 / 读 API 全 200，写 API（sync/run）不被
  令牌挡成 404；页面把 `__LUMEN_TOKEN__` 替换成空串（窗口里脚本拿空令牌，
  服务端不校验）。
- `TestHandlerWithTokenLocked`（新增）：AllowNoToken=false 的 `Handler()` 直用
  （没走 Run）——空令牌、错令牌全部 404（锁"空串不匹配空串"的安全网）。

## 4. DEFERRED-USER（真机手测项）

真窗口的视觉行为没法自动化，请在真机上过一遍（一键验证）：

```bash
cd lumen
go build -tags wails -o /tmp/lumen-wails.exe ./cmd/lumen && /tmp/lumen-wails.exe ui
```

- [ ] W1 桌面窗口弹出，标题 "lumen 控制台"，约 1000×720 居中，页面三卡
      （状态总览 / 团队仓库对账 / hook 采集）正常加载、刷新有数据。
- [ ] W2 托盘出现绿色 L 图标；左键点击显示主窗口；右键菜单「打开主窗口 /
      退出」都能用。
- [ ] W3 点窗口 X 关闭 = 进程退出（托盘图标消失）；`lumen watch` 若在跑，
      不受影响（另一进程）。
- [ ] W4 `--browser` 回到浏览器模式（Edge/Chrome --app 独立窗口，URL 带令牌）。
- [ ] W5 默认构建（无 tag）的 `lumen ui` 行为与改前一致（浏览器打开）。
- [ ] W6 `bash scripts/release.sh` 出的 win64 包：lumen.exe 双击 `ui` 开窗口；
      装 go-winres 的机器上 exe 文件图标是绿色 L。

**已自动化冒烟**（不是真窗口，但证明 tag 过的二进制能跑）：`-tags wails`
构建的 `lumen ui --browser` 在三件套隔离（USERPROFILE / HOME /
LUMEN_CONFIG_DIR 都指临时目录）+ `LUMEN_UI_NO_OPEN=1` 下：回环绑定 + 32 位
令牌 URL 打印 + SIGTERM 干净退出，全过。窗口模式（Wails 运行时 / WebView2
初始化 / 托盘）没有自动化路径，即 W1–W3。

## 5. 出入与疑虑

- **`go mod tidy` 必须带 tag**：wails 的 import 只在 `//go:build wails` 文件里，
  裸跑 `go mod tidy`（无 tag）会把 wails 从 go.mod 摘掉、带窗口的构建跟着坏。
  依赖变动后用 `GOFLAGS=-tags=wails go mod tidy`。日常门禁（vet/test）不跑
  tidy，不会静默坏；这条已写进 `ui_present_wails.go` 的头注释。
- `presentUI` 的签名比任务书多了个 `browser bool`（任务书 sketches
  `presentUI(ctx, opts)`）：`--browser` flag 定义在共享 flagset（cmd_ui.go），
  两形态天然都认识，值经参数传入——wails 版用它绕过窗口，浏览器版忽略。
- **beta.24 的一处 API 出入**：任务书提议的窗口选项 `Center: true` 在 beta.24
  的 `WebviewWindowOptions` 里不存在（源码核对过）——居中靠
  `InitialPosition` 的零值 `WindowCentered`（不给 X/Y 就是默认居中），正好是
  要的行为，无需设置。其余用法（SystemTray 的 SetIcon/SetTooltip/SetMenu/
  OnClick、AssetOptions.Handler、空 URL 默认 "/"、默认 quit-on-last-window-
  closed）全部对照 beta.24 源码逐一核实，与 magpie 的用法一致。
- 托盘图标直接用 192px PNG（Wails Windows 托盘收 PNG 字节并自缩）；go-winres
  的 exe 图标走 icon-512（winres.json 里另带了 per-monitor v2 DPI manifest，
  照 magpie 的 build/windows/winres.json 同款——GUI 应用在高分屏上不糊）。
  没有单独做 16/32px 的小尺寸托盘优化，真机看着糊再调。
- 单实例不做：连开两个 `lumen ui` 会有两个窗口/两个托盘图标。对账动作
  syncMu 是进程内的，两个进程并发对账与「watcher + 控制台并发对账」是同一
  类既有状态，不加锁。若真机觉得碍事，Wails 有 SingleInstance 选项可后补。
- 页面页脚的固定文案「只监听 127.0.0.1 · 每个请求校验本机令牌」在窗口模式
  下不准确（不经 TCP、无令牌）。两种形态共用同一份 console.html，为一句
  文案加占位符不值当——USAGE §10 已按形态写清，真机在意再改。
- Wails v3 是 beta（beta.24）：lumen 只用到 New/Run/Quit、一个窗口、一个
  托盘、AssetOptions.Handler 这一小块成熟面，与 magpie 同版本同用法；
  升级 Wails 时以 magpie 升级后的用法为准。
