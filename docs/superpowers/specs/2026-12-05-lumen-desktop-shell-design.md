# lumen 桌面壳设计：登录与全部业务在壳内完成

**日期**：2026-12-05　**状态**：已实施（验收见 `notes/2026-12-05-desktop-shell-acceptance.md`）
**依据**：用户指令（「登录和登录后的所有业务处理都通过 Wails 桌面壳交互，不走服务端 web」）；方向文档 P9（网页端永远完整，客户端是同一份界面的壳）、P10（守护进程无界面）、§6.12（一个二进制三个入口）、O10（桌面壳）。
**取代**：`2026-12-04-lumen-ui-console-design.md` §1 的「不做：代理服务端网页」与 §3/§4 的「令牌只在 URL/头里、窗口模式不经 TCP」。其余部分（本机端点与 CLI 同链、注入式 Opts、测试口径）继续有效。实施中定下的实现级修订见第 10 章。

## 1. 一页结论

- **`lumen ui` 就是完整的 lumen 客户端**：登录、会话、项目、看板、任务、共享、设备、管理，全部在桌面窗口里完成，用户不需要打开服务器网页。服务端网页照旧完整（P9），只是不再是日常入口。
- **双击 exe 直接进壳**（`-tags wails` 构建）：无参数启动不再走终端里的设备码引导，而是开桌面窗口；由资源管理器双击启动时自动转成无控制台的分离启动，窗口旁边不挂空终端。
- **同一份 React 界面**：`web/` 的构建产物抽成两端共用的嵌入包（`internal/webdist`），服务端与客户端各嵌一份；客户端在本机直接出页面，不向服务器取前端，也不依赖服务器上装的是哪个版本的前端。
- **本机代理代替跨域**：界面里的 `/api/…` 由壳转发到服务器，并带上本机的登录凭据。图片、附件下载这类「导航型」请求因此天然可用，React 的请求层不改地址。
- **壳里登录 = 本机登录**：首次使用在壳里填服务器地址 + 用户名 + 密码，等价于 `lumen login`（token 进 keyring、地址进 `server.json`），并**自动拉起后台采集**；「退出」等价于 `lumen logout`（先停 watcher 再清凭据）。
- **原控制台变成「本机」页**：状态总览、团队仓库对账、hook 采集三块搬进 React 界面，端点与 CLI 仍是同一条实现链。
- **两种构建形态同一套界面**：默认构建在浏览器（Edge/Chrome `--app` 独立窗口）里出，`-tags wails` 在桌面窗口 + 托盘里出。前端没构建进二进制时回退到原来的精简控制台并说明原因，不出白屏。

## 2. 请求怎么走

```
浏览器 / WebView2 ──http──▶ lumen ui（回环 HTTP）
  /  /assets/*  /图标        → 嵌入的 React 构建产物（公开，不校验；带页面 CSP）
  /?token=…                 → 校验令牌 → 种 Cookie → 302 到干净的 /
  /expired                  → 「界面会话已失效」落点页（不校验）
  /api/…（先查本机端点表）   → /api/status /api/hooks* /api/sync* /api/open-team-web
  /api/shell（GET）          → 壳信息：服务器地址、默认地址、是否登录、watcher 是否在跑
  /api/shell/login（POST）   → {host?, username, password} → 服务器换 token → 存本机
  /api/shell/logout（POST）  → = lumen logout（先停 watcher，再清凭据）
  /api/auth/password/login   → 壳内登录的别名（界面在非壳形态下也发这里）
  /api/auth/logout           → 壳内注销的别名
  其余 /api/…                → 代理：带上 Bearer 转给服务器，Cookie 双向剥掉
```

- 本机端点表是**精确路径**匹配，命中即本机处理，其余才代理。**服务端路由与本机端点不许撞名**：`uiconsole.LocalAPIPaths()` 是「本机处理、不代理」的完整清单，`internal/api` 里的守护测试拿 chi 的路由表对照它；有意遮盖的只有登录 / 注销两个别名，单列在 `uiconsole.ShadowedServerPaths()`，守护测试对它们另行核对（必须真的是服务端路由，否则表该删行）。
- 未登录（没有服务器地址或 token）时被代理的接口回 `401 not_logged_in`，React 的请求层按既有口径跳登录页。壳分不清「服务器的端点」与「谁也不知道的路径」，所以**不在本机表里的接口不带凭据是 401 而不是 404**；登录之后由服务器回它自己的 404。
- 界面会话失效（壳重启过、标签页是上一次留下的）：接口一律是壳的掩蔽 404（纯文本）。界面的请求层在壳形态下认出「非 JSON 的 404」就整页跳到 `/expired`，说清楚该重新打开，而不是满屏「加载失败」。
- **为什么代理而不是让界面直连服务器**：直连要服务端开 CORS、请求层自己带 token、图片与下载链接逐个拼 token；代理把这些一次性解决，服务端零改动。

## 3. 登录模型

| 场景 | 行为 |
|---|---|
| 本机已登录（`lumen login` 过） | 壳打开即是登录态，`/api/me` 经代理返回用户 |
| 首次使用 | 登录页多一个「服务器地址」输入框，提交到 `/api/shell/login` |
| 预填顺序 | 本次启动内上次用过的 → 这台设备当前配置的（`data-lumen-host`）→ 默认配置文件 `defaults.json`（设备配置目录优先，其次 exe 旁边） |
| 快捷方式 / 分发指定服务器 | `lumen.exe --host <服务器>`（无参数）或环境变量 `LUMEN_UI_DEFAULT_HOST` 覆盖默认值 |
| 省略服务器地址 | 沿用当前配置的地址；没有就用 `defaults.json` 的值 |
| 换服务器 | 先退出再登录；服务器地址随登录一起保存 |
| 点「退出」 | 按钮变红进入确认态（说明后果），再点一下走 `lumen logout`：**先停 watcher**（状态目录 `watch.stop`，最多 20s），再吊销服务端会话、清本机凭据与采集指纹；停不下来时 409 并就地提示，登录态不动 |

登录态只有一份：界面的登录态就是这台设备的登录态，不另设「界面会话」。登录地址在**本次启动内**记得（退出后马上再登录不用重填）；跨启动不另加持久记忆——`lumen logout` 把 `server.json` 的地址置空是既有语义（保证配合 `LUMEN_TOKEN` 时退出后不会「又登录了」），没有为壳改它。

## 4. 安全模型

壳的 `/api/…` 现在能**以用户身份调用服务器**，本机端点能**写用户的 agent 配置**（hook 条目、团队仓库对账），比原控制台敏感得多，所以：

- **只绑回环**（不变）；每次启动生成 **128-bit 随机令牌**与**随机主机名** `lumen-<随机>.localhost`。
- **入口 URL 带一次令牌**：`http://lumen-<随机>.localhost:<端口>/?token=…` → 校验通过后种 `lumen_ui` Cookie（`HttpOnly; SameSite=Strict; Path=/`，host-only，会话级）→ 302 到不带查询串的 `/`。之后页面、图片、下载、接口全靠 Cookie；JS 读不到令牌，令牌不进页面地址。
- **Host 校验**：请求的 Host 必须恰好是本次的主机名，否则 404——挡 DNS 重绑定，也挡「扫 127.0.0.1 端口」。
- **为什么要随机主机名**：Cookie 不按端口隔离。绑在 `127.0.0.1` 上时，本机任何端口上的网页都能读到这枚 Cookie，而且 `127.0.0.1:A` 与 `127.0.0.1:B` 算同站，`SameSite` 挡不住它带着 Cookie 发请求。`*.localhost` 子域各自成站，别人既读不到也设不了，更猜不到主机名。Chromium（WebView2 / Edge / Chrome）自己把 `*.localhost` 解析到回环，不依赖系统 DNS。
- **Origin 校验**：写操作（非 GET/HEAD/OPTIONS）带了 `Origin` 就必须是本机界面自己的来源，否则 404——Cookie 已是 `SameSite=Strict`，这是第二道。
- **校验失败一律 404**（不给探测 oracle，不变）。`X-Lumen-Token` 头仍然认（给脚本与测试）；接口地址里的 `?token=` 不算凭据。
- **令牌不落盘**：原来把带令牌的 URL 写进 `<stateDir>/ui/url.txt`，没有人读，现在删掉。
- **代理不转发 Cookie、不回传 Set-Cookie**：本机界面永远只有 Cookie 一种凭据，服务器那边只认 Bearer；请求侧的 `Origin` / `Referer` / `X-Lumen-Token` 也不外传（Referer 里带着本次的随机主机名与端口）。
- **页面 CSP**：壳出的页面与静态资源带 `script-src 'self'; object-src 'none'; frame-ancestors 'none'; …`——壳的 origin 权限更大，页面侧多一道防线：没有内联脚本、没有事件属性，将来哪处渲染被注入，脚本也执行不了。前端本来就没有原始 HTML 渲染（react-markdown 默认安全渲染），构建产物只有一个外链模块脚本，所以这条策略零改动可用。图片放行外部地址是与服务端网页保持同一口径。只加在壳出的响应上，代理来的原样。
- 页面与静态资源不校验令牌：它们本来就是在服务器上公开的东西，不含秘密。
- 所有响应都带 `nosniff` 与 `Referrer-Policy: no-referrer`（随机主机名不经 Referer 外泄）。

窗口形态由此从「不经 TCP」改成与浏览器形态同一条回环 HTTP：WebView2 的自定义协议在流式响应、下载、Range 上各有各的边界，完整的 Web 应用不值得替它们逐个踩坑；回环 + 随机主机名 + Cookie 的安全模型两种形态共用一份代码、一套测试。

## 5. 代理

- `net/http/httputil.ReverseProxy`（标准库），`FlushInterval = -1`：边收边转，会话详情这种几十 MB 的响应不在壳里攒。
- 请求：补 `Authorization: Bearer <本机 token>`，去掉 `Cookie`；其余头原样（含 `Accept-Encoding`，服务器的 gzip 原样转给 WebView 解）。
- 响应：状态码与头原样（含 `Content-Encoding` / `Content-Length`），去掉 `Set-Cookie` 与逐跳头。
- 服务器连不上 → `502 server_unreachable`（JSON）；服务器回 401 → 原样 401（界面跳登录）。
- 不设整体超时（大响应），只设拨号 / TLS / 响应头超时；连接走系统代理设置，与 `lumen` 其余请求一致。

## 6. 界面改动（React）

- `shell.ts`：壳在出 `index.html` 时往 `<html>` 写 `data-lumen-shell="1" data-lumen-host="…"`（host 经 HTML 转义）；服务端网页没有这两个属性 → 一切照旧。
- **登录页**：壳形态下多「服务器地址」一栏，提交到 `/api/shell/login`；错误用壳附的人话（`message`）说——「用户名或密码错误」「连不上服务器 <地址>：…」「服务器地址不对…」；页脚显示「桌面客户端」而不是每次启动随机的本机主机名。
- **顶栏**：壳形态下多「本机」入口；「退出」是两步确认按钮，走 `/api/shell/logout`（先停 watcher，再清凭据；停止期间显示进度，失败就地显示原因）。
- **本机页**（`/local`）：状态总览 / 团队仓库对账 / hook 采集，逐项对应原 `console.js` 的逻辑；非壳形态打开时说明「只在桌面客户端里可用」。
- **请求层**：壳形态下，门卫掩蔽的接口 404 带 `X-Lumen-Shell-Session: expired` 标记头 → 整页跳 `/expired`（只认这个头；上游服务端自己的纯文本 404 表示缺接口 / 版本不一致，按普通错误提示，见 §10 第 8 条）。服务器网页上没有这个标记，行为不变。

## 7. 与旧设计相比变了什么

| 旧 | 新 | 为什么 |
|---|---|---|
| 窗口模式经 Wails 资产管线直达 Handler，不经 TCP、不校验令牌 | 两种形态都走回环 HTTP + Cookie | 完整 Web 应用需要下载 / 流式 / Range；代理让本机端点变敏感，令牌校验不能省 |
| 令牌在 URL 与 `X-Lumen-Token` 头里 | 入口 URL 用一次令牌换 HttpOnly Cookie | 静态资源与导航型请求带不了自定义头 |
| 监听在 `127.0.0.1` | 随机 `lumen-*.localhost` 主机名 + Host 校验 | Cookie 不按端口隔离 |
| 前端只嵌在服务端 | `internal/webdist` 两端共用 | P9：同一份界面 |
| 控制台不碰服务端 | 代理 + 壳内登录 | 用户指令 |
| 无参数（双击）= 终端里的设备码引导 | 桌面窗口构建：无参数 = 开壳 | 登录已在壳里，终端引导多余 |
| `Handler()` / `AllowNoToken` / `URLFile` | 删除 | 没有第二个入口了 |

## 8. 测试与验收

- **安全模型**（`internal/uiconsole`）：无令牌 / 错令牌 / 错 Host / 跨站 Origin → 404；入口 URL 换 Cookie 后 302，Cookie 是 HttpOnly + SameSite=Strict + host-only；页面带壳标记与 CSP；`..` 不回退；前端未构建时回退精简控制台。
- **代理**（契约）：带上 Bearer、不带 Cookie / Origin / Referer / 本机令牌头；响应的 `Set-Cookie` 被剥；401 原样；连不上 → 502；**300KB 分多块的响应经代理逐字节一致**，gzip 原样转发（性能优化刚踩过「小样本测不出截断」的坑）。
- **登录 / 注销**：地址归一化；省略地址时沿用当前配置、再用外部 `defaults.json` 的默认值；凭据错误 / 坏地址 / 连不上三种错误口径；登录响应不回显 token；注销先停 watcher（注入的 `StopWatcher`）再清凭据，停止失败时 409 且一步不碰。
- **路由守护**（`internal/api`）：`LocalAPIPaths` 与服务端路由不相交（别名除外）；别名必须真的是服务端路由。人为加一条撞名路由即红。
- **冒烟** `scripts/ui-console-smoke.sh`（真实进程）：隔离的 lumen-server + 真实客户端。第一层用 curl 走完整条流程（入口换 Cookie → 壳内登录 → **登录自动拉起真实 watcher** → 代理 → 本机端点 → 注销（先停采集）→ 重启换令牌）；`UI_WINDOW=1` 再起 wails 构建的真实桌面窗口、`UI_BROWSER=1` 用无头 Edge/Chrome 开默认构建，两者由 `scripts/ui-window-e2e.ts` 经 CDP 把界面走一遍（登录 → 错误口径 → 会话列表 → 详情 → 本机页 → 退出），每步留截图。**壳内登录走的是真实链路，会往系统凭据库写一条**（条目名带测试端口，碰不到成员自己的条目；注销删除，退出钩子兜底删）。
- **窗口调试口**：`LUMEN_UI_DEBUG_PORT=<端口>` 让 WebView2 在回环开 Chromium 远程调试口。Wails 的纯 Go 加载器会清空 `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS`，那条路走不通，所以给了这个只认一个参数的开关；开着它等于把界面交给本机能连到该端口的进程，生产不设。

## 9. 审阅要点（可否决）

1. 服务端网页**保留**，只是不再是日常入口（P9 不动）。若要彻底关掉服务端网页，是另一个决定。
2. 壳里「退出」= `lumen logout`（**先停 watcher**，再清凭据与采集指纹）。若希望「只退出界面、采集继续」，需要另设界面会话，与「登录态只有一份」冲突。
3. 窗口形态不再「不经 TCP」，改为回环 HTTP + 随机主机名 + Cookie。
4. 默认构建（浏览器形态）同样出完整界面；前端没构建进二进制时回退精简控制台。
5. 桌面窗口构建的**无参数入口 = 开壳**（原来是终端里的设备码引导）；双击启动时自动转无控制台的分离启动。
6. 壳出的页面带严格 CSP（脚本只许同源外链文件）。

## 10. 实施中定下的修订（2026-12-05）

写代码时才看清的事，记在这里免得日后改回去：

1. **双击入口**（`ui_present_wails.go` `runNoArgs`）：控制台里只有本进程一个（`GetConsoleProcessList ≤ 1`，含「没有控制台」）就判定为双击 / 由 GUI 启动 → `cmdUi --detach`；否则带控制台附着运行。分离启动的子进程参数按解析后的值重拼（无参数入口的命令行里根本没有 `ui` 子命令，照搬 `os.Args` 会变成 `lumen.exe --detach-child` → 未知命令）；`--host` 经环境变量 `LUMEN_UI_DEFAULT_HOST` 传给子进程。默认构建的无参数入口不变（仍是终端引导）。
2. **壳标记必须写进 `<html>` 开标签里面**：第一版把它拼在标签后面（`<html lang="zh-CN"> data-lumen-shell=…`），界面读不到；`TestInjectShell` / `TestServesEmbeddedUI` 锁定形状。
3. **`LocalAPIPaths` 含两个别名**：守护测试第一次跑就抓到「别名由壳在本机接住却不在清单里」的自相矛盾。
4. **确认按钮不依赖 `window.confirm`**：WebView2 里不保证有原生对话框，而且就地变红的按钮比弹窗更清楚是哪一个按钮（`components/ConfirmButton.tsx`，4 秒不动自动还原）。
5. **`ApiError` 多一个人话字段**：壳的本机端点在 `error` 码之外附 `message`（`{"error":…,"message":…}`），界面优先显示它。
6. **冒烟脚本的几条硬教训**（详见 AGENTS.md Gotchas）：先构建前端再编译客户端（占位页的二进制走回退控制台，`/login` 就是 404）；Git Bash 会把 `cmdkey /list` 的 `/list` 当路径改写；驱动真实窗口的脚本必须同步收掉进程树、不能放进退出钩子，并带看门狗；无头浏览器要用真实的家目录（假 `USERPROFILE` 会让 Windows 建出带 `Everyone:(DENY)` 的 INetCache）。
7. **主题的时序（2026-12-07，发行包验收时抓到）**：深色 / 亮色切换的持久化是壳的本机端点 `GET|POST /api/ui-theme`（写设备 `settings.json`——壳每次启动换 origin，localStorage 记不住），页面侧的写回是「发完不管」的 POST。两条规矩，都是为了让用户刚点的选择不被旧值打回：`loadTheme` 只要标签页内（sessionStorage）已有定论就不再问壳——持久化的值可能落后一步；真要问（新会话的第一次）就记修订号，响应回来时用户若已切过则不覆盖。**壳出页面时按 `settings.json` 给 `<html>` 预挂 `class="light"`**（`injectShell`），亮色用户启动第一帧就是对的配色，不会先画深色再翻亮色；`loadTheme` 以 `<html>` 上已生效的类为准。GUI 冒烟里读持久化值必须轮询（POST 与随后的 GET 是两条连接，服务端不保证先后），并用 `Page.addScriptToEvaluateOnNewDocument` 断言重载后 `DOMContentLoaded` 那一刻 `.light` 已在。
8. **掩蔽 404 必须带会话标记（2026-12-08，真实用户环境抓到）**：壳的门卫把「Host 不对 / 凭据没了」的接口请求掩蔽成 404，而服务端（chi）对未知路由的默认应答也是**纯文本 404**——两者形状一样，前端原来「纯文本 404 = 壳重启过」的判定会把**服务端版本旧、缺接口**（如旧服务端没有 `/api/projects`、`/api/agents`）误判成「界面会话已失效」，用户重开窗口也没用。现在门卫的掩蔽 404 在接口请求上带 `X-Lumen-Shell-Session: expired` 头，前端只认这个头跳 `/expired`；上游 404 按普通错误抛出，并附「服务器没有这个接口：客户端与服务端版本可能不一致」的人话提示。契约由 `TestGuardMasks`（掩蔽带标记）、`TestProxyContract`（上游 404 不带标记）与 `web/test/api.test.ts`（前端只认标记）三处锁定。
9. **注销先停 watcher；打开客户端/登录自动拉起；默认地址外置（2026-12-08，用户指令）**：watcher 与界面同名（`lumen.exe`），不能按进程名只杀它——控制通道改为状态目录里的 `watch.stop`（watcher 起 200ms 看门狗；`watcher.Stop(20s)` 写文件并轮询单例锁端口）。`lumen logout` 与壳内「退出」都先停采集再清凭据；壳通过注入的 `Opts.StopWatcher` 调用，停止失败才回 409。**打开客户端（cmd 层 `ensureWatcher`）与壳内登录成功后都会在「已登录且未运行」时后台拉起 watcher**（`watch --quiet --detach-child`；不走 `watch --detach`，后者按 `os.Args` 拼参数会拼错），失败只记日志不影响登录/界面。默认服务器地址从二进制里抽到可编辑的 `defaults.json`：查找顺序 `LUMEN_DEFAULT_HOST` → 设备配置目录 → exe 旁边；本地包装本机地址、服务器包装团队地址，`lumen install` 把 exe 旁的那份拷到安装目录（目标已存在不覆盖）。登录页的服务器输入框默认值就取它。
