# lumen hook 会话采集：设计（阶段一）

**日期**：2026-12-04　**状态**：待用户确认
**分支**：`hook-capture`（自 `collab-c1` 切出，基线 `8eadcbd`）
**参考**：teamai-cli 的 hook 采集子系统（本工作区 `teamai-cli/`，只借设计与覆盖面，不抄代码——它是 TS，lumen 用 Go 重写）
**性质**：新增第五个采集来源（hook），**watcher 路线原样保留**；这是一次对总纲「采集只用 watcher」铁律的**显式修订**，依据是用户 2026-12-04 的直接指令。

## 0. 一页结论

- **做**：`lumen hook` 接收器（常驻二进制的一个子命令，被各 agent 的 hook 调用）、事件 spool（本地 JSONL）、25 个工具的**数据驱动描述表**、`lumen hooks install/remove/status` 安装器（走 `internal/configedit` 显式写入口）、watcher 里的 drain goroutine（把 spool 变成会话上传）。
- **来源约定**：hook 事件合成的会话 `source = "hook-<toolid>"`（如 `hook-cursor`）；`transcript.Source` 的校验从枚举扩为「三个内置 ∨ `hook-<kebab>` 模式」。
- **分工**：有解析器的工具（claude / codex 族、zcode）装 hook 但**不合成会话**（watcher 拥有会话真相，避免一稿两传）；没有解析器的 20 个工具，hook 事件合成的会话是它们**唯一**的采集通道。
- **安全底线**：hook 接收器永远 exit 0（fail-open）、不联网、不在前台做任何慢活；安装只写 lumen 自己的条目（manifest 记账），经用户显式命令驱动；Codex 沙盒下 hook 写不出 spool 的可能性被接受为「事件丢失，不影响 agent」，实测结果列为验收项。
- **不做**（teamai-cli 有、lumen v1 不做）：team hooks、投票/上报、dashboard 推送、前台 additionalContext 注入、POSIX 快路径优化、PreToolUse 拦截。

## 1. 背景与裁决

fork 时代 hook 方案失败并沉淀为总纲铁律 1（「采集只用 watcher」），根因是 **Codex 的 `workspace-write` 沙盒会拦 hook 子进程写家目录与联网**（AGENTS.md Gotchas 第一条）。用户 2026-12-04 指令重开 hook 路线，参考 teamai-cli 的覆盖面。本设计把那次失败当作输入而不是包袱：

1. **hook 是加法**：watcher 与现有 ingest 管线一字不改（`handleIngest` 的事务、三态幂等、脱敏全部复用）。hook 采集只新增「事件产生 → spool → drain → 合成 UnifiedTranscript → 复用 ingest」这一条旁路。
2. **沙盒假设前置**：设计不假设 hook 进程能写 HOME。spool 位置按工具族可配置；Codex 族默认指向 lumen state 目录，若沙盒拦截则该事件丢失（fail-open），实测结论进验收记录——这与协作 spec 把 S-B 降级为验收项 A16 是同一个思路。
3. **安装即显式**：lumen 写用户 agent 配置的唯一写入口仍是 `internal/configedit` + `internal/agentcfg`（约束 7）。hook 安装 = `lumen hooks install`，用户亲手跑；manifest 记账保证卸载只收回自己写的。

## 2. 侦察结论（teamai-cli，2026-12-04 实测）

事实源：侦察报告（对话记录）+ `teamai-cli/src/{tools.ts,builtin-hooks.ts,hooks.ts,hook-handlers.ts,dashboard-collector.ts,...}`。要点：

- **25 个工具**：`claude, codex, codex-internal, claude-internal, tclaude, tcodex, cursor, copilot, joycode, qoder, qoder-cn, kiro, trae, trae-cn, zcode, omp, pi, codebuddy, openclaw, hermes, dsh, workbuddy, opencode, muse, agy`。其中 **trae / trae-cn 连 teamai-cli 也没有 hook 面**（无格式，跳过安装）——「全适配」的边界是其余 23 个。
- **六个配置格式族**：claude-settings 形（claude、claude-internal、tclaude、joycode、qoder、qoder-cn、codebuddy、workbuddy、dsh）、codex-hooks 形（codex、codex-internal、tcodex、muse）、cursor 形、copilot 形、zcode 形、以及五类「生成脚本/扩展」形（kiro、hermes、openclaw、omp/pi/opencode）、agy 单条目形。
- **事件集**：settings 族统一 SessionStart / UserPromptSubmit / PostToolUse(*) / Stop（+SubagentStop/Start/SessionEnd 按工具）；桥接族（kiro/hermes/openclaw/omp/pi/opencode/agy）事件名不同，由适配器归一化。
- **协议**：hook 进程收 stdin JSON，stdout 可回 JSON（lumen 永远不回、不注入），永远 exit 0（`|| true` 兜底）；前台处理极快（teamai 用 detached 后台 + 60s 超时 + 快路径），lumen 的接收器目标是**单进程内完成、<50ms、零网络**。
- **存储**：teamai 用 `~/.teamai/dashboard/events.jsonl`（append + 文件锁 + pending 侧文件 + 压缩）；读侧合并按 sessionId。lumen 的 spool 采纳同样的「JSONL + 锁 + pending 侧文件」骨架，砍掉压缩（drain 会消费掉事件，见 §5）。
- **go 重写相关**：会话 id 派生链（payload session_id → env → pid 兜底）、跨工具去重（读时合并）、fail-open 全包一层、Windows 下的 WMI 脱离作业对象（teamai 为后台派生用；lumen 接收器单进程无后台，**不需要**）。

## 3. 范围

**做**（阶段一）：

1. `internal/hookcap` 新包：事件 schema、会话 id 派生、spool 存储（JSONL + 锁 + pending 侧文件）、**工具描述表**（数据文件 + 校验）。
2. `lumen hook <event> --tool <id>` 接收器子命令：stdin → 归一化事件 → append spool → exit 0。
3. `lumen hooks install|remove|status [--tool <id>]`：按描述表把 lumen 条目写进各工具配置；manifest（`<stateDir>/hooks/managed.json`）记账；卸载只收回自己的条目。
4. watcher 进程内的 drain goroutine：tail spool → 按 sessionId 聚合 → 对无解析器工具合成 `UnifiedTranscript`（source=`hook-<tool>`）→ 复用现有脱敏 + upload；对有解析器工具只消费不合成（v1）。
5. server 端：`Source` 校验扩展；前端/统计零改动（source 只是字符串，GROUP BY 天然兼容）。

**不做**（明确出栈）：trae / trae-cn（teamai 也没有 hook 面）；team hooks / 桥接回注；additionalContext 注入（lumen 的 hook 永远是纯采集）；POSIX 快路径（接收器本身就是单次 <50ms 的进程，无需 bundle 级优化）；hook 事件的 token 计价（v1 只透传 payload 里自报的 token 数，如有）。

## 4. 架构与数据流

```
agent 工具（25 个，按描述表）
  → hook 事件（stdin JSON）→ lumen hook <event> --tool <id>   ← 永远 exit 0，<50ms，零网络
  → <stateDir>/hooks/spool/events.jsonl（append；锁 + pending 侧文件）
lumen watcher（同一进程新增 drain goroutine，每 5s 一轮）
  → 读 spool → 按 (tool, sessionId) 聚合成活跃会话 → 会话静默 10min 或收到 session_end/stop 落定
  → 有解析器？→ 丢弃（watcher 的文件采集拥有真相）日志计数
  → 无解析器？→ 合成 UnifiedTranscript{Source:"hook-<tool>", Messages:[user 提示串, agent 停止尾部]}
  → redact.Redact → watcher.Upload（复用：blob HEAD 去重 + sha256 三态幂等）→ 消费掉已上传事件
lumen-server：不感知来源差异（source 只是字符串）
```

## 5. 数据模型

### 5.1 spool 事件（`events.jsonl` 每行一个 JSON）

```go
type Event struct {
    Version   int    `json:"v"`                  // 1
    Tool      string `json:"tool"`               // 描述表里的 id（kebab）
    Kind      string `json:"kind"`               // session_start|prompt_submit|tool_use|stop|session_end
    SessionID string `json:"sessionId"`          // 派生：payload.session_id → sessionId → conversation_id → env → "pid-<ppid>[-<cwdhash>]"
    Cwd       string `json:"cwd,omitempty"`
    Prompt    string `json:"prompt,omitempty"`   // prompt_submit 的正文；≤2000 字符截断
    ToolName  string `json:"toolName,omitempty"` // tool_use 的工具名（只记名字，不记输入）
    Tail      string `json:"tail,omitempty"`     // stop 时宿主给的 transcript 尾部摘录（如有）；≤500 字符
    Tokens    *int   `json:"tokens,omitempty"`   // 宿主自报 token（多数没有）
    At        int64  `json:"at"`                 // 接收器收到事件的毫秒时间
}
```

派生与截断在接收器完成；spool 里永远是干净、有界的数据。

### 5.2 安装 manifest（`<stateDir>/hooks/managed.json`）

```go
type Managed struct {
    Version int               `json:"v"`
    Entries []ManagedEntry    `json:"entries"`
}
type ManagedEntry struct {
    Tool      string `json:"tool"`
    File      string `json:"file"`      // 绝对路径
    Kind      string `json:"kind"`      // 配置格式族
    InstalledAt int64 `json:"installedAt"`
}
```

只记「这个文件里有 lumen 条目」；条目内识别靠命令里的 `lumen hook ` 前缀标记（与 teamai 的 `[teamai] ` 前缀同思路），卸载时按前缀删行、保他人条目。

### 5.3 Source 扩展

`transcript.Source.Valid()`：`claude-code | codex | zcode | hook-<kebab>`（正则 `^hook-[a-z0-9][a-z0-9-]{0,30}$`）。**描述表是 hook- 前缀合法 id 的语义来源，transcript 包只认模式**——保持 transcript 不依赖上层（与任务标记语法定在 task 的同一理由）。

## 6. 工具描述表（数据，不是代码）

一张 Go 表（`internal/hookcap/tools.go`，纯数据 + 校验测试锁定 25 行），每行：

```go
type ToolSpec struct {
    ID          string   // "cursor"
    Name        string   // 展示名
    HomeEnv     string   // 探测家目录的环境变量（多为空 = 用 HOME 下固定相对路径）
    HomeRel     string   // "~/.cursor"
    DetectRel   string   // 存在性探测的相对路径（该目录存在才装，绝不给没装的工具造目录）
    Format      string   // claude-settings|codex-hooks|cursor|copilot|zcode|claude-file|script-kiro|script-hermes|files-openclaw|ext-omp|ext-pi|ext-opencode|agy-single|none
    Events      string   // 事件名映射档位：claude|cursor|codex|agy|bridge-*（接收器归一化用）
    Project     string   // 项目级配置路径模式（多数支持；v1 只装用户级——见 §9）
    SandboxNote string   // codex/dsh 的沙盒提示
    Synth       bool     // drain 是否为它合成会话（= lumen 无此工具解析器）
}
```

23 个有 hook 面的工具 + `trae` / `trae-cn` 两行 `Format:"none"`（显式记录「不支持」，防止将来误加）。格式族与配置路径逐字对照侦察报告 §3 的表（claude 形 `~/.claude/settings.json`；codex 形 `~/.codex/hooks.json`；cursor `~/.cursor/hooks.json`；copilot `~/.copilot/hooks/teamai.json`；zcode `~/.zcode/cli/config.json` 的 `hooks.events`；kiro `<dir>/lumen.json`；hermes `<dir>/hooks/lumen.sh` + `config.yaml`；openclaw `<workspace>/hooks/…`；omp/pi/opencode 生成扩展；agy `~/.gemini/config/hooks.json` 单条目；muse `~/.config/muse/settings.json`）。

**v1 只装用户级**（project 级路径留字段不做）：项目级写入会碰团队共享文件与信任门（codex project trust），风险密度高，收益低。

## 7. 接收器协议（`lumen hook`）

- 调用形（安装器写进各工具配置的命令）：`"<lumen.exe 路径>" hook <event> --tool <id>`；claude 族沿用宿主惯例包 `bash -lc "… 2>/dev/null" || true`；codex 族用 `commandWindows`/`command` 双字段；zcode 用 `type:"process"` argv；扩展族生成脚本内 spawn。
- stdin：一次读完（500ms EOF 守护，防不关 stdin 的宿主）；非对象 JSON → 丢弃（事件仍记一行 `kind:"unknown"`？——不，直接丢，记 debug 日志）。
- 事件名归一化：`hook_event_name` PascalCase/camelCase/kebab 全收；agy 的 `afterAgent`/`beforeAgent`、cursor 的 `beforeSubmitPrompt` 等按描述表 `Events` 档位映射到五种 kind；映射不到 → 丢弃。
- **永远 exit 0**；任何错误只写 stderr（多数宿主忽略）。零网络、零子进程。
- 幂等去重不做在接收器（宿主重试极罕见；drain 侧按 (tool,sessionId,kind,at) 精确去重）。

## 8. 安装器（`lumen hooks install|remove|status`）

- 逐工具：探测 `DetectRel` 存在才动；`configedit` 家族做最小改动（JSON 两级键 splice / TOML 表 splice / 生成文件全量写）；写前备份沿用 configedit 既有行为。
- codex 特有：写 `hooks.json` 后必须重跑信任登记（teamai 的 `codex app-server` 信任门同款）——v1 先检测并提示用户手动信任，自动信任列为验收项实测后定。
- 幂等：manifest + 条目前缀双确认；重复安装 = 无操作；`remove` 只删 lumen 前缀条目，manifest 清空该工具。
- `status`：每工具一行「已装/未装/工具不存在/格式不支持」。

## 9. drain 与合成

- watcher 进程新增 goroutine（分享循环同款纪律：失败只记日志不拖累采集）。
- 聚合：以 (tool, sessionId) 为会话键；`prompt_submit` 追加用户消息；`tool_use` 计数；`stop` 落定一轮（合成一稿）；`session_end` 强制落定并关闭会话；10 分钟静默自动落定。
- 合成：`UnifiedTranscript{ID: tool+"-"+sessionID 的 sha256 前 16, Source: "hook-"+tool, Cwd, MessageCount, UserMsgCount, TokenUsage(自报或 0), Messages: [每条 prompt 一条 MsgUser；stop 的 Tail（若有）一条 MsgAgent]}`。sha256 幂等键 = 对聚合内容的规范化哈希——同会话再无新事件就不会重传。
- 有解析器工具（claude、codex、codex-internal、tclaude、tcodex、zcode、joycode? ——以描述表 `Synth:false` 为准）：事件只计数不合成，日志一行。
- 脱敏：合成稿走 `redact.Redact`（密钥正则扫 Text），与 watcher 同一函数，无新路径。

## 10. 安全与隐私

- hook 接收器是攻击面最小化的小程序：只读 stdin、只写 spool、永不回 stdout JSON、永不拦截 agent。
- spool 数据留在本机；上传走 watcher 既有的「默认脱敏 + 用户已登录」路径；prompt 全文上传与现有会话上传同密级（本来就是采集产品的语义）。
- 安装器不给未安装的工具造目录；不动他人条目；卸载幂等可回滚。

## 11. 测试策略（T）与验收（A）

- T1 描述表锁定测试：25 行、格式族分布、trae=none、Synth 集合与解析器清单互斥。
- T2 事件归一化：五种 kind × 六个事件档位的映射表；未知事件丢弃；截断边界（2000/500）。
- T3 spool 并发：双写者争锁退化为 pending 侧文件，读侧合并去重（借 teamai 的语义，Go 实现）。
- T4 合成：prompt/stop 聚合 → UnifiedTranscript 字段逐项断言；sha256 幂等键稳定。
- T5 安装器：每个格式族一条黄金文件测试（claude/codex/cursor/copilot/zcode/扩展），断言「只动自己条目、他人条目原样」；卸载幂等。
- T6 Source 校验：`hook-cursor` 过、`hook-` 空名拒、`HOOK-CLA` 拒、内置三值不回归。
- T7 drain→ingest 集成（api 包测试夹具）：spool 注入事件 → drain → fake 上传 → transcript 行 source=`hook-cursor`。
- A1 真实进程全流程（§12）：隔离 HOME + 真安装器 → 真 `lumen hook` 二进制喂事件 → 真 watcher drain → 真服务端入库 → 会话在 `source=hook-cursor` 下可见。
- A2 Codex 沙盒实测：在 workspace-write 下触发 codex hook，记录事件是否丢失——结果无论如何都写进验收记录（这是铁律 1 的原始场景，必须留给实测下结论）。
- A3 卸载回滚：装 → 卸 → 两家配置与基线逐字节一致（除时间戳类字段）。

## 12. 全流程测试脚本

`scripts/hook-capture-smoke.sh`：起隔离服务端 + 隔离 HOME → `lumen hooks install --tool cursor`（真写 `~/.cursor/hooks.json`）→ 用真二进制 `lumen hook prompt_submit --tool cursor` 喂三条事件 → `lumen hook stop` → 跑 watcher `--once`（drain 合成上传）→ curl 断言服务器上 `source=hook-cursor` 的会话含 prompt 文本 → `lumen hooks remove` → 配置回滚断言 → 末行 `ok`。

## 13. 计划

单计划即可（Go 单仓、无网页）：`plans/2026-12-04-lumen-hook-capture.md`，任务分组——① hookcap 包（schema/描述表/spool/接收器）② 安装器与 manifest ③ Source 扩展与 drain 合成 ④ 冒烟脚本与文档。每个任务先写失败测试。
