# AI 使用观察页（统计） Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 新开一页「统计」（`/stats`）：按「我的 / 全站 / 某个项目」和近 7 / 30 / 90 天，实时汇总成员的 AI 使用、任务交付和返工线索，每个数字都能下钻到底层的会话与任务。

**Architecture:** 全部现算，不存汇总。只为 `transcripts` 加两列（`compaction_count`、`active_days`：入库时从内容里算，服务启动后在后台回填一次历史行）。`internal/db/usage_stats.go` 用同一份范围判定（`ResolveUsageScope`）支撑三个只读接口——`GET /api/stats/usage` 及其下的 `/sessions`、`/tasks`；汇总给的是范围内的全量数字，下钻列表按 `TranscriptCanSeeSQL` 过滤并报告无权查看的条数。前端 `web/src/pages/Stats.tsx` 把范围与天数放在网址里，成员表、下钻明细、任务区、趋势与用法各是一个组件（`web/src/components/usage/`）。

**Tech Stack:** Go 1.27 + chi + modernc SQLite（`json_each`）；React 19 + TanStack Query v5（`useInfiniteQuery`）+ react-router-dom v7 + Tailwind v4；bun test；冒烟是 bash 脚本与 CDP 页面走查。

---

## 执行之前

- 设计文档：`docs/superpowers/specs/2026-12-10-usage-stats-design.md`。下文说「设计 §N」都指它；口径以它为准，代码注释里也标了对应的小节。
- **不要提交。** 这个仓库的改动由用户自己在工作流里提交：计划里没有提交步骤，执行时也不要 `git commit`，除非用户明确要求。
- 不要碰真实的数据目录。验证全走 `go test`（内存库或临时目录）和两个冒烟脚本（它们各起一个隔离的服务端）。要人工看页面时，服务端由用户用自己的 `LUMEN_SECRET` 启动。
- 迁移编号：计划写的是 `0011`。动手前看一眼 `internal/db/migrations/`；如果 `0011` 已经被别的改动占了，就用下一个空号，并把 Task 2 里的版本断言改成同一个数字。
- 同一个工作目录里可能有别的会话在干活：改已有文件之前先读当前内容。
- 顺序不能乱：Task 2（迁移）在 Task 3（入库）之前；后端（Task 1–10）在前端（Task 11–15）之前——页面要对着已经能用的接口调。
- Go 测试输出的耗时数字每次都不同，Expected 里只看前面那几个字。
- 这份计划的 18 个任务已经在仓库外的一份干净 HEAD 副本上按顺序回放过：每一步写下去的文件、每一条命令和它的结果都与下文一致。照着做即可；某一步的结果和 Expected 对不上，先停下来看是哪一步走样了，不要跳过去。

---

## 文件结构

| 文件 | 责任 |
|---|---|
| `internal/transcript/activity.go` | 纯函数：数压缩、取活动日期，以及入库与回填共用的 `ActiveDaysJSON` |
| `internal/transcript/activity_test.go` | 上面的单测 |
| `internal/db/migrations/0011_usage_stats.sql` | `transcripts` 加 `compaction_count`、`active_days` 两列 |
| `internal/db/shares_test.go` | schema 版本断言 10 → 11 |
| `internal/api/ingest.go` | 入库时算出并写入两列 |
| `internal/api/usage_ingest_test.go` | 新传、重传两种情况下两列的值 |
| `internal/api/usage_repair.go` | `RepairTranscriptDerived`：启动后回填历史行 |
| `internal/api/usage_repair_test.go` | 回填的单测 |
| `cmd/lumen-server/main.go` | 启动后的协程里多调一次回填 |
| `internal/db/usage_stats.go` | wire 类型、范围判定、窗口计算、`UsageOverview` |
| `internal/db/usage_stats_test.go` | 范围、窗口、成员行、任务数字的单测 |
| `internal/db/usage_stats_lists.go` | 两个下钻列表：`UsageSessions`、`UsageTasks` |
| `internal/db/usage_stats_lists_test.go` | 趋势与用法、两个列表的单测 |
| `internal/api/usage_stats_handlers.go` | 三个 handler：解析参数、映射错误 |
| `internal/api/usage_stats_test.go` | 三个端点的参数校验与状态码 |
| `internal/api/server.go`、`internal/api/collab_helpers.go` | 注册三条路由；`writeCollabErr` 认 `ErrForbidden` |
| `web/src/types.ts` | wire 类型 |
| `web/src/lib/usage.ts` | 网址参数、排序、数字格式、下钻映射（纯函数） |
| `web/test/usage.test.ts` | 上面的 bun 单测 |
| `web/src/components/usage/` | `ui.ts`、`UsageList`、`SessionRow`、`TaskRow`、`Drilldown`、`MemberTable`、`TaskPanel`、`UsageCharts` |
| `web/src/pages/Stats.tsx` | 路由页：控件、分区、网址状态 |
| `web/src/main.tsx`、`web/src/components/TopNav.tsx` | 路由与顶栏入口 |
| `USAGE.md` | §4.12「统计：AI 使用观察页」 |
| `scripts/full-pipeline-smoke.sh` | 新增 N 段：三个接口的断言 |
| `scripts/ui-gui-full-e2e.ts` | 新增 9c 步与成员走查：页面走查 |

---

### Task 1：纯函数：数压缩、取活动日期

`compaction_count` 与 `active_days` 两列的值都从会话内容里算。算法定在 `internal/transcript`，入库（Task 3）和回填（Task 4）共用同一份，两边算出来的才一致。

**Files:**

- Create: `internal/transcript/activity.go`
- Test: `internal/transcript/activity_test.go`

- [ ] **Step 1：写失败的测试**

创建 `internal/transcript/activity_test.go`（Go）：

```go
package transcript

import (
	"testing"
	"time"
)

// 东八区：日期边界落在 UTC 的 16:00，能测出「按哪个时区取日期」。
var cst = time.FixedZone("CST", 8*3600)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	t = t.In(cst)
	return &t
}

func TestCompactionCount(t *testing.T) {
	tr := &UnifiedTranscript{Messages: []Message{
		{Type: MsgUser}, {Type: MsgCompactionSummary}, {Type: MsgAgent}, {Type: MsgCompactionSummary},
	}}
	if got := CompactionCount(tr); got != 2 {
		t.Errorf("CompactionCount = %d, want 2", got)
	}
	if got := CompactionCount(&UnifiedTranscript{}); got != 0 {
		t.Errorf("empty transcript: CompactionCount = %d, want 0", got)
	}
}

func TestActiveDays(t *testing.T) {
	// 去重、升序；并入顶层时间戳；UTC 的 17:30 在东八区已经是第二天。
	tr := &UnifiedTranscript{
		Timestamp: *at("2026-12-12T01:00:00Z"), // 东八区 12-12 09:00
		Messages: []Message{
			{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},  // 12-10 09:00
			{Type: MsgAgent, Timestamp: at("2026-12-10T09:00:00Z")}, // 12-10 17:00，同一天
			{Type: MsgUser, Timestamp: at("2026-12-10T17:30:00Z")},  // 12-11 01:30
			{Type: MsgAgent}, // 没有时间戳
		},
	}
	got := ActiveDays(tr, cst)
	want := []string{"2026-12-10", "2026-12-11", "2026-12-12"}
	if len(got) != len(want) {
		t.Fatalf("ActiveDays = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ActiveDays[%d] = %s, want %s", i, got[i], want[i])
		}
	}
	// 同一组时间戳换一个时区，日期可以不同：UTC-10 下第一条落在 12-09。
	if got := ActiveDays(&UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},
	}}, time.FixedZone("HST", -10*3600)); got[0] != "2026-12-09" {
		t.Errorf("ActiveDays in UTC-10 = %v, want first day 2026-12-09", got)
	}
}

func TestActiveDaysWithoutTimestamps(t *testing.T) {
	if got := ActiveDays(&UnifiedTranscript{}, cst); len(got) != 0 {
		t.Errorf("no time info at all: ActiveDays = %v, want empty", got)
	}
}

func TestActiveDaysJSON(t *testing.T) {
	a, _ := time.Parse(time.RFC3339, "2026-12-09T20:00:00Z") // 东八区 12-10 04:00
	b, _ := time.Parse(time.RFC3339, "2026-12-11T20:00:00Z") // 东八区 12-12 04:00
	// 没有任何时间信息：退化成起止两个时刻所在的日期。
	got := ActiveDaysJSON(&UnifiedTranscript{}, a.UnixMilli(), b.UnixMilli(), cst)
	if want := `["2026-12-10","2026-12-12"]`; got != want {
		t.Errorf("fallback = %s, want %s", got, want)
	}
	// 起止是同一时刻：只有一个日期。
	if got := ActiveDaysJSON(&UnifiedTranscript{}, a.UnixMilli(), a.UnixMilli(), cst); got != `["2026-12-10"]` {
		t.Errorf("same instant = %s, want [\"2026-12-10\"]", got)
	}
	// 有内容日期时不用退化值。
	tr := &UnifiedTranscript{Messages: []Message{{Type: MsgUser, Timestamp: at("2026-12-01T01:00:00Z")}}}
	if got := ActiveDaysJSON(tr, a.UnixMilli(), b.UnixMilli(), cst); got != `["2026-12-01"]` {
		t.Errorf("content days = %s, want [\"2026-12-01\"]", got)
	}
	// 空列表编成 []，不是 null——这是列的缺省值，查询靠它判断。
	if got := DaysJSON(nil); got != "[]" {
		t.Errorf("DaysJSON(nil) = %s, want []", got)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/transcript/ -run 'TestCompactionCount|TestActiveDays'`

Expected: FAIL——编译不过，报 `undefined: CompactionCount`（函数还没写）

- [ ] **Step 3：写实现**

四个函数：`CompactionCount` 数 `compaction-summary` 消息；`ActiveDays` 取有内容的日子（去重、升序，并入顶层 `timestamp`）；`DaysJSON` 把日期编成 JSON 数组（空列表编成 `[]`）；`ActiveDaysJSON` 是入库与回填共用的入口——内容里一个日期都取不到时，退化成起止两个时刻所在的日期（`InstantsDays`）。

创建 `internal/transcript/activity.go`（Go）：

```go
package transcript

import (
	"encoding/json"
	"sort"
	"time"
)

// CompactionCount 数会话里有几条上下文压缩标记（统计页的「反复压缩」）。
func CompactionCount(tr *UnifiedTranscript) int {
	n := 0
	for i := range tr.Messages {
		if tr.Messages[i].Type == MsgCompactionSummary {
			n++
		}
	}
	return n
}

// ActiveDays 返回会话有内容的日子：消息时间戳与顶层时间戳在 loc 时区下的日期（YYYY-MM-DD），
// 去重、升序。完全没有时间信息时返回空列表。
func ActiveDays(tr *UnifiedTranscript, loc *time.Location) []string {
	seen := map[string]struct{}{}
	add := func(ts time.Time) {
		if !ts.IsZero() {
			seen[ts.In(loc).Format("2006-01-02")] = struct{}{}
		}
	}
	for i := range tr.Messages {
		if ts := tr.Messages[i].Timestamp; ts != nil {
			add(*ts)
		}
	}
	add(tr.Timestamp)
	return sortedDays(seen)
}

// InstantsDays 返回若干毫秒时刻在 loc 时区下的日期，去重、升序。回填时文件读不出来，就拿行的
// 起止时间凑一对日期，不让这一行的活跃天数凭空变成 0。
func InstantsDays(loc *time.Location, ms ...int64) []string {
	seen := map[string]struct{}{}
	for _, t := range ms {
		seen[time.UnixMilli(t).In(loc).Format("2006-01-02")] = struct{}{}
	}
	return sortedDays(seen)
}

// DaysJSON 把日期列表编成 JSON 数组；空列表编成 []（active_days 列的缺省值），不是 null。
func DaysJSON(days []string) string {
	if days == nil {
		days = []string{}
	}
	b, _ := json.Marshal(days) // 字符串切片的序列化不会失败
	return string(b)
}

// ActiveDaysJSON 是入库与回填共用的算法，产出 transcripts.active_days 列的值：先取内容里的
// 日期，一条都取不到时退化为 fromMs、toMs 两个时刻所在的日期。
func ActiveDaysJSON(tr *UnifiedTranscript, fromMs, toMs int64, loc *time.Location) string {
	days := ActiveDays(tr, loc)
	if len(days) == 0 {
		days = InstantsDays(loc, fromMs, toMs)
	}
	return DaysJSON(days)
}

func sortedDays(seen map[string]struct{}) []string {
	days := make([]string, 0, len(seen))
	for d := range seen {
		days = append(days, d)
	}
	sort.Strings(days)
	return days
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/transcript/ -run 'TestCompactionCount|TestActiveDays'`

Expected: `ok  	lumen/internal/transcript`

- [ ] **Step 5：格式与静态检查**

Run: `gofmt -l internal/transcript`

Expected: 没有输出

Run: `go vet ./internal/transcript/`

Expected: `no test files` 之类的一行提示，或没有输出；退出码 0

---

### Task 2：迁移：`transcripts` 加两列

先改 schema 版本断言让它失败，再加迁移。迁移由 `internal/db/db.go` 的 `Migrate` 逐个执行（每个文件一个事务），文件名前缀就是版本号。

**Files:**

- Create: `internal/db/migrations/0011_usage_stats.sql`
- Modify: `internal/db/shares_test.go:60-63`

- [ ] **Step 1：把版本断言改成 11**

在 `internal/db/shares_test.go` 里找到：

```go
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 10 {
		t.Errorf("schema 版本 = %d, %v；want 10", version, err)
	}
}
```

改成：

```go
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 11 {
		t.Errorf("schema 版本 = %d, %v；want 11", version, err)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run TestShareMigrationCreatesTables`

Expected: FAIL，报 `schema 版本 = 10 …；want 11`

- [ ] **Step 3：写迁移**

创建 `internal/db/migrations/0011_usage_stats.sql`（SQL）：

```sql
-- 统计页（AI 使用观察）用的两个派生列。都在入库时从会话内容算出；升级前已有的行由服务
-- 启动后的 RepairTranscriptDerived 回填一次（internal/api/usage_repair.go）。
-- compaction_count：会话里上下文压缩标记（type = compaction-summary）的条数。
-- active_days：有内容的日期（YYYY-MM-DD，服务器时区）去重升序的 JSON 数组，
--              如 ["2026-12-09","2026-12-10"]；[] 表示还没有算过。
ALTER TABLE transcripts ADD COLUMN compaction_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE transcripts ADD COLUMN active_days TEXT NOT NULL DEFAULT '[]';
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/`

Expected: `ok  	lumen/internal/db`

---

### Task 3：入库时写入两列

`handleIngest` 解析出 `UnifiedTranscript` 之后，用 Task 1 的函数算出两个值，随 `INSERT … ON CONFLICT DO UPDATE` 一起写进 `transcripts`（设计 §7「入库」）。重传同一条会话时两列跟着刷新。

**Files:**

- Modify: `internal/api/ingest.go:65-149`
- Test: `internal/api/usage_ingest_test.go`

- [ ] **Step 1：写失败的测试**

创建 `internal/api/usage_ingest_test.go`（Go）：

```go
package api

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func tsPtr(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// contentDays 是入库算法的期望值：消息时间戳与顶层时间戳在服务器时区下的日期，去重、升序、
// 编成 JSON——与 transcript.ActiveDaysJSON 的「有内容日期」分支同一个口径。
func contentDays(tr *transcript.UnifiedTranscript) string {
	seen := map[string]struct{}{}
	add := func(ts time.Time) {
		if !ts.IsZero() {
			seen[ts.In(time.Local).Format("2006-01-02")] = struct{}{}
		}
	}
	for i := range tr.Messages {
		if ts := tr.Messages[i].Timestamp; ts != nil {
			add(*ts)
		}
	}
	add(tr.Timestamp)
	days := []string{}
	for d := range seen {
		days = append(days, d)
	}
	sort.Strings(days)
	b, _ := json.Marshal(days)
	return string(b)
}

// 入库时顺手算好统计页要用的两列：压缩次数、有内容的日期（服务器时区）。新建和内容变了
// 的重传（updated）都写，两列跟着内容走。
func TestIngestWritesDerivedColumns(t *testing.T) {
	f := newCollabFixture(t)
	tr := transcript.UnifiedTranscript{V: 1, ID: "sess-derived", Source: transcript.SourceCodex,
		Timestamp: *tsPtr("2026-12-03T10:00:00Z"),
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Text: "先看看", Timestamp: tsPtr("2026-12-02T09:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-02T12:00:00Z")},
			{Type: transcript.MsgUser, Text: "继续", Timestamp: tsPtr("2026-12-03T01:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-03T02:00:00Z")},
		}}
	raw := func(tr transcript.UnifiedTranscript) string {
		b, err := json.Marshal(tr)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	derived := func(row string) (int, string) {
		t.Helper()
		var compactions int
		var days string
		if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, row).
			Scan(&compactions, &days); err != nil {
			t.Fatal(err)
		}
		return compactions, days
	}
	check := func(step string, row string, wantCompactions int, tr transcript.UnifiedTranscript) {
		t.Helper()
		compactions, days := derived(row)
		if compactions != wantCompactions || days != contentDays(&tr) {
			t.Fatalf("%s: derived = %d, %s; want %d, %s", step, compactions, days, wantCompactions, contentDays(&tr))
		}
	}

	row, status := f.ingest(t, "owner", raw(tr))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	check("created", row, 2, tr)

	tr.Messages = tr.Messages[1:] // 少一条用户消息（也少了一个日期），压缩还是 2 条
	if _, status = f.ingest(t, "owner", raw(tr)); status != "updated" {
		t.Fatalf("second upload status = %q", status)
	}
	check("updated", row, 2, tr)

	tr.Messages = tr.Messages[1:] // 再少一条压缩
	if _, status = f.ingest(t, "owner", raw(tr)); status != "updated" {
		t.Fatalf("third upload status = %q", status)
	}
	check("updated again", row, 1, tr)
}

// 完全没有时间信息的会话：活跃日期退化成起止时刻所在的日期（入库时起止都是现在），不会留下 []。
func TestIngestDerivedColumnsWithoutTimestamps(t *testing.T) {
	f := newCollabFixture(t)
	row, _ := f.ingest(t, "owner", `{"v":1,"id":"sess-notime","source":"codex","messages":[]}`)
	var compactions int
	var days string
	if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, row).
		Scan(&compactions, &days); err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(time.Local).Format("2006-01-02")
	if compactions != 0 || days != `["`+today+`"]` {
		t.Fatalf("derived = %d, %s; want 0, [%s]", compactions, days, today)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/api/ -run 'TestIngestWritesDerivedColumns|TestIngestDerivedColumnsWithoutTimestamps'`

Expected: FAIL——报 `created: derived = 0, []; want 2, […]`：两列还没人写

- [ ] **Step 3：改 `ingest.go`（四处）**

第一处：算出两个值。`startMs, lastMs` 已经算好，接在它后面。

在 `internal/api/ingest.go` 里找到：

```go
	startMs, lastMs := start.UnixMilli(), last.UnixMilli()

	tx, err := s.DB.Begin()
	if err != nil {
```

改成：

```go
	startMs, lastMs := start.UnixMilli(), last.UnixMilli()

	// 统计页的两个派生值从内容里算：压缩次数、有内容的日期（服务器时区）。升级前已有的
	// 行由启动后的 RepairTranscriptDerived 回填。
	compactions := transcript.CompactionCount(&tr)
	daysJSON := transcript.ActiveDaysJSON(&tr, startMs, lastMs, time.Local)

	tx, err := s.DB.Begin()
	if err != nil {
```

第二处：`INSERT` 的列清单加上两列，占位符从 23 个变成 25 个。

在 `internal/api/ingest.go` 里找到：

```go
			model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
			output_tokens, reasoning_tokens, total_tokens, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id, transcript_id) DO UPDATE SET
			repo_id=excluded.repo_id, sha256=excluded.sha256, model=excluded.model,
```

改成：

```go
			model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
			output_tokens, reasoning_tokens, total_tokens, created_at, updated_at,
			compaction_count, active_days)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id, transcript_id) DO UPDATE SET
			repo_id=excluded.repo_id, sha256=excluded.sha256, model=excluded.model,
```

第三处：`ON CONFLICT … DO UPDATE SET` 也更新两列。

在 `internal/api/ingest.go` 里找到：

```go
			output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
			total_tokens=excluded.total_tokens,
			created_at=MIN(transcripts.created_at, excluded.created_at), updated_at=excluded.updated_at`,
		id, repoID, user.ID, tr.ID, string(tr.Source), declared,
		tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
```

改成：

```go
			output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
			total_tokens=excluded.total_tokens,
			created_at=MIN(transcripts.created_at, excluded.created_at), updated_at=excluded.updated_at,
			compaction_count=excluded.compaction_count, active_days=excluded.active_days`,
		id, repoID, user.ID, tr.ID, string(tr.Source), declared,
		tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
```

第四处：参数列表末尾接上这两个值，顺序与列清单一致。

在 `internal/api/ingest.go` 里找到：

```go
		tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
		tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
		tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, startMs, lastMs)
	if err != nil {
		writeErr(w, 500, "internal")
```

改成：

```go
		tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
		tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
		tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, startMs, lastMs,
		compactions, daysJSON)
	if err != nil {
		writeErr(w, 500, "internal")
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/api/ -run 'TestIngestWritesDerivedColumns|TestIngestDerivedColumnsWithoutTimestamps'`

Expected: `ok  	lumen/internal/api`

---

### Task 4：回填历史行 + 启动时挂上

升级之前入库的会话没有这两个值。服务启动后在后台协程里逐行读 `BlobDir/transcripts/<user_id>/<id>.json` 补算一遍，做法照 `RepairTranscriptTimes`：带完成标记（`app_meta` 的 `transcript_derived_v1`），按 `sha256` 做乐观校验，中途出错不写标记、下次启动重跑（设计 §7「回填」）。

**Files:**

- Create: `internal/api/usage_repair.go`
- Test: `internal/api/usage_repair_test.go`
- Modify: `cmd/lumen-server/main.go:64-69`

- [ ] **Step 1：写失败的测试**

创建 `internal/api/usage_repair_test.go`（Go）：

```go
package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/transcript"
)

// 升级前已有的会话行，两个派生列由启动后的回填补齐：读落盘的 JSON 算压缩次数与活跃日期；
// 文件读不出来就拿行上的起止时间凑日期；完成标记保证只跑一次；扫描期间内容变过的行不碰。
func TestRepairTranscriptDerived(t *testing.T) {
	f := newCollabFixture(t)
	tr := transcript.UnifiedTranscript{V: 1, ID: "sess-backfill", Source: transcript.SourceCodex,
		Timestamp: *tsPtr("2026-12-03T10:00:00Z"),
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Timestamp: tsPtr("2026-12-02T09:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-03T02:00:00Z")},
		}}
	raw, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := f.ingest(t, "owner", string(raw))
	lost, _ := f.ingest(t, "owner", plainTranscript("sess-lost", "hi", `~\x`))
	if err := os.Remove(filepath.Join(f.s.BlobDir, "transcripts", f.owner.ID, lost+".json")); err != nil {
		t.Fatal(err)
	}
	derived := func(id string) (int, string) {
		t.Helper()
		var compactions int
		var days string
		if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, id).
			Scan(&compactions, &days); err != nil {
			t.Fatal(err)
		}
		return compactions, days
	}
	reset := func() {
		t.Helper()
		if _, err := f.s.DB.Exec(`UPDATE transcripts SET compaction_count = 0, active_days = '[]'
			WHERE id IN (?, ?)`, row, lost); err != nil {
			t.Fatal(err)
		}
	}
	reset()

	n, err := f.s.RepairTranscriptDerived()
	if err != nil || n != 2 {
		t.Fatalf("first repair = %d, %v; want 2", n, err)
	}
	if compactions, days := derived(row); compactions != 1 || days != contentDays(&tr) {
		t.Errorf("backfilled row = %d, %s; want 1, %s", compactions, days, contentDays(&tr))
	}
	var created, updated int64
	if err := f.s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE id = ?`, lost).
		Scan(&created, &updated); err != nil {
		t.Fatal(err)
	}
	want := transcript.DaysJSON(transcript.InstantsDays(time.Local, created, updated))
	if compactions, days := derived(lost); compactions != 0 || days != want {
		t.Errorf("row without file = %d, %s; want 0, %s", compactions, days, want)
	}

	// 完成标记生效：再调用不扫描，也不改动数据。
	reset()
	if n, err = f.s.RepairTranscriptDerived(); err != nil || n != 0 {
		t.Fatalf("second repair = %d, %v; want 0", n, err)
	}
	if compactions, days := derived(row); compactions != 0 || days != "[]" {
		t.Errorf("second repair touched the row: %d, %s", compactions, days)
	}

	// 扫描期间行内容变过（并发入库）：sha 对不上就不写——入库已经带着新内容算好了。
	var current string
	if err := f.s.DB.QueryRow(`SELECT sha256 FROM transcripts WHERE id = ?`, row).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.repairDerivedRow(derivedRow{id: row, userID: f.owner.ID, sha: "stale-" + current}); err != nil || n != 0 {
		t.Fatalf("stale sha: wrote %d rows, %v; want 0", n, err)
	}
	if compactions, days := derived(row); compactions != 0 || days != "[]" {
		t.Errorf("stale repair touched the row: %d, %s", compactions, days)
	}

	// 标记被清掉（例如数据目录是从旧备份恢复的）：下次启动重跑，结果一样。
	if _, err := f.s.DB.Exec(`DELETE FROM app_meta WHERE key = ?`, transcriptDerivedRepairKey); err != nil {
		t.Fatal(err)
	}
	if n, err = f.s.RepairTranscriptDerived(); err != nil || n != 2 {
		t.Fatalf("repair after marker cleared = %d, %v; want 2", n, err)
	}
	if compactions, days := derived(row); compactions != 1 || days != contentDays(&tr) {
		t.Errorf("repaired again = %d, %s; want 1, %s", compactions, days, contentDays(&tr))
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/api/ -run TestRepairTranscriptDerived`

Expected: FAIL——编译不过，报 `f.s.RepairTranscriptDerived undefined`

- [ ] **Step 3：写回填**

创建 `internal/api/usage_repair.go`（Go）：

```go
package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"lumen/internal/transcript"
)

// transcriptDerivedRepairKey 是压缩次数 / 活跃日期回填的完成标记（app_meta 键）。
const transcriptDerivedRepairKey = "transcript_derived_v1"

// derivedRow 是回填开始时拍下的行快照：sha 用来做乐观校验，起止时间是文件读不出来时的退化值。
type derivedRow struct {
	id, userID, sha  string
	created, updated int64
}

// RepairTranscriptDerived 一次性回填 transcripts 的两个派生列（compaction_count、active_days）。
//
// 这两列从会话内容里算，入库时写；升级前已有的行缺省是 0 和 []，由这里按落盘的
// UnifiedTranscript 补齐（统计页的「活跃天数」「反复压缩」靠它们）。与 RepairTranscriptTimes
// 同一套做法：逐份读 JSON，不能每次启动都做——成功后写 app_meta 标记，之后直接短路。
//
// 文件缺失、解析失败的行不跳过：active_days 退化成行上起止时间所在的日期，免得这些行的
// 活跃天数凭空是 0。更新带 sha 乐观校验：扫描期间行内容变过的，并发入库已经带着新内容
// 算好了，不去覆盖。返回写了多少行；中途出错不写标记，下次启动重跑。
func (s *Server) RepairTranscriptDerived() (int, error) {
	if s.BlobDir == "" {
		return 0, errors.New("repair transcript derived: BlobDir is empty")
	}
	var done string
	err := s.DB.QueryRow(`SELECT value FROM app_meta WHERE key=?`, transcriptDerivedRepairKey).Scan(&done)
	if err == nil {
		return 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	rows, err := s.DB.Query(`SELECT id, user_id, sha256, created_at, updated_at FROM transcripts`)
	if err != nil {
		return 0, err
	}
	var all []derivedRow
	for rows.Next() {
		var r derivedRow
		if err := rows.Scan(&r.id, &r.userID, &r.sha, &r.created, &r.updated); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	changed, stale := 0, 0
	for _, r := range all {
		n, err := s.repairDerivedRow(r)
		if err != nil {
			return changed, err
		}
		if n > 0 {
			changed++
		} else {
			stale++
		}
	}

	if _, err := s.DB.Exec(`INSERT INTO app_meta (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		transcriptDerivedRepairKey, fmt.Sprintf("%d", time.Now().Unix())); err != nil {
		return changed, err
	}
	if len(all) > 0 {
		log.Printf("transcript derived repair: %d/%d rows filled (%d changed during the scan)",
			changed, len(all), stale)
	}
	return changed, nil
}

// repairDerivedRow 回填一行，返回写了几行（0 = 行内容在扫描期间变过）。
func (s *Server) repairDerivedRow(r derivedRow) (int, error) {
	compactions := 0
	var days []string
	data, err := os.ReadFile(filepath.Join(s.BlobDir, "transcripts", r.userID, r.id+".json"))
	if err == nil {
		var tr transcript.UnifiedTranscript
		if json.Unmarshal(data, &tr) == nil {
			compactions = transcript.CompactionCount(&tr)
			days = transcript.ActiveDays(&tr, time.Local)
		}
	}
	if len(days) == 0 {
		days = transcript.InstantsDays(time.Local, r.created, r.updated)
	}
	res, err := s.DB.Exec(`UPDATE transcripts SET compaction_count=?, active_days=?
		WHERE id=? AND sha256=?`, compactions, transcript.DaysJSON(days), r.id, r.sha)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/api/ -run TestRepairTranscriptDerived`

Expected: `ok  	lumen/internal/api`

- [ ] **Step 5：启动协程里多调一次**

在 `cmd/lumen-server/main.go` 里找到：

```go
			log.Printf("transcript times repair: %v", err)
		}
	}()
	router := s.Router()
```

改成：

```go
			log.Printf("transcript times repair: %v", err)
		}
		// 统计页的两个派生列（压缩次数、活跃日期）也是逐份读 JSON，接在时间回填之后跑，
		// 同样带完成标记。回填跑完之前，统计页的活跃天数与压缩数字偏小。
		if _, err := s.RepairTranscriptDerived(); err != nil {
			log.Printf("transcript derived repair: %v", err)
		}
	}()
	router := s.Router()
```

- [ ] **Step 6：整体编译与静态检查**

Run: `go build ./...`

Expected: 没有输出

Run: `go vet ./cmd/... ./internal/api/`

Expected: 没有输出

---

### Task 5：数据层：wire 类型、范围判定、时间窗口

新建 `internal/db/usage_stats.go`。wire 类型一次定好（设计 §8）；`ResolveUsageScope` 是三个接口共用的范围校验（设计 §5），返回 `ErrNotFound`（项目不让你看到）或新增的 `ErrForbidden`（看得到、但不是管理员）；`NewUsageWindow` 把窗口对齐到服务器本地时区的零点（设计 §4.1）。这一步的 import 块只有 `errors`、`math`、`time` 和 `task`——Go 不允许留着没用到的 import；`sort` 在 Task 6 加进来，`database/sql` 在 Task 7 加进来。

**Files:**

- Create: `internal/db/usage_stats.go`
- Test: `internal/db/usage_stats_test.go`

- [ ] **Step 1：写失败的测试**

创建 `internal/db/usage_stats_test.go`（Go）：

```go
package db

import (
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"lumen/internal/task"
)

// usageClock 是统计测试的固定时钟：2026-12-10（周四）12:00，配一个近 7 天的窗口——
// 窗口从 12-04 的本地零点起，到这个时刻止。
func usageClock() (now time.Time, w UsageWindow) {
	now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	return now, NewUsageWindow(7, now)
}

func localDay(ms int64) string { return time.UnixMilli(ms).In(time.Local).Format("2006-01-02") }

// daysOf 把若干时刻的本地日期编成 active_days 的值（去重、升序）。
func daysOf(ms ...int64) string {
	seen := map[string]bool{}
	for _, m := range ms {
		seen[localDay(m)] = true
	}
	out := []string{}
	for d := range seen {
		out = append(out, d)
	}
	sort.Strings(out)
	b, _ := json.Marshal(out)
	return string(b)
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameTaskSummary(a, b UsageTaskSummary) bool {
	return a.Done == b.Done && a.WithDue == b.WithDue && a.OnTime == b.OnTime && a.LinkedDone == b.LinkedDone &&
		sameFloat(a.SessionsPerDoneTask, b.SessionsPerDoneTask) && sameFloat(a.CycleMedianDays, b.CycleMedianDays)
}

// usageSession 是一条统计测试用的会话行：时间、计数、压缩次数、活跃日期全由调用者指定。
type usageSession struct {
	user                 string
	cwd                  string
	createdAt, updatedAt int64
	msgs, tools, prompts int
	compactions          int
	added, removed       int64
	days                 string
}

func mustUsageSession(t *testing.T, d *DB, f usageSession) string {
	t.Helper()
	id := NewID()
	mustExec(t, d, `INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, cwd, message_count, tool_count, user_msg_count,
			lines_added, lines_removed, compaction_count, active_days, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, f.user, "tid-"+id, "claude-code", "sha256-"+id, f.cwd, f.msgs, f.tools, f.prompts,
		f.added, f.removed, f.compactions, f.days, f.createdAt, f.updatedAt)
	return id
}

// usageTask 是统计测试用的任务：建好之后把处理人、状态和时间戳直接写成指定的值（0 = 不设）。
type usageTask struct {
	assignee             string
	status               task.Status // 空 = 待开始
	createdAt, updatedAt int64
	doneAt, dueAt        int64
}

func mustUsageTask(t *testing.T, d *DB, projectID, createdBy string, f usageTask) string {
	t.Helper()
	tk, err := d.CreateTask(NewTask{ProjectID: projectID, CreatedBy: createdBy,
		Fields: task.TaskUpdate{Title: pstr("任务")}})
	if err != nil {
		t.Fatal(err)
	}
	status := f.status
	if status == "" {
		status = task.StatusTodo
	}
	var doneAt, dueAt any
	if f.doneAt != 0 {
		doneAt = f.doneAt
	}
	if f.dueAt != 0 {
		dueAt = f.dueAt
	}
	mustExec(t, d, `UPDATE tasks SET assignee_id = ?, status = ?, created_at = ?, updated_at = ?,
		done_at = ?, due_at = ? WHERE id = ?`,
		nullable(f.assignee), string(status), f.createdAt, f.updatedAt, doneAt, dueAt, tk.ID)
	return tk.ID
}

func mustLink(t *testing.T, d *DB, taskID, transcriptID string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO task_sessions (task_id, transcript_id, how, created_at) VALUES (?,?,'manual',?)`,
		taskID, transcriptID, time.Now().UnixMilli())
}

func mustCollaborator(t *testing.T, d *DB, taskID, userID, role string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO task_collaborators (task_id, user_id, role, added_by, created_at) VALUES (?,?,?,?,?)`,
		taskID, userID, role, userID, time.Now().UnixMilli())
}

func TestUsageWindowStartsAtLocalMidnight(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	w := NewUsageWindow(7, now)
	want := time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local).UnixMilli()
	if w.From != want || w.To != now.UnixMilli() || w.Days != 7 {
		t.Fatalf("window = %+v, want [%d, %d]", w, want, now.UnixMilli())
	}
	if w := NewUsageWindow(1, now); w.From != time.Date(2026, 12, 10, 0, 0, 0, 0, time.Local).UnixMilli() {
		t.Errorf("one day = [%d, %d], want today from midnight", w.From, w.To)
	}
}

func TestUsageScopeResolve(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer) // owner 是项目管理员，peer 是普通成员
	other := mustProject(t, d, outsider)
	resolve := func(user, scope, project string) error {
		_, err := d.ResolveUsageScope(user, scope, project)
		return err
	}

	// 我的：人人可选。
	for _, u := range []*User{root, owner, peer, outsider} {
		if err := resolve(u.ID, "me", ""); err != nil {
			t.Errorf("scope=me as %s: %v", u.Username, err)
		}
	}
	// 全站：只有站点管理员。
	if err := resolve(root.ID, "team", ""); err != nil {
		t.Errorf("scope=team as site admin: %v", err)
	}
	for _, u := range []*User{owner, peer, outsider} {
		if err := resolve(u.ID, "team", ""); !errors.Is(err, ErrForbidden) {
			t.Errorf("scope=team as %s: got %v, want ErrForbidden", u.Username, err)
		}
	}
	// 某个项目：项目管理员与站点管理员可以；普通成员看得到项目但不是管理员（403）；
	// 圈外人连项目都看不到（404，不泄露存在性）。
	if err := resolve(owner.ID, "project", pr.ID); err != nil {
		t.Errorf("scope=project as project admin: %v", err)
	}
	if err := resolve(root.ID, "project", pr.ID); err != nil {
		t.Errorf("scope=project as site admin: %v", err)
	}
	if err := resolve(peer.ID, "project", pr.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("scope=project as plain member: got %v, want ErrForbidden", err)
	}
	if err := resolve(outsider.ID, "project", pr.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("scope=project as outsider: got %v, want ErrNotFound", err)
	}
	if err := resolve(owner.ID, "project", "no-such-project"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project: got %v, want ErrNotFound", err)
	}
	// 已归档的项目照常可看。
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := resolve(owner.ID, "project", pr.ID); err != nil {
		t.Errorf("archived project: %v", err)
	}
	if err := resolve(peer.ID, "project", other.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's project: got %v, want ErrNotFound", err)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run 'TestUsageWindowStartsAtLocalMidnight|TestUsageScopeResolve'`

Expected: FAIL——编译不过，报 `undefined: NewUsageWindow`、`d.ResolveUsageScope undefined`

- [ ] **Step 3：写实现（文件的前半部分）**

创建 `internal/db/usage_stats.go`（Go）：

```go
package db

import (
	"errors"
	"math"
	"time"

	"lumen/internal/task"
)

// ErrForbidden：调用者看得到这个范围，但没有资格看它的统计——既不是站点管理员，也不是项目
// 管理员。与 ErrNotFound 分开：后者是「项目根本不让你看到」。
var ErrForbidden = errors.New("db: forbidden")

// ---- wire 类型（设计 2026-12-10 usage-stats §8）----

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

type UsageTrendBucket struct {
	Label    string `json:"label"`  // 按日 MM-DD；按周是周一的 MM-DD
	Active   int64  `json:"active"` // 管理范围：桶内活跃成员数；me：桶内活跃天数
	Sessions int64  `json:"sessions"`
}

type UsageTrend struct {
	Unit    string             `json:"unit"` // day | week
	Buckets []UsageTrendBucket `json:"buckets"`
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
	CycleDays   *float64      `json:"cycleDays"` // 已完成 → 创建到完成的天数
	Links       int64         `json:"links"`     // 有效关联数
	IdleDays    *float64      `json:"idleDays"`  // 仅 stalled
}

type UsageOverview struct {
	Scope          string           `json:"scope"` // me | team | project
	Days           int              `json:"days"`
	From           int64            `json:"from"` // 毫秒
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

// ---- 范围与窗口 ----

// UsageScope 是统计页选定的范围（设计 §5）。三个查询共用这一份判定，别处不得另写条件。
type UsageScope struct {
	Kind      string // me | team | project
	ProjectID string // 仅 project
	UserID    string // 调用者
}

// ResolveUsageScope 判定调用者能不能选这个范围：
//
//	ErrNotFound  scope=project 但调用者看不到这个项目（不存在，或不是成员）
//	ErrForbidden scope=team 而调用者不是站点管理员；或 scope=project 而调用者只是项目普通成员
//
// 参数本身的合法性（scope 的取值、project 是否缺失）由 HTTP 层负责。已归档项目照常可看。
func (d *DB) ResolveUsageScope(userID, scope, projectID string) (*UsageScope, error) {
	s := &UsageScope{Kind: scope, UserID: userID}
	switch scope {
	case "me":
		return s, nil
	case "team":
		u, err := d.GetUser(userID)
		if err != nil {
			return nil, err
		}
		if u.Role != "admin" {
			return nil, ErrForbidden
		}
		return s, nil
	case "project":
		seen, err := d.CanSeeProject(userID, projectID)
		if err != nil {
			return nil, err
		}
		if !seen {
			return nil, ErrNotFound
		}
		role, ok, err := d.ProjectRole(userID, projectID)
		if err != nil {
			return nil, err
		}
		if !ok || role != "admin" {
			return nil, ErrForbidden
		}
		s.ProjectID = projectID
		return s, nil
	}
	return nil, ErrNotFound
}

// sessionCond 返回范围内的会话条件（别名 t）及其参数。汇总不按调用者的可见性过滤——管理范围
// 内成员的数字是全量的；只有下钻列表和两个榜单再叠 TranscriptCanSeeSQL（设计 §5「汇总全量、
// 下钻受限」）。me 本来就只有本人的会话，且受查看范围约束。
func (s *UsageScope) sessionCond() (string, []any) {
	switch s.Kind {
	case "me":
		return `t.user_id = ? AND ` + TranscriptCanSeeSQL, append([]any{s.UserID}, CanSeeArgs(s.UserID)...)
	case "project":
		return projectFolderSQL, []any{s.ProjectID}
	}
	return `1=1`, nil
}

// taskScopeCond 返回范围内的任务条件（别名 k）：一律不含回收站，不按人筛。
// me 是本人看得到的项目里的任务（成员行上的创建、协作两个数用它）。
func (s *UsageScope) taskScopeCond() (string, []any) {
	switch s.Kind {
	case "me":
		return `k.deleted_at IS NULL AND ` + TaskCanSeeSQL, TaskCanSeeArgs(s.UserID)
	case "project":
		return `k.deleted_at IS NULL AND k.project_id = ?`, []any{s.ProjectID}
	}
	return `k.deleted_at IS NULL`, nil
}

// taskOwnedCond 是「本人负责的任务」：me 的任务汇总与任务列表只看处理人是本人的（设计 §4.3）。
func (s *UsageScope) taskOwnedCond() (string, []any) {
	cond, args := s.taskScopeCond()
	if s.Kind == "me" {
		return cond + ` AND k.assignee_id = ?`, usageArgs(args, s.UserID)
	}
	return cond, args
}

// UsageWindow 是统计的时间窗口 [From, To]，两端闭合。From 是本地时区下「今天减 (Days-1) 天」
// 那一天的零点（设计 §4.1），To 是请求时刻。now 由调用者传入，测试里是固定值。
type UsageWindow struct {
	Days int
	From int64
	To   int64
}

func NewUsageWindow(days int, now time.Time) UsageWindow {
	local := now.In(time.Local)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	return UsageWindow{Days: days, From: midnight.AddDate(0, 0, -(days - 1)).UnixMilli(), To: now.UnixMilli()}
}

// usageDay 返回某个毫秒时刻在服务器时区下的日期，与 active_days 里是同一种字符串。
func usageDay(ms int64) string { return time.UnixMilli(ms).In(time.Local).Format("2006-01-02") }

// usageArgs 把追加的参数接在 base 之后，不动 base 本身——同一份条件的参数要拼进多条查询。
func usageArgs(base []any, more ...any) []any {
	out := make([]any, 0, len(base)+len(more))
	out = append(out, base...)
	return append(out, more...)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func int64Ptr(v int64) *int64       { return &v }
func float64Ptr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool          { return &v }
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/ -run 'TestUsageWindowStartsAtLocalMidnight|TestUsageScopeResolve'`

Expected: `ok  	lumen/internal/db`

---

### Task 6：数据层：成员行与 `UsageOverview`

`UsageOverview` 算一页的汇总，这里先只拼成员行（设计 §4.2、§4.3）：每个成员一行，会话类数字来自窗口内开始的会话，活跃天数来自 `active_days`。任务数字（Task 7）和趋势、用法（Task 8）随后各加几行。

**Files:**

- Modify: `internal/db/usage_stats.go`
- Modify: `internal/db/usage_stats_test.go`

- [ ] **Step 1：追加失败的测试**

在 `internal/db/usage_stats_test.go` 末尾追加（与原有内容之间空一行）：

```go
// 成员行（设计 §4.2、§4.3）：会话按开始时间归窗口；开始得早、窗口内还在用的会话不计入会话数，
// 但它窗口内的那天算活跃天数；没有会话的成员也在表里；项目范围只算归属项目的会话。
func TestUsageOverviewMembers(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`

	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in + 10*60*1000,
		msgs: 30, tools: 60, prompts: 10, days: daysOf(in)})
	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 2*hour, updatedAt: in + 3*24*hour,
		msgs: 120, tools: 300, prompts: 20, compactions: 2,
		days: daysOf(in, in+24*hour, in+2*24*hour, in+3*24*hour)})
	mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: w.From - hour, updatedAt: w.From + 4*24*hour,
		msgs: 10, tools: 5, prompts: 2, days: daysOf(w.From-hour, w.From+4*24*hour)})

	// 全站：四个用户都在，活跃天数降序、用户名升序。
	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	if o.Scope != "team" || o.Me != nil || o.Team == nil {
		t.Fatalf("overview = %+v", o)
	}
	rows := o.Team.Rows
	if o.Team.Total != 4 || o.Team.Active != 1 || len(rows) != 4 {
		t.Fatalf("members = %+v", o.Team)
	}
	for i, name := range []string{"owner", "outsider", "peer", "root"} {
		if rows[i].User.Username != name {
			t.Errorf("rows[%d] = %s, want %s", i, rows[i].User.Username, name)
		}
	}
	got := rows[0]
	if got.ActiveDays != 5 || got.Sessions != 2 || got.Prompts != 30 || got.CompactedSessions != 1 {
		t.Errorf("owner row = %+v", got)
	}
	if got.ToolsPerPrompt == nil || *got.ToolsPerPrompt != 12 { // (60+300) / (10+20)
		t.Errorf("owner toolsPerPrompt = %v, want 12", got.ToolsPerPrompt)
	}
	if got.FoldersLinked != nil {
		t.Errorf("foldersLinked must be absent outside the project scope: %+v", got)
	}
	for _, r := range rows[1:] {
		if r.ActiveDays != 0 || r.Sessions != 0 || r.Prompts != 0 || r.CompactedSessions != 0 || r.ToolsPerPrompt != nil {
			t.Errorf("member without sessions = %+v, want zeros", r)
		}
	}

	// 项目范围：只算通过目录关联归属项目的会话；没关联目录的成员标出来。
	pr := mustProject(t, d, owner, peer)
	if err := d.AddProjectFolder(pr.ID, owner.ID, a); err != nil {
		t.Fatal(err)
	}
	// peer 有一条会话在同一个目录，但他没做关联——不归属项目。
	mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 5, tools: 5, prompts: 1, days: daysOf(in)})
	proj, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	rows = o.Team.Rows
	if o.Team.Total != 2 || o.Team.Active != 1 || len(rows) != 2 ||
		rows[0].User.Username != "owner" || rows[1].User.Username != "peer" {
		t.Fatalf("project members = %+v", o.Team)
	}
	if rows[0].ActiveDays != 5 || rows[0].Sessions != 2 || *rows[0].FoldersLinked != 1 {
		t.Errorf("owner in the project = %+v", rows[0])
	}
	if rows[1].ActiveDays != 0 || rows[1].Sessions != 0 || rows[1].FoldersLinked == nil || *rows[1].FoldersLinked != 0 {
		t.Errorf("peer in the project = %+v, want zeros and foldersLinked 0", rows[1])
	}

	// 我的：只有自己一行，没有成员表。
	me, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if o.Me == nil || o.Team != nil || o.Me.User.Username != "peer" || o.Me.Sessions != 1 || o.Me.ActiveDays != 1 ||
		o.Me.FoldersLinked != nil {
		t.Fatalf("me = %+v, team = %+v", o.Me, o.Team)
	}

	// 「我的」受查看范围约束：管理员把下限设在 12-09，peer 在那之前就不活跃的会话不再计入；
	// 站点管理员的全站汇总不受影响。
	if err := d.SetSessionVisibilitySince(w.From + 5*24*hour); err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if o.Me.Sessions != 0 || o.Me.ActiveDays != 0 {
		t.Errorf("me with a visibility window = %+v, want zeros", o.Me)
	}
	if o, err = d.UsageOverview(team, w); err != nil {
		t.Fatal(err)
	}
	if o.Team.Rows[0].User.Username != "owner" || o.Team.Rows[0].Sessions != 2 {
		t.Errorf("site admin must not be affected by the visibility window: %+v", o.Team.Rows)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run TestUsageOverviewMembers`

Expected: FAIL——编译不过，报 `undefined: d.UsageOverview`

- [ ] **Step 3：写实现**

先在 import 块里加上 `sort`（`UsageOverview` 用它排成员行）：

在 `internal/db/usage_stats.go` 里找到：

```go
import (
	"errors"
	"math"
	"time"

	"lumen/internal/task"
)
```

改成：

```go
import (
	"errors"
	"math"
	"sort"
	"time"

	"lumen/internal/task"
)
```

再在文件末尾追加三个查询函数和 `UsageOverview`：

在 `internal/db/usage_stats.go` 末尾追加（与原有内容之间空一行）：

```go
// ---- 汇总 ----

// usageMemberRows 取成员表的行：team 是全部用户，project 是项目现任成员（带关联目录数），
// me 只有本人。按用户名升序；没有会话的成员也在。
func (d *DB) usageMemberRows(s *UsageScope) ([]UsageMember, error) {
	if s.Kind == "project" {
		rows, err := d.Query(`SELECT u.id, u.username, u.display_name,
			(SELECT COUNT(*) FROM project_folders pf WHERE pf.project_id = pm.project_id AND pf.user_id = u.id)
			FROM project_members pm JOIN users u ON u.id = pm.user_id
			WHERE pm.project_id = ? ORDER BY u.username, u.id`, s.ProjectID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []UsageMember{}
		for rows.Next() {
			var m UsageMember
			var folders int64
			if err := rows.Scan(&m.User.ID, &m.User.Username, &m.User.DisplayName, &folders); err != nil {
				return nil, err
			}
			m.FoldersLinked = int64Ptr(folders)
			out = append(out, m)
		}
		return out, rows.Err()
	}
	q, args := `SELECT id, username, display_name FROM users ORDER BY username, id`, []any{}
	if s.Kind == "me" {
		q, args = `SELECT id, username, display_name FROM users WHERE id = ?`, []any{s.UserID}
	}
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageMember{}
	for rows.Next() {
		var m UsageMember
		if err := rows.Scan(&m.User.ID, &m.User.Username, &m.User.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type usageSessionAgg struct {
	sessions, prompts, tools, compacted int64
}

// usageSessionAgg 按人汇总窗口内开始的会话：条数、提问数、工具调用数、压缩 2 次及以上的条数。
func (d *DB) usageSessionAgg(cond string, args []any, w UsageWindow) (map[string]*usageSessionAgg, error) {
	rows, err := d.Query(`SELECT t.user_id, COUNT(*), COALESCE(SUM(t.user_msg_count),0),
		COALESCE(SUM(t.tool_count),0),
		COALESCE(SUM(CASE WHEN t.compaction_count >= 2 THEN 1 ELSE 0 END),0)
		FROM transcripts t WHERE `+cond+` AND t.created_at BETWEEN ? AND ?
		GROUP BY t.user_id`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*usageSessionAgg{}
	for rows.Next() {
		var user string
		var a usageSessionAgg
		if err := rows.Scan(&user, &a.sessions, &a.prompts, &a.tools, &a.compacted); err != nil {
			return nil, err
		}
		out[user] = &a
	}
	return out, rows.Err()
}

type usageDayRow struct{ user, day string }

// usageActiveDays 取「某人某天有活动」的去重清单，只含窗口内的日期。活跃天数与趋势图共用它。
func (d *DB) usageActiveDays(cond string, args []any, fromDay, toDay string) ([]usageDayRow, error) {
	rows, err := d.Query(`SELECT t.user_id, j.value FROM transcripts t, json_each(t.active_days) j
		WHERE `+cond+` AND j.value >= ? AND j.value <= ?
		GROUP BY t.user_id, j.value`, usageArgs(args, fromDay, toDay)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []usageDayRow{}
	for rows.Next() {
		var r usageDayRow
		if err := rows.Scan(&r.user, &r.day); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UsageOverview 算一页的汇总（设计 §4）：成员行、任务汇总、趋势、两个直方图、两个榜单。
// 全部现算，不缓存。
func (d *DB) UsageOverview(s *UsageScope, w UsageWindow) (*UsageOverview, error) {
	o := &UsageOverview{Scope: s.Kind, Days: w.Days, From: w.From, To: w.To}
	cond, args := s.sessionCond()

	rows, err := d.usageMemberRows(s)
	if err != nil {
		return nil, err
	}
	agg, err := d.usageSessionAgg(cond, args, w)
	if err != nil {
		return nil, err
	}
	days, err := d.usageActiveDays(cond, args, usageDay(w.From), usageDay(w.To))
	if err != nil {
		return nil, err
	}
	dayCount := map[string]int64{}
	for _, r := range days {
		dayCount[r.user]++
	}
	for i := range rows {
		u := rows[i].User.ID
		rows[i].ActiveDays = dayCount[u]
		if a := agg[u]; a != nil {
			rows[i].Sessions, rows[i].Prompts, rows[i].CompactedSessions = a.sessions, a.prompts, a.compacted
			if a.prompts > 0 {
				rows[i].ToolsPerPrompt = float64Ptr(round1(float64(a.tools) / float64(a.prompts)))
			}
		}
	}
	if s.Kind == "me" {
		o.Me = &rows[0]
	} else {
		o.Team = &UsageMembers{Total: len(rows), Rows: rows}
		for _, r := range rows {
			if r.ActiveDays > 0 {
				o.Team.Active++
			}
		}
		// 查询按用户名排好了；稳定的降序排活跃天数，得到「活跃天数降序、用户名升序」。
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].ActiveDays > rows[j].ActiveDays })
	}

	return o, nil
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/ -run TestUsageOverviewMembers`

Expected: `ok  	lumen/internal/db`

---

### Task 7：数据层：任务数字

成员行上的完成、按期、创建、协作四个数，以及任务区的汇总（完成数、按期、周期中位数、每任务会话数；设计 §4.3、§4.4）。

**Files:**

- Modify: `internal/db/usage_stats.go`
- Modify: `internal/db/usage_stats_test.go`

- [ ] **Step 1：追加失败的测试**

在 `internal/db/usage_stats_test.go` 末尾追加（与原有内容之间空一行）：

```go
// 任务（设计 §4.3、§4.4）：任务按完成时间归窗口；按期只算有截止日的；周期取中位数；
// 回收站与窗口外完成的不算；汇总含没有处理人的任务，所以各行相加可以大于汇总。
func TestUsageOverviewTasks(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	s1 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})
	s2 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})

	t1 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 72*hour, dueAt: in + 73*hour, updatedAt: in + 72*hour}) // 按时，周期 3 天
	t2 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 24*hour, updatedAt: in + 24*hour}) // 没有截止日，周期 1 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 48*hour, dueAt: in + 47*hour, updatedAt: in + 48*hour}) // 超期，周期 2 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: w.From - 2*hour, doneAt: w.From - hour, updatedAt: w.From - hour}) // 窗口外完成
	_ = mustUsageTask(t, d, pr.ID, peer.ID, usageTask{status: task.StatusDone, // 没有处理人，peer 建的
		createdAt: in, doneAt: in + 96*hour, updatedAt: in + 96*hour}) // 周期 4 天
	t6 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 10*hour, updatedAt: in + 10*hour})
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, createdAt: w.To, updatedAt: w.To}) // 待开始
	t8 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, status: task.StatusDone,
		createdAt: in, doneAt: in + 24*hour, updatedAt: in + 24*hour}) // peer 完成、owner 参与
	mustExec(t, d, `UPDATE tasks SET deleted_at = ? WHERE id = ?`, w.To, t6) // 回收站
	mustCollaborator(t, d, t8, owner.ID, "participant")
	mustCollaborator(t, d, t8, root.ID, "watcher") // 仅关注不算参与
	mustLink(t, d, t1, s1)
	mustLink(t, d, t1, s2)
	mustLink(t, d, t2, s1)

	// 完成 5 个（上面 5 个已完成的）；有截止日 2 个、按时 1 个；挂了会话的 2 个、共 3 条关联 → 1.5；
	// 周期 [1,1,2,3,4] 的中位数是 2。
	want := UsageTaskSummary{Done: 5, WithDue: 2, OnTime: 1, LinkedDone: 2,
		SessionsPerDoneTask: float64Ptr(1.5), CycleMedianDays: float64Ptr(2)}
	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	if !sameTaskSummary(o.Tasks, want) {
		t.Errorf("task summary = %+v, want %+v", o.Tasks, want)
	}
	byName := map[string]UsageMember{}
	for _, r := range o.Team.Rows {
		byName[r.User.Username] = r
	}
	if r := byName["owner"]; r.TasksDone != 3 || r.WithDue != 2 || r.OnTime != 1 ||
		r.TasksCreated != 5 /* T1、T2、超期那个、待开始、T8；回收站里的不算 */ || r.TasksCollab != 1 {
		t.Errorf("owner tasks = %+v", r)
	}
	if r := byName["peer"]; r.TasksDone != 1 || r.WithDue != 0 || r.OnTime != 0 || r.TasksCreated != 1 || r.TasksCollab != 0 {
		t.Errorf("peer tasks = %+v", r)
	}
	if r := byName["root"]; r.TasksDone != 0 || r.TasksCollab != 0 {
		t.Errorf("watching a task is not participating: %+v", r)
	}

	// 我的：任务只看本人负责的（处理人是本人）。owner 完成了 T1 T2 T3：周期中位数 2，每任务 1.5 条会话。
	me, err := d.ResolveUsageScope(owner.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	want = UsageTaskSummary{Done: 3, WithDue: 2, OnTime: 1, LinkedDone: 2,
		SessionsPerDoneTask: float64Ptr(1.5), CycleMedianDays: float64Ptr(2)}
	if !sameTaskSummary(o.Tasks, want) {
		t.Errorf("me task summary = %+v, want %+v", o.Tasks, want)
	}
	if o.Me.TasksCreated != 5 || o.Me.TasksCollab != 1 || o.Me.TasksDone != 3 {
		t.Errorf("me row tasks = %+v", o.Me)
	}

	// 没有完成任务的范围：比率和中位数都是空，不是 0。
	empty := mustProject(t, d, root, outsider)
	proj, err := d.ResolveUsageScope(root.ID, "project", empty.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	if o.Tasks != (UsageTaskSummary{}) {
		t.Errorf("empty project task summary = %+v, want all zero and nil", o.Tasks)
	}
}
func TestMedian(t *testing.T) {
	if got := median([]float64{3, 1, 2}); got != 2 {
		t.Errorf("odd median = %v, want 2", got)
	}
	if got := median([]float64{4, 1, 3, 2}); got != 2.5 {
		t.Errorf("even median = %v, want 2.5", got)
	}
	if got := median(nil); got != 0 {
		t.Errorf("empty median = %v, want 0", got)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run TestUsageOverviewTasks`

Expected: FAIL——断言不成立：报 `task summary = {Done:0 …}, want {Done:5 …}`（任务数字都还是 0）

- [ ] **Step 3：写实现**

import 块加上 `database/sql`（按人汇总时要读可空的 `assignee_id`）：

在 `internal/db/usage_stats.go` 里找到：

```go
import (
	"errors"
	"math"
	"sort"
	"time"

	"lumen/internal/task"
)
```

改成：

```go
import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"time"

	"lumen/internal/task"
)
```

在文件末尾追加三个函数：`usageMemberTasks`（按人数任务）、`usageTaskSummary`（任务区四个数）、`median`：

在 `internal/db/usage_stats.go` 末尾追加（与原有内容之间空一行）：

```go
type usageDoneAgg struct{ n, due, onTime int64 }

type usageTaskAggs struct {
	done    map[string]*usageDoneAgg // 按处理人：窗口内完成的
	created map[string]int64         // 按创建人：窗口内创建的
	collab  map[string]int64         // 按参与人：窗口内完成且参与的（不含仅关注）
}

// usageMemberTasks 按人数任务，范围是 taskScopeCond（不按人筛）。
func (d *DB) usageMemberTasks(s *UsageScope, w UsageWindow) (*usageTaskAggs, error) {
	cond, args := s.taskScopeCond()
	out := &usageTaskAggs{done: map[string]*usageDoneAgg{}, created: map[string]int64{}, collab: map[string]int64{}}

	rows, err := d.Query(`SELECT k.assignee_id, COUNT(*),
		COALESCE(SUM(CASE WHEN k.due_at IS NOT NULL THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN k.due_at IS NOT NULL AND k.done_at <= k.due_at THEN 1 ELSE 0 END),0)
		FROM tasks k WHERE `+cond+` AND k.done_at BETWEEN ? AND ? GROUP BY k.assignee_id`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var user sql.NullString
		var a usageDoneAgg
		if err := rows.Scan(&user, &a.n, &a.due, &a.onTime); err != nil {
			rows.Close()
			return nil, err
		}
		if user.Valid {
			out.done[user.String] = &a
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = d.Query(`SELECT k.created_by, COUNT(*) FROM tasks k
		WHERE `+cond+` AND k.created_at BETWEEN ? AND ? GROUP BY k.created_by`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var user sql.NullString
		var n int64
		if err := rows.Scan(&user, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if user.Valid {
			out.created[user.String] = n
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = d.Query(`SELECT tc.user_id, COUNT(*) FROM tasks k
		JOIN task_collaborators tc ON tc.task_id = k.id AND tc.role = 'participant'
		WHERE `+cond+` AND k.done_at BETWEEN ? AND ? GROUP BY tc.user_id`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var user string
		var n int64
		if err := rows.Scan(&user, &n); err != nil {
			return nil, err
		}
		out.collab[user] = n
	}
	return out, rows.Err()
}

// usageTaskSummary 算任务区的四个数。窗口内完成的任务在这里全取出来（量很小），中位数在 Go 里算。
func (d *DB) usageTaskSummary(cond string, args []any, w UsageWindow) (UsageTaskSummary, error) {
	var sum UsageTaskSummary
	rows, err := d.Query(`SELECT k.created_at, k.done_at, k.due_at,
		(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL)
		FROM tasks k WHERE `+cond+` AND k.done_at BETWEEN ? AND ?`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return sum, err
	}
	defer rows.Close()
	var cycles []float64
	var links int64
	for rows.Next() {
		var created, done, due sql.NullInt64
		var n int64
		if err := rows.Scan(&created, &done, &due, &n); err != nil {
			return sum, err
		}
		sum.Done++
		if due.Valid {
			sum.WithDue++
			if done.Int64 <= due.Int64 {
				sum.OnTime++
			}
		}
		if n > 0 {
			sum.LinkedDone++
			links += n
		}
		cycles = append(cycles, float64(done.Int64-created.Int64)/86400000)
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	if sum.Done > 0 {
		sum.CycleMedianDays = float64Ptr(round1(median(cycles)))
		if sum.LinkedDone > 0 {
			sum.SessionsPerDoneTask = float64Ptr(round1(float64(links) / float64(sum.LinkedDone)))
		}
	}
	return sum, nil
}

// median 取中位数：偶数个时取中间两个的平均。空切片是 0（调用方保证非空）。
func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}
```

`UsageOverview` 改三处。第一处：取完成员行要用的会话数字之后，再取按人的任务数：

在 `internal/db/usage_stats.go` 里找到：

```go
	days, err := d.usageActiveDays(cond, args, usageDay(w.From), usageDay(w.To))
	if err != nil {
		return nil, err
	}
	dayCount := map[string]int64{}
```

改成：

```go
	days, err := d.usageActiveDays(cond, args, usageDay(w.From), usageDay(w.To))
	if err != nil {
		return nil, err
	}
	tasks, err := d.usageMemberTasks(s, w)
	if err != nil {
		return nil, err
	}
	dayCount := map[string]int64{}
```

第二处：给每一行填上任务数字：

在 `internal/db/usage_stats.go` 里找到：

```go
			if a.prompts > 0 {
				rows[i].ToolsPerPrompt = float64Ptr(round1(float64(a.tools) / float64(a.prompts)))
			}
		}
	}
```

改成：

```go
			if a.prompts > 0 {
				rows[i].ToolsPerPrompt = float64Ptr(round1(float64(a.tools) / float64(a.prompts)))
			}
		}
		if t := tasks.done[u]; t != nil {
			rows[i].TasksDone, rows[i].WithDue, rows[i].OnTime = t.n, t.due, t.onTime
		}
		rows[i].TasksCreated = tasks.created[u]
		rows[i].TasksCollab = tasks.collab[u]
	}
```

第三处：返回之前算任务汇总（`taskOwnedCond`：「我的」只看本人负责的）：

在 `internal/db/usage_stats.go` 里找到：

```go
	}

	return o, nil
}
```

改成：

```go
	}

	ownedCond, ownedArgs := s.taskOwnedCond()
	if o.Tasks, err = d.usageTaskSummary(ownedCond, ownedArgs, w); err != nil {
		return nil, err
	}
	return o, nil
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/ -run TestUsageOverviewTasks`

Expected: `ok  	lumen/internal/db`

---

### Task 8：数据层：趋势、两个直方图、两个榜单

都取「窗口内开始的会话」（设计 §4.1「趋势分桶」、§4.6）。趋势桶是左闭右开的 `[Start, End)`：零点属于新的一格，把右端截到 `to` 反而会让跨零点的活跃日算错——测试里专门盯了这一点。

**Files:**

- Modify: `internal/db/usage_stats.go`
- Test: `internal/db/usage_stats_lists_test.go`

- [ ] **Step 1：写失败的测试（新文件）**

创建 `internal/db/usage_stats_lists_test.go`（Go）：

```go
package db

import (
	"testing"
	"time"
)

func sessionIDs(sessions []UsageSession) []string {
	out := []string{}
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

func taskIDsOf(tasks []UsageTask) []string {
	out := []string{}
	for _, tk := range tasks {
		out = append(out, tk.ID)
	}
	return out
}

func trendNumbers(tr UsageTrend, pick func(b UsageTrendBucket) int64) []int64 {
	out := []int64{}
	for _, b := range tr.Buckets {
		out = append(out, pick(b))
	}
	return out
}

func sameInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 趋势与用法（设计 §4.1、§4.6）：按日 / 按周分桶；活跃数取自 active_days；两个直方图的档位；
// 两个榜单的排序；榜单只列调用者看得到的会话。
func TestUsageOverviewTrendAndUsage(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	now, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	// owner 从 12-04 到 12-08 每天开始一条，peer 在 12-09 开始一条；owner 的第一条与 peer 的那条
	// 今天也活跃过（active_days 里带 12-10）。
	_ = mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 15, tools: 0, prompts: 5, added: 10, days: daysOf(in, now.UnixMilli())})
	s2 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 24*hour, updatedAt: in + 24*hour,
		msgs: 45, tools: 10, prompts: 5, compactions: 3, added: 900, removed: 300, days: daysOf(in + 24*hour)})
	s3 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 2*24*hour, updatedAt: in + 2*24*hour,
		msgs: 80, tools: 30, prompts: 5, compactions: 1, added: 100, removed: 300, days: daysOf(in + 2*24*hour)})
	s4 := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 3*24*hour, updatedAt: in + 3*24*hour,
		msgs: 150, tools: 60, prompts: 5, added: 50, removed: 50, days: daysOf(in + 3*24*hour)})
	_ = mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 4*24*hour, updatedAt: in + 4*24*hour,
		msgs: 300, tools: 0, prompts: 0, added: 10, removed: 5, days: daysOf(in + 4*24*hour)}) // 没有提问：不进工具分布
	s6 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + 5*24*hour, updatedAt: in + 5*24*hour,
		msgs: 20, tools: 4, prompts: 1, compactions: 2, added: 200, removed: 200, days: daysOf(in+5*24*hour, now.UnixMilli())})
	if err := d.AddProjectFolder(pr.ID, owner.ID, a); err != nil {
		t.Fatal(err)
	}
	if err := d.AddProjectFolder(pr.ID, peer.ID, a); err != nil {
		t.Fatal(err)
	}

	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	o, err := d.UsageOverview(team, w)
	if err != nil {
		t.Fatal(err)
	}
	// 趋势：近 7 天按日，每格的活跃成员数与窗口内开始的会话数。
	if o.Trend.Unit != "day" || len(o.Trend.Buckets) != 7 {
		t.Fatalf("trend = %+v", o.Trend)
	}
	for i, want := range []string{"12-04", "12-05", "12-06", "12-07", "12-08", "12-09", "12-10"} {
		if o.Trend.Buckets[i].Label != want {
			t.Errorf("bucket %d label = %s, want %s", i, o.Trend.Buckets[i].Label, want)
		}
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 1, 2}) {
		t.Errorf("active members per day = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 1, 0}) {
		t.Errorf("sessions per day = %v", got)
	}
	// 会话长度：20 以内两条（15 与 20），其余各一档。
	lengths := []int64{}
	for _, b := range o.Lengths {
		lengths = append(lengths, b.Sessions)
	}
	if o.Lengths[0].Label != "≤20" || o.Lengths[4].Label != ">200" || !sameInt64s(lengths, []int64{2, 1, 1, 1, 1}) {
		t.Errorf("lengths = %+v", o.Lengths)
	}
	// 工具调用/提问：s1 是 0，s2 是 2，s3 与 s6 是 6 与 4，s4 是 12；没有提问的那条不参与。
	tools := []int64{}
	for _, b := range o.ToolsPerPrompt {
		tools = append(tools, b.Sessions)
	}
	if o.ToolsPerPrompt[1].Label != "0–2" || len(o.ToolsPerPrompt) != 4 || !sameInt64s(tools, []int64{1, 1, 2, 1}) {
		t.Errorf("toolsPerPrompt = %+v", o.ToolsPerPrompt)
	}
	// 榜单：压缩最多的在前；删行占比最高的在前，占比相同（都是 50%）时删行多的在前。
	if got := sessionIDs(o.TopCompactions); len(got) != 3 || got[0] != s2 || got[1] != s6 || got[2] != s3 {
		t.Errorf("topCompactions = %v, want [%s %s %s]", got, s2, s6, s3)
	}
	if got := sessionIDs(o.TopDeletions); len(got) != 4 || got[0] != s3 || got[1] != s6 || got[2] != s4 || got[3] != s2 {
		t.Errorf("topDeletions = %v, want [%s %s %s %s]", got, s3, s6, s4, s2)
	}

	// 我的：趋势的活跃数是桶内的活跃天数，不是人数。
	me, err := d.ResolveUsageScope(owner.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(me, w); err != nil {
		t.Fatal(err)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 0, 1}) {
		t.Errorf("my active days = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{1, 1, 1, 1, 1, 0, 0}) {
		t.Errorf("my sessions per day = %v", got)
	}
	for _, s := range o.TopCompactions {
		if s.Username != "" {
			t.Errorf("me scope must not report the owner: %+v", s)
		}
	}

	// 近 30 天按周（周一起）：第一格从周三 11-11 起到周日，之后每格一周。
	w30 := NewUsageWindow(30, now)
	if o, err = d.UsageOverview(team, w30); err != nil {
		t.Fatal(err)
	}
	labels := []string{}
	for _, b := range o.Trend.Buckets {
		labels = append(labels, b.Label)
	}
	if o.Trend.Unit != "week" || len(labels) != 5 || labels[0] != "11-09" || labels[4] != "12-07" {
		t.Fatalf("weekly trend = %s %v", o.Trend.Unit, labels)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Sessions }); !sameInt64s(got, []int64{0, 0, 0, 3, 3}) {
		t.Errorf("sessions per week = %v", got)
	}
	if got := trendNumbers(o.Trend, func(b UsageTrendBucket) int64 { return b.Active }); !sameInt64s(got, []int64{0, 0, 0, 1, 2}) {
		t.Errorf("active members per week = %v", got)
	}
	// To 正好落在周一零点：从它开始的那一格是空的，不生成，也不死循环。
	midnightMonday := time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local)
	bs, unit := usageTrendBuckets(NewUsageWindow(30, midnightMonday))
	if unit != "week" || len(bs) != 5 || bs[4].Label != "12-07" || !bs[4].End.Equal(midnightMonday) {
		t.Errorf("window ending on Monday midnight: %+v", bs)
	}

	// 项目管理员的榜单只列他看得到的会话：peer 的会话归属项目，但 owner 没有 ACL、项目没开
	// 「关联即同意」——汇总里有，榜单里没有。站点管理员看得到全部。
	proj, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = d.UsageOverview(proj, w); err != nil {
		t.Fatal(err)
	}
	if got := sessionIDs(o.TopCompactions); len(got) != 2 || got[0] != s2 || got[1] != s3 {
		t.Errorf("project admin topCompactions = %v, want [%s %s]", got, s2, s3)
	}
	if got := sessionIDs(o.TopDeletions); len(got) != 3 || got[0] != s3 || got[1] != s4 || got[2] != s2 {
		t.Errorf("project admin topDeletions = %v, want [%s %s %s]", got, s3, s4, s2)
	}
}

// 会话下钻（设计 §5「汇总全量、下钻受限」）：只返回调用者看得到的行，另报无权查看的条数；
// 三个 view 的集合；分页；me 范围忽略 user。
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run TestUsageOverviewTrendAndUsage`

Expected: FAIL——编译不过，报 `undefined: usageTrendBuckets`（分桶函数还没写）

- [ ] **Step 3：写实现**

在文件末尾追加「趋势与用法」一段：分桶、`usageTrend`、两个直方图的分档 SQL、榜单查询，以及两个共用的行读取函数：

在 `internal/db/usage_stats.go` 末尾追加（与原有内容之间空一行）：

```go
// ---- 趋势与用法 ----

// usageTrendBucket 是趋势图的一格 [Start, End)，左闭右开：按日是一天，按周从周一起。
// 第一格的 Start 是窗口的 From（可以是周中间），之后的格子都从周一开始。
type usageTrendBucket struct {
	Label      string
	Start, End time.Time
}

// usageTrendBuckets 把窗口切成趋势图的格子：days ≤ 7 按日，否则按周（周一起）。右端不截到
// To——零点属于新的一格，截断会把跨零点的活跃日算给前一天。To 正好落在边界上时，从它开始
// 的那一格是空的，不生成。
func usageTrendBuckets(w UsageWindow) ([]usageTrendBucket, string) {
	first := time.UnixMilli(w.From).In(time.Local)
	last := time.UnixMilli(w.To).In(time.Local)
	var out []usageTrendBucket
	if w.Days <= 7 {
		for d := first; d.Before(last); d = d.AddDate(0, 0, 1) {
			out = append(out, usageTrendBucket{Label: d.Format("01-02"), Start: d, End: d.AddDate(0, 0, 1)})
		}
		return out, "day"
	}
	for start := first; start.Before(last); {
		// Weekday：周日是 0。往前退到周一：(weekday + 6) % 7。
		next := start.AddDate(0, 0, 7-((int(start.Weekday())+6)%7))
		out = append(out, usageTrendBucket{
			Label: next.AddDate(0, 0, -7).Format("01-02"), // 本格的周一
			Start: start, End: next,
		})
		start = next
	}
	return out, "week"
}

// usageBucketIndex 找某个时刻落在哪一格（左闭右开）；落在窗口外返回 -1。
func usageBucketIndex(bs []usageTrendBucket, ms int64) int {
	for i, b := range bs {
		if ms >= b.Start.UnixMilli() && ms < b.End.UnixMilli() {
			return i
		}
	}
	return -1
}

// usageTrend 算趋势：每格的活跃数（管理范围是活跃成员数，me 是活跃天数）与窗口内开始的会话数。
// days 是 usageActiveDays 的结果（窗口内全部「人 × 日」）。
func (d *DB) usageTrend(s *UsageScope, cond string, args []any, w UsageWindow, days []usageDayRow) (UsageTrend, error) {
	bs, unit := usageTrendBuckets(w)
	t := UsageTrend{Unit: unit, Buckets: make([]UsageTrendBucket, len(bs))}
	active := make([]map[string]struct{}, len(bs))
	for i, b := range bs {
		t.Buckets[i].Label = b.Label
		active[i] = map[string]struct{}{}
	}
	for _, r := range days {
		day, err := time.ParseInLocation("2006-01-02", r.day, time.Local)
		if err != nil {
			continue
		}
		if idx := usageBucketIndex(bs, day.UnixMilli()); idx >= 0 {
			if s.Kind == "me" {
				active[idx][r.day] = struct{}{}
			} else {
				active[idx][r.user] = struct{}{}
			}
		}
	}
	for i := range active {
		t.Buckets[i].Active = int64(len(active[i]))
	}

	rows, err := d.Query(`SELECT t.created_at FROM transcripts t
		WHERE `+cond+` AND t.created_at BETWEEN ? AND ?`, usageArgs(args, w.From, w.To)...)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var ms int64
		if err := rows.Scan(&ms); err != nil {
			return t, err
		}
		if idx := usageBucketIndex(bs, ms); idx >= 0 {
			t.Buckets[idx].Sessions++
		}
	}
	return t, rows.Err()
}

const usageLengthBucketSQL = `CASE WHEN t.message_count <= 20 THEN 0 WHEN t.message_count <= 50 THEN 1
	WHEN t.message_count <= 100 THEN 2 WHEN t.message_count <= 200 THEN 3 ELSE 4 END`

const usageToolBucketSQL = `CASE WHEN t.tool_count = 0 THEN 0 WHEN t.tool_count <= 2 * t.user_msg_count THEN 1
	WHEN t.tool_count <= 10 * t.user_msg_count THEN 2 ELSE 3 END`

var (
	usageLengthLabels = []string{"≤20", "21–50", "51–100", "101–200", ">200"}
	usageToolLabels   = []string{"0", "0–2", "2–10", ">10"}
)

// usageHistogram 数窗口内开始的会话落在各档的数量。桶号从 0 起连续，空档也占位。
func (d *DB) usageHistogram(bucket, cond string, args []any, w UsageWindow, labels []string, extra string) ([]UsageBucket, error) {
	out := make([]UsageBucket, len(labels))
	for i, l := range labels {
		out[i].Label = l
	}
	rows, err := d.Query(`SELECT `+bucket+` AS b, COUNT(*) FROM transcripts t
		WHERE `+cond+` AND t.created_at BETWEEN ? AND ?`+extra+` GROUP BY b`,
		usageArgs(args, w.From, w.To)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b, n int64
		if err := rows.Scan(&b, &n); err != nil {
			return nil, err
		}
		if b >= 0 && b < int64(len(out)) {
			out[b].Sessions = n
		}
	}
	return out, rows.Err()
}

const usageSessionCols = `t.id, t.transcript_id, t.source, t.model, t.cwd, u.username,
	t.created_at, t.updated_at, t.message_count, t.tool_count, t.user_msg_count,
	t.compaction_count, t.files_changed, t.lines_added, t.lines_removed`

// usageTopSessions 取一个榜单的前 20 条：只列调用者看得到的会话。pickCond 是入榜条件，pickOrder
// 是排序；可见性谓词排在全部条件之后，参数的先后与它一致。
func (d *DB) usageTopSessions(s *UsageScope, cond string, args []any, w UsageWindow, pickCond, pickOrder string) ([]UsageSession, error) {
	q := `SELECT ` + usageSessionCols + ` FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE ` + cond + ` AND t.created_at BETWEEN ? AND ? AND ` + pickCond + `
			AND ` + TranscriptCanSeeSQL + `
		ORDER BY ` + pickOrder + ` LIMIT 20`
	return d.usageSessionRows(q, usageArgs(usageArgs(args, w.From, w.To), CanSeeArgs(s.UserID)...), s.Kind)
}

// usageSessionRows 跑一条 usageSessionCols 形态的查询。me 范围不报归属人。
func (d *DB) usageSessionRows(q string, args []any, scope string) ([]UsageSession, error) {
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageSession{}
	for rows.Next() {
		s, err := scanUsageSession(rows.Scan)
		if err != nil {
			return nil, err
		}
		if scope == "me" {
			s.Username = ""
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func scanUsageSession(sc func(...any) error) (*UsageSession, error) {
	s := &UsageSession{}
	err := sc(&s.ID, &s.TranscriptID, &s.Source, &s.Model, &s.Cwd, &s.Username,
		&s.CreatedAt, &s.UpdatedAt, &s.MessageCount, &s.ToolCount, &s.UserMsgCount,
		&s.CompactionCount, &s.FilesChanged, &s.LinesAdded, &s.LinesRemoved)
	return s, err
}
```

`UsageOverview` 里，任务汇总之前算趋势，之后算直方图和榜单（榜单只列调用者看得到的会话）：

在 `internal/db/usage_stats.go` 里找到：

```go
	ownedCond, ownedArgs := s.taskOwnedCond()
	if o.Tasks, err = d.usageTaskSummary(ownedCond, ownedArgs, w); err != nil {
		return nil, err
	}
	return o, nil
}
```

改成：

```go
	if o.Trend, err = d.usageTrend(s, cond, args, w, days); err != nil {
		return nil, err
	}
	ownedCond, ownedArgs := s.taskOwnedCond()
	if o.Tasks, err = d.usageTaskSummary(ownedCond, ownedArgs, w); err != nil {
		return nil, err
	}
	if o.Lengths, err = d.usageHistogram(usageLengthBucketSQL, cond, args, w, usageLengthLabels, ``); err != nil {
		return nil, err
	}
	if o.ToolsPerPrompt, err = d.usageHistogram(usageToolBucketSQL, cond, args, w, usageToolLabels,
		` AND t.user_msg_count > 0`); err != nil {
		return nil, err
	}
	if o.TopCompactions, err = d.usageTopSessions(s, cond, args, w, `t.compaction_count >= 1`,
		`t.compaction_count DESC, t.created_at DESC`); err != nil {
		return nil, err
	}
	if o.TopDeletions, err = d.usageTopSessions(s, cond, args, w, `t.lines_added + t.lines_removed >= 100`,
		`t.lines_removed * 1.0 / (t.lines_added + t.lines_removed) DESC, t.lines_removed DESC`); err != nil {
		return nil, err
	}
	return o, nil
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/ -run TestUsageOverviewTrendAndUsage`

Expected: `ok  	lumen/internal/db`

- [ ] **Step 5：跑完整个数据层的测试**

Run: `go test ./internal/db/`

Expected: `ok  	lumen/internal/db`

---

### Task 9：数据层：两个下钻列表

`UsageSessions`（会话明细）与 `UsageTasks`（任务列表），筛选规则见设计 §4.5、§6「下钻」。会话列表只返回调用者看得到的行，并用 `hidden` 报告范围内但无权查看的条数——「汇总全量、下钻受限」落在这里。

**Files:**

- Create: `internal/db/usage_stats_lists.go`
- Modify: `internal/db/usage_stats_lists_test.go`

- [ ] **Step 1：追加失败的测试**

在 `internal/db/usage_stats_lists_test.go` 末尾追加（与原有内容之间空一行）：

```go
func TestUsageSessionsDrilldown(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	_, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	if err := d.AddProjectFolder(pr.ID, peer.ID, a); err != nil {
		t.Fatal(err)
	}
	p1 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + hour, updatedAt: in + hour,
		msgs: 5, prompts: 1, days: daysOf(in + hour)})
	p2 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: w.From - hour, updatedAt: in + 2*hour,
		msgs: 6, prompts: 1, days: daysOf(w.From-hour, in+2*hour)}) // 开始于窗口之前，窗口内还在用
	p3 := mustUsageSession(t, d, usageSession{user: peer.ID, cwd: a, createdAt: in + 3*hour, updatedAt: in + 3*hour,
		msgs: 7, prompts: 1, compactions: 2, days: daysOf(in + 3*hour)})

	proj, err := d.ResolveUsageScope(root.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	page := func(s *UsageScope, user, view string, limit, offset int) *UsageSessionPage {
		t.Helper()
		p, err := d.UsageSessions(s, w, user, view, limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 站点管理员看得到全部。
	if p := page(proj, "", "started", 50, 0); p.Total != 2 || p.Hidden != 0 || len(p.Sessions) != 2 ||
		p.Sessions[0].ID != p3 || p.Sessions[1].ID != p1 || p.Sessions[0].Username != "peer" {
		t.Errorf("started = %+v", p)
	}
	if p := page(proj, "", "active", 50, 0); p.Total != 3 || p.Sessions[0].ID != p3 || p.Sessions[1].ID != p2 ||
		p.Sessions[2].ID != p1 {
		t.Errorf("active = %+v", p)
	}
	if p := page(proj, "", "compacted", 50, 0); p.Total != 1 || p.Sessions[0].ID != p3 {
		t.Errorf("compacted = %+v", p)
	}
	// 分页。
	if p := page(proj, "", "started", 1, 1); p.Total != 2 || p.Hidden != 0 || len(p.Sessions) != 1 || p.Sessions[0].ID != p1 {
		t.Errorf("page 2 = %+v", p)
	}
	if p := page(proj, "", "started", 1, 2); p.Total != 2 || len(p.Sessions) != 0 {
		t.Errorf("page 3 = %+v", p)
	}
	// 按人筛。
	if p := page(proj, owner.ID, "started", 50, 0); p.Total != 0 || p.Hidden != 0 {
		t.Errorf("owner has no session in the project: %+v", p)
	}

	// 项目管理员 owner：汇总是全量的（peer 的两条在窗口内开始），但他看不到 peer 的会话——
	// 明细一行不给，只报条数。
	adminView, err := d.ResolveUsageScope(owner.ID, "project", pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p := page(adminView, "", "started", 50, 0); p.Total != 0 || p.Hidden != 2 || len(p.Sessions) != 0 {
		t.Errorf("project admin started = %+v, want 0 rows and 2 hidden", p)
	}
	if p := page(adminView, "", "active", 50, 0); p.Total != 0 || p.Hidden != 3 {
		t.Errorf("project admin active = %+v, want 0 rows and 3 hidden", p)
	}
	// 项目开了「关联即同意」、且 p1 挂到了任务上：owner 是项目成员，从此看得到 p1。
	tk := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{createdAt: in, updatedAt: in})
	mustLink(t, d, tk, p1)
	mustExec(t, d, `UPDATE projects SET link_consent = 1 WHERE id = ?`, pr.ID)
	if p := page(adminView, "", "started", 50, 0); p.Total != 1 || p.Hidden != 1 || p.Sessions[0].ID != p1 {
		t.Errorf("project admin after consent = %+v, want p1 visible and 1 hidden", p)
	}

	// 我的：只有本人看得到的，hidden 恒为 0；传入的 user 被忽略；行上不报归属人。
	mePeer, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := page(mePeer, owner.ID, "started", 50, 0); p.Total != 2 || p.Hidden != 0 || p.Sessions[0].Username != "" {
		t.Errorf("me = %+v", p)
	}
	meOutsider, err := d.ResolveUsageScope(outsider.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := page(meOutsider, "", "started", 50, 0); p.Total != 0 || p.Hidden != 0 || p.Sessions == nil {
		t.Errorf("me without sessions = %+v, want an empty list", p)
	}
}

// 任务列表（设计 §4.5）：五个筛选各自的集合与排序；回收站的不算；me 范围只看本人负责的。
func TestUsageTasksDrilldown(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	now, w := usageClock()
	hour := int64(time.Hour / time.Millisecond)
	in := w.From + hour
	a := `~\code\a`
	day := 24 * hour
	sBefore := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in, updatedAt: in,
		msgs: 1, prompts: 1, days: daysOf(in)})
	sAfter := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: in + 72*hour, updatedAt: in + 72*hour,
		msgs: 1, prompts: 1, days: daysOf(in + 72*hour)})
	sLate := mustUsageSession(t, d, usageSession{user: owner.ID, cwd: a, createdAt: w.From + 6*day, updatedAt: w.From + 6*day,
		msgs: 1, prompts: 1, days: daysOf(w.From + 6*day)}) // 12-10，只在更窄的窗口里

	done := in + day
	t1 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, dueAt: done + hour, updatedAt: done}) // 按时，周期 1 天
	t2 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, dueAt: done - hour, updatedAt: done}) // 超期
	t3 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "done",
		createdAt: in, doneAt: done, updatedAt: done})
	t4 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: done, updatedAt: done})
	t5 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: now.AddDate(0, 0, -30).UnixMilli(), updatedAt: now.AddDate(0, 0, -20).UnixMilli()}) // 20 天没动
	t6 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: peer.ID, status: "paused",
		createdAt: now.AddDate(0, 0, -15).UnixMilli(), updatedAt: now.AddDate(0, 0, -10).UnixMilli()}) // 10 天
	_ = mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, // 待开始：不算停滞
		createdAt: now.AddDate(0, 0, -30).UnixMilli(), updatedAt: now.AddDate(0, 0, -30).UnixMilli()})
	t8 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: in + 5*hour, updatedAt: now.UnixMilli() - hour}) // 1 小时前动过
	t9 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{assignee: owner.ID, status: "doing",
		createdAt: in + 7*hour, updatedAt: now.AddDate(0, 0, -20).UnixMilli()})
	t10 := mustUsageTask(t, d, pr.ID, owner.ID, usageTask{status: "doing", // 没有处理人
		createdAt: in + 6*hour, updatedAt: now.AddDate(0, 0, -20).UnixMilli()})
	t11 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: in + 10*hour, updatedAt: in + 10*hour})
	t12 := mustUsageTask(t, d, pr.ID, peer.ID, usageTask{assignee: peer.ID, status: "done",
		createdAt: in, doneAt: in + 12*hour, updatedAt: in + 12*hour})
	mustExec(t, d, `UPDATE tasks SET deleted_at = ? WHERE id = ?`, now.UnixMilli(), t9) // 回收站
	mustCollaborator(t, d, t11, owner.ID, "participant")
	mustCollaborator(t, d, t12, root.ID, "watcher") // 仅关注不算参与
	mustLink(t, d, t1, sAfter)                      // 完成之后才开始的会话：返工线索
	mustLink(t, d, t2, sBefore)                     // 完成之前开始的：不算
	mustLink(t, d, t3, sAfter)
	mustExec(t, d, `UPDATE task_sessions SET removed_at = ? WHERE task_id = ?`, now.UnixMilli(), t3) // 已解除：不算
	mustLink(t, d, t4, sLate)

	team, err := d.ResolveUsageScope(root.ID, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	list := func(s *UsageScope, user, filter string, win UsageWindow, idle int) *UsageTaskPage {
		t.Helper()
		p, err := d.UsageTasks(s, win, user, filter, idle, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 全部：窗口内完成的 6 个（回收站的不算），按完成时间倒序；行上带着周期、按期与关联数。
	p := list(team, "", "done", w, 14)
	if p.Total != 6 || len(p.Tasks) != 6 || p.Tasks[5].ID != t11 || p.Tasks[4].ID != t12 {
		t.Errorf("done = %+v", p.Tasks)
	}
	byID := map[string]UsageTask{}
	for _, tk := range p.Tasks {
		byID[tk.ID] = tk
	}
	if r := byID[t1]; r.OnTime == nil || !*r.OnTime || r.CycleDays == nil || *r.CycleDays != 1 || r.Links != 1 ||
		r.ProjectName != "项目-owner" || r.Assignee == nil || r.Assignee.Username != "owner" || r.IdleDays != nil {
		t.Errorf("t1 row = %+v", r)
	}
	if r := byID[t2]; r.OnTime == nil || *r.OnTime {
		t.Errorf("t2 row must be late: %+v", r)
	}
	if r := byID[t3]; r.OnTime != nil || r.CycleDays == nil || *r.CycleDays != 1 || r.Links != 0 {
		t.Errorf("t3 row (no due date, link removed) = %+v", r)
	}
	if r := byID[t11]; r.CycleDays == nil || *r.CycleDays != round1(10.0/24) {
		t.Errorf("t11 row = %+v", r)
	}

	// 完成后又开了会话：T1（sAfter）与 T4（sLate）；T2 的会话开始得太早，T3 的关联已解除。
	if got := taskIDsOf(list(team, "", "reworked", w, 14).Tasks); !sameIDs(got, t1, t4) {
		t.Errorf("reworked = %v, want %v", got, []string{t1, t4})
	}
	// 窗口缩到近 2 天：只有 T4 的那条会话（12-10）落在窗口里。
	narrow := NewUsageWindow(2, now)
	if got := taskIDsOf(list(team, "", "reworked", narrow, 14).Tasks); !sameIDs(got, t4) {
		t.Errorf("reworked in a narrow window = %v, want %v", got, []string{t4})
	}
	// 进行中很久：待开始的不算，回收站的不算；按没动的天数倒序，最久的在前。
	p = list(team, "", "stalled", w, 14)
	if got := taskIDsOf(p.Tasks); p.Total != 2 || !sameIDs(got, t5, t10) {
		t.Errorf("stalled 14 = %v (%d), want %v", got, p.Total, []string{t5, t10})
	}
	if r := p.Tasks[0]; r.IdleDays == nil || *r.IdleDays != 20 || r.OnTime != nil || r.CycleDays != nil {
		t.Errorf("stalled row = %+v", r)
	}
	if got := taskIDsOf(list(team, "", "stalled", w, 7).Tasks); !sameIDs(got, t5, t6, t10) {
		t.Errorf("stalled 7 = %v", got)
	}
	if got := list(team, "", "stalled", w, 30).Tasks; len(got) != 0 {
		t.Errorf("stalled 30 = %v, want none", got)
	}
	// 创建的、参与的：必须按人。
	if got := taskIDsOf(list(team, owner.ID, "created", w, 14).Tasks); !sameIDs(got, t1, t2, t3, t8, t10) {
		t.Errorf("created by owner = %v", got)
	}
	if got := taskIDsOf(list(team, peer.ID, "created", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("created by peer = %v", got)
	}
	if got := taskIDsOf(list(team, owner.ID, "collab", w, 14).Tasks); !sameIDs(got, t11) {
		t.Errorf("collab of owner = %v, want %v", got, []string{t11})
	}
	if got := taskIDsOf(list(team, root.ID, "collab", w, 14).Tasks); len(got) != 0 {
		t.Errorf("watching is not participating: %v", got)
	}
	// 带人筛 done / stalled：只看这个人的。
	if got := taskIDsOf(list(team, peer.ID, "done", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("done by peer = %v", got)
	}
	if got := taskIDsOf(list(team, peer.ID, "stalled", w, 7).Tasks); !sameIDs(got, t6) {
		t.Errorf("stalled of peer = %v", got)
	}
	// 分页。
	if p, err := d.UsageTasks(team, w, "", "done", 14, 2, 2); err != nil || p.Total != 6 || len(p.Tasks) != 2 {
		t.Errorf("page = %+v, %v", p, err)
	}

	// 我的：只看本人负责的；传入的 user 被忽略。
	mePeer, err := d.ResolveUsageScope(peer.ID, "me", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := taskIDsOf(list(mePeer, owner.ID, "done", w, 14).Tasks); !sameIDs(got, t4, t11, t12) {
		t.Errorf("my done = %v", got)
	}
	if got := taskIDsOf(list(mePeer, "", "stalled", w, 7).Tasks); !sameIDs(got, t6) {
		t.Errorf("my stalled = %v", got)
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/db/ -run 'TestUsageSessionsDrilldown|TestUsageTasksDrilldown'`

Expected: FAIL——编译不过，报 `undefined: d.UsageSessions`

- [ ] **Step 3：写实现（新文件）**

创建 `internal/db/usage_stats_lists.go`（Go）：

```go
package db

import (
	"database/sql"

	"lumen/internal/task"
)

// UsageSessionPage 是会话下钻的一页：Total 是返回给调用者的行数，Hidden 是范围内但调用者
// 无权查看的条数——两者相加正好对上汇总里的数字。
type UsageSessionPage struct {
	Total    int64          `json:"total"`
	Hidden   int64          `json:"hidden"`
	Sessions []UsageSession `json:"sessions"`
}

// UsageTaskPage 是任务列表的一页。
type UsageTaskPage struct {
	Total int64       `json:"total"`
	Tasks []UsageTask `json:"tasks"`
}

// usageSessionFilter 在范围条件之后追加「某个人的」与 view 对应的集合条件（设计 §4.2）。
// 占位符的先后与片段拼接的先后一致。
func usageSessionFilter(cond string, args []any, userID, view string, w UsageWindow) (string, []any) {
	where, args := cond, usageArgs(args)
	if userID != "" {
		where += ` AND t.user_id = ?`
		args = usageArgs(args, userID)
	}
	switch view {
	case "active": // 窗口内有活动的会话：开始于窗口之前、窗口内还在用的也算
		where += ` AND t.created_at <= ? AND t.updated_at >= ?`
		args = usageArgs(args, w.To, w.From)
	case "compacted": // 窗口内开始、且压缩了 2 次及以上
		where += ` AND t.compaction_count >= 2 AND t.created_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
	default: // started：窗口内开始
		where += ` AND t.created_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
	}
	return where, args
}

func usageSessionOrder(view string) string {
	if view == "active" {
		return ` ORDER BY t.updated_at DESC, t.id DESC`
	}
	return ` ORDER BY t.created_at DESC, t.id DESC`
}

// UsageSessions 列出下钻的会话。汇总里的数字是全量的，这里只返回调用者看得到的行，并用 Hidden
// 报告其余有多少条（设计 §5「汇总全量、下钻受限」）。view 取 active / started / compacted；
// userID 为空是范围内全部人；me 范围忽略 userID，恒为本人。
func (d *DB) UsageSessions(s *UsageScope, w UsageWindow, userID, view string, limit, offset int) (*UsageSessionPage, error) {
	if s.Kind == "me" {
		userID = s.UserID
	}
	cond, args := s.sessionCond()
	where, args := usageSessionFilter(cond, args, userID, view, w)

	// 范围内共多少条、其中调用者看得到多少条。可见性谓词写在 SELECT 列表里，所以它的参数排在最前。
	var total, visible int64
	err := d.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN `+TranscriptCanSeeSQL+` THEN 1 ELSE 0 END),0)
		FROM transcripts t WHERE `+where, usageArgs(CanSeeArgs(s.UserID), args...)...).Scan(&total, &visible)
	if err != nil {
		return nil, err
	}
	// 这一页只给看得到的：可见性谓词接在全部条件之后。
	args = usageArgs(args, CanSeeArgs(s.UserID)...)
	sessions, err := d.usageSessionRows(`SELECT `+usageSessionCols+` FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE `+where+` AND `+TranscriptCanSeeSQL+usageSessionOrder(view)+` LIMIT ? OFFSET ?`,
		usageArgs(args, limit, offset), s.Kind)
	if err != nil {
		return nil, err
	}
	return &UsageSessionPage{Total: visible, Hidden: total - visible, Sessions: sessions}, nil
}

// UsageTasks 列出任务区的任务（设计 §4.5）。created 与 collab 必须带 userID——HTTP 层已校验。
// 带 userID 时 done / reworked / stalled 限定处理人；me 范围忽略传入的 userID，恒为本人。
func (d *DB) UsageTasks(s *UsageScope, w UsageWindow, userID, filter string, idleDays, limit, offset int) (*UsageTaskPage, error) {
	if s.Kind == "me" {
		userID = s.UserID
	}
	where, args := s.taskScopeCond()
	var byAssignee bool
	switch filter {
	case "created":
		where += ` AND k.created_at BETWEEN ? AND ? AND k.created_by = ?`
		args = usageArgs(args, w.From, w.To, userID)
	case "collab":
		where += ` AND k.done_at BETWEEN ? AND ? AND EXISTS (SELECT 1 FROM task_collaborators tc
			WHERE tc.task_id = k.id AND tc.user_id = ? AND tc.role = 'participant')`
		args = usageArgs(args, w.From, w.To, userID)
	case "reworked": // 已完成，且挂着一条在完成之后才开始、并在窗口内开始的会话
		where += ` AND k.status = 'done' AND k.done_at IS NOT NULL AND EXISTS (
			SELECT 1 FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
			WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL AND t.created_at > k.done_at
				AND t.created_at BETWEEN ? AND ?)`
		args = usageArgs(args, w.From, w.To)
		byAssignee = true
	case "stalled": // 进行中或暂停，且已经 idleDays 天没有任何更新；不受窗口限制
		where += ` AND k.status IN ('doing','paused') AND k.updated_at < ?`
		args = usageArgs(args, w.To-int64(idleDays)*86400000)
		byAssignee = true
	default: // done：窗口内完成
		where += ` AND k.done_at BETWEEN ? AND ?`
		args = usageArgs(args, w.From, w.To)
		byAssignee = true
	}
	if byAssignee && userID != "" {
		where += ` AND k.assignee_id = ?`
		args = usageArgs(args, userID)
	}
	// 排序：完成的按完成时间倒序，创建的按创建时间倒序，停滞的把最久没动的排在最前。
	order := map[string]string{
		"created": ` ORDER BY k.created_at DESC, k.id DESC`,
		"stalled": ` ORDER BY k.updated_at ASC, k.id ASC`,
	}[filter]
	if order == "" {
		order = ` ORDER BY k.done_at DESC, k.id DESC`
	}

	var total int64
	if err := d.QueryRow(`SELECT COUNT(*) FROM tasks k WHERE `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT k.id, k.title, k.status, k.project_id, p.name,
		a.id, a.username, a.display_name,
		k.due_at, k.created_at, k.done_at, k.updated_at,
		(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL)
		FROM tasks k
		LEFT JOIN projects p ON p.id = k.project_id
		LEFT JOIN users a ON a.id = k.assignee_id
		WHERE `+where+order+` LIMIT ? OFFSET ?`, usageArgs(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageTask{}
	for rows.Next() {
		var tk UsageTask
		var status string
		var assigneeID, assigneeName, assigneeDisplay sql.NullString
		var due, created, done, updated sql.NullInt64
		var links int64
		if err := rows.Scan(&tk.ID, &tk.Title, &status, &tk.ProjectID, &tk.ProjectName,
			&assigneeID, &assigneeName, &assigneeDisplay,
			&due, &created, &done, &updated, &links); err != nil {
			return nil, err
		}
		tk.Status, tk.Links = task.Status(status), links
		if assigneeID.Valid {
			tk.Assignee = &task.UserRef{ID: assigneeID.String, Username: assigneeName.String,
				DisplayName: assigneeDisplay.String}
		}
		if due.Valid {
			tk.DueAt = int64Ptr(due.Int64)
		}
		if done.Valid {
			tk.CycleDays = float64Ptr(round1(float64(done.Int64-created.Int64) / 86400000))
			if due.Valid {
				tk.OnTime = boolPtr(done.Int64 <= due.Int64)
			}
		}
		if filter == "stalled" {
			tk.IdleDays = float64Ptr(round1(float64(w.To-updated.Int64) / 86400000))
		}
		out = append(out, tk)
	}
	return &UsageTaskPage{Total: total, Tasks: out}, rows.Err()
}
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/db/`

Expected: `ok  	lumen/internal/db`

---

### Task 10：接口：三个 handler 与路由

HTTP 层只做参数解析和错误映射（设计 §8、§10）：参数不合法返回 400 `bad_request`；范围被拒绝时把 `ErrNotFound` → 404、`ErrForbidden` → 403 `forbidden`。三个接口共用 `usageParams`。

**Files:**

- Create: `internal/api/usage_stats_handlers.go`
- Test: `internal/api/usage_stats_test.go`
- Modify: `internal/api/server.go:51-54`
- Modify: `internal/api/collab_helpers.go:34-40`

- [ ] **Step 1：写失败的测试**

创建 `internal/api/usage_stats_test.go`（Go）：

```go
package api

import (
	"testing"
	"time"

	"lumen/internal/db"
)

// 三个统计接口的参数校验与权限（设计 §5、§8）。口径本身在 internal/db 的测试里。
func TestUsageEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	folder := `~\code\a`
	peerTr := mustCreateTranscriptInFolder(t, f.s, f.peer.ID, &folder, time.Now().UnixMilli(), nil)
	// 测试辅助是直接插行的，不走入库：活跃日期要自己补上（真实入库会算）。
	today := time.Now().In(time.Local).Format("2006-01-02")
	if _, err := f.s.DB.Exec(`UPDATE transcripts SET active_days = ? WHERE id = ?`,
		`["`+today+`"]`, peerTr); err != nil {
		t.Fatal(err)
	}
	f.ok(t, "peer", "POST", "/api/projects/"+id+"/folders", map[string]any{"folder": folder}, nil)

	// 每次都用一个新变量解码：omitempty 省掉的键不会把上一次的值清掉。
	overview := func(user, path string) db.UsageOverview {
		t.Helper()
		var o db.UsageOverview
		f.ok(t, user, "GET", path, nil, &o)
		return o
	}

	// 缺省是「我的」：人人可用；响应里只有 me，没有成员表；天数缺省 30。
	o := overview("peer", "/api/stats/usage")
	if o.Scope != "me" || o.Days != 30 || o.Me == nil || o.Me.User.Username != "peer" || o.Me.Sessions != 1 || o.Team != nil {
		t.Fatalf("me overview = %+v / %+v", o.Me, o.Team)
	}
	if o.Tasks != (db.UsageTaskSummary{}) || len(o.Trend.Buckets) == 0 || len(o.Lengths) != 5 || len(o.ToolsPerPrompt) != 4 {
		t.Errorf("empty overview parts = %+v %+v %+v %+v", o.Tasks, o.Trend, o.Lengths, o.ToolsPerPrompt)
	}

	// 全站：只有站点管理员。
	f.want(t, "peer", "GET", "/api/stats/usage?scope=team", nil, 403, "forbidden")
	o = overview("root", "/api/stats/usage?scope=team&days=7")
	if o.Scope != "team" || o.Days != 7 || o.Me != nil || o.Team == nil || o.Team.Total != 4 || o.Team.Active != 1 {
		t.Fatalf("team overview = %+v / %+v", o.Me, o.Team)
	}

	// 某个项目：项目管理员与站点管理员可以；普通成员看得到项目但不是管理员（403）；圈外人
	// 连项目都看不到（404）；不带 project 是 400。
	o = overview("owner", "/api/stats/usage?scope=project&project="+id+"&days=90")
	if o.Scope != "project" || o.Days != 90 || o.Team == nil || o.Team.Total != 2 || o.Me != nil {
		t.Fatalf("project overview = %+v / %+v", o.Me, o.Team)
	}
	overview("root", "/api/stats/usage?scope=project&project="+id)
	f.want(t, "peer", "GET", "/api/stats/usage?scope=project&project="+id, nil, 403, "forbidden")
	f.want(t, "outsider", "GET", "/api/stats/usage?scope=project&project="+id, nil, 404, "not_found")
	f.want(t, "owner", "GET", "/api/stats/usage?scope=project", nil, 400, "bad_request")

	// 参数校验：scope、days。
	for _, path := range []string{
		"/api/stats/usage?scope=bogus",
		"/api/stats/usage?days=0",
		"/api/stats/usage?days=366",
		"/api/stats/usage?days=abc",
	} {
		f.want(t, "peer", "GET", path, nil, 400, "bad_request")
	}

	// 会话下钻：汇总全量、下钻受限——owner 是项目管理员，但看不到 peer 的会话。
	sessions := func(user, path string) db.UsageSessionPage {
		t.Helper()
		var sp db.UsageSessionPage
		f.ok(t, user, "GET", path, nil, &sp)
		return sp
	}
	drill := "/api/stats/usage/sessions?scope=project&project=" + id + "&view=started"
	if sp := sessions("owner", drill); sp.Total != 0 || sp.Hidden != 1 || len(sp.Sessions) != 0 {
		t.Fatalf("project admin drilldown = %+v", sp)
	}
	if sp := sessions("root", drill); sp.Total != 1 || sp.Hidden != 0 || len(sp.Sessions) != 1 ||
		sp.Sessions[0].ID != peerTr || sp.Sessions[0].Username != "peer" || sp.Sessions[0].TranscriptID == "" {
		t.Fatalf("site admin drilldown = %+v", sp)
	}
	// 我的：不报归属人（username 被省略，不是空串）。
	if sp := sessions("peer", "/api/stats/usage/sessions?view=started&limit=1"); sp.Total != 1 || sp.Hidden != 0 ||
		len(sp.Sessions) != 1 || sp.Sessions[0].Username != "" {
		t.Fatalf("me drilldown = %+v", sp)
	}
	for _, c := range []struct {
		user, path string
		status     int
		code       string
	}{
		{"peer", "/api/stats/usage/sessions?view=bogus", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?limit=101", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?limit=abc", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?offset=-1", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?scope=team", 403, "forbidden"},
		{"outsider", "/api/stats/usage/sessions?scope=project&project=" + id, 404, "not_found"},
	} {
		f.want(t, c.user, "GET", c.path, nil, c.status, c.code)
	}

	// 任务列表：缺省 me + done；五个筛选的校验。
	var tp db.UsageTaskPage
	f.ok(t, "peer", "GET", "/api/stats/usage/tasks", nil, &tp)
	if tp.Total != 0 || tp.Tasks == nil {
		t.Fatalf("me tasks = %+v", tp)
	}
	f.ok(t, "root", "GET", "/api/stats/usage/tasks?scope=team&filter=stalled&idle=7", nil, &tp)
	f.want(t, "peer", "GET", "/api/stats/usage/tasks?scope=team", nil, 403, "forbidden")
	for _, path := range []string{
		"/api/stats/usage/tasks?filter=bogus",
		"/api/stats/usage/tasks?filter=created", // 必须带 user
		"/api/stats/usage/tasks?filter=collab",
		"/api/stats/usage/tasks?filter=stalled&idle=0",
		"/api/stats/usage/tasks?filter=stalled&idle=366",
		"/api/stats/usage/tasks?idle=abc",
		"/api/stats/usage/tasks?limit=500",
	} {
		f.want(t, "peer", "GET", path, nil, 400, "bad_request")
	}
}
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `go test ./internal/api/ -run TestUsageEndpoints`

Expected: FAIL——断言不成立：路由还没注册，拿到的是 404

- [ ] **Step 3：写实现**

三个 handler：

创建 `internal/api/usage_stats_handlers.go`（Go）：

```go
package api

import (
	"net/http"
	"strconv"
	"time"

	"lumen/internal/db"
)

// ---- 统计页（AI 使用观察，设计 2026-12-10 usage-stats）----
// 三个接口共用一套参数解析与范围校验（usageParams）；口径都在 internal/db/usage_stats.go。

const usageDefaultDays = 30

// usageParams 解析 scope / project / days 并校验调用者能不能选这个范围。失败时已写好响应。
// scope 缺省 me；scope=project 必须带 project；days 取 1..365，缺省 30。
func (s *Server) usageParams(w http.ResponseWriter, r *http.Request) (*db.UsageScope, db.UsageWindow, bool) {
	q := r.URL.Query()
	scope := q.Get("scope")
	if scope == "" {
		scope = "me"
	}
	days := usageDefaultDays
	switch scope {
	case "me", "team", "project":
	default:
		writeErr(w, 400, "bad_request")
		return nil, db.UsageWindow{}, false
	}
	if scope == "project" && q.Get("project") == "" {
		writeErr(w, 400, "bad_request")
		return nil, db.UsageWindow{}, false
	}
	if v := q.Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return nil, db.UsageWindow{}, false
		}
		days = n
	}
	sc, err := s.DB.ResolveUsageScope(UserFrom(r).ID, scope, q.Get("project"))
	if err != nil {
		writeCollabErr(w, err)
		return nil, db.UsageWindow{}, false
	}
	return sc, db.NewUsageWindow(days, time.Now()), true
}

// usageInt 取分页用的整数参数：缺省（或 0）用 def；不是整数、为负或超过 max 都是 400。
func usageInt(w http.ResponseWriter, v string, def, max int) (int, bool) {
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > max {
		writeErr(w, 400, "bad_request")
		return 0, false
	}
	if n == 0 {
		n = def
	}
	return n, true
}

// handleUsageOverview GET /api/stats/usage：一页的汇总。
func (s *Server) handleUsageOverview(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	out, err := s.DB.UsageOverview(sc, win)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// handleUsageSessions GET /api/stats/usage/sessions：会话下钻。view 取 active / started / compacted，
// 缺省 started；limit 缺省 50、上限 100。
func (s *Server) handleUsageSessions(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := usageInt(w, q.Get("limit"), 50, 100)
	if !ok {
		return
	}
	offset, ok := usageInt(w, q.Get("offset"), 0, 1<<30)
	if !ok {
		return
	}
	view := q.Get("view")
	if view == "" {
		view = "started"
	}
	switch view {
	case "active", "started", "compacted":
	default:
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.UsageSessions(sc, win, q.Get("user"), view, limit, offset)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// handleUsageTasks GET /api/stats/usage/tasks：任务列表。filter 缺省 done；created 与 collab
// 必须带 user；idle 只对 stalled 有效，取 1..365，缺省 14。
func (s *Server) handleUsageTasks(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := usageInt(w, q.Get("limit"), 50, 100)
	if !ok {
		return
	}
	offset, ok := usageInt(w, q.Get("offset"), 0, 1<<30)
	if !ok {
		return
	}
	filter := q.Get("filter")
	if filter == "" {
		filter = "done"
	}
	switch filter {
	case "done", "created", "collab", "reworked", "stalled":
	default:
		writeErr(w, 400, "bad_request")
		return
	}
	if (filter == "created" || filter == "collab") && q.Get("user") == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	idle := 14
	if v := q.Get("idle"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return
		}
		idle = n
	}
	out, err := s.DB.UsageTasks(sc, win, q.Get("user"), filter, idle, limit, offset)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}
```

在 `server.go` 的 `/stats/overview` 后面注册三条路由：

在 `internal/api/server.go` 里找到：

```go
			prot.Delete("/session-shares/{id}", s.handleDeleteSessionShare)
			prot.Get("/stats/overview", s.handleStatsOverview)
			prot.Get("/blobs/{sha}", s.handleBlobServe)
			prot.Head("/blobs/{sha}", s.handleBlobServe)
```

改成：

```go
			prot.Delete("/session-shares/{id}", s.handleDeleteSessionShare)
			prot.Get("/stats/overview", s.handleStatsOverview)
			// 统计页（AI 使用观察）：一页汇总 + 两个下钻列表。
			prot.Get("/stats/usage", s.handleUsageOverview)
			prot.Get("/stats/usage/sessions", s.handleUsageSessions)
			prot.Get("/stats/usage/tasks", s.handleUsageTasks)
			prot.Get("/blobs/{sha}", s.handleBlobServe)
			prot.Head("/blobs/{sha}", s.handleBlobServe)
```

`writeCollabErr` 认 `db.ErrForbidden`：

在 `internal/api/collab_helpers.go` 里找到：

```go
	case errors.Is(err, db.ErrNotFound), errors.Is(err, db.ErrTaskDeleted):
		code, errCode = 404, "not_found"
	case errors.Is(err, db.ErrBadCursor):
		code, errCode = 400, "bad_request"
```

改成：

```go
	case errors.Is(err, db.ErrNotFound), errors.Is(err, db.ErrTaskDeleted):
		code, errCode = 404, "not_found"
	case errors.Is(err, db.ErrForbidden):
		code, errCode = 403, "forbidden"
	case errors.Is(err, db.ErrBadCursor):
		code, errCode = 400, "bad_request"
```

- [ ] **Step 4：跑测试，确认通过**

Run: `go test ./internal/api/ -run TestUsageEndpoints`

Expected: `ok  	lumen/internal/api`

- [ ] **Step 5：后端整体验证**

Run: `go build ./...`

Expected: 没有输出

Run: `go vet ./...`

Expected: 没有输出

Run: `go test ./...`

Expected: 每个包一行 `ok`，没有 `FAIL`

---

### Task 11：前端：wire 类型与纯函数

本仓库的前端只给纯函数写单测（`web/test/`），组件靠 `tsc` 和冒烟走查。这一步的类型对应 `internal/db/usage_stats.go` 的 JSON 标签，函数是页面要用的全部纯逻辑：网址参数、成员排序、数字格式、点哪一列下钻到哪个列表。

**Files:**

- Modify: `web/src/types.ts`（文件末尾）
- Create: `web/src/lib/usage.ts`
- Test: `web/test/usage.test.ts`

- [ ] **Step 1：写失败的测试**

创建 `web/test/usage.test.ts`（TypeScript）：

```ts
import { expect, test } from "bun:test";
import {
  USAGE_DAYS,
  barHeight,
  deletionShare,
  drillOf,
  formatOnTime,
  formatRate,
  formatRatio,
  memberSortValue,
  parseUsageParams,
  sameTarget,
  sortMembers,
  usageQuery,
} from "../src/lib/usage";
import type { UsageMember } from "../src/types";

function member(
  username: string,
  extra: Partial<UsageMember> = {},
): UsageMember {
  return {
    user: { id: username, username, displayName: "" },
    activeDays: 0,
    sessions: 0,
    prompts: 0,
    toolsPerPrompt: null,
    compactedSessions: 0,
    tasksDone: 0,
    onTime: 0,
    withDue: 0,
    tasksCreated: 0,
    tasksCollab: 0,
    ...extra,
  };
}

test("网址参数：缺省值随角色，非法值退回缺省，查询串与网址同一个形态", () => {
  expect(USAGE_DAYS).toEqual([7, 30, 90]);
  // 什么都没写：站点管理员进全站，其他人进我的；天数 30。
  expect(parseUsageParams("", true)).toEqual({ scope: "team", project: undefined, days: 30 });
  expect(parseUsageParams("", false)).toEqual({ scope: "me", project: undefined, days: 30 });
  // 普通成员不能选全站；项目必须带 id（没有就退回各自的缺省）；显式的「我的」保留。
  expect(parseUsageParams("scope=team&days=7", false)).toEqual({ scope: "me", project: undefined, days: 7 });
  expect(parseUsageParams("scope=me", true)).toEqual({ scope: "me", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project", true)).toEqual({ scope: "team", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project", false)).toEqual({ scope: "me", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project&project=p1", false)).toEqual({
    scope: "project",
    project: "p1",
    days: 30,
  });
  // 非法的天数退回 30。
  expect(parseUsageParams("days=45", false).days).toBe(30);
  expect(parseUsageParams("days=abc", false).days).toBe(30);
  expect(parseUsageParams("days=0", false).days).toBe(30);
  // 查询串：范围、天数、（项目范围时）项目。
  expect(usageQuery({ scope: "me", days: 90 })).toBe("scope=me&days=90");
  expect(usageQuery({ scope: "project", project: "p 1", days: 7 })).toBe(
    "scope=project&days=7&project=p+1",
  );
});

test("成员表排序：按列升降，空比率排在最后，并列按用户名", () => {
  const rows = [
    member("wangle", { sessions: 3, toolsPerPrompt: null, onTime: 0, withDue: 0 }),
    member("zhang", { sessions: 3, toolsPerPrompt: 2.5, onTime: 3, withDue: 4 }),
    member("li", { sessions: 10, toolsPerPrompt: 12, onTime: 1, withDue: 1 }),
  ];
  // memberSortValue：工具调用/提问为空是 -1；按期取比率。
  expect(memberSortValue(rows[0], "toolsPerPrompt")).toBe(-1);
  expect(memberSortValue(rows[1], "toolsPerPrompt")).toBe(2.5);
  expect(memberSortValue(rows[2], "onTime")).toBe(1);
  expect(memberSortValue(rows[1], "onTime")).toBe(0.75);
  expect(memberSortValue(rows[0], "onTime")).toBe(-1);

  const names = (sorted: UsageMember[]) => sorted.map((r) => r.user.username);
  // 降序：大在前，空在最后；并列按用户名升序。
  expect(names(sortMembers(rows, "sessions", "desc"))).toEqual(["li", "wangle", "zhang"]);
  expect(names(sortMembers(rows, "toolsPerPrompt", "desc"))).toEqual(["li", "zhang", "wangle"]);
  // 升序：空比率仍是 -1，所以排最前。
  expect(names(sortMembers(rows, "toolsPerPrompt", "asc"))).toEqual(["wangle", "zhang", "li"]);
  // 升序时并列也按用户名升序。
  expect(names(sortMembers(rows, "onTime", "desc"))).toEqual(["li", "zhang", "wangle"]);
  // 不改原数组。
  expect(names(rows)).toEqual(["wangle", "zhang", "li"]);
});

test("数字格式：比率、按期、覆盖率、柱高、删行占比", () => {
  expect(formatRatio(12)).toBe("12.0");
  expect(formatRatio(1.25)).toBe("1.3");
  expect(formatRatio(null)).toBe("—");
  expect(formatRatio(undefined)).toBe("—");
  expect(formatOnTime(7, 8)).toBe("7/8");
  expect(formatOnTime(0, 0)).toBe("—");
  expect(formatRate(14, 15)).toBe("93%");
  expect(formatRate(0, 0)).toBe("—");
  expect(barHeight(0, 10)).toBe(0);
  expect(barHeight(10, 10)).toBe(100);
  expect(barHeight(1, 100)).toBe(6); // 有值就看得见
  expect(barHeight(5, 0)).toBe(0); // 没有最大值
  expect(deletionShare(900, 300)).toBe(25); // 增 900、删 300
  expect(deletionShare(0, 0)).toBeNull();
});

test("下钻：点哪一列列出什么", () => {
  const row = member("zhang", { user: { id: "u1", username: "zhang", displayName: "张三" } });
  expect(drillOf(row, "activeDays")).toEqual({
    kind: "sessions",
    view: "active",
    user: "u1",
    title: "张三 · 窗口内有活动的会话",
  });
  // 没有显示名时用用户名。
  expect(drillOf(member("li"), "sessions")).toEqual({
    kind: "sessions",
    view: "started",
    user: "li",
    title: "li · 窗口内开始的会话",
  });
  const viewOf = (key: Parameters<typeof drillOf>[1]) => {
    const t = drillOf(row, key);
    return t.kind === "sessions" ? t.view : `not sessions: ${t.filter}`;
  };
  expect(viewOf("prompts")).toBe("started");
  expect(viewOf("toolsPerPrompt")).toBe("started");
  expect(viewOf("compactedSessions")).toBe("compacted");
  // 完成与按期列出同一个列表。
  expect(drillOf(row, "tasksDone")).toEqual(drillOf(row, "onTime"));
  expect(drillOf(row, "tasksDone")).toMatchObject({ kind: "tasks", filter: "done" });
  expect(drillOf(row, "tasksCreated")).toMatchObject({ kind: "tasks", filter: "created" });
  expect(drillOf(row, "tasksCollab")).toMatchObject({ kind: "tasks", filter: "collab" });
  // sameTarget：同一行同一列才算同一个。
  expect(sameTarget(drillOf(row, "sessions"), drillOf(row, "sessions"))).toBe(true);
  expect(sameTarget(null, drillOf(row, "sessions"))).toBe(false);
  expect(sameTarget(drillOf(row, "sessions"), drillOf(row, "activeDays"))).toBe(false);
});
```

- [ ] **Step 2：跑测试，确认它失败**

Run: `cd web && bun test test/usage.test.ts`

Expected: FAIL——报 `Cannot find module '../src/lib/usage'`

- [ ] **Step 3：追加 wire 类型**

在 `web/src/types.ts` 末尾追加（与原有内容之间空一行）：

```ts
// ---- 统计页（internal/db/usage_stats.go；设计 2026-12-10 usage-stats §8）----
// 比率类字段在分母为 0 时是 null（Go 侧是指针）；omitempty 省掉的键是 undefined。

export type UsageScopeKind = "me" | "team" | "project";

// db.UsageMember：成员表的一行。「我的」也是同一行，只是没有 foldersLinked。
export interface UsageMember {
  user: UserRef;
  activeDays: number;
  sessions: number;
  prompts: number;
  toolsPerPrompt: number | null;
  compactedSessions: number;
  tasksDone: number;
  onTime: number;
  withDue: number;
  tasksCreated: number;
  tasksCollab: number;
  foldersLinked?: number; // 仅项目范围：在项目里关联的目录数
}

export interface UsageMembers {
  total: number;
  active: number; // activeDays ≥ 1 的行数
  rows: UsageMember[];
}

export interface UsageTaskSummary {
  done: number;
  withDue: number;
  onTime: number;
  linkedDone: number;
  sessionsPerDoneTask: number | null;
  cycleMedianDays: number | null;
}

export interface UsageTrendBucket {
  label: string;
  active: number; // 管理范围：桶内活跃成员数；me：桶内活跃天数
  sessions: number;
}

export interface UsageTrend {
  unit: "day" | "week";
  buckets: UsageTrendBucket[];
}

export interface UsageBucket {
  label: string;
  sessions: number;
}

export interface UsageSession {
  id: string;
  transcriptId: string;
  source: string;
  model: string | null;
  cwd?: string;
  username?: string; // 管理范围才有
  createdAt: number;
  updatedAt: number;
  messageCount: number;
  toolCount: number;
  userMsgCount: number;
  compactionCount: number;
  filesChanged: number;
  linesAdded: number;
  linesRemoved: number;
}

export interface UsageTask {
  id: string;
  title: string;
  status: TaskStatus;
  projectId: string;
  projectName: string;
  assignee: UserRef | null;
  dueAt: number | null;
  onTime: boolean | null; // 已完成且有截止日 → true/false，否则 null
  cycleDays: number | null; // 已完成 → 创建到完成的天数
  links: number;
  idleDays: number | null; // 仅「进行中很久」的列表
}

export interface UsageOverview {
  scope: UsageScopeKind;
  days: number;
  from: number;
  to: number;
  me?: UsageMember;
  team?: UsageMembers;
  tasks: UsageTaskSummary;
  trend: UsageTrend;
  lengths: UsageBucket[];
  toolsPerPrompt: UsageBucket[];
  topCompactions: UsageSession[];
  topDeletions: UsageSession[];
}

export interface UsageSessionPage {
  total: number; // 返回给调用者的行数
  hidden: number; // 范围内但无权查看的条数
  sessions: UsageSession[];
}

export interface UsageTaskPage {
  total: number;
  tasks: UsageTask[];
}
```

- [ ] **Step 4：写纯函数**

创建 `web/src/lib/usage.ts`（TypeScript）：

```ts
// 统计页的纯函数：网址参数、成员表排序、数字格式。不依赖 React，可以直接测（test/usage.test.ts）。

import type { UsageMember } from "../types";

export type UsageDays = 7 | 30 | 90;
export const USAGE_DAYS: UsageDays[] = [7, 30, 90];

export interface UsageParams {
  scope: "me" | "team" | "project";
  project?: string;
  days: UsageDays;
}

// parseUsageParams 从网址里读范围与天数。缺省（没写或不合法）：站点管理员进「全站」，其他人进
// 「我的」，天数 30——不报错，网址是可以手改的。选了别人的项目要等接口回 403/404 才知道（前端
// 不判断项目管理员），页面据此给出「回到我的」。
export function parseUsageParams(search: string, isAdmin: boolean): UsageParams {
  const q = new URLSearchParams(search);
  const scope = q.get("scope");
  const project = q.get("project") ?? undefined;
  const days = Number(q.get("days"));
  const byDefault = isAdmin ? "team" : "me";
  return {
    scope: scope === "me" ? "me" : scope === "team" ? (isAdmin ? "team" : "me")
      : scope === "project" && project ? "project" : byDefault,
    project: scope === "project" && project ? project : undefined,
    days: days === 7 || days === 30 || days === 90 ? days : 30,
  };
}

// usageQuery 是这三个接口共用的查询串，也是网址里的参数。
export function usageQuery(p: UsageParams): string {
  const qs = new URLSearchParams({ scope: p.scope, days: String(p.days) });
  if (p.project) qs.set("project", p.project);
  return qs.toString();
}

export type MemberSortKey =
  | "activeDays"
  | "sessions"
  | "prompts"
  | "toolsPerPrompt"
  | "compactedSessions"
  | "tasksDone"
  | "onTime"
  | "tasksCreated"
  | "tasksCollab";

// memberSortValue 是排序用的数值。比率为空的（没有提问、没有截止日的任务）记 -1，排在最后。
export function memberSortValue(row: UsageMember, key: MemberSortKey): number {
  switch (key) {
    case "toolsPerPrompt":
      return row.toolsPerPrompt ?? -1;
    case "onTime":
      return row.withDue > 0 ? row.onTime / row.withDue : -1;
    default:
      return row[key];
  }
}

// sortMembers 按某一列排，并列的按用户名升序。返回新数组。
export function sortMembers(
  rows: UsageMember[],
  key: MemberSortKey,
  dir: "asc" | "desc",
): UsageMember[] {
  return [...rows].sort((a, b) => {
    const va = memberSortValue(a, key);
    const vb = memberSortValue(b, key);
    if (va !== vb) return dir === "desc" ? vb - va : va - vb;
    return a.user.username.localeCompare(b.user.username);
  });
}

// formatRatio：一位小数；空值显示「—」。
export function formatRatio(v: number | null | undefined): string {
  return v === null || v === undefined ? "—" : v.toFixed(1);
}

// formatOnTime：「按时数 / 有截止日数」；一个有截止日的都没有时是「—」。
export function formatOnTime(onTime: number, withDue: number): string {
  return withDue > 0 ? `${onTime}/${withDue}` : "—";
}

// formatRate：覆盖率（整百分比）；分母为 0 时是「—」。
export function formatRate(num: number, den: number): string {
  return den > 0 ? `${Math.round((num / den) * 100)}%` : "—";
}

// barHeight 是柱高（百分比，0–100）：最大的一根到顶，其余按比例；有值的不低于 6，免得看不见。
export function barHeight(value: number, max: number): number {
  if (value <= 0 || max <= 0) return 0;
  return Math.max(6, Math.round((value / max) * 100));
}

// deletionShare 是一条会话「删行 ÷ 增删合计」的整百分比；没有改动时是空。
export function deletionShare(added: number, removed: number): number | null {
  const total = added + removed;
  return total > 0 ? Math.round((removed / total) * 100) : null;
}

// DrillTarget 是「点了一个数字之后列出什么」：会话明细（按 view 取集合）或任务列表（按 filter）。
export type DrillTarget =
  | { kind: "sessions"; view: "active" | "started" | "compacted"; user: string; title: string }
  | { kind: "tasks"; filter: "done" | "created" | "collab"; user: string; title: string };

// drillOf：成员行上点某一列时列出什么（设计 §6 的下钻表）。
export function drillOf(row: UsageMember, key: MemberSortKey): DrillTarget {
  const prefix = `${row.user.displayName || row.user.username} · `;
  const user = row.user.id;
  switch (key) {
    case "activeDays":
      return { kind: "sessions", view: "active", user, title: `${prefix}窗口内有活动的会话` };
    case "compactedSessions":
      return { kind: "sessions", view: "compacted", user, title: `${prefix}压缩 2 次及以上的会话` };
    case "tasksDone":
    case "onTime":
      return { kind: "tasks", filter: "done", user, title: `${prefix}窗口内完成的任务` };
    case "tasksCreated":
      return { kind: "tasks", filter: "created", user, title: `${prefix}窗口内创建的任务` };
    case "tasksCollab":
      return { kind: "tasks", filter: "collab", user, title: `${prefix}窗口内完成且参与的任务` };
    default: // 会话数、提问、工具调用/提问
      return { kind: "sessions", view: "started", user, title: `${prefix}窗口内开始的会话` };
  }
}

export function sameTarget(a: DrillTarget | null, b: DrillTarget): boolean {
  return a !== null && JSON.stringify(a) === JSON.stringify(b);
}
```

- [ ] **Step 5：跑测试，确认通过**

Run: `cd web && bun test test/usage.test.ts`

Expected: 4 个 pass、0 个 fail

- [ ] **Step 6：类型检查**

Run: `cd web && bun x tsc --noEmit`

Expected: 没有输出（类型检查通过）

---

### Task 12：前端：页面骨架、路由与顶栏入口

`/stats` 这一页先立起骨架（设计 §6「入口与网址」「顶部控件」）：范围下拉、天数分段按钮、范围与天数写进网址、加载中与出错两种状态。此时数据区只有一行标题；成员表、任务区、趋势图在后面三个任务里加。

**Files:**

- Create: `web/src/components/usage/ui.ts`
- Create: `web/src/components/usage/UsageList.tsx`
- Create: `web/src/pages/Stats.tsx`
- Modify: `web/src/main.tsx:11-35`
- Modify: `web/src/components/TopNav.tsx:91-97`

- [ ] **Step 1：两个共用的小文件**

`ui.ts`：几个类名。`UsageList.tsx`：下钻明细与任务区共用的分页列表，以及把接口错误翻成一句话的 `describeUsageError`——汇总加载失败时整页要报「统计加载失败」而不是静默（设计 §10），明细失败只在自己那一块报错。

创建 `web/src/components/usage/ui.ts`（TypeScript）：

```ts
// 统计页共用的几个类名。

// 分段按钮（天数、任务筛选页签）。
export const segBtn = (active: boolean) =>
  `px-2.5 py-1 text-xs transition-colors ${
    active ? "bg-zinc-700 text-zinc-100" : "bg-zinc-900 text-zinc-400 hover:text-zinc-200"
  }`;

// 「我的」数字卡。
export const cardCls = "min-w-0 rounded-lg border px-4 py-3 text-left transition-colors";
```

创建 `web/src/components/usage/UsageList.tsx`（TSX）：

```tsx
// 统计页两个列表（下钻明细、任务区）共用的分页取数与「加载更多」。每页 50 行，按 offset 接着取。
// 加载失败就地报错并给重试，不影响页面上其它部分。

import type { ReactNode } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { api, ApiError } from "../../api";
import type { UsageSessionPage, UsageTaskPage } from "../../types";

export type UsagePage = UsageSessionPage | UsageTaskPage;

const PAGE = 50;
const rowCount = (p: UsagePage) => ("sessions" in p ? p.sessions.length : p.tasks.length);

// describeUsageError 把接口错误翻成一句人话。汇总与明细共用：what 是出错的那一块（「统计」），
// 不传就是明细自己。
export function describeUsageError(err: unknown, what = ""): string {
  if (err instanceof ApiError && err.code === "endpoint_missing") {
    return "服务端版本过旧：缺少统计接口（/api/stats/usage）。请先升级 lumen-server，再刷新。";
  }
  return `${what}加载失败`;
}

function useUsagePages(path: string) {
  return useInfiniteQuery({
    queryKey: ["usage-pages", path],
    queryFn: ({ pageParam }) => api<UsagePage>(`${path}&limit=${PAGE}&offset=${pageParam * PAGE}`),
    initialPageParam: 0,
    getNextPageParam: (last, all) =>
      all.reduce((n, p) => n + rowCount(p), 0) < last.total ? all.length : undefined,
  });
}

export default function UsageList({
  path,
  empty,
  note,
  render,
}: {
  path: string; // 不带分页参数的接口地址
  empty: string; // 一行都没有时的话
  note?: (first: UsagePage) => ReactNode; // 列表末尾的说明（例如无权查看的条数）
  render: (page: UsagePage) => ReactNode;
}) {
  const q = useUsagePages(path);
  const pages = q.data?.pages ?? [];
  const count = pages.reduce((n, p) => n + rowCount(p), 0);
  if (q.isLoading) return <p className="px-2 py-3 text-xs text-zinc-500">加载中…</p>;
  if (q.error) {
    return (
      <p className="px-2 py-3 text-xs text-red-300">
        {describeUsageError(q.error)}
        <button
          type="button"
          onClick={() => void q.refetch()}
          className="ml-2 underline hover:text-red-200"
        >
          重试
        </button>
      </p>
    );
  }
  return (
    <>
      {pages.map((p, i) => <div key={i}>{render(p)}</div>)}
      {count === 0 && <p className="px-2 py-3 text-xs text-zinc-600">{empty}</p>}
      {pages.length > 0 && note?.(pages[0])}
      {q.hasNextPage && (
        <button
          type="button"
          onClick={() => void q.fetchNextPage()}
          disabled={q.isFetchingNextPage}
          className="mt-1 w-full rounded-md border border-zinc-800 py-1.5 text-xs text-zinc-400 transition-colors hover:border-zinc-600 hover:text-zinc-200 disabled:opacity-40"
        >
          {q.isFetchingNextPage ? "加载中…" : "加载更多"}
        </button>
      )}
    </>
  );
}
```

- [ ] **Step 2：写页面（第一版）**

创建 `web/src/pages/Stats.tsx`（TSX）：

```tsx
// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。
// 范围、项目、天数写在网址里，可以收藏。数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, fetchMe } from "../api";
import type { ProjectSummary, UsageOverview } from "../types";
import { USAGE_DAYS, parseUsageParams, usageQuery, type UsageParams } from "../lib/usage";
import TopNav from "../components/TopNav";
import { describeUsageError } from "../components/usage/UsageList";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = meQ.data?.user.role === "admin";
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」。网址里没写时不回写网址。
  const params = useMemo(
    () => parseUsageParams(searchParams.toString(), isAdmin),
    [searchParams, isAdmin],
  );

  // 范围下拉的候选：站点管理员能看全部项目，项目管理员能看自己管理的项目。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    enabled: meQ.isSuccess,
  });
  const manageable = (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin");
  const showScope = isAdmin || manageable.length > 0;
  const isMe = params.scope === "me";

  // 改范围或天数：写进网址。
  const go = (next: UsageParams) => {
    setSearchParams(usageQuery(next), { replace: true });
  };

  const query = usageQuery(params);
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: () => api<UsageOverview>(`/api/stats/usage?${query}`),
    enabled: meQ.isSuccess,
  });
  const data = q.data;

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue = params.scope === "project" ? `project:${params.project}` : params.scope;
  // 网址里的项目不在候选里（例如已归档）：补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageable.map((p) => (
                <option key={p.id} value={`project:${p.id}`}>
                  项目：{p.name}
                </option>
              ))}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {(meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <p className="rounded-xl border border-zinc-800 bg-zinc-900/30 p-4 text-base font-semibold tracking-tight">
          {isMe
            ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
            : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`}
        </p>
      )}
    </div>
  );
}
```

- [ ] **Step 3：注册路由**

在 `web/src/main.tsx` 里找到：

```tsx
import Projects from "./pages/Projects";
import Shares from "./pages/Shares";
import Task from "./pages/Task";
import { loadTheme } from "./theme";
```

改成：

```tsx
import Projects from "./pages/Projects";
import Shares from "./pages/Shares";
import Stats from "./pages/Stats";
import Task from "./pages/Task";
import { loadTheme } from "./theme";
```

在 `web/src/main.tsx` 里找到：

```tsx
          <Route path="/projects/:id" element={<Project />} />
          <Route path="/tasks/:id" element={<Task />} />
          <Route path="/admin" element={<Admin />} />
          <Route path="/shares" element={<Shares />} />
```

改成：

```tsx
          <Route path="/projects/:id" element={<Project />} />
          <Route path="/tasks/:id" element={<Task />} />
          {/* 统计：AI 使用观察（我的 / 全站 / 某个项目） */}
          <Route path="/stats" element={<Stats />} />
          <Route path="/admin" element={<Admin />} />
          <Route path="/shares" element={<Shares />} />
```

- [ ] **Step 4：顶栏加「统计」**

在 `web/src/components/TopNav.tsx` 里找到：

```tsx
          项目
        </NavLink>
        <NavLink to="/shares" className={() => itemCls(onShares && !devicesActive)}>
          共享
```

改成：

```tsx
          项目
        </NavLink>
        <NavLink to="/stats" className={({ isActive }) => itemCls(isActive)}>
          统计
        </NavLink>
        <NavLink to="/shares" className={() => itemCls(onShares && !devicesActive)}>
          共享
```

- [ ] **Step 5：类型检查**

Run: `cd web && bun x tsc --noEmit`

Expected: 没有输出（类型检查通过）

---

### Task 13：前端：成员表与下钻明细

管理范围是一张成员表（点表头排序，点数字下钻），「我的」换成一行数字卡。下钻明细在表格下方展开，同一时间只展开一个；无权查看的会话不占行，列表末尾显示「另有 N 条你无权查看」（设计 §6「成员」「下钻」）。

**Files:**

- Create: `web/src/components/usage/SessionRow.tsx`
- Create: `web/src/components/usage/TaskRow.tsx`
- Create: `web/src/components/usage/Drilldown.tsx`
- Create: `web/src/components/usage/MemberTable.tsx`
- Modify: `web/src/pages/Stats.tsx`

- [ ] **Step 1：四个组件**

`SessionRow` 与会话列表页的行一致；`TaskRow` 给任务类明细用（完成、创建、协作三个数字下钻出来的是任务）；`Drilldown` 按点的是哪一列决定请求哪个列表；`MemberTable` 导出成员表（缺省）与「我的」数字卡（`MemberCards`）。

创建 `web/src/components/usage/SessionRow.tsx`（TSX）：

```tsx
// 统计页的会话明细行（下钻明细与两个榜单共用）。会话没有标题，也不显示会话号：来源徽标、
// 模型、目录、开始时间和几个计数，点行进会话详情页——与会话列表页一致。

import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import type { UsageSession } from "../../types";
import { folderName } from "../../lib/folder";
import { formatDateTime } from "../../lib/format";
import SourceBadge from "../SourceBadge";

export default function SessionRow({
  s,
  showUser,
  trailing,
}: {
  s: UsageSession;
  showUser: boolean; // 管理范围的榜单要标出归属人
  trailing?: ReactNode; // 榜单的排名依据
}) {
  return (
    <Link
      to={`/t/${s.id}`}
      className="flex items-center gap-3 rounded-md px-2 py-1.5 text-xs transition-colors hover:bg-zinc-800/60"
    >
      <SourceBadge source={s.source} />
      <span className="min-w-0 flex-1 truncate text-zinc-200">{s.model ?? "未知模型"}</span>
      {showUser && s.username && <span className="shrink-0 text-zinc-500">@{s.username}</span>}
      <span className="hidden min-w-0 max-w-48 shrink-0 truncate text-zinc-600 md:inline" title={s.cwd ?? ""}>
        📁 {folderName(s.cwd ?? "")}
      </span>
      <span className="hidden shrink-0 text-zinc-500 lg:inline">{formatDateTime(s.createdAt)}</span>
      <span className="shrink-0 text-zinc-500">
        消息 {s.messageCount} · 工具 {s.toolCount} · 压缩 {s.compactionCount}
      </span>
      {trailing && <span className="shrink-0 text-zinc-300">{trailing}</span>}
    </Link>
  );
}
```

创建 `web/src/components/usage/TaskRow.tsx`（TSX）：

```tsx
// 统计页的任务行：任务号、标题、状态、处理人、周期、按期、会话数；点行进任务页。

import { Link } from "react-router-dom";
import type { UsageTask } from "../../types";
import { STATUS_DOT, STATUS_LABEL } from "../../lib/collab";
import { formatDate } from "../../lib/format";

export default function TaskRow({ tk, showProject }: { tk: UsageTask; showProject: boolean }) {
  const onTime =
    tk.onTime === null ? (
      <span className="text-zinc-600">{tk.dueAt === null ? "无截止日" : "未完成"}</span>
    ) : (
      <span className={tk.onTime ? "text-emerald-400" : "text-red-400"}>{tk.onTime ? "按期" : "超期"}</span>
    );
  return (
    <Link
      to={`/tasks/${tk.id}`}
      className="flex items-center gap-3 rounded-md px-2 py-1.5 text-xs transition-colors hover:bg-zinc-800/60"
    >
      <span className="shrink-0 font-mono text-emerald-400">{tk.id}</span>
      <span
        title={STATUS_LABEL[tk.status]}
        aria-label={STATUS_LABEL[tk.status]}
        className={`h-1.5 w-1.5 shrink-0 rounded-full ${STATUS_DOT[tk.status]}`}
      />
      <span className="min-w-0 flex-1 truncate text-zinc-200">{tk.title}</span>
      {showProject && <span className="hidden shrink-0 text-zinc-600 md:inline">{tk.projectName}</span>}
      <span className="shrink-0 text-zinc-500">
        {tk.assignee ? tk.assignee.displayName || tk.assignee.username : "未指定处理人"}
      </span>
      {tk.dueAt !== null && <span className="hidden shrink-0 text-zinc-600 xl:inline">截止 {formatDate(tk.dueAt)}</span>}
      {tk.idleDays !== null && (
        <span className="shrink-0 text-amber-400">{tk.idleDays.toFixed(1)} 天没动</span>
      )}
      {tk.cycleDays !== null && <span className="shrink-0 text-zinc-500">周期 {tk.cycleDays.toFixed(1)} 天</span>}
      {onTime}
      <span className="shrink-0 text-zinc-500">会话 {tk.links}</span>
    </Link>
  );
}
```

创建 `web/src/components/usage/Drilldown.tsx`（TSX）：

```tsx
// 统计页的下钻明细：成员行（或「我的」数字卡）上点一个数字，这里列出它底下的会话或任务。
// 只拿得到调用者看得到的行，其余在末尾以条数说明——条数加行数正好是汇总里的那个数字。

import type { DrillTarget } from "../../lib/usage";
import SessionRow from "./SessionRow";
import TaskRow from "./TaskRow";
import UsageList from "./UsageList";

export default function Drilldown({
  query,
  target,
  showProject,
  onClose,
}: {
  query: string; // 范围与天数的查询串
  target: DrillTarget;
  showProject: boolean; // 全站范围的任务明细标出所属项目
  onClose: () => void;
}) {
  const base =
    target.kind === "sessions"
      ? `/api/stats/usage/sessions?${query}&user=${encodeURIComponent(target.user)}&view=${target.view}`
      : `/api/stats/usage/tasks?${query}&user=${encodeURIComponent(target.user)}&filter=${target.filter}`;
  const sessions = target.kind === "sessions";
  return (
    <div className="mt-3 rounded-lg border border-zinc-800 bg-zinc-900/40 p-2">
      <div className="mb-1 flex items-center gap-2 px-2">
        <p className="text-sm font-medium text-zinc-200">{target.title}</p>
        <button
          type="button"
          onClick={onClose}
          className="ml-auto text-xs text-zinc-500 hover:text-zinc-300"
        >
          收起
        </button>
      </div>
      <UsageList
        path={base}
        empty={sessions ? "窗口内没有这样的会话" : "窗口内没有这样的任务"}
        note={(first) =>
          "hidden" in first && first.hidden > 0 ? (
            <p className="px-2 py-2 text-xs text-zinc-600">另有 {first.hidden} 条你无权查看</p>
          ) : null
        }
        render={(p) =>
          "sessions" in p
            ? p.sessions.map((s) => <SessionRow key={s.id} s={s} showUser={false} />)
            : p.tasks.map((tk) => <TaskRow key={tk.id} tk={tk} showProject={showProject} />)
        }
      />
    </div>
  );
}
```

创建 `web/src/components/usage/MemberTable.tsx`（TSX）：

```tsx
// 统计页的成员表（管理范围）与「我的」数字卡：每个数字可点，点下去在下方展开它底下的明细。
// 点表头排序；缺省按活跃天数降序、用户名升序（接口就是这么返回的）。

import type { UsageMember } from "../../types";
import {
  drillOf,
  formatOnTime,
  formatRatio,
  sameTarget,
  type DrillTarget,
  type MemberSortKey,
} from "../../lib/usage";
import { cardCls } from "./ui";

// COLUMNS 是成员表的九个数字列：标签、排序键、悬停说明（口径的速记）。
export const COLUMNS: { key: MemberSortKey; label: string; hint: string }[] = [
  { key: "activeDays", label: "活跃天数", hint: "窗口内有会话活动的天数；跨天的会话每天都算" },
  { key: "sessions", label: "会话", hint: "窗口内开始的会话数" },
  { key: "prompts", label: "提问", hint: "这些会话里本人发的消息数之和" },
  {
    key: "toolsPerPrompt",
    label: "工具调用/提问",
    hint: "每次提问带出多少次工具调用：低是一问一答，高是把活交给 agent 连着干",
  },
  { key: "compactedSessions", label: "反复压缩", hint: "压缩了 2 次及以上的会话数" },
  { key: "tasksDone", label: "完成", hint: "窗口内完成、本人是处理人的任务" },
  { key: "onTime", label: "按期", hint: "完成的任务里，有截止日的当中按时完成的：按时数 / 有截止日数" },
  { key: "tasksCreated", label: "创建", hint: "窗口内创建、本人是创建者的任务" },
  { key: "tasksCollab", label: "协作", hint: "窗口内完成、本人参与的任务；仅关注的不算" },
];

function cell(row: UsageMember, key: MemberSortKey): string {
  switch (key) {
    case "toolsPerPrompt":
      return formatRatio(row.toolsPerPrompt);
    case "onTime":
      return formatOnTime(row.onTime, row.withDue);
    default:
      return String(row[key]);
  }
}

export default function MemberTable({
  rows,
  projectScope,
  sortKey,
  sortDir,
  onSort,
  onPick,
  picked,
}: {
  rows: UsageMember[];
  projectScope: boolean;
  sortKey: MemberSortKey;
  sortDir: "asc" | "desc";
  onSort: (key: MemberSortKey) => void;
  onPick: (target: DrillTarget) => void;
  picked: DrillTarget | null;
}) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-max text-left text-xs">
        <thead>
          <tr className="border-b border-zinc-800 text-zinc-500">
            <th className="px-2 py-1.5 font-medium">成员</th>
            {COLUMNS.map((c) => (
              <th key={c.key} className="px-2 py-1.5 font-medium">
                <button
                  type="button"
                  onClick={() => onSort(c.key)}
                  title={c.hint}
                  className="hover:text-zinc-200"
                >
                  {c.label}
                  {c.key === sortKey ? (sortDir === "desc" ? " ↓" : " ↑") : ""}
                </button>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.user.id} className="border-b border-zinc-800/60 last:border-0">
              <td className="whitespace-nowrap px-2 py-1.5 text-zinc-200">
                {row.user.displayName || row.user.username}
                {projectScope && row.foldersLinked === 0 && (
                  <span
                    title="这个成员还没有把目录关联到项目，他的会话不会出现在项目统计里"
                    className="ml-2 rounded border border-amber-800 bg-amber-950/60 px-1.5 py-0.5 text-[10px] text-amber-300"
                  >
                    未关联目录
                  </span>
                )}
              </td>
              {COLUMNS.map((c) => {
                const target = drillOf(row, c.key);
                return (
                  <td key={c.key} className="px-2 py-1.5">
                    <button
                      type="button"
                      onClick={() => onPick(target)}
                      title={c.hint}
                      className={`w-full rounded px-1.5 py-0.5 text-right tabular-nums transition-colors hover:bg-zinc-800 ${
                        sameTarget(picked, target) ? "bg-sky-950/60 text-sky-200" : "text-zinc-200"
                      }`}
                    >
                      {cell(row, c.key)}
                    </button>
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      {projectScope && (
        <p className="mt-2 text-xs text-zinc-600">
          会话只统计通过关联目录归属本项目的；标了「未关联目录」的成员，会话数一定是 0。
        </p>
      )}
      {rows.length === 0 && <p className="mt-2 text-xs text-zinc-600">这个范围里还没有成员</p>}
    </div>
  );
}

// MemberCards 是「我的」：同一行九个数字摆成卡片，同样可点。
export function MemberCards({
  row,
  onPick,
  picked,
}: {
  row: UsageMember;
  onPick: (target: DrillTarget) => void;
  picked: DrillTarget | null;
}) {
  return (
    <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-5">
      {COLUMNS.map((c) => {
        const target = drillOf(row, c.key);
        return (
          <button
            key={c.key}
            type="button"
            onClick={() => onPick(target)}
            title={c.hint}
            className={`${cardCls} ${
              sameTarget(picked, target)
                ? "border-sky-700 bg-sky-950/30"
                : "border-zinc-800 bg-zinc-900/50 hover:border-zinc-600"
            }`}
          >
            <p className="truncate text-xs text-zinc-500">{c.label}</p>
            <p className="mt-1 truncate text-lg font-semibold tabular-nums text-zinc-100">
              {cell(row, c.key)}
            </p>
          </button>
        );
      })}
    </div>
  );
}
```

- [ ] **Step 2：页面接上成员表与下钻（第二版）**

把 `web/src/pages/Stats.tsx` 整个替换成：

```tsx
// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。
// 范围、项目、天数写在网址里，可以收藏。数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, fetchMe } from "../api";
import type { ProjectSummary, UsageOverview } from "../types";
import {
  USAGE_DAYS,
  parseUsageParams,
  sortMembers,
  usageQuery,
  type DrillTarget,
  type MemberSortKey,
  type UsageParams,
} from "../lib/usage";
import TopNav from "../components/TopNav";
import Drilldown from "../components/usage/Drilldown";
import MemberTable, { MemberCards } from "../components/usage/MemberTable";
import { describeUsageError } from "../components/usage/UsageList";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">{title}</h2>
      {children}
    </section>
  );
}

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = meQ.data?.user.role === "admin";
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」。网址里没写时不回写网址。
  const params = useMemo(
    () => parseUsageParams(searchParams.toString(), isAdmin),
    [searchParams, isAdmin],
  );
  const [sortKey, setSortKey] = useState<MemberSortKey>("activeDays");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [picked, setPicked] = useState<DrillTarget | null>(null);

  // 范围下拉的候选：站点管理员能看全部项目，项目管理员能看自己管理的项目。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    enabled: meQ.isSuccess,
  });
  const manageable = (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin");
  const showScope = isAdmin || manageable.length > 0;
  const isMe = params.scope === "me";

  // 改范围或天数：写进网址，并收起已展开的明细（它属于上一个范围）。
  const go = (next: UsageParams) => {
    setPicked(null);
    setSearchParams(usageQuery(next), { replace: true });
  };

  const query = usageQuery(params);
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: () => api<UsageOverview>(`/api/stats/usage?${query}`),
    enabled: meQ.isSuccess,
  });
  const data = q.data;
  const rows = useMemo(
    () => sortMembers(data?.team?.rows ?? [], sortKey, sortDir),
    [data, sortKey, sortDir],
  );

  function onSort(key: MemberSortKey) {
    if (key === sortKey) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortKey(key);
      setSortDir("desc");
    }
  }

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue = params.scope === "project" ? `project:${params.project}` : params.scope;
  // 网址里的项目不在候选里（例如已归档）：补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);

  const drilldown = picked && (
    <Drilldown
      key={JSON.stringify(picked)}
      query={query}
      target={picked}
      showProject={params.scope === "team"}
      onClose={() => setPicked(null)}
    />
  );

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageable.map((p) => (
                <option key={p.id} value={`project:${p.id}`}>
                  项目：{p.name}
                </option>
              ))}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {(meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <>
          <Section
            title={
              isMe
                ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
                : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`
            }
          >
            {null}
          </Section>

          {/* 项目范围的那句说明（会话只算关联目录的）在成员表自己脚下，不在这里重复。 */}
          <Section title={isMe ? "我的数字" : "成员"}>
            {isMe && data.me && (
              <>
                <MemberCards row={data.me} onPick={setPicked} picked={picked} />
                {drilldown}
              </>
            )}
            {!isMe && (
              <>
                <MemberTable
                  rows={rows}
                  projectScope={params.scope === "project"}
                  sortKey={sortKey}
                  sortDir={sortDir}
                  onSort={onSort}
                  onPick={setPicked}
                  picked={picked}
                />
                {drilldown}
              </>
            )}
          </Section>
        </>
      )}
    </div>
  );
}
```

- [ ] **Step 3：类型检查**

Run: `cd web && bun x tsc --noEmit`

Expected: 没有输出（类型检查通过）

---

### Task 14：前端：任务区

一行四个汇总数，下面三个筛选页签（全部、完成后又开了会话、进行中很久），第三个页签旁有 7 / 14 / 30 天的选择；「完成后又开了会话」下面注明这是返工的线索，不是结论（设计 §6「任务」）。

**Files:**

- Create: `web/src/components/usage/TaskPanel.tsx`
- Modify: `web/src/pages/Stats.tsx`

- [ ] **Step 1：写 `TaskPanel`**

创建 `web/src/components/usage/TaskPanel.tsx`（TSX）：

```tsx
// 统计页的任务区：四个汇总数 + 三个筛选页签（全部 / 完成后又开了会话 / 进行中很久）+ 任务列表。

import { useState } from "react";
import type { UsageTaskSummary } from "../../types";
import { formatOnTime, formatRate, formatRatio } from "../../lib/usage";
import TaskRow from "./TaskRow";
import UsageList from "./UsageList";
import { segBtn } from "./ui";

type TaskFilter = "done" | "reworked" | "stalled";

const FILTERS: { key: TaskFilter; label: string; empty: string }[] = [
  { key: "done", label: "全部", empty: "窗口内没有完成的任务" },
  { key: "reworked", label: "完成后又开了会话", empty: "窗口内没有完成后又开了会话的任务" },
  { key: "stalled", label: "进行中很久", empty: "没有停了很久的进行中任务" },
];
const IDLE_DAYS = [7, 14, 30] as const;

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="min-w-0">
      <p className="text-xs text-zinc-500">{label}</p>
      <p className="mt-0.5 text-lg font-semibold tabular-nums text-zinc-100">{value}</p>
      {sub && <p className="text-xs text-zinc-600">{sub}</p>}
    </div>
  );
}

export default function TaskPanel({
  query,
  summary,
  showProject,
}: {
  query: string; // 范围与天数的查询串
  summary: UsageTaskSummary;
  showProject: boolean; // 全站范围要标出任务属于哪个项目
}) {
  const [filter, setFilter] = useState<TaskFilter>("done");
  const [idle, setIdle] = useState<(typeof IDLE_DAYS)[number]>(14);
  const path =
    filter === "stalled"
      ? `/api/stats/usage/tasks?${query}&filter=stalled&idle=${idle}`
      : `/api/stats/usage/tasks?${query}&filter=${filter}`;
  const current = FILTERS.find((f) => f.key === filter) ?? FILTERS[0];
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">任务</h2>
      <div className="mb-3 flex flex-wrap gap-x-8 gap-y-2">
        <Stat label="完成" value={String(summary.done)} />
        <Stat
          label="按期（按时 / 有截止日）"
          value={formatOnTime(summary.onTime, summary.withDue)}
          sub={`有截止日的占 ${formatRate(summary.withDue, summary.done)}`}
        />
        <Stat label="周期中位数" value={formatRatio(summary.cycleMedianDays)} sub="创建到完成，单位天" />
        <Stat
          label="每任务会话数"
          value={formatRatio(summary.sessionsPerDoneTask)}
          sub={`挂了会话的占 ${formatRate(summary.linkedDone, summary.done)}`}
        />
      </div>
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <div className="flex overflow-hidden rounded-md border border-zinc-700">
          {FILTERS.map((f) => (
            <button
              key={f.key}
              type="button"
              onClick={() => setFilter(f.key)}
              className={segBtn(filter === f.key)}
            >
              {f.label}
            </button>
          ))}
        </div>
        {filter === "stalled" && (
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {IDLE_DAYS.map((n) => (
              <button
                key={n}
                type="button"
                onClick={() => setIdle(n)}
                className={segBtn(idle === n)}
              >
                {n} 天没动
              </button>
            ))}
          </div>
        )}
      </div>
      {filter === "reworked" && (
        <p className="mb-1 px-1 text-xs text-zinc-600">
          这是返工的线索，不是结论：收尾、补充、提问都会落进来，点开看。
        </p>
      )}
      <UsageList
        path={path}
        empty={current.empty}
        render={(p) =>
          "tasks" in p
            ? p.tasks.map((tk) => <TaskRow key={tk.id} tk={tk} showProject={showProject} />)
            : null
        }
      />
    </section>
  );
}
```

- [ ] **Step 2：页面接上任务区与那行容易误读的说明（第三版）**

把 `web/src/pages/Stats.tsx` 整个替换成：

```tsx
// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。
// 范围、项目、天数写在网址里，可以收藏。数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, fetchMe } from "../api";
import type { ProjectSummary, UsageOverview } from "../types";
import {
  USAGE_DAYS,
  parseUsageParams,
  sortMembers,
  usageQuery,
  type DrillTarget,
  type MemberSortKey,
  type UsageParams,
} from "../lib/usage";
import TopNav from "../components/TopNav";
import Drilldown from "../components/usage/Drilldown";
import MemberTable, { MemberCards } from "../components/usage/MemberTable";
import TaskPanel from "../components/usage/TaskPanel";
import { describeUsageError } from "../components/usage/UsageList";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">{title}</h2>
      {children}
    </section>
  );
}

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = meQ.data?.user.role === "admin";
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」。网址里没写时不回写网址。
  const params = useMemo(
    () => parseUsageParams(searchParams.toString(), isAdmin),
    [searchParams, isAdmin],
  );
  const [sortKey, setSortKey] = useState<MemberSortKey>("activeDays");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [picked, setPicked] = useState<DrillTarget | null>(null);

  // 范围下拉的候选：站点管理员能看全部项目，项目管理员能看自己管理的项目。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    enabled: meQ.isSuccess,
  });
  const manageable = (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin");
  const showScope = isAdmin || manageable.length > 0;
  const isMe = params.scope === "me";

  // 改范围或天数：写进网址，并收起已展开的明细（它属于上一个范围）。
  const go = (next: UsageParams) => {
    setPicked(null);
    setSearchParams(usageQuery(next), { replace: true });
  };

  const query = usageQuery(params);
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: () => api<UsageOverview>(`/api/stats/usage?${query}`),
    enabled: meQ.isSuccess,
  });
  const data = q.data;
  const rows = useMemo(
    () => sortMembers(data?.team?.rows ?? [], sortKey, sortDir),
    [data, sortKey, sortDir],
  );

  function onSort(key: MemberSortKey) {
    if (key === sortKey) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortKey(key);
      setSortDir("desc");
    }
  }

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue = params.scope === "project" ? `project:${params.project}` : params.scope;
  // 网址里的项目不在候选里（例如已归档）：补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);

  const drilldown = picked && (
    <Drilldown
      key={JSON.stringify(picked)}
      query={query}
      target={picked}
      showProject={params.scope === "team"}
      onClose={() => setPicked(null)}
    />
  );

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageable.map((p) => (
                <option key={p.id} value={`project:${p.id}`}>
                  项目：{p.name}
                </option>
              ))}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {(meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <>
          <Section
            title={
              isMe
                ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
                : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`
            }
          >
            {null}
          </Section>

          {/* 项目范围的那句说明（会话只算关联目录的）在成员表自己脚下，不在这里重复。 */}
          <Section title={isMe ? "我的数字" : "成员"}>
            {isMe && data.me && (
              <>
                <MemberCards row={data.me} onPick={setPicked} picked={picked} />
                {drilldown}
              </>
            )}
            {!isMe && (
              <>
                <MemberTable
                  rows={rows}
                  projectScope={params.scope === "project"}
                  sortKey={sortKey}
                  sortDir={sortDir}
                  onSort={onSort}
                  onPick={setPicked}
                  picked={picked}
                />
                {drilldown}
              </>
            )}
          </Section>

          <TaskPanel query={query} summary={data.tasks} showProject={params.scope === "team"} />
          <p className="-mt-4 mb-6 text-xs text-zinc-600">
            成员表各行相加可能不等于任务汇总：汇总里还有没指定处理人的任务和已离开项目的成员做的任务。
            按期按现在的截止时间算。
          </p>
        </>
      )}
    </div>
  );
}
```

- [ ] **Step 3：类型检查**

Run: `cd web && bun x tsc --noEmit`

Expected: 没有输出（类型检查通过）

---

### Task 15：前端：趋势图与「用法」

趋势是每桶并列两根柱的柱状图；「用法」是两个直方图（用 div 画柱，不引图表库）和两个前 20 名榜单（设计 §6「趋势」「用法」）。这一步之后 `Stats.tsx` 是最终形态。

**Files:**

- Create: `web/src/components/usage/UsageCharts.tsx`
- Modify: `web/src/pages/Stats.tsx`

- [ ] **Step 1：写 `UsageCharts`**

创建 `web/src/components/usage/UsageCharts.tsx`（TSX）：

```tsx
// 统计页的趋势图、两个直方图与两个榜单。柱子用 div 画，不引图表库。

import type { ReactNode } from "react";
import type { UsageBucket, UsageSession, UsageTrend } from "../../types";
import { barHeight, deletionShare } from "../../lib/usage";
import SessionRow from "./SessionRow";

function bar(value: number, max: number, cls: string) {
  return <div className={cls} style={{ height: `${barHeight(value, max)}%` }} />;
}

// Labels 是柱子底下的一行刻度。
function Labels({ labels }: { labels: string[] }) {
  return (
    <div className="mt-1 flex gap-1">
      {labels.map((l, i) => (
        <span key={`${l}-${i}`} className="min-w-0 flex-1 truncate text-center text-[10px] text-zinc-600">
          {l}
        </span>
      ))}
    </div>
  );
}

// TrendChart 每格两根柱：活跃数（管理范围是活跃成员数，「我的」是活跃天数）与窗口内开始的会话数。
export function TrendChart({ trend, isMe }: { trend: UsageTrend; isMe: boolean }) {
  const max = Math.max(1, ...trend.buckets.flatMap((b) => [b.active, b.sessions]));
  const activeLabel = isMe ? "活跃天数" : "活跃成员";
  return (
    <div>
      <div className="flex h-28 items-end gap-1">
        {trend.buckets.map((b) => (
          <div
            key={b.label}
            className="flex h-full min-w-0 flex-1 items-end gap-0.5"
            title={`${b.label}：${activeLabel} ${b.active} · 新开始会话 ${b.sessions}`}
          >
            {bar(b.active, max, "flex-1 rounded-sm bg-sky-700/80")}
            {bar(b.sessions, max, "flex-1 rounded-sm bg-zinc-600")}
          </div>
        ))}
        {trend.buckets.length === 0 && <p className="text-xs text-zinc-600">窗口内没有数据</p>}
      </div>
      <Labels labels={trend.buckets.map((b) => b.label)} />
      <p className="mt-1 text-[10px] text-zinc-600">
        <span className="mr-1 inline-block h-2 w-2 rounded-sm bg-sky-700/80 align-middle" />
        {activeLabel}
        <span className="ml-3 mr-1 inline-block h-2 w-2 rounded-sm bg-zinc-600 align-middle" />
        新开始会话{trend.unit === "week" ? "（每柱一周，从周一起）" : "（每柱一天）"}
      </p>
    </div>
  );
}

// Histogram 是一个分档直方图；条数写在悬停提示与下面一行里。
export function Histogram({
  title,
  buckets,
  hint,
}: {
  title: string;
  buckets: UsageBucket[];
  hint: string;
}) {
  const max = Math.max(1, ...buckets.map((b) => b.sessions));
  return (
    <div>
      <p className="mb-1 text-xs font-medium text-zinc-400" title={hint}>
        {title}
      </p>
      <div className="flex h-24 items-end gap-2">
        {buckets.map((b) => (
          <div
            key={b.label}
            className="flex h-full flex-1 flex-col justify-end"
            title={`${b.label}：${b.sessions} 条会话`}
          >
            <div
              className="w-full rounded-sm bg-violet-700/70"
              style={{ height: `${barHeight(b.sessions, max)}%` }}
            />
          </div>
        ))}
      </div>
      <Labels labels={buckets.map((b) => b.label)} />
      <p className="mt-1 text-[10px] text-zinc-600">
        {buckets.map((b) => `${b.label}：${b.sessions}`).join(" · ")}
      </p>
    </div>
  );
}

function RankList({
  title,
  sessions,
  metric,
  showUser,
}: {
  title: string;
  sessions: UsageSession[];
  metric: (s: UsageSession) => ReactNode; // 排名依据
  showUser: boolean;
}) {
  return (
    <div className="min-w-0">
      <p className="mb-1 text-xs font-medium text-zinc-400">{title}</p>
      {sessions.length === 0 ? (
        <p className="text-xs text-zinc-600">窗口内没有这样的会话</p>
      ) : (
        sessions.map((s) => (
          <SessionRow key={s.id} s={s} showUser={showUser} trailing={metric(s)} />
        ))
      )}
    </div>
  );
}

// TopLists 是两个前 20 名榜单：只列调用者看得到的会话。
export function TopLists({
  compactions,
  deletions,
  showUser,
}: {
  compactions: UsageSession[];
  deletions: UsageSession[];
  showUser: boolean;
}) {
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <RankList
        title="反复压缩最多的会话（前 20）"
        sessions={compactions}
        showUser={showUser}
        metric={(s) => `压缩 ${s.compactionCount} 次`}
      />
      <RankList
        title="删行占比最高的会话（前 20，改动不少于 100 行）"
        sessions={deletions}
        showUser={showUser}
        metric={(s) => `删行占 ${deletionShare(s.linesAdded, s.linesRemoved)}%`}
      />
    </div>
  );
}
```

- [ ] **Step 2：页面接上趋势图与「用法」（最终版）**

把 `web/src/pages/Stats.tsx` 整个替换成：

```tsx
// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。
// 范围、项目、天数写在网址里，可以收藏。数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, fetchMe } from "../api";
import type { ProjectSummary, UsageOverview } from "../types";
import {
  USAGE_DAYS,
  parseUsageParams,
  sortMembers,
  usageQuery,
  type DrillTarget,
  type MemberSortKey,
  type UsageParams,
} from "../lib/usage";
import TopNav from "../components/TopNav";
import Drilldown from "../components/usage/Drilldown";
import MemberTable, { MemberCards } from "../components/usage/MemberTable";
import TaskPanel from "../components/usage/TaskPanel";
import { describeUsageError } from "../components/usage/UsageList";
import { Histogram, TopLists, TrendChart } from "../components/usage/UsageCharts";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">{title}</h2>
      {children}
    </section>
  );
}

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = meQ.data?.user.role === "admin";
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」。网址里没写时不回写网址。
  const params = useMemo(
    () => parseUsageParams(searchParams.toString(), isAdmin),
    [searchParams, isAdmin],
  );
  const [sortKey, setSortKey] = useState<MemberSortKey>("activeDays");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [picked, setPicked] = useState<DrillTarget | null>(null);

  // 范围下拉的候选：站点管理员能看全部项目，项目管理员能看自己管理的项目。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    enabled: meQ.isSuccess,
  });
  const manageable = (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin");
  const showScope = isAdmin || manageable.length > 0;
  const isMe = params.scope === "me";

  // 改范围或天数：写进网址，并收起已展开的明细（它属于上一个范围）。
  const go = (next: UsageParams) => {
    setPicked(null);
    setSearchParams(usageQuery(next), { replace: true });
  };

  const query = usageQuery(params);
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: () => api<UsageOverview>(`/api/stats/usage?${query}`),
    enabled: meQ.isSuccess,
  });
  const data = q.data;
  const rows = useMemo(
    () => sortMembers(data?.team?.rows ?? [], sortKey, sortDir),
    [data, sortKey, sortDir],
  );

  function onSort(key: MemberSortKey) {
    if (key === sortKey) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortKey(key);
      setSortDir("desc");
    }
  }

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue = params.scope === "project" ? `project:${params.project}` : params.scope;
  // 网址里的项目不在候选里（例如已归档）：补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);

  const drilldown = picked && (
    <Drilldown
      key={JSON.stringify(picked)}
      query={query}
      target={picked}
      showProject={params.scope === "team"}
      onClose={() => setPicked(null)}
    />
  );

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageable.map((p) => (
                <option key={p.id} value={`project:${p.id}`}>
                  项目：{p.name}
                </option>
              ))}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {(meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <>
          <Section
            title={
              isMe
                ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
                : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`
            }
          >
            <TrendChart trend={data.trend} isMe={isMe} />
          </Section>

          {/* 项目范围的那句说明（会话只算关联目录的）在成员表自己脚下，不在这里重复。 */}
          <Section title={isMe ? "我的数字" : "成员"}>
            {isMe && data.me && (
              <>
                <MemberCards row={data.me} onPick={setPicked} picked={picked} />
                {drilldown}
              </>
            )}
            {!isMe && (
              <>
                <MemberTable
                  rows={rows}
                  projectScope={params.scope === "project"}
                  sortKey={sortKey}
                  sortDir={sortDir}
                  onSort={onSort}
                  onPick={setPicked}
                  picked={picked}
                />
                {drilldown}
              </>
            )}
          </Section>

          <TaskPanel query={query} summary={data.tasks} showProject={params.scope === "team"} />
          <p className="-mt-4 mb-6 text-xs text-zinc-600">
            成员表各行相加可能不等于任务汇总：汇总里还有没指定处理人的任务和已离开项目的成员做的任务。
            按期按现在的截止时间算。
          </p>

          <Section title="用法">
            <div className="grid gap-6 lg:grid-cols-2">
              <Histogram
                title="会话长度分布"
                buckets={data.lengths}
                hint="窗口内开始的会话按消息数分档"
              />
              <Histogram
                title="工具调用/提问分布"
                buckets={data.toolsPerPrompt}
                hint="按单条会话的「工具调用 ÷ 提问数」分档；没有提问的会话不参与"
              />
            </div>
            <div className="mt-6">
              <TopLists
                compactions={data.topCompactions}
                deletions={data.topDeletions}
                showUser={!isMe}
              />
            </div>
          </Section>
        </>
      )}
    </div>
  );
}
```

- [ ] **Step 3：类型检查**

Run: `cd web && bun x tsc --noEmit`

Expected: 没有输出（类型检查通过）

- [ ] **Step 4：前端整体验证**

Run: `cd web && bun test`

Expected: `6 pass`、`0 fail`（`web/test` 下三个测试文件全过）

Run: `cd web && bun run build`

Expected: 最后一行 `✓ built in …`

`bun run build` 先 `tsc --noEmit` 再打包，打包产物会覆盖入库的占位页 `internal/webdist/dist/index.html`。构建完把它还原（`assets/` 本来就在 `.gitignore` 里，不用管）：

```bash
git checkout -- internal/webdist/dist/index.html
```


---

### Task 16：文档：USAGE.md 加 §4.12

三处：目录、§4.1 的导航一行、新的一节（三个范围谁能看、页面四块、口径速记、容易误读的地方）。

**Files:**

- Modify: `USAGE.md:27-28`、`USAGE.md:93-99`、`USAGE.md` 第四章末尾

- [ ] **Step 1：改 USAGE.md（三处）**

在 `USAGE.md` 里找到：

```markdown
   - [4.10 退出登录与界面会话](#410-退出登录与界面会话)
   - [4.11 启动方式与安全模型](#411-启动方式与安全模型)
5. [agent 参与任务的三条路](#5-agent-参与任务的三条路)
6. [团队仓库对账（lumen sync）](#6-团队仓库对账lumen-sync)
```

改成：

```markdown
   - [4.10 退出登录与界面会话](#410-退出登录与界面会话)
   - [4.11 启动方式与安全模型](#411-启动方式与安全模型)
   - [4.12 统计：AI 使用观察页](#412-统计ai-使用观察页)
5. [agent 参与任务的三条路](#5-agent-参与任务的三条路)
6. [团队仓库对账（lumen sync）](#6-团队仓库对账lumen-sync)
```

在 `USAGE.md` 里找到：

```markdown
### 4.1 界面总览

窗口顶部一行导航贯穿所有页面：**会话 / 项目 / 共享 / 设备 / 本机 / 管理**。

- **本机**只在桌面客户端里有（服务器网页上没有这一页，见 §4.8）；
```

改成：

```markdown
### 4.1 界面总览

窗口顶部一行导航贯穿所有页面：**会话 / 项目 / 统计 / 共享 / 设备 / 本机 / 管理**。

- **本机**只在桌面客户端里有（服务器网页上没有这一页，见 §4.8）；
```

在 `USAGE.md` 里找到：

```markdown
- **本机**只在桌面客户端里有（服务器网页上没有这一页，见 §4.8）；
- **管理**只有 admin 能看到；
- 导航行右侧是页面自带的筛选控件（例如会话页的搜索与仓库筛选）和**退出**按钮；
- 页面加载中显示「加载中…」，出错时页面内就地显示原因（红色提示条），不会白屏。
```

改成：

```markdown
- **本机**只在桌面客户端里有（服务器网页上没有这一页，见 §4.8）；
- **管理**只有 admin 能看到；
- **统计**人人都有，能选的范围随角色而变（见 §4.12）；
- 导航行右侧是页面自带的筛选控件（例如会话页的搜索与仓库筛选）和**退出**按钮；
- 页面加载中显示「加载中…」，出错时页面内就地显示原因（红色提示条），不会白屏。
```

在 `USAGE.md` 里找到：

```markdown
安全模型（成员需要知道的）：界面服务只绑回环；每次启动生成随机令牌与随机主机名（`lumen-<随机>.localhost`），入口 URL 带一次令牌、换成 **HttpOnly + SameSite=Strict 的 Cookie**，之后接口只认 Cookie；请求的主机名不是本次的随机主机名、或没有凭据，一律 404（本机其它端口上的网页、跨站页面、扫端口的脚本都摸不到）。界面到服务器走本机代理并带上这台设备的凭据，服务器那边**不需要为客户端开跨域**。壳出的页面带严格的内容安全策略（脚本只许同源文件）。

## 5. agent 参与任务的三条路
```

改成：

```markdown
安全模型（成员需要知道的）：界面服务只绑回环；每次启动生成随机令牌与随机主机名（`lumen-<随机>.localhost`），入口 URL 带一次令牌、换成 **HttpOnly + SameSite=Strict 的 Cookie**，之后接口只认 Cookie；请求的主机名不是本次的随机主机名、或没有凭据，一律 404（本机其它端口上的网页、跨站页面、扫端口的脚本都摸不到）。界面到服务器走本机代理并带上这台设备的凭据，服务器那边**不需要为客户端开跨域**。壳出的页面带严格的内容安全策略（脚本只许同源文件）。

### 4.12 统计：AI 使用观察页

顶栏的「统计」是给管理观察用的一页：按**范围**（我的 / 全站 / 某个项目）和**时间窗口**（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付和返工线索，成员表和「我的」数字卡上的每个数字都能点下去看它底下的会话或任务。范围、项目、天数写在地址栏里（`/stats?scope=…&days=…`），可以收藏。它用于管理观察与改进，不做正式考核。

| 范围 | 谁能选 | 统计哪些会话 | 统计哪些任务 |
|---|---|---|---|
| 我的 | 所有人 | 自己上传、且自己看得到的 | 自己负责的（处理人是本人） |
| 全站 | 站点管理员 | 全部 | 全部 |
| 某个项目 | 站点管理员、该项目的项目管理员 | 通过关联目录归属到本项目的（§4.6） | 本项目的 |

- **数字是全量的，内容照旧。** 项目管理员的成员表统计本项目所有成员的会话，哪怕他没有这些会话的查看权限；点进明细时仍只看得到原有规则允许他看的，其余只显示「另有 N 条你无权查看」。
- **页面的四块**：
  - **趋势**：每格（近 7 天按日，更长按周）两个数——活跃（管理范围是活跃成员数，「我的」是活跃天数）和新开始的会话数。
  - **成员**：每人一行——活跃天数、会话、提问、工具调用/提问、反复压缩、完成、按期、创建、协作。点表头排序，点数字下钻。「我的」里换成自己的一行数字卡。项目范围里没关联目录的成员会标「未关联目录」，他的会话数一定是 0。
  - **任务**：完成数、按期（按时数 / 有截止日数）、周期中位数、每任务会话数；下面三个页签——**全部**（窗口内完成的）、**完成后又开了会话**（挂着一条完成之后才开始、且在窗口内开始的新会话——返工的**线索**，不是结论）、**进行中很久**（进行中或暂停、N 天没更新，N 可选 7 / 14 / 30，不受上面时间窗口限制）。
  - **用法**：会话长度分布、工具调用/提问分布，以及「反复压缩最多」「删行占比最高（改动不少于 100 行）」两个前 20 名。
- **口径速记**：会话按**开始时间**归入时间窗口；任务按**完成时间**归入（创建数按创建时间）；按期只算**有截止日的**任务；周期（创建到完成）取**中位数**；创建、协作两列按任务的创建者 / 参与人算，不看处理人；「工具调用/提问」是每次提问带出多少次工具调用（低是一问一答，高是把活交给 agent 连着干）；日期按**服务器所在时区**划分。
- **容易误读的地方**：成员表各行相加可能不等于任务汇总（汇总里还有没指定处理人的任务和已离开项目的成员做的任务）；「完成后又开了会话」收尾、补充、提问都会落进来；按期按**现在的**截止时间算。
- 升级到带统计页的版本后，服务端会在后台把历史会话的「活跃天数」「压缩次数」补算一遍，补完之前这两项偏小。

## 5. agent 参与任务的三条路
```

- [ ] **Step 2：确认章节与锚点**

Run: `grep -n '^### 4.12\|^## 5' USAGE.md`

Expected: 两行：`### 4.12 统计：AI 使用观察页` 在前，`## 5. agent 参与任务的三条路` 在后

---

### Task 17：冒烟：全链路脚本加 N 段

接在 M 段（管理员查看时间）之后。此时采集已经停了（L 段注销时停的），新会话直接传给 `/api/ingest`。顺序有讲究：先把任务标成已完成，再传一条新会话并挂上去——它开始于完成之后，才构成「完成后又开了会话」。这段在仓库外的副本里对着真实的服务端跑通过。

**Files:**

- Modify: `scripts/full-pipeline-smoke.sh`（文件末尾 `echo ok` 之前）

- [ ] **Step 1：在 `echo ok` 之前插入 N 段**

在 `scripts/full-pipeline-smoke.sh` 里找到：

```bash
echo "PASS 管理员查看时间（普通用户只看得到之后活跃的会话，admin 不受限）"

echo ok
```

改成：

```bash
echo "PASS 管理员查看时间（普通用户只看得到之后活跃的会话，admin 不受限）"

# ---- N) 统计页（AI 使用观察）：成员行全量、下钻受限、返工与停滞两条线索 ----
# 三个接口共用一套范围校验（设计 2026-12-10 usage-stats §5、§8）。采集在 L 段注销时已经停了，
# 新会话直接传给服务端。顺序有讲究：先把任务标成已完成，再传一条新会话并挂上去——它开始于
# 完成之后，才构成「完成后又开了会话」。
post_transcript() { # post_transcript <token> <会话id> <开始时间（毫秒）>：不经采集，直接传一条会话
  python - "$2" "$3" "$CWD_J" > "$WORK/ingest.json" <<'PY'
import datetime, json, sys
ts = datetime.datetime.fromtimestamp(int(sys.argv[2]) / 1000, datetime.timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")
msg = lambda kind, **kw: dict(type=kind, timestamp=ts, **kw)
print(json.dumps({"v": 1, "id": sys.argv[1], "source": "codex", "timestamp": ts, "cwd": sys.argv[3],
    "tokenUsage": {"inputTokens": 10, "cachedInputTokens": 0, "outputTokens": 5, "reasoningOutputTokens": 0, "totalTokens": 15},
    "messageCount": 5, "toolCount": 1, "userMessageCount": 1,
    "messages": [msg("user", text="hi"), msg("compaction-summary", text="上下文已压缩"), msg("tool-call", toolName="bash"),
                 msg("compaction-summary", text="又压缩了一次"), msg("agent", text="ok")]}))
PY
  # unifiedTranscript 用 <文件 而不是 @文件：前者是普通表单字段，后者是文件 part，服务端读不到。
  curl -s -X POST "$BASE/api/ingest" -H "Authorization: Bearer $1" \
    -F "sha256=$(python -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$NWORK/ingest.json")" \
    -F "unifiedTranscript=<$NWORK/ingest.json" > /dev/null
}
MID_=$(api "$MEMBER_TOKEN" GET /api/me | python -c 'import json,sys; print(json.load(sys.stdin)["user"]["id"])')
expect "任务指定处理人并标成已完成" "$(api "$MEMBER_TOKEN" PATCH "/api/tasks/$TASK" "{\"assigneeId\":\"$MID_\",\"status\":\"done\"}")" '"status":"done"'
# 新会话的「开始时间」取服务端的时钟（响应头 Date，整秒），不取本机时钟：发行验收时服务端在
# 另一台机器上，两边差几秒，这条会话就可能排不到「完成」之后。先睡 1 秒再取，保证它晚于完成时间。
sleep 1
SRV_MS_=$(curl -s -D - -o /dev/null "$BASE/api/me" | python -c 'import email.utils, sys; print(int(email.utils.parsedate_to_datetime(next(l for l in sys.stdin if l.lower().startswith("date:")).split(":", 1)[1].strip()).timestamp() * 1000))')
post_transcript "$MEMBER_TOKEN" "fp-session-6" "$SRV_MS_"
expect_eq "直接传上来的第 6 条会话" "$(count_sessions "$MEMBER_TOKEN")" "6"
SID_6=$(api "$MEMBER_TOKEN" GET "/api/transcripts?project=$PID_" | python -c 'import json,sys; d=json.load(sys.stdin); print(next((t["id"] for t in d["transcripts"] if t["transcriptId"]=="fp-session-6"), ""))')
[ -n "$SID_6" ] || { echo "FAIL 项目会话里找不到 fp-session-6"; exit 1; }
expect "完成之后开始的会话挂到任务上" "$(api "$MEMBER_TOKEN" POST "/api/tasks/$TASK/sessions" "{\"transcriptId\":\"$SID_6\"}")" '"how":"manual"'

USAGE=$(api "$MEMBER_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_&days=7")
python - "$USAGE" <<'PY' || { echo "FAIL 项目范围的统计不对：$USAGE"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "project" and o["days"] == 7, o
team = o["team"]
assert team["total"] == 1 and team["active"] == 1, team
row = team["rows"][0]
assert row["user"]["username"] == "member", row
assert row["sessions"] == 6 and row["compactedSessions"] == 1, row
assert row["foldersLinked"] == 1 and row["activeDays"] >= 1, row
assert row["tasksDone"] == 1 and row["tasksCreated"] == 1, row
t = o["tasks"]
assert t["done"] == 1 and t["linkedDone"] == 1 and t["sessionsPerDoneTask"] == 2, t
assert t["cycleMedianDays"] is not None, t
assert len(o["lengths"]) == 5 and len(o["toolsPerPrompt"]) == 4, o
assert len(o["trend"]["buckets"]) == 7, o["trend"]
PY
echo "PASS 项目范围的统计（成员行全量、任务汇总、直方图与趋势齐全）"

expect "完成后又开了会话" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=reworked")" "\"id\":\"$TASK\""
expect "反复压缩过的会话（第 6 条压了 2 次）" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=compacted")" "\"id\":\"$SID_6\""
expect "停滞列表（刚改过的任务不算）" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=stalled&idle=7")" '"total":0'
expect "完成的任务列表" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=done")" '"total":1'
DRILL=$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=started&limit=2")
python - "$DRILL" <<'PY' || { echo "FAIL 会话下钻不对：$DRILL"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 6 and d["hidden"] == 0 and len(d["sessions"]) == 2, d
assert d["sessions"][0]["username"] == "member", d
PY
echo "PASS 任务线索与会话下钻（返工 1 条、停滞 0 条、下钻 6 条）"

# 汇总全量、下钻受限：member2 不是成员时连项目都看不到（404）；普通成员选不了全站（403）；
# 加进来并升为项目管理员后，看得到成员行的数字，但看不到 member 的会话内容。
expect "圈外人看不到项目的统计" "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_")" '"error":"not_found"'
expect "普通成员选不了全站" "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=team")" '"error":"forbidden"'
expect "member2 进项目并成为项目管理员" "$(api "$MEMBER_TOKEN" POST "/api/projects/$PID_/members" '{"username":"member2","role":"admin"}')" '"username":"member2"'
python - "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_&days=7")" <<'PY' || { echo "FAIL 第二个项目管理员看不到成员行"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
rows = {r["user"]["username"]: r for r in o["team"]["rows"]}
assert o["team"]["total"] == 2, o["team"]
assert rows["member"]["sessions"] == 6, rows
assert rows["member2"]["sessions"] == 0 and rows["member2"]["foldersLinked"] == 0, rows
PY
python - "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=started")" <<'PY' || { echo "FAIL 下钻受限不对"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 0 and d["hidden"] == 6 and d["sessions"] == [], d
PY
echo "PASS 汇总全量、下钻受限（成员行 6 条会话；明细 0 行、另有 6 条无权查看）"

# 全站（站点管理员）与「我的」。
python - "$(api "$ADMIN_TOKEN" GET "/api/stats/usage?scope=team&days=30")" <<'PY' || { echo "FAIL 全站统计不对"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "team" and "me" not in o, o
rows = {r["user"]["username"]: r for r in o["team"]["rows"]}
assert o["team"]["total"] == 3 and o["team"]["active"] == 1, o["team"]
assert rows["member"]["sessions"] == 6 and rows["member"]["tasksDone"] == 1, rows
assert o["tasks"]["done"] == 1, o["tasks"]
PY
python - "$(api "$MEMBER_TOKEN" GET "/api/stats/usage")" <<'PY' || { echo "FAIL 我的统计不对"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "me" and o["days"] == 30 and "team" not in o, o
assert o["me"]["user"]["username"] == "member" and o["me"]["sessions"] == 6, o["me"]
PY
python - "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?limit=1")" <<'PY' || { echo "FAIL 我的下钻不对"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 6 and len(d["sessions"]) == 1 and "username" not in d["sessions"][0], d
PY
expect "参数校验" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage?days=0")" '"error":"bad_request"'
expect "按创建人筛必须带 user" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?filter=created")" '"error":"bad_request"'
echo "PASS 全站与我的（缺省范围、缺省天数、下钻不报归属人）"

echo ok
```

- [ ] **Step 2：语法检查**

Run: `bash -n scripts/full-pipeline-smoke.sh`

Expected: 没有输出

---

### Task 18：冒烟：页面走查与全量验证

GUI 冒烟在真实的桌面窗口里走页面：管理员新增一步（切天数、点数字下钻、切任务筛选、切到项目范围），成员的权限走查里多看一眼统计页（只有「我的」）。这两处用到的页面表达式已经在无头 Chrome 里对着同一份前端逐条走过；完整的 GUI 冒烟要桌面窗口，留到最后一步跑。最后把后端、前端、两个冒烟整体跑一遍。

**Files:**

- Modify: `scripts/ui-gui-full-e2e.ts:512`（新增 9c 步）
- Modify: `scripts/ui-gui-full-e2e.ts`（14 步「成员权限走查」）

- [ ] **Step 1：加 9c 步（管理员）**

在 `scripts/ui-gui-full-e2e.ts` 里找到：

```ts
  }, cdp);

  // 10) 共享库：我的（清单 + 开启分享）→ 草稿 → 发布 → 共享 → 设备。
  await step("共享库（发布流）", async () => {
```

改成：

```ts
  }, cdp);

  // 9c) 统计页（AI 使用观察）：天数切换、成员表下钻、任务筛选页签。
  await step("统计页（成员表、下钻与任务筛选）", async () => {
    // 任务页没有顶栏：整页导航到统计页。
    await cdp.eval(`location.assign("/stats"); true`);
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/stats" && document.body.innerText.includes("活跃天数")`,
      "统计页",
    );
    await injectHelpers(cdp);
    // 站点管理员默认进「全站」。GUI 冒烟的种子会话是夹具的旧时间戳（不在窗口内），
    // 所以这里只断言结构与交互，不断言具体数字。
    assert(
      await cdp.eval<boolean>(`/近 30 天活跃成员 \\d+ 人，共 \\d+ 人/.test(document.body.innerText)`),
      "趋势标题应是全站范围",
    );
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "7 天")`), "点不到 7 天");
    await waitFor(
      cdp,
      `location.search.includes("days=7") && /近 7 天活跃成员 \\d+ 人/.test(document.body.innerText)`,
      "天数写进网址",
    );
    // 点第一行的「创建」列（第九列、按钮索引 7）：管理员当天建过任务，表格下方展开它创建的任务。
    assert(
      await cdp.eval<boolean>(`(() => {
        const row = document.querySelector("tbody tr");
        if (!row) return false;
        const buttons = row.querySelectorAll("button");
        if (buttons.length < 9) return false;
        buttons[7].click();
        return true;
      })()`),
      "点不到成员行的创建数",
    );
    await waitFor(
      cdp,
      `document.body.innerText.includes("窗口内创建的任务") && document.querySelectorAll('a[href^="/tasks/"]').length >= 1`,
      "下钻明细",
    );
    await cdp.shot("09c-stats-drilldown");
    assert(
      await cdp.eval<boolean>(`window.__e2e.clickText("button", "完成后又开了会话")`),
      "点不到任务筛选",
    );
    await waitFor(cdp, `document.body.innerText.includes("这是返工的线索")`, "线索说明");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "进行中很久")`), "点不到进行中很久");
    await waitFor(cdp, `document.body.innerText.includes("14 天没动")`, "停滞天数选项");
    // 切到项目范围：下拉的值是 project:<id>；用原生 setter 改值再派发 change（React 只认这一种）。
    // 没关联目录的成员在名字旁标出来。
    assert(
      await cdp.eval<boolean>(`(() => {
        const s = document.querySelector('select[aria-label="范围"]');
        if (!s) return false;
        const opt = Array.from(s.options).find((o) => o.textContent.startsWith("项目："));
        if (!opt) return false;
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value").set.call(s, opt.value);
        s.dispatchEvent(new Event("change", { bubbles: true }));
        return true;
      })()`),
      "点不到项目范围",
    );
    await waitFor(
      cdp,
      `location.search.includes("scope=project") && document.body.innerText.includes("未关联目录")`,
      "项目范围",
    );
    await cdp.shot("09c-stats");
  }, cdp);

  // 10) 共享库：我的（清单 + 开启分享）→ 草稿 → 发布 → 共享 → 设备。
  await step("共享库（发布流）", async () => {
```

- [ ] **Step 2：14 步里加成员的统计页**

在 `scripts/ui-gui-full-e2e.ts` 里找到：

```ts
    await waitFor(cdp, `document.body.innerText.includes("GUI 冒烟项目")`, "成员看到项目");
    await cdp.shot("14-member");
  }, cdp);
```

改成：

```ts
    await waitFor(cdp, `document.body.innerText.includes("GUI 冒烟项目")`, "成员看到项目");
    await cdp.shot("14-member");
    // 统计页：普通成员只有「我的」——没有范围下拉，也没有成员表。
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("统计")`), "点不到统计");
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/stats" && document.body.innerText.includes("我的数字")`,
      "成员的统计页",
    );
    assert(
      await cdp.eval<boolean>(`document.querySelectorAll("select, tbody").length === 0`),
      "普通成员不应看到范围下拉或成员表",
    );
    await cdp.shot("14-member-stats");
  }, cdp);
```

- [ ] **Step 3：后端全量验证**

Run: `go build ./...`

Expected: 没有输出

Run: `go vet ./...`

Expected: 没有输出

Run: `gofmt -l internal cmd`

Expected: 没有输出

Run: `go test ./...`

Expected: 每个包一行 `ok`，没有 `FAIL`

- [ ] **Step 4：前端全量验证**

Run: `cd web && bun test`

Expected: `6 pass`、`0 fail`（`web/test` 下三个测试文件全过）

Run: `cd web && bun run build`

Expected: 最后一行 `✓ built in …`

`bun run build` 先 `tsc --noEmit` 再打包，打包产物会覆盖入库的占位页 `internal/webdist/dist/index.html`。构建完把它还原（`assets/` 本来就在 `.gitignore` 里，不用管）：

```bash
git checkout -- internal/webdist/dist/index.html
```


- [ ] **Step 5：跑两个冒烟**

两个脚本各自起隔离的服务端、各用独立的工作目录，末行输出 `ok` 就是通过。全链路那个会开一个浏览器标签页（设备码批准页，批准经 API 完成，不用人点）；GUI 那个会弹桌面窗口。

```bash
bash scripts/full-pipeline-smoke.sh "$PWD" "${TEMP:-/tmp}/lumen-usage-pipeline"
bash scripts/ui-gui-full-smoke.sh "$PWD" "${TEMP:-/tmp}/lumen-usage-gui"
```

Expected: 全链路脚本多出四行 PASS——「项目范围的统计（…）」「任务线索与会话下钻（…）」「汇总全量、下钻受限（…）」「全站与我的（…）」，末行 `ok`；GUI 脚本多出一行 `PASS 统计页（成员表、下钻与任务筛选）`，截图目录里多出 `09c-stats-drilldown.png`、`09c-stats.png`、`14-member-stats.png`，末行 `ok`。

- [ ] **Step 6：人工看一眼（需要你起服务端）**

服务端由用户用自己的 `LUMEN_SECRET` 启动。以站点管理员打开 `/stats`，核对：

- 顶栏「项目」后面有「统计」；缺省进「全站」，网址里没有参数；点「7 天」后网址变成 `?scope=team&days=7`。
- 成员表缺省按活跃天数降序；点表头会排序；点任何数字在表下展开明细，「收起」能收起。
- 切到某个项目：没关联目录的成员名字旁有「未关联目录」，表下有一句说明。
- 任务区三个页签与 7 / 14 / 30 天都能切；「完成后又开了会话」下有「这是返工的线索，不是结论」。
- 以普通成员登录：没有范围下拉，只有「我的数字」；手工把网址改成 `?scope=team` 会看到「没有权限查看这个范围」和「回到我的」。
- 亮色与暗色主题下各看一遍。

---

## 自检记录

- **Spec coverage**（设计文档各节 → 任务）：§4.1 窗口与日期 → Task 5、Task 8（趋势分桶）；§4.2 会话 → Task 5（`sessionCond`）、Task 6（按开始时间）、Task 9（`view=active`）；§4.3 成员行 → Task 6（会话类、`foldersLinked`）、Task 7（任务类）；§4.4 任务汇总 → Task 7；§4.5 任务列表筛选 → Task 9；§4.6 用法 → Task 8；§5 范围与权限 → Task 5（`ResolveUsageScope`）、Task 9（汇总全量、下钻受限）、Task 10（403 / 404）；§6 页面 → Task 12（入口、网址、顶部控件、出错）、Task 13（成员、下钻）、Task 14（任务）、Task 15（趋势、用法）；§7 数据模型 → Task 2（迁移）、Task 3（入库）、Task 4（回填）；§8 接口 → Task 5（wire 类型）、Task 9、Task 10；§9 实现分层 → 文件结构表；§10 边界与错误处理 → Task 12（统计加载失败、回到我的）、Task 14（线索提示语与那行容易误读的说明）、Task 4（回填失败只记日志）；§11 测试 → Task 1–10 的单测、Task 17 与 Task 18 的冒烟。非目标（阈值、快照、导出、成本对比、自定义日期）没有对应任务，符合设计。
- **Placeholder scan**：没有任何占位表述，也没有用「参照上一个任务」带过的步骤。每个改代码的步骤都给出完整文件、追加的内容，或精确的「找到 → 改成」片段。
- **Type consistency**：`ResolveUsageScope(userID, scope, projectID string) (*UsageScope, error)`、`NewUsageWindow(days int, now time.Time) UsageWindow`、`UsageOverview(s *UsageScope, w UsageWindow)`、`UsageSessions(s, w, userID, view string, limit, offset int)`、`UsageTasks(s, w, userID, filter string, idleDays, limit, offset int)` 在 Task 5–9 定义、Task 10 调用；wire 类型的 JSON 标签与 `web/src/types.ts`（Task 11）一一对应；`drillOf` 返回的 `DrillTarget` 与 `Drilldown` 请求的列表参数一致（Task 11 定义，Task 13 使用）；`describeUsageError(err, what)` 在 Task 12 定义、同任务与 `UsageList` 使用；`MemberTable` / `MemberCards` / `Drilldown` / `TaskPanel` / `TrendChart` / `Histogram` / `TopLists` 的 props 与 `Stats.tsx` 各版本的调用一致。以上由回放时的 `go build`、`go vet`、`tsc --noEmit`（`noUnusedLocals`）逐任务确认。
- **回放结论**：18 个任务、45 条命令的结果与 Expected 一致；按计划拼出的最终文件与验证过的版本逐字节相同（`internal/db/usage_stats.go` 只有函数先后的次序不同）。两个冒烟脚本的完整运行不在回放范围内：全链路脚本新增的 N 段单独对着真实服务端跑通过，GUI 冒烟新增步骤用的页面表达式在无头 Chrome 里对着同一份前端逐条走过。
