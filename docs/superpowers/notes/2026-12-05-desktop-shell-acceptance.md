# 桌面壳（`lumen ui` = 完整客户端）验收记录

2026-12-05。任务：用户指令「登录和登录后的所有业务处理都通过 Wails 桌面壳交互，不走服务端 web」。设计与实施修订见 `specs/2026-12-05-lumen-desktop-shell-design.md`。分支 `collab-stage2`，**未提交**。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `gofmt -l .` | 空 |
| `go vet ./...`、`go vet -tags wails ./cmd/lumen`、`GOOS=linux go vet ./cmd/lumen ./cmd/lumen-server` | 全过 |
| `go test ./... -count=1`（占位页状态 = 提交态） | 21 个含测试包全绿 |
| 带真实前端产物重跑 `internal/uiconsole` / `internal/api` / `internal/webdist` | 全绿（`TestServesEmbeddedUI` 走完整路径：壳标记、host 转义、前端路由回退、资源长缓存、CSP） |
| web `tsc --noEmit` + `vite build` | 过 |
| 双形态构建（默认 / `-tags wails`） | 过 |
| `scripts/ui-console-smoke.sh`（第一层：真实服务端 + 真实客户端，curl 走完整条流程） | ok——门卫掩蔽 / Host 校验 / 入口换 Cookie / 页面壳标记 / 壳内登录（token 真的进了系统凭据库）/ 代理（`/api/me`、会话列表）/ 本机端点（状态、对账装与卸、hook 装与卸）/ watcher 在跑时注销被拒 / 注销后 401、凭据清干净 / 重启换令牌与主机名 |
| 同上 `UI_WINDOW=1`（第二层：wails 构建的真实桌面窗口，WebView2 146，经 CDP 驱动界面） | ok——登录页（壳标记、服务器地址栏、页脚）/ 密码错误口径 / 壳内登录（`/api/me` 200、Cookie 是 HttpOnly）/ 会话详情 / 本机页（三块、已登录用户、hook 列表 ≥ 20 行）/ 两步确认退出 / 退出后 401 且登录页预填 / 页面无未捕获异常 |
| 同上 `UI_BROWSER=1`（第三层：默认构建 + 无头 Edge，同一份 e2e） | ok（同上 7 步） |
| 回归冒烟 | `collab-c1`、`hook-capture`、`sync`、`mcp`、`share-s1` 全 ok（`share-s1` 原先依赖「本机没有别的 watcher」，现已自带单例锁端口隔离） |
| 无参数入口实测 | (a) 新控制台里独占启动 → 自动转无控制台的分离启动，只剩一个 `lumen-wails.exe ui --detach-child` + 窗口；(b) `lumen-wails.exe --host http://127.0.0.1:3989` → 窗口里 `/api/shell` 的 `defaultHost` 正是它（经 `LUMEN_UI_DEFAULT_HOST` 传给分离出去的子进程） |

界面 e2e 的七张截图（登录页 / 密码错误 / 会话列表 / 详情 / 本机页 / 退出确认态 / 退出后）在冒烟工作目录的 `shots/window` 与 `shots/attach` 下，逐张人工复核过；`USAGE.md` §10 收录了登录页与本机页两张。

## 2. 测试抓到的真问题

| 问题 | 怎么发现的 | 修法 |
|---|---|---|
| 壳标记被写在 `<html lang="zh-CN">` 标签**之后**（`<html …> data-lumen-shell=…`），界面读不到 | `TestInjectShell` 第一跑就红 | 属性写进开标签里面；形状由测试锁定 |
| `LocalAPIPaths` 自称「本机处理的全部路径」却不含有意遮盖的两个别名 | 路由守护测试（`internal/api/shell_routes_test.go`）第一跑就红 | 清单含别名；别名单列 `ShadowedServerPaths()` 并另行核对 |
| 分离启动的子进程照搬父进程命令行：无参数入口下变成 `lumen.exe --detach-child`（未知命令） | 写双击入口时读代码发现，随后实测确认 | 子进程参数按解析后的值重拼；`--host` 经环境变量传递 |
| 代理响应上壳的页面 CSP 会不会误加 / `Referrer-Policy` 的归属 | 加 CSP 时 `TestProxyContract` 的断言先写错再改正 | CSP 只加在壳出的页面与静态资源上；nosniff / no-referrer 两条基础头所有响应都带 |

冒烟脚本自己踩的坑（都已固化进脚本与 AGENTS.md Gotchas）：`cmdkey /list` 被 Git Bash 改写参数；先编译客户端后构建前端导致嵌入占位页；收进程树放进了进程退出钩子；无头浏览器用假 `USERPROFILE` 建出删不掉的 INetCache；两层 e2e 的先后把壳提前收掉。

## 3. 显式裁决（可否决）

1. **桌面窗口构建的无参数入口 = 开壳**（原来是终端里的设备码引导）。默认构建的无参数入口不变。
2. **「双击启动」的判定**：控制台里只有本进程一个（`GetConsoleProcessList ≤ 1`），没有控制台也算——所以在 Git Bash / MSYS 里敲 `lumen`（无参数）会直接分离启动、终端立刻回来。从 cmd / PowerShell / Windows Terminal 里敲则附着运行（Ctrl+C 退出）。
3. **壳里「退出」= `lumen logout`**：先停后台采集（`watch.stop`），再清本机凭据与采集指纹。没有做「只退出界面、采集继续」——那需要另设界面会话，与「登录态只有一份」冲突。2026-12-08 起由「运行中拒绝（409）」改为「自动停采集」。
4. **登录地址只在本次启动内记忆**（`sessionStorage`）；跨启动的预填顺序是 当前配置 → `defaults.json` 的默认地址（2026-12-08 起从二进制里抽成外部文件，本地包指本机、服务器包指团队地址）。没有为壳去改 `ClearAuth` 把 `server.json` 地址置空的既有语义（它保证配合 `LUMEN_TOKEN` 时退出后不会「又登录了」）。
5. **壳出的页面带严格 CSP**（`script-src 'self'`、`object-src 'none'`、`frame-ancestors 'none'`…）。图片放行外部地址，与服务器网页同口径。前端因此**不许引入内联脚本、事件属性或原始 HTML 渲染**。
6. **调试口 `LUMEN_UI_DEBUG_PORT`**：只认这一个环境变量、只生成 `--remote-debugging-port=<端口>`；生产不设。
7. **冒烟会往真实的系统凭据库写一条**（`lumen:http://127.0.0.1:<测试端口>`）：壳内登录本来就是这条链，不真写就测不到；条目名带测试端口碰不到成员自己的，注销删除、退出钩子兜底删，并在收尾断言凭据库里没有残留。
8. **被代理的接口不带凭据是 401 而不是 404**（壳分不清「服务器的端点」与「谁也不知道的路径」）；门卫本身的失败（错 Host / 错令牌 / 跨站 Origin）仍是 404。
9. **`share-s1-smoke.sh` 自带单例锁端口隔离**（默认 49872）：成员机器上常驻真实 watcher 后，这个脚本原先的隐含前置条件不再成立。

## 4. 已知上限

- **每次启动换主机名 = 换 origin**：WebView2 / 浏览器会为每个随机主机名各留一份缓存与存储，受各家的磁盘上限自动淘汰，没有主动清理。前端不用 localStorage，所以没有跨启动丢偏好的问题；**别在壳里引入依赖 localStorage 持久化的功能**。
- **退出要先停后台采集**，而 watcher 没有控制通道；Windows 上 `taskkill /IM lumen.exe /F` 会连界面进程一起结束（同名）。要「一键停采集」得先给 watcher 一个控制通道，未做。
- **发行包的 `lumen.exe` 仍是控制台子系统**：资源管理器双击时会先开一个终端，进程发现自己是被双击启动的之后立刻转成分离启动再退出，所以终端一闪。完全不闪要么给快捷方式加 `ui --detach`，要么改 GUI 子系统 + AttachConsole（会影响全部 CLI 子命令的输入输出，没做）。
- **多个界面实例可以并存**（各自随机的端口与主机名），没有单实例；它们共享同一个 WebView2 用户数据目录，所以浏览器参数必须一致——开着 `LUMEN_UI_DEBUG_PORT` 再起一个不带的会建不出环境。
- **前端没构建进二进制时**（全新克隆直接 `go build`）壳回退到包内的精简控制台，那一页没有登录能力，会提示去跑 `lumen login`；发行包不会出现这种情况（`release.sh` 先构建前端）。
- `*.localhost` 由 Chromium（WebView2 / Edge / Chrome）自己解析到回环；Firefox 对 `*.localhost` 的处理未验证——非 Windows 平台的浏览器形态以 Chromium 系为准（未验证）。
- 自动化没有覆盖：真实大会话（渐进渲染）在壳里的滚动 / 搜索 / 图片、附件下载与剪贴板、DPI / 多显示器。

## 5. 与审阅要点（spec §9）的对照

| 要点 | 落实 |
|---|---|
| 服务端网页保留，只是不再是日常入口 | 未改服务端任何业务代码；`internal/api` 只动了嵌入来源与新增一条守护测试 |
| 退出 = `lumen logout`，watcher 在跑则拒绝 | 落实；拒绝原因就地显示在顶栏 |
| 窗口形态改走回环 HTTP + 随机主机名 + Cookie | 落实；两种形态同一份代码、同一套测试 |
| 默认构建同样出完整界面；未构建时回退 | 落实；第三层冒烟跑的就是默认构建 |
| 双击 = 开壳 + 自动分离 | 落实并实测两条路径 |
| 页面严格 CSP | 落实；两层界面 e2e 在 CSP 下通过 |

## 6. 桌面 GUI 全业务走查（2026-12-06 追加）

应「客户端使用桌面 GUI 测试所有业务流程和功能」：`scripts/ui-gui-full-smoke.sh` + `scripts/ui-gui-full-e2e.ts` 驱动**真实的 Wails 桌面窗口**（CDP），在隔离的服务端 + 后台采集 + 本地团队仓库环境里把业务功能按使用顺序走了一遍，16 步全绿，每步截图（`shots/gui/`）：

登录（壳标记 / 地址栏 / 失败口径 / 壳内登录）→ 会话列表（筛选、团队切换）→ 会话详情 → 新建项目 → 项目配置（关联仓库 / 添加成员）→ 看板列「+」快建任务 → 任务抽屉（评论 / 附件上传）→ 任务详情（状态流转 / 简报渲染含任务标记）→ 共享库（开启分享 → 设备 60s 打包 → 草稿 → 发布 → 共享库出现 @Admin v1 → 设备页）→ 本机页（四格状态 / 对账装 teamskill + junction 文件断言 / hook 装 Cursor + hooks.json 断言 / 卸载回滚 / 关闭并卸载）→ 管理（GUI 建用户 / ACL 矩阵勾选授权）→ 注销（watcher 在跑 409 就地显示 → 停采集 → 退出成功 → 401）→ **成员二次登录**（看到被授权的会话 / 项目，无管理入口）→ 退出 → 全程无未捕获异常。

这轮走查抓到并修掉三个真产品 bug：

1. **协作写接口偶发 500 internal**：deferred 事务「先读后升级」在并发写时立即回 `SQLITE_BUSY`（绕过 busy_timeout）。修：`db.Open` 的 DSN 加 `_txlock=immediate`；回归测试 `TestWriteTransactionsWaitInsteadOfBusy`（去掉修复即红）。`writeCollabErr` 的 500 兜底现在会记日志（原来只回三个字，无法排障——这次就是靠它定位的）。
2. **wails 构建的 hook 条目自己认不出**：`hookCmdMarker` 只认 `lumen / lumen.exe`，桌面窗口构建的二进制是 `lumen-wails.exe`——装出的条目状态永远「未安装」、卸载删不掉。修：标记接受 `-后缀` 变体，测试表加了三个用例。
3. **会话详情头部仓库名压到相邻格**（既有问题，服务器网页同样存在）：`truncate` 落在行内 span 上不生效；改块级 + 栅格项 `min-w-0`。

脚本自身的坑沉淀在根 AGENTS.md Gotchas「GUI 全业务 e2e 的坑」（PowerShell `-f` 的 `\t`、cygpath -m 正斜杠 vs WMI 命令行、React 表单 requestSubmit、DataTransfer 造附件、夹具命名别与对账撞）。

## 7. DEFERRED-USER（真机手测清单）

自动化能证明的到上面为止；下面是用户环境里的验证，不是代码缺口。

- **A1 资源管理器真实双击 `lumen.exe`**：窗口出现；终端一闪即关；任务管理器里只剩一个 `lumen.exe ui --detach-child`。
- **A2 托盘**：图标在；左键显示主窗口；右键菜单「打开主窗口 / 退出」都能用。
- **A3 对真实服务器登录一次**：登录页预填 `defaults.json` 的默认地址（本地包本机 / 服务器包团队地址）→ 会话 / 项目 / 任务 / 共享 / 设备 / 管理逐页走查 →「本机」页四格状态正确。
- **A4 「打开团队网页」按钮在桌面窗口里的行为**：应当用系统浏览器打开服务器网页（自动化没有覆盖 `window.open` 在 WebView2 里的落点）。
- **A5 退出**：后台采集在跑时点两下「退出」应**先停采集再退出**（按钮旁显示进度）；停不下来才显示原因。退出后登录页预填刚用过的地址 → 重新登录成功。
- **A6 `lumen ui --browser`**：Edge `--app` 独立窗口（无地址栏）里的完整界面。
- **A7 关窗口**：进程与 WebView2 子进程全部退出，随机端口释放。
- **A8 DPI / 缩放**：150% 缩放、多显示器下登录页与本机页布局。
- **A9 `notes/ui-wails-acceptance.md` 的 W1–W6** 里仍适用的项。
- **A10 真实大会话**在壳里的详情页：滚动、Ctrl+F、图片。
