# 会话同步到本地 Codex：验收记录

**日期**：2026-12-10　　**分支**：`session-pull`（基于 `collab-stage2` 的 `62ae88e`）
**设计**：`specs/2026-12-10-session-pull-design.md`　　**计划**：`plans/2026-12-10-session-pull.md`
**结论**：全链路冒烟 **12/12 通过**（含真实 Codex 的端到端与「再次采集」）；全量门禁绿（`gofmt` / `go vet` / 23 包测试 / web `bun test` + `tsc` + build）；界面在真实桌面壳里点过。验收过程中纠正的文档错误见 §4，范围外的发现见 §5，留给真机的事项见 §6。

**环境**：Windows 10.0.26300；Codex 0.174.0-alpha.17（桌面版自带的 `codex.exe`；合入时又用升级后的 0.176.0-alpha.10.1 重跑过，见 §9）；模型端点是脚本起的本机假服务（录下请求、答 500），不带任何真实密钥。

## 1. 自动化

隔离口径：`USERPROFILE` / `HOME` / `LUMEN_CONFIG_DIR` / `LOCALAPPDATA` / `APPDATA` / `CODEX_HOME` 全在 `%TEMP%\lumen-session-pull\smoke` 里（脚本开头 `rm -rf` 后重建，每轮都是干净状态）；服务端 `127.0.0.1:3997`、隔离数据目录；不读真实的 `~/.codex`，不碰成员自己的 lumen / codex 进程。唯一落到系统里的是**登录凭据**（`lumen login` 写系统凭据库，条目名带测试端口），脚本注销删除、退出钩子兜底；每轮跑完核对条目数为 0。

| # | 断言 | 怎么验的 |
|---|---|---|
| 1 | 服务端起来，admin 预置 | 网页 token 是 64 位十六进制 |
| 2 | admin 建 author / outsider / reader，三个都能登录网页 | |
| 3 | author 用**真实的** `lumen login`（设备码）登录，`lumen upload` 一条 Codex 会话，分享给 reader，随后注销 | 会话取 testdata 的 `codex-crud.jsonl`，改 id / cwd / 时间，首条用户消息换成已知文本 |
| 4 | 没被分享的成员同步不了，也没有落盘文件 | 输出含「会话不存在或无权查看」；rollout 计数为 0 |
| 5 | 落盘文件正确 | 首行 `session_meta` 恰好 7 个字段、`originator=lumen`、`cwd` 是选定的目录；内容里有已知文本和同步标记；搜不到 `turn_context` / `base_instructions` / `token_count`；`task_started` 与 `task_complete` 成对；每个 `function_call` 都有同 `call_id` 的 `function_call_output` |
| 6 | 幂等 / 目录校验 / 目录建议 / 账本 | 同版本再同步输出「已经同步过」且文件数不变；不存在的目录被拦且不写文件；不带 `--cwd` 时目录建议恰好一个、直接用；账本在状态目录的 `pull-ledger.json` 里，恰好 1 条、会话行 id / 线程 id 对得上 |
| 7 | **同步出来的会话被本机采集当成自己的会话上传** | 不设 `CODEX_HOME` 时同步的文件本来就落在采集看的 `~/.codex/sessions`；这里 `CODEX_HOME` 是隔离开的，所以把同一份文件原样放进去，跑一轮真实的 `lumen watch --once`，查服务端 |
| 8–12 | 真实 Codex 认这份文件 | 见下 |

第 8–12 项（`scripts/session-pull-codex-e2e.mjs`）：会话里的 provider 写的是同步者 `config.toml` 的值，脚本把**这一个** provider 指到本机假端点，然后驱动 Codex 的 app-server（stdio 上的 JSON-RPC）：会话列表里有它 → 读得出轮次 → `thread/resume` → 发一条跟进消息，假端点收到的模型输入里是完整同步历史 + 跟进消息，`model` 是本机配置写的那个；最后用 CLI 的 `codex exec resume <id>` 再走一遍。

最后一轮（提交树上的代码，从干净状态起）的输出：

```text
PASS 服务端起来了（http://127.0.0.1:3997，admin 预置）
PASS admin 建了 author / outsider / reader，三个都能登录网页
PASS author 上传并分享了一条 Codex 会话（行 id 5abdd5302833981a970acb980d2e78e5），随后注销
PASS 没被分享的成员同步不了（权限不扩大）
PASS 落盘文件：session_meta 7 个字段、内容完整、带同步标记、没有原作者的运行配置
PASS 幂等 / 目录校验 / 目录建议 / 账本（线程 84717cfd-bfac-4f51-a08d-7f2c9be7239f）
PASS 采集把同步出来的会话传了上去（reader 名下，7 条消息：user×2 tool-call×4 agent×1；不含思考过程和同步标记）
PASS thread/list 里有这条会话（provider openai；预览："LUMEN-PULL-SMOKE 帮我把 crud 的接口过一遍"）
PASS thread/turns/list 读出 2 个轮次
PASS thread/resume（工作目录：C:\Users\jige\AppData\Local\Temp\lumen-session-pull\smoke\repo）
PASS 模型输入：15 项，同步历史 1/1 段都在，最后一条是跟进消息；model=gpt-5-codex（取自本机配置）
PASS 模型输入：16 项，同步历史 1/1 段都在，最后一条是跟进消息；model=gpt-5-codex（取自本机配置）
ok
```

另外带 trace 日志重跑过一次 resume：Codex 自己的解析器报告 `Resumed rollout with 40 items … parse errors: 0`。

每轮跑完的收尾核对：只剩成员自己开着的进程（2 个 `codex.exe`、1 个 `lumen.exe`）；系统凭据库里测试条目 0 个；3997 端口无监听；没有残留的假端点 / app-server 进程。

## 2. 全量回归

| 检查 | 结果 |
|---|---|
| `gofmt -l cmd internal` | 无输出 |
| `go build ./...` / `go vet ./...` | 通过，无输出 |
| `go test ./... -count=1` | 23 个包 `ok`，无 `FAIL`（基线 22 个 + 新增的 `internal/pull`） |
| `bun test test`（`web/`） | 4 pass / 0 fail，41 个 `expect`（基线 2 个 + 新增 2 个） |
| `bunx tsc --noEmit` | 无输出 |
| `bunx vite build` | `✓ built in 3.90s`（产物 `internal/webdist/dist/index.html` 按惯例不提交） |

提交之后又把提交树用 `git archive` 导进一个空目录（不带任何构建产物，相当于别人克隆下来）跑了一遍 Go：`gofmt` / `build` / `vet` 干净，23 个包 `ok`。

新增的测试：`codex/build_test.go` 10 个；`internal/pull` 17 个（`TestCodexErrorCodes` 10 个子测试、`TestValidateDir` 7 个）；`internal/uiconsole` 2 个（路由守卫测试 `TestShellLocalPathsDoNotShadowServerRoutes` 经 `LocalAPIPaths()` 自动覆盖 `/api/pull` 与 `/api/pull/preview`）；`internal/client` 2 个；`cmd/lumen` 3 个（`TestParsePullArgs` 8 个子测试）；`web/test/pull.test.ts` 2 个。

## 3. 界面走查

在隔离环境里起真实的壳（`lumen ui --no-open`，同一套隔离变量 + `CODEX_HOME`），用应用内浏览器打开并截图确认：

- 详情页头部出现「同步到本地」（悬停提示「把这条会话写进本机的 Codex，接着聊」）。打开的是 reader 自己的 Codex 会话，「分享」和「同步到本地」一起靠右。
- 点开对话框：默认选中「会话原目录」；因为 CLI 已经同步过同一行会话，显示「这条会话你已经同步过，再同步不会生成新会话。」
- 点同步 → 结果视图给出 `codex resume 1cea601e-907d-4c82-ab76-38880de5e5a0`，与 CLI 那次是同一个线程 id（账本在 CLI 与壳之间共用）。
- 「其他目录」填 `C:\no\such\dir` → 红字「目录不存在：C:\no\such\dir」，留在对话框里。
- 顺带观察到：壳启动时拉起了隔离的采集，它把测试会话当作 reader 自己的会话传了上去——第 3 条里打开的就是这条。

## 4. 实现与验收中纠正的问题

| 问题 | 修法 |
|---|---|
| `lumen pull <会话id> --cwd <目录>` 直接打印用法：标准库 `flag` 遇到第一个位置参数就停 | 不用 `flag`，手写 `parsePullArgs`（`--cwd X`、`--cwd=X`、`-h`、未知选项、多余的位置参数），8 个子测试钉住 |
| 设了 `$CODEX_HOME` 时文件仍写进 `~/.codex` | `pull.DefaultDeps` 先读 `CODEX_HOME`，再退到 agent 目录表、家目录；`TestDefaultDepsCodexHome` |
| 目录建议只认 `~` 开头的会话原目录；原作者家目录之外的是绝对路径，永远建议不出来 | 两种形态都处理；`TestPreviewAbsoluteCwd` |
| 壳端点遇到非 `pull.Error` 的错误只回纯文本，前端拿不到错误码 | 统一 `writeErrDetail`，码为 `internal` |
| 端到端脚本里 `thread/list` 一直是空的 | 原因不在会话文件：Codex 的会话列表只显示 provider 在**当前配置**里的会话，而脚本配置的 provider 与会话里的不一致。脚本改成读会话里的 provider、顶替那一个；这条沉淀为设计 D6 的依据 |
| **设计文档 §9 写错**：「同步标记会成为再次采集后的一条助手消息」 | 给冒烟加了「再次采集」一项后实测：标记和思考过程都不会回到平台（两者只写了界面事件，正向解析器只读 `response_item`；`TestBuildRoundTrip` 本来就断言的是这个行为）。改文档与冒烟断言，代码行为不变 |

## 5. 范围外的发现（没有改）

- **`lumen sync <url> --ref <分支>` 不认 `--ref`**（既有问题，在 `62ae88e` 上就有）：`cmd_sync.go` 里「解析两遍」的循环不起作用——`flag` 每次都停在第一个位置参数，后一遍还把前一遍解析出的值覆盖成缺省的 `main`。隔离环境里用最终二进制实测，`--ref dev` 写在地址后面和前面都一样，输出都是「已写入配置：仓库 …（分支 main）」，也就是分支参数被静默忽略、始终按 `main` 对账。与本次功能无关，没有动；单独修的时候可以把 `syncOn` 的参数解析换成 `parsePullArgs` 那种手写方式。

## 6. 已知限制

- 设了 `$CODEX_HOME` 的机器：同步写进 `$CODEX_HOME/sessions`（Codex 读得到），但本机采集不读 `CODEX_HOME`，这条会话**不会**被再次上传。没设时两边都是 `~/.codex`，正常上传（§1 第 7 项验证的就是这种）。
- 图片不同步；思考过程只留在本机界面；工具调用显示为 `server=lumen` 的 MCP 工具卡。
- 不增量：平台上的会话有更新，再同步会生成另一条新会话；同步出来的会话与原会话在平台上是两条记录。
- 用户消息里的空白在采集时就折叠了，同步无法还原（既有行为）。

## 7. 留给真机（DEFERRED-USER）

1. **Codex 桌面应用窗口**里的实际走查：会话列表里点开、用真实模型续聊。本次验证用的是同一个 `codex.exe`，走的是 app-server 协议和 `codex exec resume`，没有驱动桌面界面。
2. 第二台机器（A、B 的路径不同）。
3. Claude Code / ZCode 会话详情页不出入口：由渲染条件 `inShell && d.source === "codex"` 保证，没有逐个点开看。

## 8. 对照验收清单（设计 §13）

| 清单 | 结果 | 依据 |
|---|---|---|
| 桌面壳里打开一条自己的 Codex 会话，出现「同步到本地」；Claude Code 会话和服务器网页上不出现 | 通过（Codex 一侧实测；另两侧由渲染条件保证） | §3；`inShell && d.source === "codex"` |
| 不选目录直接同步：建议里有同仓库目录时默认选中它，同步成功 | 通过（会话原目录默认选中、同步成功；同仓库命中由单测覆盖） | §3 界面；冒烟第 6 项；`TestPreview` |
| 成功后在 Codex 会话列表里能看到这条会话，历史轮次完整；`codex resume <id>` 可用，发新消息时模型接得上前文 | 通过 | 冒烟第 8–12 项 |
| 续聊用的是本机 Codex 的模型、沙箱与审批策略；文件里搜不到 A 的模型名和系统指令 | 通过（模型为直接断言；沙箱与审批策略依据是文件不含 `turn_context`，由 Codex 在 resume 时用本机配置补齐） | `model=gpt-5-codex`；冒烟第 5 项 |
| 目录填一个不存在的路径 → 「目录不存在」，不写任何文件 | 通过 | 冒烟第 6 项；§3 |
| 同一会话再同步一次 → 不产生新文件；删掉文件再同步 → 生成新会话 | 通过（前者冒烟 + 界面；后者单测） | 冒烟第 6 项；`TestCodexIdempotent` |
| 无权查看的会话 id → 「会话不存在或无权查看」 | 通过 | 冒烟第 4 项 |
| CLI：`lumen pull <id>` 与 `lumen pull <id> --cwd <目录>` 都能同步，输出里有 `codex resume <id>` | 通过（带 `--cwd` 的首次同步走 CLI；不带 `--cwd` 的默认目录在界面里首次同步，CLI 里走的是幂等路径） | 冒烟第 6 项；§3 |
| `go test ./...` 全绿；`tsc --noEmit` + `vite build` 通过；路由守卫测试覆盖 `/api/pull` | 通过 | §2 |

## 9. 合并到 `collab-stage2`

功能提交基于 `62ae88e`。2026-12-10 先对着当时的分支头 `540d465`（关联任务）试算并试合并过一次：2 个文件冲突，按两边保留解决后门禁全绿。2026-12-11 实际合入时分支头已经到了 `32a823f`（AI 使用洞察），冲突是 3 个文件，都是两边在同一位置各加了几行：

| 文件 | 冲突 | 解决 |
|---|---|---|
| `web/src/pages/Detail.tsx` | 3 处：import、`useState`、对话框挂载 | 两边都保留 |
| `USAGE.md` | 1 处：§4.3 列表里「分享」那一条之后 | 两条都保留：「关联任务」在前，「同步到本地」在后 |
| `web/src/types.ts` | 1 处：统计页的类型与 `Pull*` 类型都追加在文件末尾，两边共用同一个结尾的 `}` | 对方的类型在前并补上 `}`，空一行接 `Pull*` 类型。只删冲突标记会把两个接口粘在一起，这一处不能机械地「两边都保留」 |

合并结果两个方向都核对过：相对 `collab-stage2` 只多出功能提交的 29 个文件（一行没删），相对 `session-pull` 恰好只多出对方两个提交的改动。合并后的树上：`bun test` 8 pass，`tsc` 与 `vite build` 通过，`go test ./...` 23 个包 `ok`，带真实 Codex 的冒烟 12/12——这一次用的是升级后的 Codex 0.176.0-alpha.10.1，功能在新版本上同样成立。「关联任务」的入口在详情页头部下方的信息栏里，「同步到本地」在头部操作区，两者不在同一个弹性容器里，靠右的逻辑互不影响——这一条是读合并后的代码得出的，没有在界面上看合并后的页面。
