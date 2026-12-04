# 阶段二（团队仓库对账）设计补遗

**日期**：2026-12-04　**状态**：实施中（依据：方向文档 §6.7/§7.2、协作 spec §13、S-C 预检、S3 引擎勘察 2026-12-04）
**分支**：`collab-stage2`（自 `hook-capture` 切出）
**范围**：团队仓库对账引擎（pull → 期望状态 → S3 引擎落地 → 记账）+ `lumen sync` 配置面。**v1 不做**：rules 装配（各家指令位形不同，先记日志）、舰队状态服务端页（reconverse 装的 junction 会被现有清单扫描拾取，设备页自然可见）、资产库 UI、转交。

## 1. 一页结论

- 守护进程每 60s：`git pull --ff-only` 团队仓库（系统 git，O3）→ 期望状态 = 仓库树（`skills/<name>/SKILL.md`、`mcp/<name>.yaml`）→ 与 `installed` 账本比对 → 新增/变更的经 S3 引擎落地（同一套 junction/配置写入/冲突检查），消失的经本地卸载。
- **不迁移账本**：`installed.share_id` 是 TEXT 主键，git 来源用 `git/<repoSlug>/<name>` 命名空间复用整张表；`Version` 用每条目单调计数（ContentSHA 变化时 +1）。避免 state.db 迁移（spec §13 的「换主键」方案被此替代——实现等价、零迁移）。
- **skill 走现有归档管线**：检出目录按 `prepareSkill` 同款 walk（排除 `.git` 等）→ `redact.MatchFileBytes` 逐文件（**安装时闸门**，P8：git 成为发布路径后闸门必须在这里）→ `share.BuildArchive` → 喂给从 `installVersion` 尾部抽出的 `installFromContent`——InspectArchive/冲突/落地/记账一行不改。
- **MCP 走现有写入链**：`mcp/<name>.yaml` → `share.MCPSpec`；原始 yaml 先过 `redact.ContainsSecret`（含明文密钥的定义拒装，槽声明 `{{lumen-secret:槽}}` 除外）→ 槽经 `client.LoadSecret("git/<repoSlug>/<name>", 槽)`（env `LUMEN_SECRET_<槽>` 兜底）→ 现有 MCP 安装函数。
- **冲突即停**（按条目）：某条目安装失败 → 该条目保持旧版本（或未装），其余条目继续；`git pull` 失败 → 整轮跳过、下轮重试，绝不推进。
- **消失即卸**：账本里 `git/<repoSlug>/` 前缀但仓库树没有的条目 → `LocalUninstaller.UninstallLocal`（成员改过的实体自动进 backup，teamai 语义）。
- **上报过滤**：`reportInstalls` 跳过 `git/` 前缀行——服务端 `ReplaceDeviceInstalls` 会丢弃未知 share_id（`WHERE EXISTS (shares)`），git 行是本地事实，舰队可见性走现有清单扫描（junction 即 skill）。

## 2. 团队仓库布局（v1）

```
skills/<name>/SKILL.md（+ 同目录支撑文件）
mcp/<name>.yaml        # {"transport":"stdio","command":"...","args":["..."],"env":{...}}
                       # 密钥用 {{lumen-secret:槽}} 声明；明文密钥 → 拒装
docs/                  # v1 对账不消费（资产库 v1 的输入）
lumen.yaml、rules/     # v1 对账忽略（status 里注明）
```

`<name>` 校验：`[a-z0-9][a-z0-9-]{0,63}`（junction 安全）。

## 3. 配置与命令面

- `settings.json` 增 `sync: {"repo":"<url>","ref":"main"}`（空 = 关）。
- `lumen sync <url> [--ref main]`：写入并立即拉取一轮；`lumen sync off`：对账 + 卸载全部 `git/` 条目并清配置；`lumen sync status`：仓库、最近一次对账结果（逐条目：ok/updated/blocked/conflict/removed）。
- 凭据：系统 git 自己的凭据（O3）；引擎只跑 `git clone/pull`，不碰认证。

## 4. 引擎（`internal/reconcile` 新包）

| 步骤 | 函数 | 说明 |
|---|---|---|
| pull | `ensureCheckout(dir, repo, ref)` | 无则 `git clone --depth 1 --branch <ref>`；有则 `git pull --ff-only`；失败返回 err（整轮跳过） |
| 解析 | `ScanRepo(dir) (Skills []SkillEntry, MCPs []MCPEntry, Ignored []string, err)` | skills/ 与 mcp/ 两个目录；跳过项（rules/、lumen.yaml、docs/）进 Ignored |
| 打包 | `packageSkill(entry, repoSlug) (ver share.ShareVersion, archive []byte, err)` | walk（`share.SkillExcluded`）→ redact 逐文件（命中=blocked）→ manifest `ContentSHA()` → `BuildArchive` → `ArchiveSHA`；`Version` = 账本旧值+1（新条目 1） |
| 落地 | `library.InstallFromContent(...)` / `library.InstallMCPFromContent(...)` | 从 `installVersion` 抽出尾部（InspectArchive→…→Upsert），签名收 `ver + archive`；MCP 版直接收 `ver`（Definition 内嵌 spec，`Secrets` 从 yaml 槽声明提取） |
| 卸载 | `LocalUninstaller.UninstallLocal` | 消失条目；幂等 |
| 记账 | 沿用 `Ledger.Upsert/Delete` | share_id = `git/<repoSlug>/<name>`；ContentSHA = manifest 树哈希（skill）/ specSHA（mcp） |

对账结果：`Result{Updated, Installed, Removed, Blocked, Failed []string, Skipped string}`，`lumen sync status` 与日志消费。

## 5. 测试

- T1 ScanRepo：正常布局、坏名字拒、rules/docs 进 Ignored。
- T2 打包：redact 命中 → blocked；ContentSHA 与 `prepareSkill` 产物一致（同内容同哈希）。
- T3 installFromContent 抽取不改行为：既有 install 测试全绿 + 新增「从字节安装」等价断言。
- T4 端到端（临时 git 仓库）：commit → 对账装上（junction 在）→ 改 SKILL.md + commit → 更新（版本 +1，旧实体清理）→ 删除 + commit → 卸载（backup 语义）；`git pull` 冲突 → 整轮跳过。
- T5 reportInstalls 过滤 `git/` 前缀。
- T6 settings sync 字段 + `lumen sync` 三子命令。

## 6. 全链路（冒烟 + 用户仓库）

`scripts/sync-smoke.sh`：本地 bare 仓库当 origin → 推布局 → watcher 一轮 → 断言 junction 与 `sync status` → 改仓库 → 更新 → 删 → 卸载。用户仓库（GitHub `JJFighting/lumen-test`）在总装 e2e 里走真实 URL（先推布局上去）。
