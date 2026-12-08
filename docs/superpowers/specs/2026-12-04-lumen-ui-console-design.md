# lumen ui：本机图形控制台设计

**日期**：2026-12-04　**状态**：已被取代大半（2026-12-05）

> **2026-12-05 注记**：用户指令「登录和登录后的所有业务处理都通过 Wails 桌面壳交互，不走服务端 web」之后，`lumen ui` 升级成完整的桌面客户端，设计与验收见 `2026-12-05-lumen-desktop-shell-design.md` 与 `notes/2026-12-05-desktop-shell-acceptance.md`。本文里**继续有效**的：本机端点与 CLI 同链、注入式 Opts、三区块的交互口径（已原样移植成 React 的「本机」页）、T2–T5 测试。**已失效**的：§1 的「不做：代理服务端网页」、§3/§4 的「令牌在 URL 与 `X-Lumen-Token` 头里」「窗口模式不经 TCP」（现为回环 HTTP + 随机主机名 + HttpOnly Cookie）、监听在 `127.0.0.1` 固定地址、`OpenBrowser` / `Handler()` / `AllowNoToken` / `URLFile`。包内的精简控制台（`console.html` / `console.js`）现在是「前端没构建进二进制」时的回退页。
**依据**：用户指令（「客户端 lumen.exe 加上 GUI，提高常用功能的产品体验，比如团队仓库对账」）；方向文档 §6.12（一个二进制三个入口、P10 守护进程无界面、O10 桌面壳阶段三再定）
**定位**：`lumen ui` 是**本机控制台**——一个只绑 127.0.0.1 的本地网页控制台 + 自动打开系统浏览器。它不是方向文档 §6.12 说的「桌面壳」（Wails 等，O10 仍留阶段三），而是其前置形态：先给设备侧的常用功能一个图形入口，桌面壳（打包决定）随时可以替换它。

## 1. 一页结论

- 新命令 **`lumen ui`**：起一个只绑 `127.0.0.1` 的本地 HTTP 控制台（随机空闲端口），自动打开系统浏览器；Ctrl+C 退出。**零新依赖**：页面是包内 embed 的单文件 HTML（原生 JS + fetch），服务是 Go 标准库。
- **功能面**（设备侧常用操作，网页端做不到的那些）：状态总览（登录态 / 采集运行 / 对账配置 / hook 安装概况）、**团队仓库对账**（配置仓库地址、立即对账、逐条目结果、关闭并卸载）、**hook 采集**（逐工具安装/卸载按钮）、团队网页直达链接。
- **安全**：只绑回环；启动生成 128-bit 随机令牌，打开的 URL 自带 `?token=`，所有 API 请求校验令牌（防本机其它进程与浏览器跨源探测）；令牌缺失一律 404。
- **与 watcher 的关系**：watcher（`lumen watch`/`install` 的服务）保持无界面。控制台与 watcher 共享 state.db/settings（SQLite WAL + busy_timeout 足够）；「立即对账」直接跑一轮 Reconciler——与 watcher 的对账循环并发安全（短事务 + busy_timeout）。
- **不做**（明确出栈）：代理服务端网页（团队网页另开浏览器即可，P9）；lumen 自己的对话输入框（方向文档明确不做）；写会话类有状态数据（P11）；桌面壳打包（O10）。

## 2. 交互与页面

单页应用（无路由），顶部三个卡片 + 一个工具条：

| 区块 | 内容 | 动作 |
|---|---|---|
| **状态总览** | 登录（用户名 + 服务器地址 / 未登录提示）、采集（watcher 运行中/未运行，经单例锁端口探测）、对账（仓库地址 + 最近一轮逐条目结果）、hook（已装 n 个工具） | 「打开团队网页」（server.json 的 host，新标签） |
| **团队仓库对账** | 仓库地址 + 分支输入、最近一轮结果（新增/更新/移除/失败/阻止明细） | **立即对账**、保存配置并启动 60s 循环提示（配置写 settings.json，循环由 watcher 跑）、**关闭并卸载**（卸掉全部 `git/` 条目 + 清配置） |
| **hook 采集** | 25 工具逐行：工具名、检测状态、安装状态（含 needs_secret/conflict 明细） | 每行 **安装 / 卸载** 按钮（走 hookcap.Install/Remove，与 CLI 同一实现）；批量「安装全部已检测」 |

配置变更（sync on/off、hooks install/remove）与 CLI 完全同一条实现链（`client.SaveSettings`、`hookcap.Install/Remove`、`reconcile.Reconciler`），控制台只是这些能力的一张图形表皮——不新增写入口（约束 7）。

## 3. 技术形态

- **新包 `internal/uiconsole`**：
  - `Console{Opts}` + `Run(ctx) (url string, err error)`：随机空闲端口绑定 `127.0.0.1`、生成令牌、`http.Serve`；`/`与`/assets/app.js`带令牌校验后出页面；JSON API 全在 `/api/` 前缀下且逐一校验令牌（查询参数 `?token=` 或 `X-Lumen-Token` 头），失败一律 404（不给探测 oracle）。
  - Opts 注入：UserHome、LookupEnv、StateDir、Settings 读写、Ledger（可 nil）、Reconciler 工厂、Hooks 安装器依赖（LumenPath 等）、OpenBrowser 函数、Now。
  - 页面资产：`console.html` + `console.js`（`//go:embed`），原生 JS，深色风格与 lumen 网页一致；无构建步骤。
- **`cmd/lumen/cmd_ui.go`**：`lumen ui [--addr 127.0.0.1:0] [--no-open]`——组装 Opts（复用 cmd_hooks/cmd_watch 的既有构造方式）、`OpenBrowser`（Windows `rundll32 url.dll,FileProtocolHandler`、darwin `open`、其它 `xdg-open`；失败只打印 URL）、`LUMEN_UI_ADDR`/`LUMEN_UI_NO_OPEN` 环境变量（冒烟与测试覆盖）。main.go 命令表与用法文本。
- **对账接线**：控制台的「立即对账」与「保存配置」复用 cmd_watch 的 Reconciler 构造（settings.sync → reconcile.Reconciler）；若构造器在 cmd 层不可复用就抽到 `internal/reconcile`（FromSettings），**不复制逻辑**。

## 4. 安全

- 只绑回环 + 随机令牌（见 §1）；令牌在启动日志里也打印一份（用户复制 URL 用）。
- 控制台能改的（hooks 配置、settings、对账）都是设备主人已能用 CLI 做的事——GUI 不新增权力，只降低门槛；因此**不要求重复登录**（本机已经持有 keyring 凭据）。
- 页面无第三方资源、无外链脚本；团队网页链接是唯一的出站 URL。

## 5. 测试与验收

- T1 令牌：无令牌/错令牌 → 404；正确令牌 → 200（页面与每个 API）。
- T2 状态 JSON 形状锁定（login/watch/sync/hooks 四组字段）。
- T3 对账动作：临时目录 + 本地 bare origin → POST run → Result 落盘且 junction 落地（复用 sync 冒烟的断言思路）。
- T4 hooks 动作：install/remove 经临时家目录黄金断言（与 install_test 同款）。
- T5 settings 写入：sync on/off 表单 → settings.json 断言。
- A1 全链冒烟 `scripts/ui-console-smoke.sh`：隔离三件套 + 起控制台（固定地址 + NO_OPEN）→ 带令牌 curl 走 状态/对账 run/hooks install/status → 断言落盘 → 末行 ok。
- A2 浏览器实测：真实打开控制台页面截图（走查三区块与按钮）。

## 6. 文档

USAGE.md 加「本机控制台（lumen ui）」一节；AGENTS.md 技术栈分层加 `internal/uiconsole`、命令表加 `lumen ui`；方向文档 §6.12 的 `lumen ui` 条目注记「以本地网页控制台形态落地（2026-12-04），桌面壳仍留阶段三」。
