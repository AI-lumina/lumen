# Lumen ZCode 会话采集设计文档

**日期**：2026-11-26
**状态**：待用户审阅
**前置**：M4 已合并 main（a3c489d）——watcher 去抖/上传、图片管线、ingest、ACL、前端渲染器均已交付
**性质**：新增第三个采集来源。claude-code / codex 两家的解析与发现逻辑不变；§7.4 的两处共享改动会作用到三家，§7.1 的助手上提与 §7.5 的 Read 渲染器小改对两家的行为不变

---

## 1. 背景与目标

lumen 的 watcher 目前只采两家：Codex（`~/.codex/sessions/**/rollout-*.jsonl`）与 Claude Code（`~/.claude/projects/**/*.jsonl`）。团队同时使用 ZCode，它的会话存在 `~/.zcode/cli/db/db.sqlite`，现在一条也采不到。

目标取自用户原话——**"要确保 db.sqlite 里面的会话能采集的到"**，具体化为五条：

1. **不漏**：ZCode 会话列表里的会话（interactive + fork），lumen 里都有。
2. **全**：每个会话包含用户提问、助手回复、思考、工具调用及输出、图片。
3. **用量准**：token 用量在新旧版本 ZCode 的会话上都不能是 0。
4. **不扰**：不影响 ZCode 自身运行。
5. **不拖累**：不影响 codex / claude 两家的采集。

非目标：驱动 ZCode、给 ZCode 注册任何 hook（lumen 铁律是纯 watcher）、subagent 子会话、ZCode 模型计价。

## 2. 已确认的决策

| 决策点 | 采用 | 理由 |
|---|---|---|
| 采集范围 | interactive + fork **全量** | fork 有独有内容——lumen M1–M4 的开发会话本身就是 fork。全量上传与 ZCode 自己的会话列表一致，不依赖任何未公开的内部约定 |
| 不采的会话类型 | `subagent_child`、`selection_side_chat` | 子会话过程已体现在主会话的 Agent 工具结果里，且数量大（本机 1007 个），会刷屏 |
| 图片 | 采集上传，复用现有图片管线 | 用户选定 |
| 费用 | 不加价目，未知模型费用 $0；token 照常统计 | 团队走订阅制，维护价目是持续负担 |
| 接入方式 | 原生 SQLite 来源（新包，与 claudecode / codex 并列） | 无中间层。"导出 JSONL 中转"多一层磁盘写与双重指纹；"ZCode 插件推送"违反纯 watcher 铁律 |
| 文本附件 | 只留一行引用，不读内容 | 见 §9 |
| 历史回填 | 不自动，用户显式跑 `lumen watch --once --backfill` | 装完就把全部历史上传给团队，涉及隐私同意 |

## 3. 实测记录

设计前对真实 `db.sqlite`（1.2GB，WAL 模式，ZCode 正在写入）做了只读勘察，并用 lumen 同款驱动（modernc.org/sqlite v1.62.0）跑了一次性探针（系统临时目录，跑完即删）。**本设计的每条规则都以这些数字为依据。**

| 验证项 | 结果 |
|---|---|
| ZCode 运行中只读打开 | 成功，82ms（含一次全表 count） |
| 写入尝试 | 被拒：`attempt to write a readonly database` |
| `PRAGMA journal_mode` / `query_only` | `wal` / `1` |
| 发现查询（最新 100 会话） | 5ms |
| 最大会话全量读取 | 4355 条消息 20ms；14597 个 part 共 27.7MB，148ms |
| 会话总数 | interactive 327、fork 22、subagent_child 1007、selection_side_chat 1 |
| `time_deleted` / `time_archived` 非空的会话 | 均为 0 |
| `session.time_updated` 滞后于最后一条 part 的会话 | 0 / 327 |
| 会话行相对首条消息的出现时机 | 早 66ms ~ 1.6s；零消息的 interactive 会话 0 个 |
| `part` 表里的图片 `file` 行（用户附件） | 49 个，磁盘全部可解析 |
| 工具结果图片（`tool.state.attachments`） | interactive + fork 会话内去重后 494 个引用（413 jpeg、81 png），磁盘全部可解析，无多命中 |
| 映射后保留体积最大的会话 | 约 23.5MB（原始 25.4MB） |
| 原始体积超过 5MB 的会话 | 15 / 349 |
| 旧版消息（无 `semantics` 字段） | 存在，内容是真实用户提问 |
| `model_usage` 无行的会话 | 2026-08：62/63；2026-11：3/69 |
| assistant 消息 tokens 之和 vs `model_usage` 之和 | 非 fork 的新会话误差 <0.5% |
| 有 token 的 assistant 消息 | 59097 条；reasoning 非零 0 条，`cache.write` 非零 0 条 |
| `total == input + output` | 59097 / 59097 成立 |
| `cache.read > input` | 0 条 |
| 模型名键 | `modelID` 非空 24911 条；其余 34187 条只有小写 d 的 `modelId` |
| `state.output` / `state.error` 的 JSON 类型 | 恒为字符串或缺失，从不是对象 |

### 3.1 勘察中被推翻的四个初始假设

记录在此，避免后人重犯：

1. **"按 `semantics.kind == user_prompt` 过滤用户消息"**——旧版会话没有 `semantics` 字段，这样过滤会整批丢掉真实提问。过滤必须是"只排除明确标记为隐藏的"。
2. **"用量取 `model_usage` 表"**——该表是 ZCode 后来才加的，约 2/3 的历史会话没有行。全版本都有的只有 assistant 消息自带的 `tokens`。
3. **"图片是本地文件，已被清理"**——检查脚本被 sqlite3 输出里的 `\r` 误导。实际以 data-URL 文本存在 artifacts 目录。
4. **"图片都在 `part` 表的 `file` 行里"**——那只覆盖用户附件（49 个）。工具读到的图、截图、渲染结果共 494 个引用，藏在 `tool.state.attachments` 里，`part` 表没有对应的行。漏掉这一处会丢掉绝大部分图片。

## 4. ZCode 存储模型

库路径 `<ZcodeDir>/cli/db/db.sqlite`，`ZcodeDir` 默认 `~/.zcode`。本机没有环境变量覆盖，也没有第二个会话库（`backup/` 下是快照，`v2/tasks-index.sqlite` 是任务索引）。

### 4.1 相关表（只列本设计用到的列）

```
session            id, parent_id, directory, title, time_created, time_updated,
                   time_deleted, time_archived, task_type
message            id, session_id, time_created, time_updated, data(JSON), sequence
part               id, message_id, session_id, time_created, time_updated, data(JSON), sequence
```

时间列均为毫秒 Unix 时间戳。`task_type` 取值：`interactive` / `fork` / `subagent_child` / `selection_side_chat`。

`message.data` 的要点：`role`（user / assistant）、`time.created`、模型名、`tokens{total, input, output, reasoning, cache{read, write}}`、`semantics{origin, kind, transcriptVisibility}`（旧版无此字段）、`synthetic`、`metadata.visibility`、顶层 `visibility`。

**键名有新旧两套**，读的时候必须两个都认：

| 含义 | 新版键 | 旧版键 |
|---|---|---|
| 模型名 | `modelID` | `modelId`（小写 d） |
| 提供方 | `providerID` | `providerId` |

实测 34187 条 assistant 消息只有旧版键。只认 `modelID` 会让 58% 的用量归到"未知模型"。

### 4.2 查询用到的索引

| 索引 | 列 |
|---|---|
| `message_session_sequence_idx` | (session_id, sequence, time_created, id) |
| `part_session_idx` | (session_id) |
| `part_session_message_sequence_idx` | (session_id, message_id, sequence) |
| `session_task_type_idx` | (task_type) |

### 4.3 part 类型与出现量（近 30 个 interactive 会话）

| type | 数量 | 含义 | 处理 |
|---|---|---|---|
| `tool` | 约 5800 | 工具调用，`state{status, input, output, error, attachments}` | → `MsgToolCall` |
| `text` | 2426 | 正文 | → user / agent 文本 |
| `text`（`synthetic: true`） | 约 2800 | 宿主注入的提醒（token 提醒、"用户很久没听到你"等） | 丢弃 |
| `reasoning` | 3288 | 思考 | → `MsgThinking` |
| `step-start` / `step-finish` | 4342 / 4295 | 步进事件，`step-finish` 带逐请求 tokens | 丢弃（用量另取，见 §6.4） |
| `timeline` | 32 | 模型切换等分隔事件 | 丢弃 |
| `compaction` | 15 | 上下文压缩标记 | → `MsgCompactionSummary` |
| `file` | 1 | 用户附件，`{mime, filename, url}` | 见 §6.5 |

`tool` part 的键集合有五种变体（`blockIndex` / `declarationIndex` / `metadata` 有无不同），`tool` 与 `state` 两个键恒在；`state` 里 `input` 恒在，`output` 与 `error` 互斥出现（709 个错误态带 `error`）。

消息级语义（同一范围）：`assistant_response` 4190、`user_prompt` 367、`system_reminder`（hidden）2311、`todo_reminder`（hidden）340、`timeline_event` 32、`compact_summary`（hidden）7。

### 4.4 图片的两个存放位置

| 位置 | 内容 | 数量（interactive + fork） |
|---|---|---|
| `part` 表的 `file` 行 | 用户附加的图片，位于 user 消息里 | 49 |
| `tool.state.attachments[]` | 工具产生的图片：Read 读图、截图、cadcraft 渲染等。数组元素是内嵌的 `file` 对象 `{type, mime, url, filename}`，`part` 表里没有对应的行 | 去重后 494 个引用 |

磁盘上的引用形态与位置：

- **`zcode-artifact://<sessionID>/<name>`**（两种位置都是这个形态）。磁盘位置是 `<ZcodeDir>/cli/artifacts/<sessionID>/`，文件名为 `<前缀>-<name>.<ext>`，前缀不可预知（如 `prompt-attachment-…`、`call_…`）。文件内容是 data-URL 文本：`data:image/png;base64,…`。URI 里的 `<sessionID>` 是图片**最初产生**的会话，fork 会话里引用父会话的图片时两者不同——解析必须用 URI 里的 id，不能用当前会话 id。
- **绝对本地路径**（旧版粘贴附件）。本机见到的 14 个都是 `text/plain`，位于 `~/.zcode/tmp/paste-attachments/`。

## 5. 架构与数据流

```
watcher 主循环（每轮 10s）
  ├─ discoverCodex / discoverClaude（现状不变）：文件指纹 mtimeMs:size
  └─ discoverZcode（新增）：只读打开 db.sqlite
       session WHERE task_type IN ('interactive','fork') AND time_deleted IS NULL
       ORDER BY time_updated DESC LIMIT 200（--backfill 不限）
       → 每会话指纹 "time_updated:消息数"
       → 与另外两家合并，进同一套 5 动作去抖状态机
  → Ready：zcode.Convert（查库）→ redact.Redact → sha256 → multipart POST /api/ingest
  → commit 回读：zcode.BashOutputs → 现有 parseCommitFromOutput → POST /api/commit-track
```

去抖状态机、指纹持久化、单例锁、指数退避、脱敏、上传、blob HEAD 去重、`--once` / `--backfill`、allow/deny 过滤全部复用，不改。

## 6. 详细设计

### 6.1 发现与指纹

```go
// internal/transcript/zcode/discover.go
type Session struct {
    ID          string
    Dir         string // session.directory，绝对路径
    TimeUpdated int64  // 毫秒
    MsgCount    int
}

// limit <= 0 表示不限（backfill）。库文件不存在返回 (nil, nil)。
func Discover(dbPath string, limit int) ([]Session, error)
```

```sql
SELECT s.id, s.directory, s.time_updated,
       (SELECT count(*) FROM message m WHERE m.session_id = s.id)
FROM session s
WHERE s.task_type IN ('interactive', 'fork') AND s.time_deleted IS NULL
ORDER BY s.time_updated DESC
LIMIT ?
```

映射到 `watcher.DiscoveredFile`：`Source = zcode`、`SessionID = id`、`Cwd = directory`、指纹状态 `{MtimeMs: time_updated, Size: 消息数}`。

- **指纹取两个值**：`time_updated` 是主信号（实测零滞后）；消息数是便宜的保险，防将来版本只在消息级变动时漏更。
- **归档会话照采**（`time_archived` 不作过滤）：它仍是真实会话，只是从主列表隐藏。
- **每轮上限沿用 200**。本机 349 个会话超过上限，首次需显式回填（见 §2）。

### 6.2 只读打开与结构自检

```go
// internal/transcript/zcode/open.go
// DSN: file:<dbPath>?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)
// SetMaxOpenConns(1)；每次操作打开、用完即关。
```

每次操作独立打开，是为了对"ZCode 升级后换库文件"自愈：旧句柄失效只影响当次，下一轮自然用新文件。

`loadSchema`（经 `openChecked` 调用）在每个入口（`Discover` / `Convert` / `BashOutputs`）各跑一次（3 次 `PRAGMA table_info`，可忽略）：

| 类别 | 列 | 缺失时 |
|---|---|---|
| 必需 | 表 `session` / `message` / `part`；`session.id`、`session.time_updated`、`session.time_created`、`message.id`、`message.session_id`、`message.data`、`part.message_id`、`part.session_id`、`part.data` | 返回 `ErrSchema{Missing}`，该来源本轮视为空 |
| 可选 | `session.task_type`、`session.time_deleted` | 去掉对应的 WHERE 条件 |
| 可选 | `session.directory` | cwd 为空 → 私有会话 |
| 可选 | `message.sequence`、`part.sequence` | 排序改用 `time_created, id` |

### 6.3 转换

```go
// internal/transcript/zcode/convert.go
type Options struct {
    ZcodeDir string // 只用于解析图片（<ZcodeDir>/cli/artifacts）；为空时不采集图片
}

var ErrNoRecords = errors.New("zcode: no mappable records") // 会话还没有可映射内容
var ErrNotFound = errors.New("zcode: session not found")    // 发现与转换之间会话被删

func Convert(dbPath, sessionID string, opts Options) (*transcript.ConversionResult, error)
```

步骤：读 `session` 行 → 读消息与 part 并按 `message_id` 归组 → 逐消息映射（下表）→ 聚合用量 → 0 条消息返回 `ErrNoRecords`。

```sql
SELECT id, time_created, data FROM message WHERE session_id = ?
  ORDER BY sequence, time_created, id;
SELECT message_id, data FROM part WHERE session_id = ?
  ORDER BY message_id, sequence, time_created, id;
```

**消息级规则**（先判，决定该消息的内容部分去留）：

| 条件 | 处理 |
|---|---|
| `role` 不是 user / assistant | 跳过，计数 |
| `semantics.transcriptVisibility == "hidden"` | 内容部分全部丢弃 |
| 顶层 `visibility` 或 `metadata.visibility` 为 `model-only` | 内容部分全部丢弃 |
| `synthetic == true` | 内容部分全部丢弃 |
| 其他（含没有 `semantics` 的旧版消息） | 按 role 映射 |

"内容部分"指 text / reasoning / tool / file；`compaction` 不受此表影响（见下）。这组条件覆盖了实测到的全部 8 种 user 组合与 3 种 assistant 组合。被丢弃且带 `user-visible` 标记的只有 4 条 fork 提示（"This session was forked from…"），属宿主噪音。

**part 级规则**：

| part | user 消息 | assistant 消息 |
|---|---|---|
| `text` | 拼入该条 user 消息的文本（多段以空行连接） | 按出现顺序各生成一条 `MsgAgent` |
| `text` 且 `synthetic == true` 或 `visibility == "model-only"` | 丢弃 | 丢弃 |
| `reasoning` | 跳过 | `MsgThinking` |
| `tool` | 跳过 | `MsgToolCall`；其 `state.attachments[]` 里的图片并入该条的 `Images` |
| `file` 且 `mime` 为 `image/*` | 图片并入该条 user 消息的 `Images` | 并入该消息的前一个输出块；前面没有则生成一条只带图片的 `MsgAgent` |
| `file` 且非图片 | 文本追加一行 `附件：<filename>（内容未采集）` | 跳过 |
| `compaction` | `MsgCompactionSummary`，Text 为 `上下文已压缩（<compactReason>）`；不受消息级规则影响；同一 `operationId` 只产出一次 | 同左 |
| `step-start` / `step-finish` / `timeline` / 未知类型 | 丢弃（未知类型计数） | 同左 |

- 一条 user 消息处理后既无文本、无图片、无引用行，则不产出消息。
- 同一条消息内产出多条消息（思考 / 文本 / 工具）时，各条的 `Timestamp` 都取该消息的 `time.created`（缺失用行 `time_created`）。

`MsgToolCall` 的字段：

| 字段 | 取值 |
|---|---|
| `ToolName` | `tool` |
| `Input` | `state.input` 原样 |
| `Output` | `state.output`：实测恒为字符串，按 JSON 字符串写入；防御性地兼容对象/数组（原样写入）；缺失则省略 |
| `Error` | `state.error` 非空时写入（实测为字符串） |
| `Images` | `state.attachments[]` 中 `type == "file"` 且 `mime` 为 `image/*` 的项，解析方式同 §6.5 |

工具为 Edit 且有输出时，写出前经 `transcript.NormalizeEditInput` 把输入改写为 diff 形态（同 claudecode，见 §7.5）。

**Transcript 头**：

| 字段 | 取值 |
|---|---|
| `V` / `ID` / `Source` | 1 / `session.id` / `zcode` |
| `Timestamp` | `session.time_created` |
| `Model` | 最近一条 assistant 消息的模型名（`modelID`，为空取 `modelId`） |
| `Cwd` | `session.directory` |
| `Git` | nil（watcher 按 cwd 补 repo，同现有两家） |
| `MessageCount` / `ToolCount` / `UserMsgCount` | 按映射结果 |
| `FilesChanged` / `LinesAdded` / `LinesRemoved` | 0（`session.summary_*` 实测全为 NULL，与现有两家一致） |
| `TokenUsage` / `BlendedTokens` / `CostUSD` | 现有 `Aggregate` / `BlendedTokens` / `CostUSD` |

### 6.4 用量

来源是 assistant 消息的 `tokens`（全版本都有）。**不取 `model_usage` 表**（§3.1 第 2 条）。

纳入条件：`tokens.total > 0`，且消息创建时间 ≥ 会话创建时间。后一条是为了 fork：fork 复制来的历史消息自带 tokens，父会话已经计过一次，再计就重复了。

`tokens.input` 含 cache read（与 Codex 的 OpenAI 口径相同；实测 `total == input + output`，`cache.read < input`）：

```
InputTokens           += input - cache.read
CachedInputTokens     += cache.read
OutputTokens          += output
ReasoningOutputTokens += reasoning
TotalTokens           += total
```

按模型分组为 `[]transcript.ModelUsage`。模型名先取 `modelID`，为空取 `modelId`（旧版只有小写 d 的键，占 58%），两者都空记 `unknown`。`cache.write` 不单独处理（留在非缓存输入里；实测无非零值）。ZCode 的模型不在价目表，费用为 0。

### 6.5 图片

图片有两个入口，共用一套解析：

```
入口 A：part 表的 file 行，mime 为 image/*            → 并入所在消息的 Images
入口 B：tool.state.attachments[] 里 type == "file"    → 并入该条 MsgToolCall 的 Images
        且 mime 为 image/* 的项

file 对象的 url
  ├─ zcode-artifact://<sess>/<name>
  │    → 目录 <ZcodeDir>/cli/artifacts/<sess>/ 内按后缀 "-<name>." 匹配
  │      sess 取 URI 里的 id（不是当前会话 id，见 §4.4）
  │      命中 0 个 → 缺失；命中多个 → 取字典序最小
  └─ 绝对路径（旧版）
       → 必须位于 <ZcodeDir> 之内才读取，否则跳过

文件内容
  ├─ "data:<mime>;base64,…" → 解码
  └─ 其他 → 视为原始字节

→ 校验文件头与声明类型一致（PNG / JPEG / GIF / WebP）
→ transcript.StoreImage(blobs, data, mediaType)   // 白名单、10MB、sha 去重
```

- **入口 B 是大头**（494 个引用 vs 入口 A 的 49 个），且 fork 会话会引用父会话 id 下的图片。
- **文件头校验是 zcode 侧自己加的**：`StoreImage` 只信 `mediaType`，不校验字节。不加这一步，一个被标成 `image/png` 的任意本地文件会被当图片上传。
- 文本文件超过 15MB 直接跳过（10MB 解码上限的 base64 约 13.3MB）。
- `mediaType` 优先取 data URL 里声明的，其次 `file` 对象的 `mime`。
- 缺失、超限、类型不符：跳过该图并计数，**会话照常上传**。

### 6.6 commit 回读

```go
// internal/transcript/zcode/bash.go
type BashCall struct {
    Command string
    Output  string
    Time    int64 // part 的 time_created，毫秒
}

func BashOutputs(dbPath, sessionID string) ([]BashCall, error)
```

取该会话 `tool == "Bash"` 且 `state.status == "completed"` 的 part。watcher 侧沿用现有逻辑：`reGitCommitCmd` 过滤命令 → `parseCommitFromOutput` → `ReportCommits`（sha 去重）。

## 7. 改动清单

### 7.1 `internal/transcript`

- `types.go`：加 `SourceZcode Source = "zcode"`，`Valid()` 纳入。
- 新文件 `shared.go`：`NormalizeEditInput` 与 `FormatCwdWithTilde` 两个助手——前者原为 claudecode 的私有 `rewriteEditInput`，后者在 claudecode / codex 里各有一份逐字相同的私有副本，上提为唯一实现（行为不变，原有 golden 测试保护）。zcode 直接复用，不抄第三份。

### 7.2 新包 `internal/transcript/zcode`

`open.go`（打开 + `loadSchema` 结构自检）、`discover.go`、`convert.go`、`artifacts.go`、`bash.go`，加对应测试与合成库构造器。不依赖 `internal/db`（打开的是外部库）。

### 7.3 `internal/watcher`

| 文件 | 改动 |
|---|---|
| `discover.go` | `DiscoverConfig.ZcodeDir`；`DiscoveredFile` 加 `State *FileState`（nil 表示走 `os.Stat`）、`Key()`、`Label()`；`Discover` 签名改为返回 `([]DiscoveredFile, error)` |
| `watch.go` | `Config.ZcodeDir`；`fillHomeDirs`、启动日志、`processFile`、`convert`、`scanAndReportCommits` 各接一处 zcode |
| `cmd/lumen/cmd_watch.go` | 设置 `ZcodeDir` |

细节：

- **状态键**：`Key()` 对 zcode 返回 `zcode:<会话id>`，文件来源仍返回 `Path`。否则所有 zcode 会话共用一个键，而已有指纹的键不能变。
- **日志名**：`Label()` 对 zcode 返回 `zcode:<会话id>`，文件来源仍是 `filepath.Base(Path)`。
- **`fillHomeDirs` 改为逐目录补默认**。现在是"codex 和 claude 都非空就提前返回"，照搬会漏掉 zcode。
- **`convert` 接管加载**：文件来源读文件，zcode 查库。签名加上 `cfg`。
- **`Discover` 返回 error**：zcode 来源出错时，已发现的文件照常返回，同时带回错误。
- **来源级错误不触发全局退避**：`runPass` 收到 `Discover` 的错误只记日志，不计入 `failures`。否则 ZCode 库一旦长期打不开（权限、结构变更），整个 watcher 会被拖进 60s 退避，codex / claude 跟着变慢。
- **同类错误只告警一次**：来源级错误按消息去重，避免后台每 60s 刷一条。
- 单个会话的转换/上传失败仍走现有路径（计数、退避、下轮重试），与文件来源一致。

### 7.4 共享改动（作用到三家）

1. **上传超时按体积放宽**（`upload.go`）。现在是固定 10s，与体积无关。zcode 最大会话映射后约 23.5MB，在 Wi-Fi 上 10s 传不完的概率不低；一旦持续超时，该会话永远传不上去，还会把整个 watcher 拖进退避。改为：基础 10s，体积超过 5MB 的部分每 MB 加 1s，上限 120s。小请求不受影响。HEAD 探测仍是 10s。
2. **`Discover` 签名变更**（见上）。现有 4 处测试调用是机械修改。

### 7.5 服务端与前端

- 服务端：无需改动。`transcripts.source` 列无约束，ingest 只经 `Source.UnmarshalJSON` 校验。ingest 的 multipart 上限是 128MB，最大会话放得下。补一条 `source=zcode` 的 ingest 测试。
- 前端：`web/src/pages/List.tsx` 与 `Detail.tsx` 的来源标签各加一个 zcode 分支（配色 + 文案 `ZCode`）。`types.ts` 里 `source` 是 `string`，不用改。
- 渲染器：ZCode 的工具名与 Claude Code 同名（Bash / Read / Edit / Write），现有渲染器直接命中；其余（`mcp__*`、Skill、Agent、TodoWrite 等）走已有的 JSON 兜底。**规划期核对渲染器后补了两处小改**：
  1. ZCode 的 Edit 输入是原始的 `{file_path, old_string, new_string}`，而 `DiffView` 只认改写后的 `{file_path, diff}` 形态（claudecode 一直在做这一步改写）。zcode 转换时必须调用 `NormalizeEditInput`，否则 diff 区为空。
  2. ZCode 的 Read 输出是带 `cat -n` 行号的纯文本，`file.tsx` 的行号剥离条件原本只对结构化输出生效。放宽到纯文本后不再双重编号；Claude Code 的纯文本输出用 `→` 分隔，不匹配该正则，行为不变。

## 8. 错误处理

| 情况 | 行为 |
|---|---|
| `~/.zcode` 或库文件不存在 | 该来源为空，静默（同另外两家的目录缺失） |
| 库打不开、损坏、被独占锁 | 本轮 zcode 来源为空；告警一次（按消息去重）；不计入退避 |
| 必需的表或列缺失 | 同上，告警里列出缺失项 |
| 可选列缺失 | 降级后继续 |
| 发现与转换之间会话被删 | `ErrNotFound` → 跳过并记指纹（删掉的会话不会再被 Discover 发现；记指纹使同一会话若再次进入 Ready 时转为 SkipUploaded，防御降级模式下的重复转换） |
| 会话还没有可映射内容 | `ErrNoRecords` → 跳过并记指纹（同现有两家的既有语义；会话内容增长后 time_updated/消息数变化，不会误抑制） |
| 单行 JSON 坏、未知 role 或 part 类型 | 跳过并计数，不让整个会话失败 |
| 图片缺失、超限、类型不符 | 跳过该图并计数，会话照常上传 |
| 转换成功但上传失败 | 不记指纹，下轮重试（现有行为） |

跳过计数非零时打一条汇总日志（`zcode <id>: skipped N bad json rows, N unknown roles, N unknown part types, …`），便于发现 ZCode 新版本带来的未知形态。

## 9. 安全与隐私

- **只读**：`mode=ro` + `query_only(1)`，实测写入被拒；配自动化测试锁住。
- **旁路文件**：只读打开会在 ZCode 的 `db/` 目录留下 `-wal` / `-shm`（合成库实测：打开后出现这两个文件，关闭后不消失；主库文件哈希不变）。这是 SQLite WAL 只读读取的固有行为——读方需要共享内存文件来定位 WAL。预期 ZCode 下次启动会正常接管，但**这一点没有在真实 ZCode 上验证过，由验收项 A6 确认**。**lumen 不去删它们**——删除另一个应用可能正在使用的 WAL 有竞态风险。
- **不读文本附件**。本机有一例附件是 apifox 接口集合，可能含 token；密钥正则兜不住任意 token。用户如果粘贴同样内容到提问里，会照常上传（那是用户主动行为），但附件内容由 lumen 代读是另一回事。
- **图片只从两处读**：`<ZcodeDir>/cli/artifacts` 目录内（解析后的路径必须仍在该目录之下，防 `..`），以及 `ZcodeDir` 之内的绝对路径。
- **文件头校验**：见 §6.5。
- **脱敏**：`redact.Redact(tr)` 在转换之后统一执行，zcode 会话同样经过敏感文件规则与 1647 条密钥正则。
- **allow/deny**：按 cwd 解析 repo，对 zcode 会话同样生效。

## 10. 测试策略

### 10.1 合成库

测试内用同一个 SQLite 驱动建 **WAL 模式的合成库**，表名、列名、索引与真实一致；行数据手写，形态取自 §4 的样本。构造器放在 zcode 包的测试文件里。

不提交真实会话数据，也不提交二进制 fixture（可评审、可 diff）。

### 10.2 用例

| 组 | 覆盖 |
|---|---|
| 只读保证 | 经 zcode 包的连接执行写入 → 报 readonly 错误 |
| 结构自检 | 缺必需表 → `ErrSchema` 列出缺失项；缺 `task_type` → 不过滤照常发现；缺 `sequence` → 按 `time_created, id` 排序 |
| 发现 | 按 `task_type` 和删除标记过滤；归档会话仍采；limit 与不限；指纹为 `time_updated:消息数`；库文件不存在返回空；`ErrSchema` |
| WAL 可见性 | 第二个连接写入且不 checkpoint → zcode 包读得到 |
| 消息映射 | 真实提问 → user；hidden 的 `system_reminder` 丢弃；无 `semantics` 的旧版消息保留；合成文本丢弃；fork 提示（`user-visible` + `synthetic`）丢弃；思考 / 文本 / 工具保持顺序；错误态工具带 `Error`；`Output` 为对象时原样写入；压缩标记且同一 `operationId` 不重复；未知 part 类型跳过 |
| 用量 | `input` 含 cache read → 非缓存输入为 `input - cache.read`；fork 不计继承消息；无 `model_usage` 表的旧会话仍有 token；`modelID` 缺失时取 `modelId`；多模型分组；未知模型费用 0 |
| 图片 | 两个入口都产出 blob，sha256 正确；同图去重；前缀不可预知时按后缀命中；多命中取字典序最小；URI 里的会话 id 与当前会话不同（fork）时按 URI 解析；文件缺失跳过；非白名单拒绝；文件头与声明不符拒绝；`ZcodeDir` 之外的绝对路径拒绝 |
| 容错 | 坏 JSON 行跳过；空会话 → `ErrNoRecords`；会话不存在 → `ErrNotFound` |
| watcher 集成 | zcode 会话走完 Record → Wait → Ready；指纹存到 `zcode:` 键；`time_updated` 变化后重新上传；`--backfill` 不截断；来源级错误不计入退避；不与文件来源的键冲突（用现有假服务器） |
| commit 回读 | Bash 输出含 `[main abc1234] 标题` → 上报，sha 去重；非 completed 状态不取 |
| 上传超时 | 体积对应的超时值：小请求 10s，23MB 约 28s，封顶 120s |
| 来源常量 | `zcode` 可序列化往返；未知来源仍被拒 |
| 服务端 | `source=zcode` 的 ingest 被接受，并受同一 ACL 谓词过滤 |

## 11. 验收标准

实机验收全部在**隔离环境**跑：临时 `LUMEN_CONFIG_DIR` + 临时 `LUMEN_DATA` 的本地服务端，不指向团队正式服务端（M2 验收曾把真实会话误传到临时服务器，教训在此）。验收完删除临时数据。

| # | 场景 | 预期 |
|---|---|---|
| A1 | ZCode 运行中，`lumen watch --once --backfill` | 本机 349 个会话全部入库（327 interactive + 22 fork），subagent 为 0 |
| A2 | 新建会话发一条消息 | 3 轮（约 30 秒）内出现在服务端 |
| A3 | 详情页 | 用户 / 助手 / 思考 / 工具调用渲染正常；来源标签为 ZCode；图片可见 |
| A4 | 用量 | token 与 ZCode 显示同量级且非 0；费用为 0 |
| A5 | 最大会话（约 23.5MB） | 上传成功，记录耗时 |
| A6 | ZCode 关闭时跑一轮 watcher，再启动 ZCode | ZCode 正常打开、正常对话 |
| A7 | watcher 运行期间正常使用 ZCode | 无卡顿、无报错 |
| A8 | 回填一个 2026-08 的旧会话 | 用户提问齐全，token 非 0 |

完成标准：`go vet` / `gofmt` / `go test ./...` 全绿，web 构建通过。

## 12. 风险与未知项

| # | 风险 | 应对 |
|---|---|---|
| R1 | 超大体积。超过 128MB 的会话会被服务端 413 拒绝，且永远传不上（本机最大 25.4MB，未触及） | 记录在案，不预先处理 |
| R2 | ZCode 升级改表结构 | 结构自检 + 可选列降级；过滤采用"只排除已知隐藏标记"，新增的语义值默认保留 |
| R3 | 旁路文件对 ZCode 的影响 | 理论上无害；A6 实测 |
| R4 | 非 Windows 或非默认安装位置未验证 | `Config.ZcodeDir` 可配；团队环境为 Windows |
| R5 | `tokens.input` 含 cache read 是按 GLM 数据推断的（59097 条里 `total == input + output` 无例外）；经 ZCode 跑其他模型可能出现非零 `cache.write`，本机未出现 | `cache.write` 留在非缓存输入里；出现样本后再校准 |
| R6 | 长时间不间歇的会话要等停顿满 2 轮才上传 | 与现有两家一致 |
| R7 | fork 的用量边界依赖"继承消息保留原始创建时间"，实测成立 | 即使将来失效，影响仅限 fork 的用量偏大，内容不受影响——这也是选 fork 全量而非裁剪的原因之一 |
| R8 | ZCode 新版本引入新的键名变体或新的隐藏标记。本机已见到模型名有两套键、图片有两个存放位置 | 未知的键与类型默认保留而不是丢弃；跳过计数写日志，便于及早发现 |

## 13. 任务分组（供实施计划）

① 上提两个共享助手 → ② `SourceZcode` + zcode 包骨架（只读打开、结构自检、合成库构造器）→ ③ 发现与指纹 + watcher 接线（配置、状态键、日志名、`Discover` 签名、来源级错误隔离）→ ④ 转换映射 → ⑤ 用量 → ⑥ 图片 → ⑦ commit 回读 → ⑧ 上传超时按体积放宽 → ⑨ 服务端测试与前端 → ⑩ 实机验收。
