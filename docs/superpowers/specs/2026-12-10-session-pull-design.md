# 会话同步到本地 Codex（`lumen pull`）

**日期**：2026-12-10　　**状态**：设计已确认（用户 2026-12-10 批准；v1 只做 Codex → Codex）
**前置**：会话详情（`internal/api/read_handlers.go`）、归一化格式与 Codex 解析器（`internal/transcript`、`internal/transcript/codex`）、桌面壳本机界面服务（`internal/uiconsole`）
**一句话**：在会话详情页点「同步到本地」（或 `lumen pull <会话行 id>`），lumen 用当前登录用户的凭据取回归一化会话，在本机把它逆转换成 Codex 原生的 rollout 文件写进 `$CODEX_HOME/sessions/`；之后在本机 Codex 里 `codex resume` 接着聊。服务端零改动。

## 0. 一页结论

- **服务端零改动。** 数据走现成的 `GET /api/transcripts/{id}`，用同步者自己的凭据：看得到的会话才同步得了，权限不扩大。
- **逆转换在本机做。** 服务端只存归一化后的 `UnifiedTranscript`（脱敏、路径相对化），原始 rollout 不保留，所以同步时在 B 的机器上把它反向构建成 rollout。
- **落点**：`$CODEX_HOME/sessions/<YYYY/MM/DD>/rollout-<YYYY-MM-DDTHH-MM-SS>-<新线程 id>.jsonl`（`$CODEX_HOME` 未设 = `~/.codex`；目录与文件名的日期时间取**本地时间**，与 Codex 自己写的文件一致）。先写临时文件再改名，永远新建，不覆盖、不追加。
- **只带对话，不带配置。** A 的模型、provider、沙箱、审批策略、系统指令一律不写；续聊全用 B 本机 Codex 的配置。唯一例外是 `model_provider`，取 B 自己 `config.toml` 的值（缺省 `"openai"`）——不写它 resume 直接报 `modelProviderNotConfigured`；而且它必须是 B **当前配置**里的值：实测会话列表只显示 provider 在当前配置里的会话，照抄 A 的 provider，这条会话在列表里就看不到。
- **格式**是 Codex 0.174 的 legacy 双轨：`response_item` 给模型、`event_msg` 给界面。已在本机真实 Codex（0.174.0-alpha.17）的隔离 `CODEX_HOME` 里验证：会话列表可见、历史轮次可见、`resume` 后模型收到完整历史、Codex 开着时新文件也会被扫到（不用重启）。
- **入口**：详情页按钮（仅桌面壳内、仅 Codex 会话）和 CLI `lumen pull`，走同一条实现链 `internal/pull`。
- **同步出来的会话会被 B 自己的采集当成 B 的新会话上传**（0 tokens），B 续聊的内容由此回到平台。
- **不做**：跨软件转换（Codex ↔ Claude Code ↔ ZCode）、图片、推送到别人的机器、增量更新已同步的会话、合并两端各自续聊的内容。

## 1. 背景

团队里 A 用 Codex 分析过一个问题，会话已经被 lumen 采集并展示在平台上。B 看完详情想接着做——现在是把结论复制出来、新开一个会话重新交代背景。

agent 的会话是本机文件（Codex 是 `$CODEX_HOME/sessions/` 下的 rollout JSONL），所以「接着聊」在技术上就是：把平台上的会话在 B 的机器上还原成一份 Codex 认识的 rollout。难点只有一个——平台存的不是原文：

- 采集时 rollout 被**归一化**成 `UnifiedTranscript`（统一的 user / agent / thinking / tool-call 消息），原始文件不上传；
- 归一化时做了脱敏（密钥换成占位符）、工具名改写（`exec_command` → `Bash`）、路径相对化；
- 原始 rollout 里还混着 A 的模型、provider、沙箱策略、审批策略、系统指令——这些是 A 的运行环境，不该跟着会话走。

## 2. 目标与非目标

| # | 目标 | 怎么算达成 |
|---|---|---|
| G1 | B 能把 A 的 Codex 会话同步到本机 Codex 并继续对话 | 同步后 Codex 会话列表里能看到，打开后历史完整；发新消息时模型收到完整历史并能据此回答 |
| G2 | 权限不扩大 | 只能同步 B 自己有权查看的会话；无权查看的会话返回 404，与网页一致 |
| G3 | 不带 A 的运行配置 | 文件里没有 A 的模型、provider、沙箱、审批策略、系统指令；续聊用 B 本机配置 |
| G4 | 不破坏本机已有会话 | 永远新建文件，不覆盖、不追加任何已有 rollout |
| G5 | 两个入口一条实现链 | 详情页与 CLI 都调 `internal/pull`，转换只有一处 |
| G6 | 失败说得清 | 目录不存在、会话太大、服务器连不上、未登录等都有明确的人话提示 |

**非目标**：跨软件转换；同步图片；把本机会话推送到别人的机器；对已同步的会话做增量更新；合并「A 在平台上继续聊」与「B 在本机继续聊」两条线；把同步出来的会话再关联回原会话（平台上它们是两条独立会话）。

## 3. 决策

| # | 决策 | 状态 | 理由 |
|---|---|---|---|
| D1 | 同步时在 B 的机器上逆转换 | 用户确认 | 服务端没有原文；在本机转换则服务端零改动，凭据模型不变（谁同步谁取数） |
| D2 | v1 只支持 Codex → Codex | 用户确认 | 需求明确「目前只做同一软件的同步」；其他来源的详情页不出入口 |
| D3 | 用 legacy 双轨格式 | 已定（实测） | alpha.17 上 legacy 历史的界面轮次只认 legacy 事件；只写 `response_item` 的话历史在界面上不可见 |
| D4 | 每次同步生成新的线程 id（随机 UUIDv4） | 已定 | 不冒充 A 的原会话 id；同一会话同步两次得到两条独立会话，互不影响 |
| D5 | 不写 `turn_context`、`base_instructions`、`token_count` | 已定（实测） | 前两者会把 A 的模型/沙箱/审批/系统指令带过来；省略后 Codex 在 resume 时用本机配置补齐 |
| D6 | `model_provider` 取 B 的 `config.toml`，缺省 `"openai"` | 已定（实测） | 会话元数据里的 provider 被原样使用；缺它 resume 报 `modelProviderNotConfigured`；provider 不在当前配置里的会话不进会话列表（Codex 按已配置的 provider 过滤）——所以不能照抄 A 的 |
| D7 | 路径与文件名用本地时间，行内时间戳用 UTC 毫秒 | 已定（读 Codex 源码） | `precompute_new_rollout_path` 用 `now_local()`，行内时间戳用 `now_utc()` |
| D8 | 同步账本放 `<状态目录>/pull-ledger.json` | 建议 | 不进 `state.db`：那个库被壳长期打开着，且注销时会清 kv；「本机已有这份会话」与登录身份无关 |
| D9 | 重建后的文件上限 64 MiB | 建议 | 正常会话几 MB 以内；超限说明源头异常，直接拒绝而不是写一个 Codex 也读不动的文件 |
| D10 | 目录建议 = 会话原目录（本机存在时）+ 本机用过的同仓库目录 | 建议 | 多数情况下 B 要的就是这两者之一，省去手输绝对路径 |
| D11 | 工具调用在界面上呈现为 `server=lumen` 的 MCP 工具卡 | 已定（实测） | legacy 界面只显示 `mcp_tool_call_begin/end` 的工具卡；`exec_command_*` 事件在这个版本上不显示 |
| D12 | 入口只在桌面壳内出现 | 已定 | 写本机文件只能在壳或 CLI 里做；服务器网页没有本机通道 |

## 4. 转换规则（`codex.BuildRollout`）

实现放 `internal/transcript/codex/build.go`，与正向解析器同包。

```go
type BuildOptions struct {
	ThreadID      string    // 必填：新线程 id（UUID）
	Cwd           string    // 必填：绝对路径
	ModelProvider string    // 必填：B 的 provider
	Author        string    // 原作者用户名，写进同步标记；可空
	SyncedAt      time.Time // 同步时间，写进同步标记；零值取 time.Now
}
type Built struct {
	Data     []byte
	ThreadID string
	Turns    int
	Messages int
	Images   int
	Notes    []string // 人话提示：图片未同步
}
func BuildRollout(tr *transcript.UnifiedTranscript, opts BuildOptions) (*Built, error)
```

### 4.1 文件头

第一行是 `session_meta`，只有这 7 个字段：

```json
{"timestamp":"2026-12-10T03:00:00.000Z","type":"session_meta","payload":{"id":"<线程 id>","timestamp":"2026-12-10T03:00:00.000Z","cwd":"C:\\work\\demo","originator":"lumen","cli_version":"0.0.0","source":"cli","model_provider":"openai"}}
```

- `cwd` 是 B 选定的目录（原生路径写法，Windows 带反斜杠）。
- `originator` 固定 `"lumen"`：在 Codex 里能认出这是 lumen 同步来的会话。
- `source` 固定 `"cli"`：Codex 的会话列表只收它认识的来源，自定义来源会被过滤掉。
- `cli_version` 固定 `"0.0.0"`：只填能通过版本号解析的占位值。
- 不写 `base_instructions`、`instructions`、`git`、`history_mode`（缺省即 legacy）。

### 4.2 轮次切分

- 遇到 `user` 消息开一个新轮次；第一条 `user` 之前的消息（少见）归入第 1 轮，该轮不写 `user_message`。
- 每个轮次：`task_started` 开头，`task_complete` 结尾；`turn_id` 是按消息时间生成的 UUIDv7。
- 一条两轮的会话长这样（`timestamp` 略）：

```text
{"type":"event_msg","payload":{"type":"task_started","turn_id":"<turn-1>","started_at":1796881200,"model_context_window":null}}
{"type":"event_msg","payload":{"type":"user_message","message":"帮我看看 main.go"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"帮我看看 main.go"}]}}
{"type":"event_msg","payload":{"type":"agent_reasoning","text":"先读文件"}}
{"type":"response_item","payload":{"type":"function_call","call_id":"call_<24hex>","name":"Read","arguments":"{\"file_path\":\"main.go\"}"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_<24hex>","output":"package main…"}}
{"type":"event_msg","payload":{"type":"mcp_tool_call_begin","call_id":"call_<24hex>","turn_id":"<turn-1>","invocation":{"server":"lumen","tool":"Read","arguments":{"file_path":"main.go"}}}}
{"type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"call_<24hex>","turn_id":"<turn-1>","invocation":{…},"duration":{"secs":0,"nanos":1000000},"result":{"Ok":{"content":[{"type":"text","text":"package main…"}]}}}}
{"type":"event_msg","payload":{"type":"agent_message","message":"入口在第 12 行"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"入口在第 12 行"}]}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"<turn-1>","last_agent_message":"入口在第 12 行","started_at":1796881200,"completed_at":1796881205,"duration_ms":5000}}
```

### 4.3 每类消息怎么写

归一化格式有六种消息类型；Codex 会话只会出现前四种，后两种是兜底：

| 归一化消息 | 给模型（`response_item`） | 给界面（`event_msg`） |
|---|---|---|
| `user` | `message` role=user，`input_text` | `user_message` |
| `thinking` | 不写 | `agent_reasoning` |
| `agent` | `message` role=assistant，`output_text` | `agent_message` |
| `tool-call`（Bash） | `function_call`，`name=exec_command`，`arguments={"cmd":…,"description":…}` | `mcp_tool_call_begin/end`，`tool=exec_command`，`arguments` 同模型侧 |
| `tool-call`（其他工具） | `function_call`，`name=<归一化工具名>`，`arguments=<Input>` | 同上，`tool=<归一化工具名>` |
| `command` | 按 `user` 写 | 按 `user` 写 |
| `compaction-summary` | 不写 | 不写 |

一次工具调用和它的结果是**同一条** `tool-call` 消息（`Input` + `Output` / `Error`），不需要配对。四行连着写，顺序固定：`function_call` → `function_call_output` → `mcp_tool_call_begin` → `mcp_tool_call_end`。

- `arguments`：`Input` 是 JSON 对象就取它的紧凑文本；是别的 JSON（自定义工具的字符串入参）包成 `{"input":<原值>}`；为空用 `{}`。Bash 的 `command` 改名为 `cmd`，其余字段（如 `description`）原样带过去。
- **每个 `function_call` 后面必须紧跟它的 `function_call_output`**——缺了的话，B 发第一条消息时模型接口会直接拒绝整个请求。
- `function_call_output.output` 恒为字符串：
  - Bash：`{"stdout":…,"stderr":…,"metadata":{"exit_code":…,"duration_seconds":…}}` 的文本，缺省的段省略。这是 Codex 旧版 shell 输出的对象格式：这条会话被再次采集时，正向解析器只认它，四个字段才能原样还原。
  - 其他工具：`Output` 是 JSON 字符串就写它的内容，否则写紧凑 JSON；`Error` 非空时写错误文本。
  - 没有输出（如 `Write`，或调用发出后会话就中断了）：写空串。
- 界面卡片上的文本：Bash 取 `stdout`（有 `stderr` 时另起一行接上），其他工具同 `output`；`Error` 非空时 `result` 为 `{"Err":…}`。
- `call_id` 为 `call_` + 24 位十六进制，由（线程 id，调用序号）散列得到，文件内唯一且可复现。

### 4.4 时间戳

- 行内 `timestamp` 与 `session_meta.timestamp`：UTC，`YYYY-MM-DDTHH-MM-SS.mmmZ`。
- 会话起始时间取 `SessionTimes()` 的 `start`（消息时间的最小值与顶层时间的包络）；为零值时用 `SyncedAt`。文件路径上的本地时间由它换算。
- 各行时间取对应消息的 `Timestamp`，保证单调不减；消息没有时间就沿用上一行加 1 秒。
- `started_at` / `completed_at` 是 unix 秒；`duration_ms` 是两者之差（毫秒，不小于 0）。

### 4.5 图片

- 消息里的图片一律不同步（`user`、`agent`、工具输出里的都算），只同步文字与其他字段；图片总数记进 `Notes`。
- 工具输出里的图片引用只是 JSON 里的字段，原样保留（B 打不开也不影响对话）。

### 4.6 同步标记

最后一轮的 `task_complete` 之前，补一条**只给界面**的 `agent_message`：

```text
<LUMEN SESSION SYNCED>
本会话由 lumen 从团队平台同步而来（来自 @alice，2026-12-10 12:00），可以在这里继续对话。
```

- 不进模型历史（没有对应的 `response_item`），不影响 B 续聊时的上下文。
- `task_complete.last_agent_message` 仍取该轮真实的最后一条助手消息。
- 首行是稳定的 ASCII 标记，便于在文件里检索。

## 5. 落盘（`internal/pull`）

### 5.1 流程

`pull.Deps.Codex(ctx, host, token, transcriptID, cwd)`：

1. 参数、目录、Codex home 三样便宜的检查放在取数之前——目录不对或本机没装 Codex 时不白等一次下载：缺 `transcriptID` / `cwd` → `bad_request`；目录不是本机已有的目录 → `dir_not_found`；Codex home 不存在 → `codex_home_missing`。
2. 用 B 的凭据取 `GET /api/transcripts/{id}`（`client.FetchTranscript`，2 分钟超时，响应体上限 256 MiB）。404 原样透出——会话不存在和无权查看在服务端就是同一个应答。
3. `Source` 不是 `codex` → `source_unsupported`。
4. 账本里已有（服务器, 会话行 id, `sha256`）且文件还在 → 直接返回原结果，`AlreadySynced=true`，不写文件。
5. `codex.BuildRollout` 重建；没有任何可同步的消息（为空，或只有思考）→ `empty_transcript`；超过 64 MiB → `too_large`。
6. 算落点；落点已存在 → `already_exists`，不覆盖；否则原子写入。
7. 追加账本；返回 `Result`。

`transcriptID` 是**会话行 id**（`TranscriptRow.ID`，即详情页地址 `/t/<id>` 里那一个），不是原始会话的 `transcriptId`。

### 5.2 Codex home 与 provider

- home：`$CODEX_HOME` 非空取它；否则 agent 配置里的 Codex 目录（`agentcfg`，缺省 `~/.codex`）。目录不存在 → `codex_home_missing`（Codex 从没在这台机器上跑过，不替它创建半个 home）；存在但没有 `sessions/` 则创建。
  - **设了 `$CODEX_HOME` 时有一个缺口**：本机采集（`agentcfg`）有意不读 `CODEX_HOME`，只看 `~/.codex`。所以同步出来的会话 Codex 读得到、却不会被再次上传。没设 `CODEX_HOME` 时两边是同一个目录，没有这个问题。这次没有为此改 `agentcfg`——那会改变现有采集的范围。
- provider：读 `<home>/config.toml` 根表的 `model_provider`。文件不存在、读取失败或没配都用 `"openai"`。
  - 必须读 B 自己的：Codex 的会话列表按「当前配置里有哪些 provider」过滤，`session_meta.model_provider` 不在其中的会话不显示。端到端验收时踩到过——会话里的 provider 与验收用的配置不一致，`thread/list` 就是空的。

### 5.3 目录校验

- 接受 `~` 开头的路径（用当前用户家目录展开），其余必须是绝对路径；统一 `filepath.Clean`。
- 必须是已存在的目录（跟随符号链接判断），否则 `dir_not_found`。Codex 自己不校验 `cwd` 是否存在，这里必须拦：否则 B 一续聊就落在一个不存在的目录里。

### 5.4 原子写

- 落点：`<home>/sessions/<YYYY>/<MM>/<DD>/rollout-<YYYY-MM-DDTHH-MM-SS>-<线程 id>.jsonl`，日期时间取会话起始时间的本地时间。
- 同目录写 `.lumen-tmp` 结尾的临时文件，`fsync` 后改名到位；任何一步失败都删掉临时文件。临时文件名不以 `.jsonl` 结尾，Codex 的扫描不会读到半截文件。
- 目标已存在（线程 id 撞车，实际不会发生）→ `already_exists`，不覆盖。

### 5.5 账本

`<状态目录>/pull-ledger.json`（状态目录 = `watcher.StateDir()`，Windows 在 `%LOCALAPPDATA%\lumen`）：

```json
[{"host":"https://lumen.example","transcriptId":"<会话行 id>","sha256":"…","threadId":"…","path":"…","cwd":"…","syncedAt":"2026-12-10T12:00:00+08:00"}]
```

- 每条记录最新的排最前，最多 200 条；同一个（服务器, 会话行 id）只留最新一条。
- 账本写失败不算同步失败：文件已经到位，结果里带一条提示。

### 5.6 目录建议

`pull.Preview(ctx, deps, host, token, transcriptID)` 取同一份详情，算出：

1. **会话原目录**：详情里的 `cwd` 在原作者家目录之下时是 `~` 折叠的展示格式（归一化时做的），用 B 的家目录展开；不在其下时就是原始的绝对路径。两种都要求在本机存在且是目录才给出（`reason: "own-path"`）。
2. **同仓库目录**：`watcher.Discover` 扫本机三家 agent 的会话，取工作目录去重后最多看 40 个；用 `watcher.ResolveRepoID` 读 git origin，与会话的 `Git.Repo` 相同的给出（`reason: "same-repo"`，按最近使用排序）。会话没有仓库（`Git.Repo` 为空）则没有这一类。

两类命中同一目录时只留前者。另外带上该会话行在账本里的记录，以及它的 `sha256` 是否仍是当前值。

## 6. 本机接口

两个端点注册在壳的本机服务（`internal/uiconsole`），进 `LocalAPIPaths()`（路由守卫测试自动覆盖），服务端没有对应路由。

### 6.1 `GET /api/pull/preview?transcriptId=<会话行 id>`

```json
{
  "supported": true,
  "source": "codex",
  "suggestions": [{"cwd": "C:\\work\\lumen", "reason": "same-repo"}],
  "synced": {"threadId": "…", "path": "…", "cwd": "…", "syncedAt": "2026-12-10T12:00:00+08:00", "current": false},
  "images": 2
}
```

- 来源不支持时 `supported=false`、`reason=source_unsupported`、`suggestions` 为空，仍是 200。
- `synced` 没有记录时为 `null`；`current=false` 表示平台上的会话在同步之后又更新过。
- `images` 是会话里的图片总数，前端据此提示「图片不同步」。

### 6.2 `POST /api/pull`

请求 `{"transcriptId":"<会话行 id>","cwd":"<目录>"}`，成功返回：

```json
{"threadId":"…","path":"…","cwd":"…","resumeCommand":"codex resume …","alreadySynced":false,"turns":12,"messages":37,"imagesSkipped":2,"notes":["图片 2 张未同步"],"syncedAt":"2026-12-10T12:00:00+08:00"}
```

### 6.3 错误码

两个端点共用；非 2xx 应答是 `{"error":"<码>","message":"<人话>"}`。

| 码 | HTTP | 场景 |
|---|---|---|
| `bad_request` | 400 | 缺 `transcriptId` 或 `cwd` |
| `not_logged_in` | 401 | 本机没有登录态 |
| `not_found` | 404 | 会话不存在或无权查看（服务端应答原样透出） |
| `source_unsupported` | 400 | 不是 Codex 会话 |
| `too_large` | 413 | 重建结果超过 64 MiB |
| `empty_transcript` | 422 | 会话里没有可同步的消息（为空，或只有思考） |
| `dir_not_found` | 400 | 目录不存在，或不是绝对路径 |
| `codex_home_missing` | 412 | 本机没有 Codex home |
| `already_exists` | 409 | 落点文件已存在 |
| `server_error` | 502 | 服务器返回其他错误（如 500） |
| `server_unreachable` | 502 | 服务器连不上 / 应答不是 JSON |
| `internal` | 500 | 其他 |

壳的 `Opts` 增加两个注入项 `PullPreview` / `PullCodex`；没有注入时端点答 500 `not_configured`（与壳内登录类端点同一口径）。

## 7. CLI

```text
lumen pull <会话行 id> [--cwd <目录>]
```

- 没给 `--cwd`：目录建议恰好一个就用它；没有或多个都报错并列出候选，让用户带 `--cwd` 重来。
- 成功输出线程 id、文件路径和 `codex resume <id>`，并提示这条会话会被本机采集作为自己的会话上传。
- 未登录走现有的 `requireAuth()`。

## 8. 前端

### 8.1 入口

详情页头部操作区，分享按钮旁加「同步到本地」。**仅当** `inShell && d.source === "codex"` 时出现：服务器网页写不了本机文件，其他来源 v1 不支持。

### 8.2 对话框（`web/src/components/PullDialog.tsx`）

```text
┌ 同步到本地 Codex ─────────────────────────────── ✕ ┐
│ 会把这条会话写进本机的 Codex，生成一条新会话；      │
│ 原作者的会话不受影响。                             │
│                                                    │
│ 工作目录                                           │
│ ● C:\work\lumen          同一仓库                  │
│ ○ C:\Users\b\lumen       会话原目录                │
│ ○ 其他目录…  [ C:\some\dir                      ] │
│                                                    │
│ 续聊用你本机 Codex 的模型、沙箱与审批策略。        │
│ 图片不同步（2 张）。                               │
│                              [ 取消 ]  [ 同步 ]    │
└────────────────────────────────────────────────────┘
```

- 打开时拉 preview：加载中显示骨架；失败显示错误和重试。
- 没有目录建议时默认选中「其他目录」，输入框为空，「同步」置灰直到填了内容。
- 账本里有记录时多一行提示：`current=false`（平台上的内容此后有更新）→「你之前同步过这条会话，平台上的内容此后有更新；这次会再生成一条新会话。」；`current=true` →「这条会话你已经同步过，再同步不会生成新会话。」
- 成功后换成结果视图：`codex resume <id>` + 复制按钮、工作目录、文件路径（等宽、截断、`title` 里放全文）、`Notes` 列表，以及一句「打开 Codex 的会话列表就能看到它」。
- 失败用 `describePullError()`（`web/src/lib/pull.ts`）显示人话：端点带了人话就用它，已知错误码给固定文案，其余回落到 `ApiError.describe()`。错误留在对话框里，可以重试。

### 8.3 类型

`web/src/types.ts` 增加 `PullSuggestion`、`PullSyncedInfo`、`PullPreview`、`PullResult`，字段与 §6 一致。

## 9. 错误与边界

| 场景 | 行为 |
|---|---|
| 会话无权查看 | 服务端 404 透出；前端显示「会话不存在或无权查看」 |
| 会话在同步之后又更新了 | 不增量、不覆盖：再同步生成一条新会话；preview 里 `current=false`，对话框给出提示 |
| 同一会话原样同步两次 | 第二次直接返回第一次的结果，不写文件 |
| 上次同步的文件被用户删了 | 当作没同步过，重新写一个新文件 |
| 本机没有 `~/.codex` | `codex_home_missing`，提示先打开一次 Codex |
| `config.toml` 里没配 provider | 用 `"openai"` |
| 同步者设了 `$CODEX_HOME` | 会话写进 `$CODEX_HOME/sessions`（Codex 从那里读）；但本机采集不读 `CODEX_HOME`，这条会话不会再被上传（§5.2） |
| B 和 A 的机器路径不一样 | 会话原目录在本机不存在就不出现在建议里；B 选一个本机目录 |
| 归一化时丢失的内容 | 空白被折叠、密钥是占位符、重建的 Read/Write/Edit/Grep 找不回原始命令——照归一化结果同步，不猜 |
| 会话不是以用户消息开头（极少见） | 第一轮没有用户消息；Codex 会话列表的预览可能为空，`codex resume <id>` 不受影响 |
| 同步出来的会话被再次采集 | 正常现象：B 的 watcher 把它当 B 的新会话上传（实测：跑一轮采集，服务端多出一条 B 名下的会话，线程 id 就是同步出来的那个）。同步标记和思考过程都**不会**回到平台——两者只写了界面事件，而正向解析器只读 `response_item`（`TestBuildRoundTrip` 钉住了这一点）。平台上这条会话因此是一份不含思考的纯对话拷贝 |
| B 再把它同步给别人 | 可行：每一跳都是上一跳的忠实拷贝，会再多一条同步标记 |
| CLI 与壳同时写账本 | 后写覆盖先写；最坏情况丢一条记录，后果只是下次可能多写一个重复文件 |
| 64 MiB 以上的会话 | 拒绝，`too_large` |

## 10. 已知限制

- **图片不同步。** 归一化格式里图片只是 blob 引用，v1 不还原。
- **思考过程只给界面看。** `agent_reasoning` 只是界面事件，不进模型历史：既避免把没有加密内容的推理项回放给模型接口，续聊的输入也更短。这条会话被再次采集时，思考过程不会回到平台。同步标记同理（只给本机界面看），也不会回到平台。
- **工具卡片的呈现与原生不同。** 同步过来的工具调用显示为 `server=lumen` 的 MCP 工具卡；另外按实测，本机 Codex 版本对 legacy 历史的线程不显示它自己的命令执行卡片——这是 Codex 对旧格式会话的既有行为，与 lumen 无关，模型侧不受影响。
- **不关联回原会话。** 平台上 A 的会话和 B 同步后采集上来的会话是两条记录。
- **用户消息里的空白在采集时就被折叠了**，同步无法还原（既有行为，不在本次范围）。
- **设了 `$CODEX_HOME` 的机器上，同步出来的会话不会再被采集。** 写入跟着 Codex 走（`$CODEX_HOME`），采集目前只看 `~/.codex`（§5.2）。

## 11. 测试

### 11.1 Go

- `internal/transcript/codex/build_test.go`
  - 逐类消息的行形态（表驱动）；轮次切分；`session_meta` 恰好 7 个字段；没有 `turn_context` / `base_instructions` / `token_count`。
  - 工具调用四行连写；Bash 的入参改名与输出对象格式；自定义工具的字符串入参；没有输出时写空串；每行 JSON 合法、每个 `function_call` 后面都跟着同 `call_id` 的 `function_call_output`。
  - 时间戳单调不减；UTC 毫秒格式。
  - **往返**：`Convert(BuildRollout(tr))` 得到的消息序列与原会话逐条一致（`thinking` 除外，它只写界面事件）——类型、工具名、`Input` 相同；`Output` 除下面两处外相同：Bash 的四个字段原样还原，文件内容本身是合法 JSON 的 `Read` 输出会从字符串变成对象（正向解析器的既有启发式）。
  - 图片计数与 `Notes`；同步标记只在最后一轮且没有 `response_item`。
- `internal/pull/pull_test.go`、`install_test.go`、`deps_test.go`（依赖全部注入：`httptest` 服务器、临时 home、临时状态目录）
  - 落点路径与文件名；`CODEX_HOME` 优先；provider 读取与缺省；目录校验（不存在、相对路径、`~` 展开）。
  - 幂等（同 sha 不重写；文件被删后重写）；sha 变化后写新文件；账本的读写、截断、写失败降级。
  - 错误码：404 透出、`source_unsupported`、`too_large`、`empty_transcript`、`codex_home_missing`、`server_unreachable`。
  - 目录建议：原目录存在/不存在（`~` 折叠与绝对路径两种形态）、同仓库命中、去重与排序。
- `internal/uiconsole`：preview 与 pull 两个端点（成功、`supported=false`、未注入时 500 `not_configured`、错误码到 HTTP 状态的映射）；`LocalAPIPaths` 守卫测试自动覆盖新路由。
- `cmd/lumen`：参数解析 `parsePullArgs`（`--cwd X`、`--cwd=X`、`-h`、多余的位置参数、未知选项——不用 `flag`，它遇到第一个位置参数就停）；`--cwd` 缺省时的候选选择（0 个 / 1 个 / 多个）；结果输出。

### 11.2 前端

- `tsc --noEmit` + `vite build`。
- 手工验收见 §13。

### 11.3 真实 Codex 端到端

自动测试不依赖 Codex 二进制。上线前在隔离的 `CODEX_HOME`（不带任何模型密钥，模型端点用本地假服务）里用本机 Codex 跑一遍：`lumen pull` 落盘 → `thread/list` 能列出来 → `thread/turns/list` 轮次完整 → `resume` 后发新消息，假端点收到的模型输入里是完整历史 → `codex exec resume` 可用；两条路径的模型请求里 `model` 都是本机配置的那个。脚本：`scripts/session-pull-smoke.sh`（隔离环境全流程：上传 / 分享 / 权限 / 落盘文件 / 幂等 / 目录 / 账本 / 同步出来的会话被再次采集，设 `CODEX_EXE` 时末尾调下一个脚本）与 `scripts/session-pull-codex-e2e.mjs`（驱动真实 Codex 的 app-server 与 CLI；拒绝真实的 `~/.codex`）。本机实测结果记在 `notes/2026-12-10-session-pull-acceptance.md`。

## 12. 实施顺序

1. `codex.BuildRollout` + 测试（含往返）。
2. `client.FetchTranscript`；`internal/pull`（校验、落盘、账本、目录建议）+ 测试。
3. 壳的本机端点 + `LocalAPIPaths` + 测试；`cmd_ui.go` 接线。
4. `lumen pull` + `main.go` 命令表与帮助。
5. 前端：`types.ts`、`PullDialog`、`Detail.tsx` 入口。
6. `scripts/session-pull-smoke.sh`：隔离环境里走通「A 登录上传 → 分享 → B 登录 `lumen pull` → 校验文件 / 账本 / 幂等 / 错误分支」。
7. 真实 Codex 端到端；全量回归；更新 `USAGE.md`（§4.3、§11、§13）。

`Detail.tsx`、`types.ts`、`USAGE.md` 与 `collab-stage2` 正在改的内容有交集，这几处的改动压到最小，方便之后合并。

实现落在分支 `session-pull`（基于 `collab-stage2` 的 `62ae88e`），与 spec / plan / 验收记录同属一个功能提交；验收清单的实测结果见 `notes/2026-12-10-session-pull-acceptance.md`。

## 13. 验收清单

- [ ] 桌面壳里打开一条自己的 Codex 会话，出现「同步到本地」；Claude Code 会话和服务器网页上不出现。
- [ ] 不选目录直接同步：建议里有同仓库目录时默认选中它，同步成功。
- [ ] 成功后在 Codex 会话列表里能看到这条会话，历史轮次完整；`codex resume <id>` 可用，发新消息时模型接得上前文。
- [ ] 续聊用的是本机 Codex 的模型、沙箱与审批策略；文件里搜不到 A 的模型名和系统指令。
- [ ] 目录填一个不存在的路径 → 「目录不存在」，不写任何文件。
- [ ] 同一会话再同步一次 → 不产生新文件；删掉文件再同步 → 生成新会话。
- [ ] 无权查看的会话 id → 「会话不存在或无权查看」。
- [ ] CLI：`lumen pull <id>` 与 `lumen pull <id> --cwd <目录>` 都能同步，输出里有 `codex resume <id>`。
- [ ] `go test ./...` 全绿；`tsc --noEmit` + `vite build` 通过；路由守卫测试覆盖 `/api/pull`。
