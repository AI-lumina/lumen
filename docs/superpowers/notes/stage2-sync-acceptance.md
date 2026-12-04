# 阶段二（团队仓库对账）验收记录

**日期**：2026-12-04　**基线**：分支 `collab-stage2`
**范围**：`plans/2026-12-04-lumen-stage2-sync.md`（对账引擎）+ 阶段一收尾（`lumen mcp`、网页）。
**设计**：`specs/2026-12-04-lumen-stage2-sync-design.md` + 方向文档 §6.7/§7.2 + 协作 spec §13。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `go vet ./...` / `gofmt -l .` | 通过 / 空 |
| `go test ./... -count=1` | **20 个含测试包全部 `ok`**（v0.2.0 的 16 + task + hookcap + mcpserver 相关 + reconcile） |
| `bash scripts/sync-smoke.sh . …` | 末行 `ok`：bare origin → 装 skill+MCP → status → 更新 v2（旧实体清理）→ 明文密钥拒装（旧版保留）→ 消失即卸 → sync off |
| `bash scripts/mcp-smoke.sh . …` | 末行 `ok`：真实双进程 initialize → tools/list → 五工具 → install --print |
| `bash scripts/hook-capture-smoke.sh . …` | 末行 `ok`（此前已验） |
| web `bun run build` | tsc --noEmit + vite build 全绿（协作页面上线后主 chunk 346KB） |

## 2. 全链路实测（用户测试仓库 GitHub `JJFighting/lumen-test`）

真实 URL、真实 GitHub 凭据推送、真实系统 git 拉取（隔离 HOME/CONFIG_DIR，不碰真实数据）：

1. 团队仓库布局（skills/demo-note-skill + mcp/demo-echo.yaml + docs + lumen.yaml）推上 `main`。
2. `lumen sync <url>`：**真实克隆 GitHub** → skill junction 落到隔离 claude 家目录（实体在状态目录版本目录 v1）；mcp 首轮失败暴露两处真问题（见 §3）→ 修复后 mcp 装上，`~/.claude.json` 中 **DEMO_TOKEN 解析为真实值**、`lumen` 条目与仓库来源条目共存（`lumen mcp install`）。
3. `lumen sync status`：仓库、分支、逐条目 v1/v2 ok。
4. claude hook（隔离 HOME 装真 claude-settings + 接收器喂事件）：claude 是 `Synth:false`——hook 事件按设计作为信号被 drain 消费；**真实 claude 会话文件**经 watcher 采集上传（16 条消息，source=claude-code），标记 `[lumen-task:T-1]` **自动关联**到任务（how=marker）。
5. 网页（真实前端嵌入 + 浏览器实测）：登录 → `/projects` 项目卡 → 项目工作台四列看板（T-1 卡含「1 会话」）→ 任务详情页（状态流转按钮**点击生效**（进行中）、简报区、附件闸门说明、关联会话区含模型名/标记徽章/详情页链接/解除按钮、提交/评论/动态区）。
6. 服务端重启：数据与迁移幂等。

## 3. 实测发现并修复的真问题

1. **对账 MCP 路径漏了注释剥离**：yaml 注释里的语法示例 `{{lumen-secret:槽}}` 会把条目误判为「槽名不合法」。修复：密钥扫描跑在剥掉整行注释之后的文本上（与解析器同约定）+ 回归测试。
2. **非法槽名静默写入**：小写槽名提取不到（引擎以为无槽），把未解析的字面量写进 agent 配置且状态 ok。修复：槽形态但名字不在 `[A-Z0-9_]`（`SecretEnvName` 约定）→ 拒装（Problem），+ 回归测试。
3. **换仓库后 pull 拉旧仓库**（实现子 agent 自测发现）：ensureCheckout 补 origin URL 校验。
4. 安装器与对账的既有约定复核：zcode 条目形状、agy 事件名等 6 条 teamai 对齐决定（见 hook 验收 §2 引用）。

## 4. 显式裁决

- **不迁移账本**：`installed.share_id` 是 TEXT 主键，git 来源用 `git/<repoSlug>/<name>` 命名空间复用整张表；替代协作 spec §13 草案的「换主键 + state.db 迁移」方案（实现等价、零迁移）。
- **claude/codex/zcode 的 hook 事件只做信号**（Synth=false，hook 阶段已定）：本次 e2e 验证了 claude 的双通道形态——hook 信号被消费 + 真实会话经 watcher 采集并标记关联。
- **上报过滤**：`git/` 前缀账本行不进 `PUT /api/device/installs`（服务端只认已知 share_id）；舰队可见性走现有清单扫描。
- 仓库 yaml 子集：args/env 只支持块写法（手写解析器，流式明确报错）；注释里的示例不再误伤（§3.1）。

## 5. DEFERRED

| 项 | 归属 |
|---|---|
| A16：`lumen mcp` 在 Codex 桌面版沙盒/审批下的实测 | 真机（用户 MSIX 环境） |
| hook 真实触发（真 Claude Code 会话触发 hook，而非接收器喂事件） | 真机，`lumen hooks install --tool claude` 后自然验证 |
| rules/ 装配、舰队状态服务端页、资产库 UI、转交 | 阶段二后续批次 |
| 协作 C1 Task 5–17 独立双审（前一目标遗留） | 控制器补课 |

## 6. 执行方式

侦察×3（S3 引擎/web 现状/6 工具发现机制）、mcp 与对账引擎与网页由实现子 agent 完成、控制器负责两轮设计文档、验证（门禁 + 复跑冒烟 + 全链路实测 + 浏览器走查）与全部提交。浏览器走查发现的两处失败均为测试脚本/console 编码问题，非产品问题（§2.5、任务标题乱码来自 curl 控制台编码）。
