# Lumen 分享 S2「发布」：验收记录

**状态**：隔离环境全链路冒烟已由 agent 执行并通过（2026-11-29）；自动化测试全绿（`go vet` + `gofmt` + `go test ./...`，14 个测试包）。下面记录冒烟做了什么、看到了什么，以及自动化覆盖不到、需要在真机确认的 DEFERRED-USER 项。

**计划**：`docs/superpowers/plans/2026-11-28-lumen-share-s2-publish.md` Task 8（执行期发现的两项修复见 §4、§5）。

## 0. 隔离环境

- 仓库 `share-s2` 分支；冒烟起点 `fa00f32`，过程中新增两个提交：`e108ad7`（webdist 占位符，§4）、`b4f8be6`（itemKey 路由 bugfix，§5）。
- 工作目录 `$TEMP/lumen-s2-smoke`：`bin/`（两个二进制，web 构建后 `go build`，embed 为真实资源库页）、`data/`（服务端 SQLite + blob）、`config/`（客户端 LUMEN_CONFIG_DIR）、`home/`（合成的假家目录）、`shots/`（UI 截图）。
- **三件套隔离**：`USERPROFILE`、`HOME`、`LUMEN_CONFIG_DIR` 同时指向临时目录，导出在 `go build` 之后；启动前断言隔离生效。全程未读真实 `~/.claude`、`~/.codex`，未碰 OS keyring（token 走 `LUMEN_TOKEN` 兜底）。
- 服务端 `127.0.0.1:3991`（3990 是已被停用的旧 E2E 端口，不用）；启动前确认无残留 lumen.exe / lumen-server.exe，watcher 单实例锁端口 49731 无占用。
- 合成夹具（全部在隔离 HOME）：
  - skill `demo-share-skill`：`~/.claude/skills/demo-share-skill/`，SKILL.md frontmatter + 附属 `reference.md`，名称与目录名一致（客户端打包强制取目录 basename）。
  - skill `demo-second-skill`：第二轮 UI 走查时补入，验证清单增量上报 + UI 全流程。
  - MCP `demo-share-mcp`：`~/.claude.json` 顶层 `mcpServers`（路径与格式先读 `internal/agentcfg/mcp_claude.go` 确认：type/command/args/env），env 里塞假密钥 `DEMO_API_KEY=S2SMOKE-FAKE-SECRET-do-not-leak`——这个精确字符串是泄漏断言的探针。
- 账号：`-seed-admin alice`（users 表空 → admin）；冒烟中经 admin API 建 `bob`（member）。token 均 64 位十六进制校验，不入本记录。

## 1. 冒烟步骤与结果

| # | 场景 | 预期 | 结果 |
|---|---|---|---|
| 1 | watcher `watch --quiet`（隔离三件套）起跑，轮询 `GET /api/shares/catalog` | 设备登记 + skill/MCP 进清单 | 通过。首台设备 MetawiseBook（agents=[claude]，catalogEnabled=true）；skill 1 条（validName、size/fileCount 齐全）；MCP 1 条（transport=stdio、command=npx、secrets=["DEMO_API_KEY"] 只有槽名，hasLeftover=false） |
| 2 | 未分享状态：`GET /api/shares`（含 kind 过滤） | 空数组，清单条目无对应 share 行 | 通过。`{"shares":[]}` |
| 3 | alice `POST /api/shares/prepare`（skill）→ 设备取指令 → 打包上传 | 草稿 pending→ready | 通过。~12s ready；definition 是 manifest（2 文件、sha256、size）；`secrets:"[]"`（skill 固定空密钥路径） |
| 4 | alice `POST .../drafts/{id}/publish`（visibility=team） | share 行出现 | 通过。行带 `ownerUsername:"alice"`、shared=true、visibility=team、currentVersion=1 |
| 5 | MCP 同链路：prepare → draft → publish | 草稿 secrets 只有槽名；发布成功 | 通过。draft definition 的 env 值是 `{{lumen-secret:DEMO_API_KEY}}` 槽引用；`secrets:"[\"DEMO_API_KEY\"]"`。首轮**失败**（§5 真 bug），修复后 ~3s ready |
| 6 | 泄漏断言（探针串，§2） | 探针串不出现在任何服务端面 | 全部通过（skill 与 MCP 两条路径各测一遍） |
| 7 | 共享 tab 数据：alice 与 bob 各自 `GET /api/shares` | 都可见，行带 `ownerUsername:"alice"`；`?kind=skill\|mcp` 过滤生效 | 通过。kind 过滤各自恰好 1 条且 kind 正确 |
| 8 | bob 视角可见性：admin 建 bob → bob 密码登录 → `GET /api/shares` | 发布后可见 | 通过。bob 见 skill+MCP 两条 @alice |
| 9 | alice `PUT /api/shares/skill/{id} {"shared":false}` 后 | bob 不再看到该 skill；alice 自己仍可见；bob 改别人的开关被拒 | 通过。bob 只剩 MCP；alice skill 行仍在（shared=false）；bob 的 PUT → 404（不可见者不泄露存在性） |
| 10 | UI 走查（§3） | 登录页 / 三 tab / 草稿卡 / 开关 / 共享行 | 通过（截图 6 张，交互细节见 §3） |
| 11 | 收尾 | 杀 watcher 与服务端 | 完成，`tasklist` 无残留 |

## 2. 泄漏断言（探针串 `S2SMOKE-FAKE-SECRET-do-not-leak`）

断言「探针串不出现」，对 **skill（固定空 secrets 路径）与 MCP（密钥槽路径）** 两条链路分别执行：

- **(a) 服务端落盘**：`grep -r` 整个 `$SMOKE/data`（含 blob 文件）——未发现。
- **(b) API 响应**：`/api/shares`、`/api/shares?kind=skill`、`/api/shares?kind=mcp`、`/api/shares/drafts`、`/api/shares/catalog`、两个 share 的详情 `/api/shares/{kind}/{id}`——逐一抓取 grep，均未发现。MCP 的 definition 里只有槽引用 `{{lumen-secret:DEMO_API_KEY}}`。
- **(c) 日志**：两代服务端进程日志（bugfix 前后各一）+ 两代 watcher 日志——均未发现。

## 3. UI 走查（ZCode 内置浏览器，agent-browser 未安装）

截图存 `$TEMP/lumen-s2-smoke/shots/`：

| 文件 | 内容 |
|---|---|
| `01-login.png` | 登录页渲染正常（用户名/密码/登录按钮/服务器地址） |
| `02-mine-tab-draft-card.png` | 「我的」tab：三 tab 按钮、待确认草稿卡（MCP demo-share-mcp、**「需要录入的密钥槽：DEMO_API_KEY」**、可见性下拉 团队/仅自己、发布/放弃按钮）、清单三行（未分享行是「开启分享」按钮、已分享行是勾选框，状态与 API 一致） |
| `03-draft-card-ready-second-skill.png` | 第二个 skill 的草稿卡（ready、可见性默认团队） |
| `04-shared-tab-alice.png` | 「共享」tab：三行 `@alice · v1 · 时间戳`（自己的）、「导入」按钮按计划置灰（S3 启用） |
| `05-devices-tab.png` | 「设备」tab：MetawiseBook 在线、`windows · Claude Code · 清单上报开` |
| `06-bob-shared-tab.png` | bob 的「共享」tab：只有 demo-second-skill 与 demo-share-mcp 两行 @alice（无「自己的」标记），**已关闭的 demo-share-skill 不出现** |

UI 全流程在浏览器里实际驱动完成：alice 登录 → UI 点「开启分享」（demo-second-skill）→ 草稿卡出现（打包中→ready，页面 8s 轮询）→ UI 选团队发布 → 共享 tab 出现条目；另驱动了一次「放弃」（confirm 文案被记录：`放弃「demo-share-mcp」的草稿？设备已打包的内容会被删除。`，草稿经 API 确认已删）。

**自动化环境的坑（记录给后来者）**：草稿卡的「放弃」走 `window.confirm`，会阻塞页面并让 Playwright 系的 click/press/evaluate 全部挂死——挂死不是点击没生效，而是确认框在等处理。解法是先 `evaluate` 把 `window.confirm` stub 成 `() => true` 再驱动点击（或 `getJsDialog().accept()` 处理真框）。此环境里 IAB 的原生 click 时灵时不灵，`evaluate` 里的 `el.click()` 最可靠；登录表单用文本框内 Enter 可靠。交互动作不依赖任何注入脚本、只触发真实 React handler，验证有效。

## 4. webdist 占位符回归（本次发现并修复，e108ad7）

git 里的 `internal/api/webdist/index.html` 自 `b0e129f`（2026-11-20，M4 打包）起就不是占位页，而是真实构建产物，引用被 gitignore 的 `/assets/index-*.js/css`——全新克隆只 `go build` 不 build web 会白屏。原始占位页是 `4f82a8f` 里的 `<!doctype html><title>lumen</title>lumen dev placeholder`。

修复顺序（顺序很关键，embed 要先吃到真实页）：web `bun run build` → `go build` 两个二进制 → 把占位页写回 `internal/api/webdist/index.html` 并单独提交（`git show 4f82a8f:...` 核对逐字一致）。此后 `git checkout -- internal/api/webdist/index.html` 恢复的就是占位页，工作树天然干净。冒烟用的二进制在回写前已构建完毕，不受影响。

## 5. 冒烟抓到的真 bug（本次修复，b4f8be6）

**MCP 的 prepare 指令在设备端永远失败**：watcher 日志每 60s 一条 `prepare ... GetFileAttributesEx claude/demo-share-mcp: The system cannot find the path specified.`。

根因：itemKey 的词汇表在两端不一致——扫描/清单端按设计文档（主设计 §device_catalog 与 wire 注释）生成 `<agent>/<name>`（`internal/library/scan.go`），打包端却只认 `mcp/<agent>/<name>` 前缀（`internal/library/draft.go`）。skill 不受影响（itemKey 是绝对路径）；MCP 全挂且无限重试。**单包测试抓不到**：`draft_test.go` 的夹具两边用了同一个错误前缀，自洽地绿着；只有真实双进程跑通清单→指令→打包全链路才暴露。

修法：不给 itemKey 形状再加一条隐式约定，而是把草稿 kind 随 wire 显式下发——`ListPendingJobs` 本就 LEFT JOIN drafts，取 `d.kind` 加进 `JobRow.DraftKind`，`share.Job` 增加 `targetKind`（additive），客户端按 `TargetKind` 分流打包路径；缺 TargetKind 的坏指令终态 failed（不再无限重试），坏的 MCP item_key 同样转终态。测试：`draft_test.go` 夹具改为 `<agent>/<name>` + TargetKind；新增 `TestPrepareMissingTargetKind`；`TestListPendingJobsItemKey` 扩展断言 DraftKind 带出与草稿丢弃后归一空串。

## 6. DEFERRED-USER 清单（真机手测项，非代码缺口）

| # | 项 | 说明 |
|---|---|---|
| 1 | 真实密钥 MCP 的发布 | 用真实第三方 MCP（env 里有真密钥）走一次发布，确认槽化在真实数据上无损 |
| 2 | Codex 侧条目 | `~/.codex/config.toml` 的 `[mcp_servers.*]` 与 `~/.codex/skills` 的探测、归并、发布 |
| 3 | 局域网第二台真机 | 第二台设备登记、同名条目跨设备归并（contentSha 相同合并、nameClash 展示）、bob 在另一台机器的浏览器视角 |
| 4 | 纯浏览器手工全流程 | 不依赖自动化：admin UI、开关、草稿确认卡（含「放弃」的 confirm 交互）、三 tab 视觉走查 |
| 5 | 真机密钥录入 | `lumen secret set` 与安装时槽值填写（S3 落地后随安装流程验收） |
| 6 | 长跑与稳定性 | watcher 挂分享循环连续运行 ≥30 分钟：job 轮询不堆积、prepare 失败重试不刷屏、清单变化增量上报 |

## 7. 环境与清理

- 门禁：`go vet ./...` 过；`test -z "$(gofmt -l .)"` 过；`go test ./... -count=1` 14 包全 ok（api 22.6s / zcode 21.0s / db 16.2s 最慢，总计约 2.5 分钟）。web：`bun install`（缓存）+ `bun run build` ≈2s，产物 embed 进两个二进制（server ≈19.4MB、client ≈18.5MB）。
- 冒烟全程数据只在 `$TEMP/lumen-s2-smoke`；token/会话未写入本记录。临时目录连同假家目录里的探针串一起整体删除即完成清理（`rm -rf "$TEMP/lumen-s2-smoke"`）。
- 冒烟进程已全部停止；49731 锁端口无残留。

## 8. 终审记录与 S3 待办

最终整体审查 Approved，两条不改代码的记录性备注（另有一条 private 可见性矩阵测试缺口与 InspectArchive 重复条目拒绝，已在本分支以测试/一行修复收口）：

1. **skill 包只写 `BlobDir/blobs/<sha>` 文件、不插 `blobs` 表行**。ingest 路径（会话采集）是写文件的；S2 无下载端点，所以现在无影响。**S3 接安装下载时需决策是否补行**：`archive_sha` 同时是 blobs 主键——按值理解（按 sha 能取到字节）成立，按表行理解（blobs 表里有对应行、走既有查询）不成立。
2. **API 层 admin 可下架 team 分享但不能重新上架**：`GetShareRow` 对非 owner 的 admin 隐藏 shared=0 的行（谓词无 admin 分支是铁律），admin 重开的调用会先 404；db 层 `SetShareFlag(isAdmin=true)` 本身支持重开。这与设计 §6「下架单向、owner 恢复」一致，但 S4 做 admin UI 时要注意这个不对称：admin 的列表里看不到已下架的行，「重新上架」不是 admin UI 能提供的操作（除非将来为 admin 单开经 db 层的通道）。
