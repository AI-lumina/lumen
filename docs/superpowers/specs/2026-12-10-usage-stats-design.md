# AI 使用观察页

**日期**：2026-12-10　　**状态**：设计定稿，未实现。切入方案与五节设计均经用户逐节确认。
**前置**：协作子系统（`0003_collab.sql`）、目录关联项目（`0010_project_folders.sql`）、会话时间回填（`internal/api/repair.go`）、统计卡片（`internal/api/stats_handlers.go`）
**一句话**：新开一页「统计」，按「我的 / 全站 / 某个项目」和近 7 / 30 / 90 天，实时汇总成员的 AI 使用、任务交付和返工线索，每个数字都能下钻到底层的会话与任务。

## 0. 一页结论

- **用途是管理观察与改进**，不挂钩薪酬。先做实时观察页；异常信号与阈值、周期快照、导出都留到以后。
- **回答五个问题**：大家用起来了吗（采用）、会不会用（用法）、交付得怎么样、哪里在返工、谁在干活。
- **三个范围**：我的（所有人）、全站（站点管理员）、某个项目（站点管理员或该项目管理员）。普通成员看不到别人的数字。
- **数字全量、内容照旧**：管理者看到的汇总是范围内的全部会话与任务；下钻时仍只看得到原有可见性规则允许的内容，其余只给条数。
- **全部现算，不存汇总**。只为 `transcripts` 加两列（`compaction_count`、`active_days`），服务启动后后台回填一次。
- **三个接口**：`GET /api/stats/usage`（一页汇总）及其下的 `/sessions`、`/tasks`（下钻列表）。

## 1. 背景

- 会话现在能通过目录关联归属项目、能手工挂到任务上，按人、按项目、按任务统计 AI 使用有了数据基础。
- 现有统计是会话列表页顶部的一排卡片（`GET /api/stats/overview`）：只有会话数、tokens、费用和每日趋势，「团队」一半仅站点管理员可见；看不到任务，也不能下钻。
- 压缩次数只存在于消息正文（`type = compaction-summary`）里，没有入库字段。活跃天数若只靠会话起止时间算，跨天的长会话会偏小。

## 2. 目标与非目标

| # | 目标 | 怎么算达成 |
|---|---|---|
| G1 | 管理者一眼看到采用、交付、参与 | 成员表每行 9 个数，全部可下钻 |
| G2 | 能找到返工与停滞的线索 | 任务列表的两个筛选，每行可点进任务 |
| G3 | 每个成员能看自己的数字 | 「我的」范围对所有登录用户可用 |
| G4 | 不扩大内容可见性 | 汇总只给数字；下钻列表按 `TranscriptCanSeeSQL` 过滤，并报告无权查看的条数 |
| G5 | 口径可核对 | 每个指标的定义写死在 §4，并有对应测试 |

**非目标**（本版不做）：异常信号与阈值、周期快照与环比、导出、成本与模型对比、自定义日期范围、计划待办（`project_todos`）的统计、改动现有统计卡片。

## 3. 决策

| # | 决策 | 理由 |
|---|---|---|
| A1 | 用途定为管理观察与改进，不做正式考核 | 用户原话「还没定，不过管理观察与改进是要的」；不挂钩钱，就不必为防刷量收紧指标 |
| A2 | 指标取采用、用法、交付、返工、任务参与五项 | 用户从候选清单里选的；成本在现有卡片里已有一半，以后要加容易 |
| A3 | 自己看自己，管理者看所辖范围 | 改进最终靠本人；全员透明会让「会不会用」变成排行榜 |
| A4 | 先做实时观察页 | 返工与停滞在观察页里就是两个筛选，用不着阈值；阈值得看过真实数据才定得出来 |
| D1 | 会话按开始时间归入窗口 | 每条会话只算一次，各周相加等于总数；与现有卡片一致 |
| D2 | 窗口按自然日对齐 | 活跃天数（日期）与会话数（时间戳）落在同一条边界上 |
| D3 | 任务按完成时间归入窗口 | 「交付了多少」看的是这段时间完成了什么；创建数另按创建时间 |
| D4 | 按期率只算有截止日的任务，并把分母摆出来 | 没有截止日谈不上按期；覆盖率要看得见 |
| D5 | 周期取中位数 | 平均值会被一两个陈年任务拉偏 |
| D6 | 工具调用的指标用「工具调用 ÷ 提问数」 | hook 采集的会话里工具调用不生成消息，「工具调用消息 ÷ 全部消息」在不同来源之间不可比，甚至超过 100% |
| D7 | 加两列并后台回填，不存汇总 | 压缩次数与活跃天数在查询时算不起；汇总现算够快，也免去口径变更时的历史包袱 |
| D8 | 日期按服务器时区划分 | 上传者的时区服务端拿不到；与会话时间回填一样，只在服务端算 |
| D9 | 项目范围的会话只算通过目录关联归属项目的 | 与项目「会话」tab 用同一个判定（`projectFolderSQL`）；没关联目录的成员单独标出 |
| D10 | 汇总全量，下钻受可见性约束 | A3 要求管理者看得到成员的数字；内容可见性规则不变 |
| D11 | 新开一页，旧卡片不动 | 卡片是会话列表的附属；观察页要范围、时间和下钻，放不进卡片 |

## 4. 口径

### 4.1 窗口与日期

- `days` 取 1..365，页面提供 7 / 30 / 90。
- `to` 是请求时刻；`from` 是服务器本地时区下「今天减 (days − 1) 天」那一天的零点。「近 7 天」就是含今天的 7 个自然日。时间戳区间两端都是闭区间。
- 日期按服务器所在时区（`time.Local`）划分，一周从周一起。`active_days` 里存的也是这个时区下的日期。
- **趋势分桶**：`days ≤ 7` 按日，否则按周。每桶是左闭右开的 `[start, end)`：按日是一天，按周从周一起；第一桶从 `from` 起（可以是周中间），右端不截到 `to`——零点属于新的一格，`to` 正好落在边界上时，从它开始的那一格是空的、不生成。每桶两个数——`active`（管理范围是桶内有活动的成员数，「我的」是桶内的活跃天数）、`sessions`（桶内开始的会话数）。最后一桶是不完整的今天或本周。

### 4.2 会话

- **范围内的会话**：
  - `me`：本人上传、且本人看得到（`t.user_id = ? AND TranscriptCanSeeSQL`）。
  - `team`：全部。
  - `project`：归属本项目的（`projectFolderSQL`）。
- **窗口内开始的会话**：`created_at ∈ [from, to]`。
- **窗口内有活动的会话**：`created_at ≤ to AND updated_at ≥ from`。
- 除「活跃天数」和趋势里的 `active` 之外，所有会话类指标都取「窗口内开始的会话」。

### 4.3 成员行

| 字段 | 定义 |
|---|---|
| `activeDays` | 该成员范围内会话的 `active_days` 落在 `[date(from), date(to)]` 内的不同日期数 |
| `sessions` | 窗口内开始的会话数 |
| `prompts` | 这些会话的 `user_msg_count` 之和 |
| `toolsPerPrompt` | `SUM(tool_count) / SUM(user_msg_count)`；分母为 0 时为空 |
| `compactedSessions` | 这些会话里 `compaction_count ≥ 2` 的条数 |
| `tasksDone` | 窗口内完成（`done_at ∈ [from, to]`）、不在回收站、处理人是该成员的任务数 |
| `withDue` / `onTime` | 上述任务里有截止日的条数；其中 `done_at ≤ due_at` 的条数 |
| `tasksCreated` | 窗口内创建、创建者是该成员的任务数 |
| `tasksCollab` | 窗口内完成、该成员是其参与人的任务数（`task_collaborators.role = 'participant'`，仅关注的不算） |
| `foldersLinked` | 仅项目范围：该成员在项目里关联的目录数 |

- **成员表的行**：`team` 是 `users` 表的全部用户；`project` 是 `project_members` 里的现任成员。没有会话的成员也在，数字为 0。接口按活跃天数降序、用户名升序返回全部行，排序在前端做。
- **任务的范围**：`me` 是本人看得到的项目里的任务（`ProjectCanSeeSQL`）；`team` 是全部；`project` 是本项目的任务。已归档项目的任务照算，回收站里的不算。
- **「我的」**：一行同样的字段（不含 `foldersLinked`）。行上的创建、协作两个数取上述范围内的任务；任务汇总和任务列表只看本人负责的任务，也就是处理人是本人的。

### 4.4 任务汇总

| 字段 | 定义 |
|---|---|
| `done` | 窗口内完成的任务数（范围内的全部，不按人筛；`me` 即本人负责的） |
| `withDue` / `onTime` | 同 §4.3 |
| `linkedDone` | 完成的任务里，至少有一条有效关联（`task_sessions.removed_at IS NULL`）的条数 |
| `sessionsPerDoneTask` | 完成的任务的有效关联总数 ÷ `linkedDone`；`linkedDone = 0` 时为空 |
| `cycleMedianDays` | 完成的任务从创建到完成的天数（`cycleDays`）的中位数，保留一位小数；偶数个取中间两个的平均；没有完成任务时为空 |

### 4.5 任务列表的筛选

| `filter` | 取哪些任务 | 排序 |
|---|---|---|
| `done` | 窗口内完成的 | `done_at` 降序 |
| `created` | 窗口内创建的；必须带 `user` | `created_at` 降序 |
| `collab` | 窗口内完成、`user` 是参与人的；必须带 `user` | `done_at` 降序 |
| `reworked` | 已完成，且有一条有效关联指向这样的会话：开始时间晚于任务的完成时间，并且在窗口内开始 | `done_at` 降序 |
| `stalled` | 进行中或暂停，且 `updated_at < to − idle × 24h`；不受窗口限制 | 停滞天数降序 |

- `idle` 取 1..365，缺省 14，页面提供 7 / 14 / 30。
- 带 `user` 时，`done`、`reworked`、`stalled` 都限定处理人。
- `me` 范围下不带 `user` 的 `done`、`reworked`、`stalled` 都限定处理人为本人。
- 周期天数 `cycleDays = (done_at − created_at) / 24h`，停滞天数 `idleDays = (to − updated_at) / 24h`，都保留一位小数。

### 4.6 用法

都取「窗口内开始的会话」。

- **会话长度分布**：按 `message_count` 分五档——≤20、21–50、51–100、101–200、>200。
- **工具调用/提问分布**：按单条会话的 `tool_count / user_msg_count` 分四档——0、(0, 2]、(2, 10]、>10。`user_msg_count = 0` 的会话不参与。
- **反复压缩最多的会话**：`compaction_count ≥ 1` 的会话里按 `compaction_count` 降序取前 20，并列按 `created_at` 降序。
- **删行占比最高的会话**：`lines_added + lines_removed ≥ 100` 的会话里按 `lines_removed / (lines_added + lines_removed)` 降序取前 20，并列按 `lines_removed` 降序。

## 5. 范围与权限

| 范围 | 谁能选 | 参数 | 拒绝时 |
|---|---|---|---|
| 我的 | 所有人 | `scope=me` | — |
| 全站 | 站点管理员（`users.role = 'admin'`） | `scope=team` | 403 `forbidden` |
| 某个项目 | 站点管理员，或该项目管理员（`project_members.role = 'admin'`） | `scope=project&project=<id>` | 项目看不到：404 `not_found`；看得到但不是管理员：403 `forbidden` |

- 三个接口共用同一套校验。校验与查询都收在 `internal/db`，HTTP 层只做参数解析和错误映射。已归档项目的统计照常可看。
- **汇总全量**：成员行、任务汇总、直方图统计范围内全部会话与任务，不看调用者对单条会话有没有查看权。
- **下钻受限**：会话列表只返回调用者看得到的行（`TranscriptCanSeeSQL`），并用 `hidden` 报告范围内但无权查看的条数。「反复压缩最多」和「删行占比最高」两个榜单只列看得到的会话，不报条数。
- **「我的」受查看范围约束**：管理员设了查看时间下限后，成员自己被隐藏的旧会话同样不计入「我的」。
- `me` 范围下 `user` 参数被忽略，恒为本人。

## 6. 页面

- **入口与网址**：顶栏在「项目」之后加「统计」，路由 `/stats`。范围、项目、天数写在 query 里（`scope`、`project`、`days`），可以收藏。缺省值：站点管理员进「全站」，其他人进「我的」；天数 30。
- **顶部控件**：一个范围下拉和一个天数分段按钮（7 / 30 / 90）。下拉里是「我的」；站点管理员另有「全站」，并列出全部项目；项目管理员列出自己管理的项目。项目逐个显示为「项目：名称」。普通成员只有「我的」，不显示范围下拉。
- **趋势**：标题给出「近 N 天活跃成员 x 人，共 y 人」（「我的」是「活跃 x 天」）。柱状图每桶并列两根柱（活跃、新开始会话），悬停显示数值。
- **成员**（管理范围）：姓名列加 9 个数字列，点表头排序，缺省按活跃天数降序、用户名升序。项目范围里 `foldersLinked = 0` 的成员在名字旁标「未关联目录」，表下注明「会话只统计通过关联目录归属本项目的」。「我的」把这张表换成自己的一行数字卡。
- **下钻**：成员行或「我的」数字卡上的每个数字可点，在表下方展开一个明细。同一时间只展开一个，每页 50 行，「加载更多」。无权查看的会话不占行，列表末尾显示「另有 N 条你无权查看」。各数字对应的明细：

| 点哪个 | 列出什么 |
|---|---|
| 活跃天数 | 窗口内有活动的会话（`view=active`） |
| 会话数、提问数、工具调用/提问 | 窗口内开始的会话（`view=started`） |
| 反复压缩 | 其中压缩 2 次及以上的（`view=compacted`） |
| 完成、按期 | 该成员窗口内完成的任务（`filter=done&user=`） |
| 创建 | 该成员窗口内创建的任务（`filter=created&user=`） |
| 协作 | 该成员窗口内完成且参与的任务（`filter=collab&user=`） |

- **会话明细行**：与会话列表页一致——来源徽标、模型、开始时间、消息数、工具调用、压缩次数，点行进 `/t/:id`。会话没有标题，也不显示会话号。
- **任务**：一行四个汇总数（完成；按期「按时数 / 有截止日数」和覆盖率；周期中位数；每任务会话数和覆盖率），下面是三个筛选页签（全部、完成后又开了会话、进行中很久），第三个页签旁有 7 / 14 / 30 天的选择。任务行：任务号、标题、状态、处理人、周期天数、按期、会话数，点行进 `/tasks/:id`。
- **用法**：两个直方图（用 div 画柱，不引图表库）和两个前 20 名榜单，榜单的行同会话明细，并多一列归属人。
- **小数位**：工具调用/提问、周期天数、停滞天数、每任务会话数都显示一位小数。
- **提示语**：「完成后又开了会话」页签下注明「这是返工的线索，不是结论」。
- **空数据**：每块各自显示空状态（如「窗口内没有会话」）；比率为空显示「—」。
- **数据刷新**：不轮询；切换范围或天数即重新请求。

## 7. 数据模型

迁移一个文件，编号取实现时的下一个空位（写本文时是 0011）：

```sql
ALTER TABLE transcripts ADD COLUMN compaction_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE transcripts ADD COLUMN active_days      TEXT NOT NULL DEFAULT '[]';
```

- `compaction_count`：会话里 `type = compaction-summary` 的消息条数。
- `active_days`：有消息时间戳的日期（`YYYY-MM-DD`，服务器时区）去重、升序后的 JSON 数组，并入顶层 `timestamp` 所在的日期。
- **入库**：`handleIngest` 解析出 `UnifiedTranscript` 后算出两列，写进 `INSERT … ON CONFLICT DO UPDATE` 的两端。内容未变的分支不写。
- **回填**：`(*Server).RepairTranscriptDerived()`（`internal/api/usage_repair.go`），服务启动后在后台协程里跑，做法照 `RepairTranscriptTimes`：
  - `app_meta` 里有完成标记 `transcript_derived_v1` 就直接返回；否则读出全部行的 `id, user_id, sha256, created_at, updated_at`。
  - 逐行读 `BlobDir/transcripts/<user_id>/<id>.json`，算出两列，按 `WHERE id = ? AND sha256 = ?` 更新。扫描期间内容变了的行跳过，并发入库已经写好了新值。
  - 文件缺失、解析失败或算不出日期：`active_days` 写该行 `created_at`、`updated_at` 所在的日期（去重），`compaction_count` 写 0。
  - 结束时写完成标记，并打一条日志（处理数、跳过数）。中途出错不写标记，下次启动重跑。
- **不加索引**：现有 `idx_transcripts_user(user_id, created_at DESC)` 够用，其余是对窗口内行的单表扫描；实测慢了再补。

## 8. 接口

三个接口的参数规则一致：`scope` 缺省 `me`。以下情况返回 400 `bad_request`——`scope=project` 却没带 `project`；`days` 不是 1..365 的整数；`view` 或 `filter` 非法；`limit` 大于 100；`offset` 为负；`idle` 不在 1..365；`created` 或 `collab` 缺 `user`。权限按 §5。查询出错返回 500 `internal`。

| 接口 | 参数 | 响应 |
|---|---|---|
| `GET /api/stats/usage` | `scope`、`project`、`days` | `UsageOverview` |
| `GET /api/stats/usage/sessions` | 同上，加 `user`、`view`（`active` / `started` / `compacted`，缺省 `started`）、`limit`（缺省 50）、`offset` | `{ total, hidden, sessions }` |
| `GET /api/stats/usage/tasks` | 同上，加 `user`、`filter`（缺省 `done`）、`idle`、`limit`、`offset` | `{ total, tasks }` |

- 会话列表的排序：`view=active` 按 `updated_at` 降序，其余按 `created_at` 降序。`total` 是返回给调用者的行数，不含无权查看的。
- wire 类型定义在 `internal/db/usage_stats.go`。标注「仅 …」的字段在不适用的行里是 `null`。

```go
type UsageOverview struct {
	Scope          string           `json:"scope"`          // me | team | project
	Days           int              `json:"days"`
	From           int64            `json:"from"`           // 毫秒
	To             int64            `json:"to"`
	Me             *UsageMember     `json:"me,omitempty"`   // scope=me
	Team           *UsageMembers    `json:"team,omitempty"` // scope=team | project
	Tasks          UsageTaskSummary `json:"tasks"`
	Trend          UsageTrend       `json:"trend"`
	Lengths        []UsageBucket    `json:"lengths"`        // 五档，顺序固定，空档也返回
	ToolsPerPrompt []UsageBucket    `json:"toolsPerPrompt"` // 四档，同上
	TopCompactions []UsageSession   `json:"topCompactions"`
	TopDeletions   []UsageSession   `json:"topDeletions"`
}

type UsageMember struct {
	User              task.UserRef `json:"user"`
	ActiveDays        int64        `json:"activeDays"`
	Sessions          int64        `json:"sessions"`
	Prompts           int64        `json:"prompts"`
	ToolsPerPrompt    *float64     `json:"toolsPerPrompt"` // 分母为 0 → null
	CompactedSessions int64        `json:"compactedSessions"`
	TasksDone         int64        `json:"tasksDone"`
	OnTime            int64        `json:"onTime"`
	WithDue           int64        `json:"withDue"`
	TasksCreated      int64        `json:"tasksCreated"`
	TasksCollab       int64        `json:"tasksCollab"`
	FoldersLinked     *int64       `json:"foldersLinked,omitempty"` // 仅项目范围
}

type UsageMembers struct {
	Total  int           `json:"total"`  // 成员表的行数
	Active int           `json:"active"` // ActiveDays ≥ 1 的行数
	Rows   []UsageMember `json:"rows"`
}

type UsageTaskSummary struct {
	Done                int64    `json:"done"`
	WithDue             int64    `json:"withDue"`
	OnTime              int64    `json:"onTime"`
	LinkedDone          int64    `json:"linkedDone"`
	SessionsPerDoneTask *float64 `json:"sessionsPerDoneTask"` // LinkedDone = 0 → null
	CycleMedianDays     *float64 `json:"cycleMedianDays"`     // Done = 0 → null
}

type UsageTrend struct {
	Unit    string             `json:"unit"` // day | week
	Buckets []UsageTrendBucket `json:"buckets"`
}

type UsageTrendBucket struct {
	Label    string `json:"label"` // 按日 MM-DD；按周是周一的 MM-DD
	Active   int64  `json:"active"` // 管理范围：桶内活跃成员数；me：桶内活跃天数
	Sessions int64  `json:"sessions"`
}

type UsageBucket struct {
	Label    string `json:"label"`
	Sessions int64  `json:"sessions"`
}

type UsageSession struct {
	ID              string  `json:"id"`
	TranscriptID    string  `json:"transcriptId"`
	Source          string  `json:"source"`
	Model           *string `json:"model"`
	Cwd             *string `json:"cwd,omitempty"`
	Username        string  `json:"username,omitempty"` // 管理范围才有
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`
	MessageCount    int     `json:"messageCount"`
	ToolCount       int     `json:"toolCount"`
	UserMsgCount    int     `json:"userMsgCount"`
	CompactionCount int     `json:"compactionCount"`
	FilesChanged    int     `json:"filesChanged"`
	LinesAdded      int64   `json:"linesAdded"`
	LinesRemoved    int64   `json:"linesRemoved"`
}

type UsageTask struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Status      task.Status   `json:"status"`
	ProjectID   string        `json:"projectId"`
	ProjectName string        `json:"projectName"`
	Assignee    *task.UserRef `json:"assignee"`  // 没有处理人 → null
	DueAt       *int64        `json:"dueAt"`     // 没有截止日 → null
	OnTime      *bool         `json:"onTime"`    // 已完成且有截止日 → true/false，否则 null
	CycleDays   *float64      `json:"cycleDays"` // 已完成 → 创建到完成的天数（不限 done 列表）
	Links       int64         `json:"links"`     // 有效关联数
	IdleDays    *float64      `json:"idleDays"`  // 仅 stalled
}
```

## 9. 实现分层

| 位置 | 职责 |
|---|---|
| `internal/transcript/activity.go` | 纯函数：`CompactionCount(tr)`、`ActiveDays(tr, loc)`，以及入库与回填共用的 `ActiveDaysJSON`（内容里取不到日期时，退化成起止两个时刻所在的日期） |
| `internal/db/usage_stats.go` | `ResolveUsageScope`（§5 的校验，返回 `ErrNotFound` 或新增的 `ErrForbidden`）；窗口计算；`UsageOverview`、`UsageSessions`、`UsageTasks` 三个查询。范围判定只有这一份，三个查询共用 |
| `internal/api/usage_stats_handlers.go` | 三个 handler：解析参数、映射错误、写 JSON |
| `internal/api/usage_repair.go` | `RepairTranscriptDerived` |
| `internal/api/ingest.go`、`server.go`、`collab_helpers.go` | 入库写两列；注册三条路由；`writeCollabErr` 认 `ErrForbidden`（403 `forbidden`） |
| `cmd/lumen-server/main.go` | 启动时起回填协程 |
| `web/src/pages/Stats.tsx` | 路由页：控件、分区布局、网址状态 |
| `web/src/components/usage/` | `MemberTable`、`Drilldown`、`TaskPanel`、`UsageCharts` |
| `web/src/components/TopNav.tsx`、`web/src/main.tsx`、`web/src/types.ts` | 入口、路由、wire 类型 |
| `USAGE.md` | 新增「统计」一节：三个范围谁能看、口径速记、两条线索怎么读 |

## 10. 边界与错误处理

**容易误读的地方**（页面上配一句说明）

- 成员表各行相加可能不等于任务汇总：汇总里还有没指定处理人的任务，以及已经离开项目的成员做的任务。
- 项目范围里标了「未关联目录」的成员，会话数一定是 0。
- 「完成后又开了会话」是线索，不是结论：收尾、补充、提问都会落进来。
- 按期按**现在的**截止时间算，事后改过截止日的任务按改后的算。
- 日期按服务器时区划分。服务器跑在 UTC 环境里时，北京时间 0 点到 8 点的会话会算到前一天。
- 升级后回填跑完之前，活跃天数和压缩的数字偏小。

**出错时**

- 前端：汇总加载失败时整页显示「统计加载失败」和重试按钮——数字缺失会被读成 0，不能像旧卡片那样静默。范围被拒绝（403 / 404）时显示「没有权限查看这个范围」和「回到我的」。明细加载失败只在明细区报错，汇总照常。
- 服务端：回填失败只记日志，不影响服务；因为没写完成标记，下次启动重试。

## 11. 测试

- **纯函数**（`internal/transcript/activity_test.go`）：数压缩；取活动日期——去重、跨天、并入顶层时间戳、完全没有时间戳时为空。
- **数据层**（`internal/db/usage_stats_test.go`，用 `newTestDB` 和协作夹具）：
  - 范围与权限：三种范围各算各的；非管理员请求 `team` 或别人项目的管理视角被拒；看不到的项目是 `ErrNotFound`；成员的「我的」受查看范围约束；已归档项目照常可看。
  - 窗口边界：开始于窗口之前、窗口内还有活动的会话，不计入会话数，计入活跃天数；`from` 落在本地零点。
  - 跨天会话的活跃天数；压缩 2 次及以上的判定。
  - 按期率排除没有截止日的任务，`withDue` 正确；周期中位数在奇数个、偶数个、为空时各对。
  - `reworked`：完成之后开始的会话才算；完成之前开始的不算；已解除关联的不算；会话不在窗口内的不算。
  - `stalled`：待办和已完成的不算；停滞天数按 `idle` 过滤。
  - 回收站的任务不算；没有会话的成员也在表里；项目范围标出未关联目录；`foldersLinked` 只在项目范围出现。
  - 直方图分档，含 `user_msg_count = 0` 的会话不参与工具调用分布。
  - 下钻：无权查看的会话只计入 `hidden`、不出现在返回里；分页正确；`me` 忽略 `user`。
- **接口层**（`internal/api/usage_stats_test.go`）：三个端点的参数校验与状态码。
- **回填**（`internal/api/usage_repair_test.go`）：有文件的行被填；缺文件的退化成起止日期；第二次调用不再改动；不覆盖扫描期间内容变了的行。
- **入库**（`internal/api/ingest_test.go` 或同目录）：新传和更新的会话带上两列。
- **schema 版本断言**随迁移编号更新。
- `go test ./...`、`go vet ./...`、`bun run build`、`bun test`。
- **冒烟**：`scripts/full-pipeline-smoke.sh` 加一段调三个接口，断言成员行、任务汇总和下钻的 `hidden`；`scripts/ui-gui-full-smoke.sh` 加一步走页面——切范围、切天数、点数字展开明细、切任务筛选。

## 12. 增补（2026-12-12）：趋势图的两个新数与按人筛选

本节是定稿后的增补，覆盖上文与之出入的地方（§4.1 与 §6 的趋势、§7、§8 的 `UsageTrendBucket`）。

### 12.1 趋势每格的四个数

- `active`、`sessions` 不变。
- **`activeSessions`（会话数）**：桶内有活动的会话条数——`active_days` 落在桶内的会话，之前开的、桶里还在用的也算。按周时一条会话在一周里活跃几天只算一次，跨周的每周各算一次。它与成员表的 `sessions`（窗口内新开的）不是一回事。
- **`workMs`（agent 累计工作时间）**：桶内各天的 `agent_time` 相加，单位毫秒。
  - **agent 工作时长**：一轮从成员发出提问起，到 agent 这一轮的最后一条输出（`agent` / `thinking` / `tool-call`）止，逐段累加相邻两条 agent 输出之间的间隔（第一段从提问起算），各轮相加。它衡量的是 agent 在干活的时间，不是成员开着会话的时间。
  - **轮内长等待封顶**：每段最长按 30 分钟（`transcript.AgentGapCap`）计。隔得更久多半是在等人确认或卡住了；取 30 分钟而不是更短，是因为 hook 合成的会话一轮只有「提问」「收尾」两个时间点，封得太短会把长的一轮算小。
  - 提问之后没有任何 agent 输出的一轮是 0；排在第一条提问之前的 agent 输出无从归属，不算；命令与压缩标记既不起轮也不续轮。
  - 跨零点的段在零点切开，各归各日（服务器时区，与 `active_days` 一致）。
- 只看一个人时（`me`，或管理范围按人筛选），`active` 是桶内活跃天数，不是人数。

### 12.2 数据模型

迁移 `0012_agent_time.sql`：`transcripts.agent_time TEXT NOT NULL DEFAULT '{}'`——JSON 对象，键是日期、值是毫秒，如 `{"2026-12-09":1860000,"2026-12-10":720000}`。

- **入库**：`handleIngest` 用 `transcript.AgentTimeJSON` 算出，与 `compaction_count`、`active_days` 一样写进 upsert 的两端。
- **回填**：`(*Server).RepairTranscriptAgentTime()`，完成标记 `transcript_agent_time_v1`。它与 `RepairTranscriptDerived` 共用骨架 `repairTranscripts`，标记各记各的——前两列早已回填完的库，这一列照样要扫一遍。文件缺失或解析不了的行写 `{}`。

### 12.3 按人筛选

- `GET /api/stats/usage` 加 `user` 参数（`UsageScope.Member`），只对 `team` / `project` 生效，`me` 不认。
- **成员行不跟着筛**：`team.rows` 永远是范围内的花名册（每行本来就是一个人的数字），页面上的成员下拉靠它列人。
- 其余每一块只看这个成员：趋势、两个直方图、两个榜单（仍叠调用者的可见性），以及任务汇总——只看处理人是这个成员的任务，与 `me` 走同一条 `taskOwnedCond`。
- 不校验 `user` 在不在范围里：不在的（例如已离开的成员）数字全是 0，由页面给出「看全部成员」的出路。
- 另两个接口的 `user` 仍是列表条件，不经 `UsageScope`。

### 12.4 页面

- 顶部控件加一个成员下拉（「全部成员」加花名册，按显示名排），`user` 写进网址；换范围时清掉，换天数时保留。
- 趋势图每格两排、共用一根横轴：轴上是三个计数（同一把尺），轴下是 agent 累计工作时间（另用一把尺——时长和条数差着量级，画在一起小的那几根就看不见了）。图例第四项带窗口内的合计。窄屏上整张图横向滚动。
- 按人筛选时：标题是「近 N 天 某人 活跃 x 天」，成员表换成这个成员的数字卡，「任务」「用法」的标题点明是谁的。

### 12.5 测试

- `internal/transcript/activity_test.go`：两轮相加、跨零点、长等待封顶、没有输出的轮、命令与压缩不续轮。
- `internal/db/usage_stats_lists_test.go`：日与周两种分桶下的 `activeSessions`（一周只算一次、跨周各算一次）与 `workMs`；按人筛选后各块只算这个成员、花名册不变、`me` 不认。
- `internal/api`：入库写 `agent_time`（新建与更新）、回填与完成标记、`user` 参数。
- `web/test/usage.test.ts`：网址里的 `user`、查询串、成员下拉的排序、时长的说法。
