# hook 采集实施计划（阶段一）

> **For agentic workers:** 本计划由控制器 inline 执行（沿用 C1 Task 5–17 的验证流水线：每任务门禁 + 与设计逐项核对）。设计唯一事实源：`specs/2026-12-04-lumen-hook-capture-design.md`。

**Goal**: hook 成为 lumen 的第五个采集来源：`lumen hook` 接收器 + spool + 23 工具描述表 + 显式安装器 + watcher drain 合成上传；watcher 与既有 ingest 管线零行为变化。

**Tech Stack**: Go 1.27 标准库 + configedit（既有）；零新依赖。

**纪律**: 铁律 1 被用户显式修订（hook 为加法，watcher 保留）；hook 接收器永远 exit 0；安装只经用户命令与 configedit；每个任务先写失败测试；提交按任务分组（用户已通过「开新分支」授权提交到 `hook-capture`）。

---

### Task 1: `internal/hookcap` —— schema、描述表、spool

**Files**: Create `internal/hookcap/{types.go,tools.go,spool.go}` + 测试 `*_test.go`。

- `types.go`：`Event`（§5.1）+ 五种 kind 常量 + `NormalizeKind(tool, hostEvent string) (string, bool)`（六档事件名映射）+ 会话 id 派生 `DeriveSessionID(payload map[string]any, env func(string) string, ppid int) string` + 截断常量。
- `tools.go`：`ToolSpec` + `Tools []ToolSpec`（25 行，含 trae/trae-cn `none`）+ `Get(id)` / `Installed(dir func(string) string)` 探测。格式族与路径按 spec §6（逐字对照侦察报告）。
- `spool.go`：`Spool{Dir}` + `Append(Event)`（文件锁 `events.jsonl.lock`，忙等待 10×25ms 后写 `events.pending-<n>.jsonl` 侧文件）+ `ReadAll() ([]Event, error)`（主文件 + 侧文件按时间合并，按 (tool,sessionId,kind,at) 去重）+ `Consume(keep func(Event) bool)`（重写主文件只留 keep=true，删侧文件）。
- 测试：25 行锁定（含 trae=none、Synth 与解析器清单互斥）、归一化映射表、派生链、并发双写者退化侧文件、去重。

### Task 2: `lumen hook` 接收器 + Source 扩展

**Files**: Create `cmd/lumen/cmd_hook.go`；Modify `cmd/lumen/main.go`（命令表）、`internal/transcript/types.go`（`Valid()` 加 `hook-` 模式）。

- stdin 500ms EOF 守护；非对象 JSON 丢弃；事件名归一化；`prompt`/`tail` 截断；`Append` 后 exit 0（任何错误也 exit 0，只打 stderr）。
- `transcript.Source.Valid()`：内置三值 ∨ `^hook-[a-z0-9][a-z0-9-]{0,30}$`；测试锁定（T6）。
- 测试：接收器端到端（httptest 不适用——直接函数级喂 stdin reader）、Source 校验表。

### Task 3: 安装器 `lumen hooks install|remove|status`

**Files**: Create `internal/hookcap/install.go`（+ 每格式族的写入函数与 `managed.go` manifest）+ 测试；Modify `cmd/lumen/main.go`。

- 六类写入：claude-settings（JSONC 容忍读取 → 改 → 缩进重写，条目前缀 `lumen hook `）、codex-hooks、cursor、copilot、zcode（`hooks.events` 嵌套 + `enabled:true`）、生成文件族（kiro/hermes/openclaw/omp/pi/opencode）与 agy 单条目；dsh 走 claude-settings 到 `$DSH_HOME` 下 lumen 状态目录 + cordis.patch.yml 行追加。
- manifest `managed.json`；`install` 幂等；`remove` 按前缀删自己条目，幂等；`status` 四态输出。
- 测试：每格式族一条黄金文件（装 → 断言他人条目原样 → 卸 → 断言与基线等价）（T5）。

### Task 4: watcher drain 与合成

**Files**: Create `internal/hookcap/drain.go`；Modify `internal/watcher/share_loop.go`（或等价位置：新增 drain goroutine，5s 轮询）。

- 聚合键 (tool, sessionId)；prompt→MsgUser、stop.Tail→MsgAgent；10min 静默落定；合成 `UnifiedTranscript`（spec §9 的 ID/Cwd/TokenUsage 规则）→ `redact.Redact` → 复用 `watcher.Upload`；有解析器工具（`Synth:false`）只消费。
- 上传成功 → `Consume` 掉已合成事件；失败保留（下轮重试）。
- 测试：聚合落定、幂等键稳定、Synth:false 不合成、失败保留重试（T4/T7 的包内版；api 级集成归 Task 5 冒烟）。

### Task 5: 全流程冒烟 + 文档

**Files**: Create `scripts/hook-capture-smoke.sh`、`docs/superpowers/notes/hook-capture-acceptance.md`；Modify `AGENTS.md`、`DEPLOY.md`。

- 冒烟按 spec §12（隔离三件套 + 服务端 + 真安装器 + 真 `lumen hook` + 真 drain + curl 断言 `source=hook-cursor` + 卸载回滚）；A2 codex 沙盒实测项记录为 DEFERRED（需要真 Codex 环境）。
- AGENTS.md：技术栈分层加 `internal/hookcap/`、命令块加 `lumen hooks`、铁律 1 改为「watcher 为主、hook 为显式安装的加法来源（2026-12-04 用户修订）」+ 指向 spec。

## 计划级修订记录

| # | 修订 | 原因 | 日期 |
|---|---|---|---|
| 1 | 合成稿的幂等键从「聚合内容哈希」改为**稳定 id**：`hook-` + sha256(tool+sessionId)[:16]；同一会话多轮在服务端收敛为同一行 "updated"（行内容为最新一轮，早先轮次消息不保留） | 会话与轮次是两回事：内容哈希会让每一轮变成新会话行，看板被同一会话刷屏；hook 源本来就是薄信号（prompt+尾摘录），薄会话可接受。要全历史需在 drain 里累积而非按轮清空——现阶段不做 | 2026-12-04 |
| 2 | tool_use 只增加 ToolCount 不生成消息；空轮次（无消息无工具）不出稿、事件照常消费 | 接收器只记工具名不记输入，消息化没有内容；空轮不清会堵死 spool | 2026-12-04 |
| 3 | spool 锁在 Windows 上的第二个竞态：`os.Remove` 后紧接的同名 O_EXCL create 返回 ErrPermission（ERROR_ACCESS_DENIED），按竞争重试；并发测试不再吞 Append 错误 | drain 实现子 agent 在 HEAD 上 8 跑 3 挂复现；此前只修了 pending 文件名碰撞这一半 | 2026-12-04 |
