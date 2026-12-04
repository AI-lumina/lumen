# hook 会话采集（阶段一）验收记录

**日期**：2026-12-04　**基线**：分支 `hook-capture`（自 `collab-c1` 切出）
**范围**：`plans/2026-12-04-lumen-hook-capture.md` 的 Task 1–5；设计见 `specs/2026-12-04-lumen-hook-capture-design.md`。
**裁决**：总纲铁律 1（「采集只用 watcher」）经用户 2026-12-04 指令显式修订——hook 是 watcher 之上的**加法**来源，watcher 路线与既有 ingest 管线零行为变化。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `go vet ./...` / `gofmt -l .` | 通过 / 空 |
| `go test ./... -count=1` | 18 个含测试包全部 `ok`（v0.2.0 的 16 个 + `internal/task` + `internal/hookcap`） |
| `bash scripts/hook-capture-smoke.sh . "$TEMP/lumen-hook-smoke"` | 末行 `ok`：真安装器写 cursor 配置 → 真接收器落 4 条事件 → 真 watcher drain 合成上传 → 服务端 `source=hook-cursor` 会话含 prompt 文本与 toolCount → 重跑幂等（1 行）→ 卸载回滚干净、manifest 清空 |

**单测覆盖**（对应设计 §11）：描述表 25 行锁定（trae/trae-cn=none、Synth=false 恰为 claude/codex/zcode）、事件归一化 18 例、会话 id 派生链、spool 并发 8 写者 40 事件不丢（两轮 Windows 竞态修复后 10 连跑）、消费保留语义、Source 模式校验、接收器参数/截断、安装器 11 个格式族黄金文件（装→他人条目逐字保留→幂等→卸→等价回滚）、drain 聚合落定/静默 10min/幂等键/失败留存/未登录跳过/redact 探针（`ghp_` 不上传明文）、watcher 接线（未注入不跑、`--once` 也跑、panic 恢复）。

## 2. 执行中的显式裁决与修复

- **稳定 ID**（计划修订 #1）：合成稿 id = `hook-` + sha256(tool+sessionId)[:16]，同一会话多轮在服务端收敛为一行 "updated"；放弃按轮出稿避免刷屏。
- **两个 Windows 锁竞态**（计划修订 #3 + 提交 `9b88d0e`）：(a) pending 侧文件名碰撞覆盖——改 O_EXCL+重试；(b) `os.Remove` 后紧接的同名 O_EXCL create 拿到 `ERROR_ACCESS_DENIED`（ErrPermission 而非 ErrExist）被当致命错误——按竞争重试。并发测试不再吞 Append 错误。
- **单例锁测试逃生口**：`LUMEN_SINGLETON_PORT` 环境变量换单例锁端口（与 `LUMEN_CONFIG_DIR` 同风格的隔离手段）；冒烟因此能与真 watcher 共存。
- 安装器的 6 条 teamai 对齐决定（zcode 条目形状、agy 原生事件名、kiro 只装 session-start、muse 补 schema_version、openclaw 不写 entries 开关、zcode 卸载不回拨 enabled）——逐条记在安装实现报告与代码注释。

## 3. DEFERRED

| 项 | 归属 |
|---|---|
| A2：Codex `workspace-write` 沙盒下 hook 能否写 spool（铁律 1 的原始场景） | 真机，与 `lumen mcp` 里程碑的 A16 同场实测 |
| 其余 22 个工具的真机安装抽查（当前覆盖：11 个格式族黄金测试 + cursor 真进程冒烟） | 真机，按需 |
| hermes 无 Stop hook 导致的统计缺口（teamai 同款限制） | 阶段二评估 |
| hook 事件的 Stop 触发即时上传加速（watcher 不等去抖） | 阶段二 |

## 4. 执行方式说明

侦察×2（Explore 子 agent）、安装器与 drain 由实现子 agent 完成、Task 1–2 与两处竞态修复由控制器 inline；本阶段未单独派规格/质量审查子 agent——质量由黄金文件测试（11 格式族 × 装/留/幂等/卸四断言）+ 冒烟全链 + 门禁承担，风险最高的一处（写用户配置）有逐字节回滚断言。
