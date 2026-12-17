# lumen 客户端自更新设计

- 日期：2026-12-17
- 状态：设计已确认，待审阅落地
- 参考实现：`magpie/internal/update/`、`magpie/internal/gui/update.go`、`magpie/internal/cli/update_cli.go`

---

## 1. 目标与范围

为 `lumen` 客户端（单二进制 `lumen.exe`，同时承担桌面壳 `lumen ui`、后台采集 `lumen watch` 与 CLI）提供可靠、可回滚、对国内网络与 Windows 杀软/WebView2 友好的自更新能力。

### 覆盖范围
- **更新源**：GitHub Releases（默认 `AI-lumina/lumen`），支持自定义镜像前缀与代理，直接兼容现有 `scripts/release.sh` 产出的发行包与 `.sha256` 校验文件。
- **桌面壳 GUI（`lumen ui`）**：默认自动检查并在后台静默下载新版本；顶栏提供可暂忽略的更新提示胶囊，`/local`「本机」页提供完整版本状态、更新说明、进度条与更新设置；一键「重启并更新」并同步重启后台 `watcher`；未点立即重启时在托盘退出时顺手完成本地替换。
- **CLI（`lumen update`）**：支持 `check`、原地更新并自动重启运行中的 `watcher`，以及 `auto` / `mirror` / `proxy` 子命令读写配置。
- **零新增外部依赖**：全部基于 Go 标准库与已有依赖 `golang.org/x/sys/windows` 实现。

### 明确非目标（YAGNI）
- 不覆盖服务端 `lumen-server` 的自更新（服务端继续沿用现有手工/脚本部署）。
- 不建设独立官网更新 Feed，不做多频道（stable / daily）。
- 不做 macOS `.app` bundle / LaunchServices / `codesign` 逻辑（保留跨平台编译通过的最小桩实现）。
- 不做 Windows UAC 提权替换脚本（`lumen install` 默认路径 `%LOCALAPPDATA%\Programs\lumen` 天然用户可写；目录不可写时直接引导手工下载）。
- 首期不强制 Ed25519 私钥签名（`Release.verify()` 预留可选验签扩展点）。

---

## 2. 模块划分与依赖方向

```
cmd/lumen/                 CLI 入口、main 启动前驱等待、cmd_update.go、ui 重启回调注入
  ├── internal/update      自更新核心引擎（无 UI/CLI 依赖，可完全独立单测）
  ├── internal/uiconsole   壳内后台 updater 协程、状态机与 /api/update/* 本机端点
  ├── internal/client      settings.json 扩展（UpdateSettings）
  └── internal/watcher     既有 Running / Stop / StateDir（重启时协同停旧 watcher）

web/src/                   仅 inShell 生效的顶栏更新胶囊 + 更新弹窗 + /local 版本与更新卡片
```

### 各模块职责边界
1. **`internal/update`**（新建叶子能力包）：
   - `version.go`：`Released(v)`（排除 `dev`、`dirty`、`git describe` 形态）、`Newer(a, b)`（严格 SemVer 2.0 比较，含预发布段）。
   - `release.go`：`Release` / `Asset` 结构、`Latest(ctx)`（GitHub API 优先，失败回退 `/releases/latest` 302 跳转）、`.sha256` / `SHA256SUMS` 解析、资产匹配与预留 `verify()`。
   - `download.go`：HTTP Range 断点续传、30s 无字节卡死超时（大文件不设总超时）、退避重试（二次起切 HTTP/1.1）、镜像前缀 → GitHub 直连 → GitHub API asset 路由回退、SHA-256 强制校验、进度与阶段回调（`WithProgress` / `WithStep`）、zip 安全提取 `lumen.exe`。
   - `network.go`：代理优先级解析（`WithProxy` > `settings.Update.Proxy` > 环境变量，支持 `"direct"`）、镜像前缀校验（`CheckMirror` / `CheckMirrorURL`）与 `MirrorError`、代理凭据脱敏。
   - `stage.go`：暂存目录选择（优先 `%LOCALAPPDATA%\lumen\cache\update\<exe哈希前12位>` 且探测同卷可 `Rename`，跨卷则落 exe 同目录隐藏文件夹 `.lumen-update\`）、过期暂存清理与 `.old` 清理。
   - `install_windows.go` / `install_other.go`：隐藏属性、挂起态试启动（`CREATE_SUSPENDED | CREATE_NO_WINDOW`）、杀软锁文件退避重试（`ERROR_SHARING_VIOLATION` / `ERROR_LOCK_VIOLATION`，最长 30s）、`InstallBinaryAside`（移位 `.old` + 原子换入 + 失败自动还原）。
   - `relaunch.go` + `predecessor_windows.go` / `predecessor_other.go`：`RelaunchBinary`（`startChecked` 报活校验 + 启动失败自动回滚 `putBack`）、`AwaitPredecessor`（写报活标记 + 等旧进程及所有 `msedgewebview2.exe` 子进程退出 + 单线程退出死锁兜底）。
   - `state.go`：`update-blocked.json`（记录被系统策略拦阻的版本）与 `update-dismissed.json`（记录顶栏 24 小时暂忽略时间）读写。
2. **`internal/client/settings.go`**（增量扩展）：
   - 新增 `Update *UpdateSettings` 字段及规范化访问方法，完全兼容旧版 `settings.json`。
3. **`internal/uiconsole/update.go`**（新增）：
   - 后台检查与自动下载协程、线程安全状态机、外部替换探测、`OnBeforeRestart` / `OnQuitForRestart` / `OnReadyTooltip` 钩子注入，以及 5 个 `/api/update/*` 本机端点。
4. **`cmd/lumen/`**：
   - `main.go`：入口最先执行 `update.AwaitPredecessor()` 并清理历史 `.old` / 过期暂存文件；注册 `update` 子命令。
   - `cmd_update.go`：实现 `lumen update [check|auto|mirror|proxy]` 与终端单行下载进度显示。
   - `cmd_ui.go` / `ui_present_wails.go` / `ui_present_browser.go`：向 `uiconsole.Opts` 注入重启与退出时顺手替换钩子；Wails 模式下在就绪时更新托盘 Tooltip。
5. **`web/src/`**：
   - `components/UpdateBanner.tsx`（或同层组件）：顶栏更新胶囊与更新详情/确认弹窗，挂载在 `TopNav.tsx`（仅 `inShell`）。
   - `pages/Local.tsx`：新增「版本与更新」卡片（置于状态总览之后），展示当前版本、检查/下载进度、更新说明与更新设置。

---

## 3. 更新源、GitHub Release 资产契约与校验

### 3.1 仓库与测试覆盖口
- 默认 GitHub 仓库：`AI-lumina/lumen`。
- 环境变量覆盖（便于本地端到端验收与自动化测试）：
  - `LUMEN_UPDATE_REPO`：覆盖 `<owner>/<repo>`；
  - `LUMEN_UPDATE_FEED`：直接指向自定义 JSON feed（用于本地 mock 服务测试，返回与 `Release` 一致的 JSON）。

### 3.2 最新版本发现（双通道兜底）
1. **主通道（GitHub Releases API）**：`GET https://api.github.com/repos/<repo>/releases/latest`，`Accept: application/vnd.github+json`，15s 超时。解析 `tag_name`、`body`（Release Notes）、`html_url` 以及 `assets[]`（`name`、`url`、`browser_download_url`、`size`）。跳过 `draft` / `prerelease`。
2. **兜底通道（Web 重定向）**：若 API 返回 403/429（未鉴权限流）或网络异常，发 `GET https://github.com/<repo>/releases/latest`（禁止自动跟随重定向），从 `Location` 头提取 `/releases/tag/<tag>`。兜底通道下 `Notes` 为空、`URL` 为标准 tag 页，文件列表直接由校验清单推导。

### 3.3 资产命名与校验清单（兼容 `scripts/release.sh`）
现有 `scripts/release.sh` 在 `dist/` 下产出：
- `lumen-<tag>-win64.zip`（内含 `lumen.exe`、`defaults.json`、`DEPLOY.md`）
- `lumen-<tag>.sha256`（`sha256sum` 格式：`<64位hex>  <filename>`）

更新器解析规则：
1. **校验清单查找顺序**：优先找 `lumen-<tag>.sha256`，其次找 `SHA256SUMS`（均按 `<hex>  <name>` 或 `<hex> *<name>` 解析，忽略非法路径）。找不到校验清单或目标资产无对应 SHA-256 时，**直接拒绝更新并返回明确错误**。
2. **客户端目标资产匹配（Windows `amd64`）**：
   - 优先匹配 `lumen-<tag>-win64.zip`（与 `release.sh` 零改造衔接）；
   - 其次兼容裸二进制 `lumen-windows-amd64.exe`；
   - 其它架构按 `lumen-<tag>-<os>-<arch>.zip` / `lumen-<os>-<arch>` 规则匹配。
3. **发版契约**：发布新版时只需把 `scripts/release.sh` 产出的 `dist/lumen-<tag>-win64.zip` 与 `dist/lumen-<tag>.sha256` 上传到对应 tag 的 GitHub Release 即可。

### 3.4 下载路由、续传与安全边界
- **下载路由顺序**（按失败自动降级）：
  1. 若配置了镜像前缀（`--mirror` 或 `settings.update.mirror`，且本次未指定 `direct`）：`<mirror>/<browser_download_url>`；
  2. GitHub 直连 `browser_download_url`；
  3. GitHub API 路由 `asset.url`（带 `Accept: application/octet-stream`，绝不走镜像）。
- **卡死与续传**：
  - 下载 HTTP client 不设总超时（防止慢网中途被切断），改用读取级 `stallAfter = 30s` 计时器（每次读到字节即重置，超时立即取消本轮作为网络错误重试）；
  - 网络中断或 429/500/502/503/504 时按 `2s → 4s → 8s → 16s → 30s` 退避重试，第 2 次起强制切 HTTP/1.1 并携带 `Range: bytes=<已下载字节>-` 续传；
  - 收到 `416` 或 `Content-Range` 起始偏移不匹配时自动清零重下；
  - 下载完成后对**完整文件**计算 SHA-256 并与清单逐字比对，不匹配立即删除暂存文件并报错（若走镜像触发，返回 `*MirrorError` 提示可改直连重试）。
- **zip 安全提取**：
  - 仅提取 zip 中路径基名为 `lumen.exe`（Windows）的单个常规文件；
  - 拒绝包含 `..` 的异常条目，解压流通过 `io.LimitReader` 限制最大 `256 MiB`；
  - 绝不解压或覆盖同目录的 `defaults.json` 或其它文件。

---

## 4. Windows 安全替换、回滚与双进程重启

### 4.1 隐藏暂存目录
- 先探测 `filepath.Dir(exe)` 是否可写（创建并删除探测临时文件）。不可写时立即标记为 `available`（`stuck: "not-writable"`），不尝试提权替换。
- 可写时优先选用 `%LOCALAPPDATA%\lumen\cache\update\<sha256(lower(clean(exe)))前12hex>\`，并通过实际空文件 `os.Rename` 探测该目录与 exe 目录是否在同一卷；同卷则使用缓存目录（不在桌面/安装目录留可见 `.new` 文件），跨卷则回退到 exe 同目录的 `.lumen-update\` 并设置 Windows `FILE_ATTRIBUTE_HIDDEN`。

### 4.2 试启动、杀软退避与原子换入
1. **挂起态试启动（`tryStart`）**：对暂存的 `lumen.exe.new` 以 `CREATE_SUSPENDED | CREATE_NO_WINDOW` 启动并立即 `Kill + Wait`，不执行任何用户代码但可触发 Windows 策略检查。
   - 按 `(path, size, mtime)` 进程内记忆一次通过记录，避免用户反复点击重启时多次触发杀软重扫；
   - 若返回 `ERROR_ACCESS_DISABLED_BY_POLICY (1260)` 或 `4550..4599`（Smart App Control / WDAC / AppLocker），删除暂存文件，返回 `*BlockedError` 并落盘 `update-blocked.json`；
   - 若返回 `ERROR_SHARING_VIOLATION (32)` / `ERROR_LOCK_VIOLATION (33)`，走杀软占用退避等待。
2. **杀软锁文件退避**：`100ms → 200ms → 400ms → 800ms → 1.5s`，此后重复 `1.5s` 直到累计 `30s`（覆盖杀软刚扫描完大文件尚未释放句柄的窗口）。
3. **移位换入与回滚（`InstallBinaryAside`）**：
   - 先尽力删除历史 `lumen.exe.old` / `lumen.exe.old-*`；
   - 若运行中的 `lumen.exe` 只读，先清除只读属性；
   - 将当前 `lumen.exe` 重命名为 `lumen.exe.old`（已被其他旧进程占用时顺延 `.old-2`、`.old-3`）；
   - 将暂存新 exe 重命名为 `lumen.exe`（同样受杀软占用退避保护）；
   - 若移入失败，立即把 `old` 移回 `lumen.exe`；原始程序保持可用。

### 4.3 桌面壳双进程重启时序（`lumen ui` + `lumen watch`）
```
用户点击「立即重启更新」
  │
  ├─ 1. 记录 watcherWasRunning := watcher.Running()
  │     若为真 → 调用 watcher.Stop(20s) 优雅停掉旧后台采集
  │
  ├─ 2. 若磁盘 exe 尚未被外部替换：
  │     old, err := update.InstallBinaryAside(staged, exe)
  │     失败 → 若 watcherWasRunning 则重新 ensureWatcher()，返回可读错误
  │
  ├─ 3. 带报活机制拉起新 UI（startChecked）：
  │     启动新 lumen.exe ui --detach-child（或保留 --browser）
  │     注入 LUMEN_REPLACES=<旧PID>、LUMEN_STARTED=<随机临时文件>
  │     │
  │     ├─ 新进程 main() 最开头执行 update.AwaitPredecessor()：
  │     │    (a) 立刻往 LUMEN_STARTED 写入自身 PID（报活）
  │     │    (b) 等待旧 PID 退出（最长 60s；若检测到旧进程仅剩 1 线程卡在 ExitProcess > 1s，终止它）
  │     │    (c) 等待旧 PID 进程树下所有 msedgewebview2.exe 退出（最长 30s，防 WebView2 profile 锁死）
  │     │    (d) 清理 .old 文件与过期暂存文件 → 正常进入 cmdUi → ensureWatcher() 拉起新版 watcher
  │     │
  │     └─ 旧 UI 等待报活（最长 20s）：
  │          ├─ 收到报活 → HTTP 返回 200 {"ok":true} → 延迟 150ms 后关停本机服务并 app.Quit()
  │          └─ 秒退或超时 → 杀掉新进程 → putBack(exe, old) 还原旧版
  │                         → 写 update-blocked.json → 若 watcherWasRunning 则拉回旧 watcher
  │                         → HTTP 返回 500 可读错误（旧 UI 继续可用）
```

### 4.4 退出时顺手替换与 CLI 联动
- **托盘退出时顺手替换**：当桌面壳处于 `ready` 且尚未被外部替换时，用户通过托盘「退出」或 Ctrl+C 关闭进程，在退出收尾阶段调用一次 `InstallBinaryAside`（仅替换、不重拉窗口）；失败只写日志，绝不阻塞退出。下次启动即运行新版。
- **CLI `lumen update` 联动**：
  - CLI 完成 `InstallBinaryAside` 后，若 `watcher.Running()` 为真，自动调用 `watcher.Stop(20s)` 并用刚换入的新 `exe` 拉起 `watch --quiet --detach-child`；
  - 若 `lumen install` 的固定目标 `%LOCALAPPDATA%\Programs\lumen\lumen.exe` 存在且与当前运行的 `exe` 路径不同，终端额外输出提醒；
  - 若桌面壳当时也在跑，壳通过 `update.Replaced(exe, startedFileInfo)` 定期感知磁盘 exe 变化，自动切为 `ready`（标记 `replacedExternally: true`），用户在壳里点击「重启更新」时跳过再次替换，直接走「停 watcher → `startChecked` 拉新 UI → 退出旧 UI」。

---

## 5. 桌面壳状态机、API、前端交互与 CLI

### 5.1 状态机（`internal/uiconsole/update.go`）
| 状态 | 含义 | 前端主操作 |
| --- | --- | --- |
| `idle` | 尚未检查（例如自动检查关闭） | 检查更新 |
| `checking` | 正在查询 GitHub Releases | 禁用按钮，显示检查中 |
| `latest` | 当前已是最新版 | 检查更新 |
| `found` | 发现新版本（自动下载关闭时停在此态，带文件 `size`） | 下载更新 |
| `downloading` | 下载/重试/校验/解包中（带 `done`/`total`/`speed`/`step`） | 显示进度条与阶段 |
| `ready` | 已下载就绪或已被外部 CLI 替换 | 立即重启更新 |
| `available` | 发现新版本但不可自动替换（`stuck: "source" \| "not-writable"`） | 打开 GitHub 发布页 |
| `blocked` | 新版本被系统策略阻止启动（带 `blocked` 详情） | 打开 GitHub 发布页 / 重试 |
| `error` | 检查或下载失败（带 `error`、`retry`、`network`、`mirror`） | 重试 / 改直连 GitHub 重试 |

后台节拍：
- 壳启动后延迟 `5s` 首次检查（当 `autoCheck` 为开）；之后每分钟评估是否到达 `everyMinutes`（默认 `360`，可选 `30 / 60 / 360 / 1440`）；
- 自动下载开启且当前为 `found` 时自动开始下载；自动下载开启且上次下载失败（`error` + `retry`）满 `30m` 后自动重试一次；
- `update-blocked.json` 中记录的同版本不会被后台时钟重复下载，但用户手动点击「检查更新 / 重试」会再试一次；
- `GET /api/update` 同时检查 `update.Replaced(exe, selfInfo)`，外部 CLI 替换后无需等下一轮时钟即可感知。

### 5.2 本机 HTTP 端点（全部受现有 `guard` 保护，未登录也可访问）
所有新增路径统一登记进 `uiconsole.LocalAPIPaths()`，由 `internal/api/shell_routes_test.go` 守护绝不与服务端路由撞名：

- **`GET /api/update`**
  返回 JSON：
  ```json
  {
    "state": "ready",
    "current": "v0.2.0",
    "commit": "a1b2c3d",
    "latest": "v0.3.0",
    "notes": "## 更新内容...",
    "url": "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0",
    "size": 28311552,
    "done": 28311552,
    "total": 28311552,
    "step": "verify",
    "speed": 4194304,
    "stuck": "",
    "stuckDir": "",
    "error": "",
    "retry": false,
    "network": false,
    "mirror": "",
    "quiet": false,
    "restarting": false,
    "replacedExternally": false,
    "blocked": null,
    "checkedAt": 1765950000000,
    "settings": {
      "autoCheck": true,
      "autoDownload": true,
      "everyMinutes": 360,
      "mirror": "",
      "proxy": ""
    }
  }
  ```
- **`POST /api/update/check`**
  请求体可选：`{"download": false, "direct": false}`。触发一次异步检查/下载（若正在下载中则幂等返回当前状态；`direct: true` 本次忽略配置的镜像前缀直连 GitHub）。
- **`POST /api/update/restart`**
  无请求体。仅在 `ready` 态允许；执行 §4.3 的双进程重启流程。成功后返回 `200 {"ok": true}` 并在 150ms 后退出旧进程；失败返回 `500 {"error": "...", "message": "..."}`（若触发回滚会在 `message` 中明确告知已保留旧版本）。
- **`POST /api/update/dismiss`**
  将顶部更新胶囊暂忽略 24 小时（写 `update-dismissed.json`），返回 `200 {"ok": true}`。
- **`POST /api/update/settings`**
  校验并保存更新设置（`autoCheck`、`autoDownload`、`everyMinutes`、`mirror`、`proxy`）到 `settings.json`：
  - `everyMinutes` 仅允许 `30 / 60 / 360 / 1440`；
  - `mirror` 非空时必须为 `https://` 合法 URL；
  - `proxy` 非空时必须为 `"direct"` 或合法 `http/https/socks5/socks5h` URL；
  - 返回更新后的状态快照。

### 5.3 前端交互（仅 `inShell` 渲染）
- **顶栏更新胶囊（`TopNav.tsx` + `UpdateBanner.tsx`）**：
  - 仅 `inShell` 时挂载 `useQuery(["local", "update"])`，平时 `60s` 轮询，`checking / downloading / restarting` 态自动切换 `1s` 轮询；
  - 状态为 `ready` / `found` / `available`（且 `!quiet`）或 `downloading` 时，在顶栏右侧主题按钮左侧展示紧凑胶囊；
  - 点击胶囊打开更新弹窗：展示版本号对比（`v0.2.0 → v0.3.0`）、Release Notes、GitHub 发布页外链、下载进度条（如有）、主操作按钮（「立即重启更新」/「下载更新」/「打开下载页」）与「24 小时内不再提示」按钮；
  - 点击「立即重启更新」后进入重启遮罩提示「正在重启到 vX.Y.Z，请稍候…」（禁用重复点击）。
- **「本机」页「版本与更新」卡片（`Local.tsx`）**：
  - 展示当前版本与 commit、上次检查时间、当前状态徽标、操作按钮（检查更新 / 下载更新 / 立即重启更新 / 重试 / 镜像失败时显示「改直连 GitHub 重试」）；
  - 下载中展示百分比进度条、阶段中文文案（正在下载 / 连接中断，等待重试 / 正在校验 SHA-256 / 正在解包）与实时速率（MB/s）；
  - 可展开查看 Release Notes；
  - 下方提供可折叠的「更新设置」表单（自动检查、自动下载、检查周期、GitHub 镜像前缀、更新代理），保存后立即触发校验反馈。
- **系统托盘**：`ui_present_wails.go` 接收 `OnUpdateReady` 回调，新版本就绪时更新托盘 Tooltip 为 `lumen（新版本 <version> 已就绪）`。

### 5.4 CLI 命令（`cmd/lumen/cmd_update.go`）
```
lumen update [check] [--mirror <prefix|off>] [--proxy <url|direct>]
lumen update auto [on|off] [download|notify] [30m|1h|6h|24h]
lumen update mirror [<prefix>|off]
lumen update proxy [<url>|direct|off]
```
- `lumen update check`：输出当前版本与最新版本对比、发布页链接，不下载不替换。
- `lumen update`：
  - 若当前版本非正式版（`!update.Released(version.Version)`），打印提示并退出，不覆盖源码构建；
  - TTY 下单行刷新下载进度（百分比、已下载/总大小、速率、阶段），非 TTY 仅打印阶段变化行；
  - 替换完成后若 `watcher` 在跑，自动重启 `watcher` 到新版本；若同时存在桌面端，给出重启提示。
- `lumen update auto / mirror / proxy`：不带参数打印当前配置，带参数校验后写入 `settings.json`（与桌面壳共用同一份配置）。

---

## 6. 设置持久化与安全边界

### 6.1 `settings.json` 扩展（`internal/client/settings.go`）
```go
type UpdateSettings struct {
	AutoCheck    *bool  `json:"autoCheck,omitempty"`    // nil/true = 开启自动检查
	AutoDownload *bool  `json:"autoDownload,omitempty"` // nil/true = 发现后自动下载
	EveryMinutes int    `json:"everyMinutes,omitempty"` // 0 = 默认 360（6h）
	Mirror       string `json:"mirror,omitempty"`       // 可选 https:// 镜像前缀
	Proxy        string `json:"proxy,omitempty"`        // 可选代理地址或 "direct"
}
```
辅助方法：`UpdateAutoCheck() bool`、`UpdateAutoDownload() bool`、`UpdateEveryMinutes() int`（非法值归一为 360）。

### 6.2 本机运行态文件（落在 `watcher.StateDir()`）
- `update-blocked.json`：`{"version":"0.3.0","error":"...","policy":true,"at":"..."}`；当当前运行版本赶上或超过记录版本时自动删除。
- `update-dismissed.json`：`{"version":"0.3.0","at":"..."}`；仅当记录版本与当前待提示版本一致且距 `at` 不足 24 小时时，`quiet=true`（发布更新版本时立即恢复胶囊提示）。

### 6.3 错误与安全不变量
- 代理优先级：`WithProxy`（CLI `--proxy`）> `settings.Update.Proxy` > 环境变量（`HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY`）。所有面向用户的错误文案必须先剥离代理 URL 中的用户名/密码。
- 元数据（GitHub Releases API / 302 跳转 / `.sha256` 清单）不信任镜像内容，最终文件必须经过完整的 SHA-256 校验；任何校验失败立即清理暂存文件。
- 所有写入 `settings.json`、`update-blocked.json`、`update-dismissed.json` 均走临时文件 + `os.Rename` 原子写。

---

## 7. 测试与验收计划

1. **`internal/update` 单元测试**：
   - `Released()` 与 `Newer()`：覆盖标准版本、预发布版本（`v0.2.0-beta.2 < v0.2.0-beta.10 < v0.2.0`）、`dev`、`v0.2.0-3-gabc`、`-dirty`；
   - `Latest()`：`httptest.Server` 覆盖 GitHub API 正常返回、API 403/429 回退 302 跳转、`lumen-<tag>.sha256` 与 `SHA256SUMS` 解析、缺失校验和拒装；
   - `download()`：HTTP Range 断点续传、416 清零重下、卡死超时（`stallAfter` 注入短值）触发重试、镜像失败回退直连 GitHub、SHA-256 篡改拒绝；
   - zip 提取：正常提取 `lumen.exe`（忽略 `defaults.json`）、缺 exe 报错、路径穿越拒绝、超大小上限拒绝；
   - Windows 替换与重启：同卷/跨卷暂存路径选择、`InstallBinaryAside` 正常换入与移入失败自动回滚、`.old` / `.old-2` 清理、假子进程报活成功与超时自动 `putBack` 回滚、`update-blocked.json` / `update-dismissed.json` 生命周期。
2. **`internal/uiconsole` 单元测试**：
   - 状态机流转（`checking → downloading → ready`、`found` 仅通知、开发版 `available/source`、只读目录 `available/not-writable`、镜像错误 + `direct` 重试、外部替换 `Replaced` 探测、`dismiss` 24h 静默）；
   - `/api/update/settings` 非法周期/镜像/代理校验与合法保存；
   - 未登录状态下 `/api/update*` 仍可正常访问（不受登录代理拦截）；
   - 重启流程测试（验证调用顺序：`StopWatcher` → 替换 → 拉新进程 → 退出；以及拉新失败时回滚与重新拉起 watcher）。
3. **路由守护与构建验证**：
   - `internal/api/shell_routes_test.go` 全绿（确认新增 `/api/update*` 不遮盖任何服务端路由）；
   - `go vet ./...`、`go vet -tags wails ./cmd/lumen`、`go test ./... -count=1` 全绿；
   - `web`：`bun run build && bun run test` 全绿（含更新卡片与胶囊组件单测）。
4. **端到端真机冒烟**：
   - 本地起 mock Release HTTP 服务，通过 `LUMEN_UPDATE_FEED` 驱动打包好的客户端完成「检测新版 → 后台下载校验 → 点击重启更新 → 新版窗口与新版 watcher 均正常拉起」全链路验证。
