# 分享 S3「安装/导入」验收记录

**日期**：2026-11-30
**分支**：`share-s3`（S2 的 `share-s2` 之上）
**结论**：自动化全链路冒烟 **25/25 通过**；全量门禁绿（`go vet` / `gofmt` / 16 包测试 / web `tsc`+build）。三项显式裁决见 §5，DEFERRED-USER 清单见 §6。

## 1. 做了什么

隔离环境（`%TEMP%/lumen-s3-smoke`，服务端 `127.0.0.1:3992`，`USERPROFILE`/`HOME`/`LUMEN_CONFIG_DIR` 三件套在 `go build` 之后导出并断言生效，watcher 单实例锁端口无残留）里跑真实双进程：

- **设备 A（alice）**：合成 skill `s3demo`（含 SKILL.md）+ 带密钥 MCP `s3mcp`（`env.DEMO_API_KEY` = 探针串 `S3SMOKE-SECRET-PROBE`，键名命中敏感词表 → 必换槽）。
- **设备 B（bob）**：干净的 `~/.claude` 与 `~/.codex` 目录。
- 流程与断言（脚本按阶段断言，25 项全部通过）：

| # | 断言 |
|---|---|
| 1 | 服务端就绪；admin 建 bob；双方 password 登录 + device flow 拿 CLI token |
| 2 | alice watcher 登记；清单含 s3demo/s3mcp |
| 3 | 两份 prepare → 草稿 ready；MCP 草稿 definition 是 `{{lumen-secret:DEMO_API_KEY}}` 槽引用 |
| 4 | 发布（visibility=team）→ bob 视角两条 `@alice` 分享 |
| 5 | bob 建 install 指令（带 Version、TargetKind）→ skill `done:ok`、MCP `done:needs_secret` |
| 6 | HOME_B：skill 链接在 `~/.claude/skills/s3demo`（junction）、实体在 `<stateDir>/library/skills/<shareID>/1/` |
| 7 | **needs_secret 阶段两个配置文件均无探针值、claude.json 未被写入**（§7.6：缺密钥不写任何配置） |
| 8 | 录密钥（`LUMEN_SECRET_DEMO_API_KEY` 环境变量兜底）→ 重启 bob watcher → 下一轮 tick 重试 → MCP 装上：`~/.claude.json` 与 `~/.codex/config.toml`（`[mcp_servers.s3mcp]`）都有明文值（§7.8：展开值进配置与手工配置同果） |
| 9 | `lumen library list` 列出两条（skill + mcp） |
| 10 | bob 卸载 skill → `done:ok`、链接消失、实体删除、记账清空 |
| 11 | alice 关 MCP 的 shared → bob 下一轮 tick 收到 `revoked` → 记账标 `source_revoked`、本机内容保留（§7.7） |
| 12 | **泄漏断言**：探针串不出现在服务端日志、两代 watcher 日志、服务端数据目录（blob/SQLite） |

## 2. UI 走查

资源库三 tab 与导入对话框（设备下拉置灰逻辑、确认框、3s 轮询、徽标）经 `tsc` + vite 构建验证编译与类型一致；导入链路的端到端行为由 API 冒烟覆盖。**纯浏览器人工走查记入 DEFERRED-USER**（§6）。

## 3. 冒烟抓到并修复的真 bug（单测抓不到，均为真实双进程才暴露）

| bug | 修法 | 提交 |
|---|---|---|
| install 指令下发**不带 Version**（S2 的 `handleDeviceJobs` wire 映射只填 prepare 需要的字段，设备拿到 0 → 终态 `failed`「指令缺少版本号」） | `JobRow` 补 `Version`、`ListPendingJobs` SELECT `j.version`、wire 映射补填；db/api 两层测试钉死 | `f1d66e4` |
| URL 的 kind 段与分享实际 kind 不一致不拦截（skill 分享走 `mcp` 路径照样建指令） | `CreateInstallJob`/`CreateUninstallJob` 增加 kind 参数，不一致按 404（不泄露存在性） | `f1d66e4` |
| **`Revoked` 派生没接线**（`handleDeviceJobs` 仍回 S2 的硬编码空列表，撤回语义全链路失效） | handler 调 `db.ListRevokedForDevice`（复用 `ShareCanSeeSQL` 取反），api 测试钉死装上报→关开关→revoked 出现 | `91b0ef3` |

另一条测试设计教训（非 bug）：夹具密钥键名用 `DEMO_K` 不命中敏感词表（无 KEY 后缀、值不像密钥），按设计**原样过网**——真实用户的键是 `*_API_KEY` 必换槽。探针必须放在会换槽的位置；冒烟夹具已改 `DEMO_API_KEY`。

## 4. 采集隔离

采集主链路零改动（本里程碑只动 `internal/library` 分享循环与新增包）；`Tick` 的安装三步（revoked/重试/上报）在清单上报**之前**、`catalogOn` 早退**之前**执行——关掉清单上报的设备安装功能不受影响。全量测试含 watcher 包回归。

## 5. 显式裁决（S2 验收 §8 待办的落实）

1. **blobs 表行不补**：skill 包只写 `BlobDir/blobs/<archive_sha>` 文件；S3 的归档下载端点按值直读文件（设备归属 + `ShareCanSeeSQL` 可见性 + 版本匹配三重校验），不走 transcript 的 `blobs` 表查询。「archive_sha 同时是 blobs 主键」按值理解成立、按表行理解不成立——该注释语义随本次裁决固定。
2. **记账不存明文值**（§7.8 优先于 §7.6 原文）：MCP 记账存 `EntrySHA`（写入条目的 canonical sha256，修改检测比对用）+ `EntrySlots`（槽引用版条目 JSON，供展示与 S4 合并基准）；冒烟断言 ledger 里无明文探针。skill 记账存版本 content_sha，卸载时重算比对。
3. **install 指令的 TargetKind 从 shares.kind 带出**：`ListPendingJobs` 补 `ShareKind` 列（JOIN 分享行），`handleDeviceJobs` 按 job.Kind 分流（prepare→DraftKind，install/uninstall→ShareKind）。空 TargetKind 的坏指令在设备端终态 failed，不无限重试。

## 6. DEFERRED-USER（真机项，非代码缺口）

1. **真实 Claude Code / Codex CLI 验证**（§13 官方验收标准）：在装完的第二个 HOME 里用 `claude mcp list` / `codex` 列出安装的 skill 与 MCP 并实际调用。
2. **真实 OS keyring 的 `lumen secret set`**：冒烟用了环境变量兜底（脚本无法驱动隐藏输入的 TTY）；真机走 keyring 路径录一次密钥并观察自动重试。
3. 纯浏览器手工全流程（导入对话框、轮询结果、needs_secret 行内提示、七态徽标）。
4. 局域网第二台真机（跨机器安装）。
5. watcher 长跑 ≥30 分钟稳定性。
6. `lumen secret rm`、`lumen library uninstall`（本地卸载路径冒烟只覆盖了 `library list` 与指令卸载）。

## 7. 已知限制（评估过、接受）

- `configedit` 的 Claude 配置锁：touch 保活行为无测试 pin（与 magpie 原版同缺口；真实参数下 stale=10s 对毫秒级写入风险极低）。
- 并发 stale 抢占的理论竞态窗口（两个抢占者在 100ms 轮询窗内相撞）——继承自 magpie，单机双进程（CLI+watcher）下触发条件苛刻，Claude Code 自身实现同构。
- TOML 表块边界：目标表与下一表头之间的空行/注释随替换消失（已在 `TestSetTOMLTableBytePreservation` 注释固化）；表头尾注释已支持（修订 #4）。
