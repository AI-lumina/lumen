# Lumen ZCode 会话采集 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让 lumen 的 watcher 能发现、转换并上传 ZCode 会话库（`~/.zcode/cli/db/db.sqlite`）里的会话，内容、图片、token 用量齐全，且不影响 codex / claude 两家与 ZCode 自身。

**Architecture:** 新增 `internal/transcript/zcode` 包，与 claudecode / codex 并列，以只读方式查询 SQLite；watcher 侧给 `DiscoveredFile` 加一个可选的指纹状态字段和按来源区分的状态键，zcode 会话与文件走同一套去抖状态机、脱敏、上传、commit 回读。服务端只需放行新的 `source` 值。

**Tech Stack:** Go 1.27（modernc.org/sqlite 已是依赖，无新依赖）；React 19 + Vite 7 + Tailwind v4。

**Spec:** `docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md`

**约定（所有任务通用）：**

- 在分支 `zcode-source` 上工作（已存在）。开工前 `git branch --show-current` 必须输出它。
- 每个 shell 开头：`export PATH="$PATH:/c/Program Files/Go/bin:$HOME/.bun/bin"`，并位于 `lumen/` 仓库根目录。
- 每个任务 TDD：先写失败测试 → 跑一遍确认失败 → 最小实现 → 跑到通过 → 提交。
- 提交前门禁必须干净：`go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`。`gofmt -l .` 退出码恒为 0，所以要看输出是否为空。写完 Go 代码先跑 `gofmt -w <改动的文件>`。
- **只用显式路径 `git add`**，不要 `git add -A` / `git add .`：`internal/api/webdist/` 是构建产物，不能提交。
- 测试里的合成会话库由 `internal/transcript/zcode/zcodetest` 构造。**任何测试都不得读取真实的 `~/.zcode`、`~/.codex`、`~/.claude`**（M2 验收曾把真实会话误传到临时服务器）。
- 模块名 `lumen`，import 路径以 `lumen/` 开头。
- 本计划的全部代码在编写时已在仓库的**临时副本**上整体干跑过一遍：每处"把 X 替换为 Y"都与真实代码精确对应，`go vet` 干净、`go test ./...` 全绿、web 构建通过。照抄即可。若某一步与真实代码对不上，**停下来报告**，不要绕过或自行改写。

---

## File Structure（新增/修改总览）

```
internal/transcript/
  shared.go                 [新建] NormalizeEditInput、FormatCwdWithTilde（从两个解析器上提）
  shared_test.go            [新建]
  types.go                  [修改] SourceZcode
  types_test.go             [修改]
  claudecode/convert.go     [修改] 删除两个私有副本，改调 transcript.*
  codex/convert.go          [修改] 删除 formatCwdWithTilde 副本
  zcode/                    [新建包]
    open.go                 只读 DSN、openRO、结构自检（loadSchema / ErrSchema）
    discover.go             Session、Discover
    convert.go              Options、Convert、消息/part 映射、用量
    artifacts.go            图片引用解析（artifact URI / data URL / 文件头校验）
    bash.go                 BashCall、BashOutputs（供 commit 回读）
    open_test.go discover_test.go convert_test.go artifacts_test.go bash_test.go
  zcode/zcodetest/db.go     [新建] 合成会话库构造器（只被测试导入）
  zcode/zcodetest/db_test.go
internal/watcher/
  discover.go               [修改] DiscoverConfig.ZcodeDir、DiscoveredFile.State/Key/Label、Discover 返回 error
  watch.go                  [修改] Config.ZcodeDir、fillHomeDirs、来源级错误隔离、convert 接管加载
  commit.go                 [修改] scanZcodeCommits
  upload.go                 [修改] 上传超时按体积放宽
  discover_test.go watch_test.go commit_test.go upload_test.go   [修改]
cmd/lumen/cmd_watch.go      [修改] 设置 ZcodeDir
internal/api/ingest_test.go [修改] source=zcode 的 ingest 测试
web/src/pages/List.tsx      [修改] 来源标签
web/src/pages/Detail.tsx    [修改] 来源标签
web/src/components/renderers/file.tsx   [修改] 纯文本输出的行号剥离
docs/superpowers/notes/zcode-acceptance.md   [新建] 实机验收清单
```

---

### Task 0: 开工前检查

**Files:** 无新建

- [ ] **Step 1: 确认分支与工作区**

Run:
```bash
cd lumen
git branch --show-current
git status --short
```
Expected: 分支为 `zcode-source`。若在 `main` 上，执行 `git switch zcode-source`。

- [ ] **Step 2: 处理遗留的 DEPLOY.md 修改**

上一次会话修正了 `DEPLOY.md` 里的一处事实错误（密码哈希是 argon2id，不是 bcrypt），尚未提交。如果 `git status --short` 显示 ` M DEPLOY.md`，单独提交它，避免之后被混进功能提交：

```bash
git add DEPLOY.md
git commit -m "docs: DEPLOY.md password hash is argon2id, not bcrypt"
```

- [ ] **Step 3: 确认基线全绿**

Run: `go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 无输出错误，所有包 `ok`。

---

### Task 1: 上提两个共享助手

ZCode 的 Edit 工具输入需要改写成 diff 形态、cwd 需要折叠家目录。这两段逻辑在 claudecode 和 codex 里各有一份**逐字相同**的私有副本。先把它们上提为 `transcript` 包的唯一实现，zcode 直接复用，不抄第三份。行为不变，原有 golden 测试负责保护。

**Files:**
- Create: `internal/transcript/shared.go`
- Create: `internal/transcript/shared_test.go`
- Modify: `internal/transcript/claudecode/convert.go`、`internal/transcript/codex/convert.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/shared_test.go`：

```go
package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sharedPtr(s string) *string { return &s }

func TestNormalizeEditInputFromOldNew(t *testing.T) {
	tc := &Message{
		Type:     MsgToolCall,
		ToolName: sharedPtr("Edit"),
		Input:    json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"y"}`),
		Output:   json.RawMessage(`"ok"`), // 字符串输出没有 structuredPatch → 由 old/new 拼 diff
	}
	NormalizeEditInput(tc)
	var got struct {
		FilePath   string `json:"file_path"`
		Diff       string `json:"diff"`
		OldString  string `json:"old_string"`
		LineOffset int    `json:"lineOffset"`
	}
	if err := json.Unmarshal(tc.Input, &got); err != nil {
		t.Fatal(err)
	}
	if got.FilePath != "a.go" || got.Diff != "-x\n+y\n" || got.OldString != "" || got.LineOffset != 0 {
		t.Fatalf("input = %s", tc.Input)
	}
}

func TestNormalizeEditInputFromStructuredPatch(t *testing.T) {
	tc := &Message{
		Type:     MsgToolCall,
		ToolName: sharedPtr("Edit"),
		Input:    json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"b"}`),
		Output:   json.RawMessage(`{"structuredPatch":[{"oldStart":12,"lines":["-a","+b"]}]}`),
	}
	NormalizeEditInput(tc)
	var got struct {
		Diff       string `json:"diff"`
		LineOffset int    `json:"lineOffset"`
	}
	if err := json.Unmarshal(tc.Input, &got); err != nil {
		t.Fatal(err)
	}
	if got.Diff != "-a\n+b\n" || got.LineOffset != 12 {
		t.Fatalf("input = %s", tc.Input)
	}
}

func TestNormalizeEditInputLeavesOthersAlone(t *testing.T) {
	cases := map[string]*Message{
		"not Edit": {
			Type: MsgToolCall, ToolName: sharedPtr("Write"),
			Input: json.RawMessage(`{"file_path":"a","content":"x"}`), Output: json.RawMessage(`"ok"`),
		},
		"no output": {
			Type: MsgToolCall, ToolName: sharedPtr("Edit"),
			Input: json.RawMessage(`{"file_path":"a","old_string":"x","new_string":"y"}`),
		},
	}
	for name, tc := range cases {
		before := string(tc.Input)
		NormalizeEditInput(tc)
		if string(tc.Input) != before {
			t.Errorf("%s: input rewritten to %s", name, tc.Input)
		}
	}
}

func TestFormatCwdWithTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	got := FormatCwdWithTilde(filepath.Join(home, "work", "repo"))
	if !strings.HasPrefix(got, "~") || strings.Contains(got, home) {
		t.Fatalf("home path %q → %q, want ~-prefixed", filepath.Join(home, "work", "repo"), got)
	}
	if FormatCwdWithTilde("/srv/app") != "/srv/app" {
		t.Fatal("non-home path must be unchanged")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/ -run 'TestNormalizeEditInput|TestFormatCwdWithTilde' -count=1`
Expected: 构建失败，`undefined: NormalizeEditInput`。

- [ ] **Step 3: 新建 shared.go**

把 claudecode/convert.go 里的 `rewriteEditInput`（约 411–473 行）与 `formatCwdWithTilde`（约 596–610 行，连同它上方的 `var reHomePrefix`）**原文搬到**新文件，只做三处改动：函数改 exported、参数类型加 `transcript.` 前缀（搬进包内后直接写 `*Message`）、删掉包名前缀。结果如下：

`internal/transcript/shared.go`：

```go
// 各解析器（claudecode / codex / zcode）共用的归一化助手。
// 两个函数原先以逐字相同的私有副本存在于 claudecode/convert.go 与
// codex/convert.go，这里上提为唯一实现，行为不变（原有 golden 测试保护）。
package transcript

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

// NormalizeEditInput 把 Edit 工具的 {file_path, old_string, new_string} 改写为
// {file_path, diff[, lineOffset]}：diff 优先取 output.structuredPatch 的补丁行，
// 否则由 old/new 拼 "-old\n+new"；改写后删除 old/new（fork sanitizeToolCall 语义）。
// 前端 DiffView 只认改写后的形态，所以每个产出 Edit 工具调用的解析器都要调用它。
// 非 Edit、无输入或无输出时不动。
func NormalizeEditInput(tc *Message) {
	if tc.ToolName == nil || *tc.ToolName != "Edit" || len(tc.Input) == 0 || tc.Output == nil {
		return
	}
	var input struct {
		FilePath  string `json:"file_path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	}
	if err := json.Unmarshal(tc.Input, &input); err != nil || input.FilePath == "" {
		return
	}
	if input.OldString == "" && input.NewString == "" {
		return // 已是 diff 形态（或空输入），不动
	}

	var out struct {
		StructuredPatch []struct {
			OldStart int      `json:"oldStart"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	_ = json.Unmarshal(tc.Output, &out)

	var diff string
	var lineOffset int
	var diffLines []string
	for hi, hunk := range out.StructuredPatch {
		if hi == 0 {
			lineOffset = hunk.OldStart
		}
		diffLines = append(diffLines, hunk.Lines...)
	}
	if len(diffLines) > 0 {
		diff = strings.Join(diffLines, "\n") + "\n"
	} else {
		var parts []string
		for _, line := range strings.Split(input.OldString, "\n") {
			parts = append(parts, "-"+line)
		}
		for _, line := range strings.Split(input.NewString, "\n") {
			parts = append(parts, "+"+line)
		}
		if len(parts) > 0 {
			diff = strings.Join(parts, "\n") + "\n"
		}
	}
	if diff == "" {
		return // 无从构造 diff（如错误结果），保留原 input
	}

	rewritten := struct {
		FilePath   string `json:"file_path"`
		Diff       string `json:"diff"`
		LineOffset int    `json:"lineOffset,omitempty"`
	}{FilePath: input.FilePath, Diff: diff, LineOffset: lineOffset}
	if raw, err := json.Marshal(rewritten); err == nil {
		tc.Input = raw
	}
}

var reHomePrefix = regexp.MustCompile(`^(/Users/[^/]+|/home/[^/]+)`)

// FormatCwdWithTilde 把家目录前缀折叠为 ~（fork formatCwdWithTilde 语义）。
func FormatCwdWithTilde(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		rest := p[len(home):]
		if rest == "" || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "\\") {
			return "~" + rest
		}
	}
	if loc := reHomePrefix.FindString(p); loc != "" {
		return "~" + p[len(loc):]
	}
	return p
}
```

- [ ] **Step 4: claudecode/convert.go 改调共享实现**

三处改动：

1. `Convert` 里 `formatted := formatCwdWithTilde(cwd)` → `formatted := transcript.FormatCwdWithTilde(cwd)`
2. `buildMessages` 里 `rewriteEditInput(tc)` → `transcript.NormalizeEditInput(tc)`
3. 删除函数 `rewriteEditInput`（连同它的注释块）以及 `var reHomePrefix` 与函数 `formatCwdWithTilde`（连同注释）；`import` 里删掉 `"os"`（该文件只有被删的函数用到它）。

- [ ] **Step 5: codex/convert.go 改调共享实现**

两处改动：

1. `formatted := formatCwdWithTilde(cwd)` → `formatted := transcript.FormatCwdWithTilde(cwd)`
2. 删除 `var reHomePrefix` 与函数 `formatCwdWithTilde`（连同注释）；`import` 里删掉 `"os"`。

- [ ] **Step 6: 跑测试确认通过，且两家 golden 不变**

Run:
```bash
gofmt -w internal/transcript/shared.go internal/transcript/shared_test.go internal/transcript/claudecode/convert.go internal/transcript/codex/convert.go
go test ./internal/transcript/... -count=1
```
Expected: `ok lumen/internal/transcript`、`ok lumen/internal/transcript/claudecode`、`ok lumen/internal/transcript/codex`。claudecode 与 codex 的测试数量与通过情况必须与 Task 0 基线一致。

- [ ] **Step 7: 提交**

```bash
git add internal/transcript/shared.go internal/transcript/shared_test.go internal/transcript/claudecode/convert.go internal/transcript/codex/convert.go
git commit -m "refactor(transcript): lift Edit normalization and cwd folding into shared helpers"
```

---

### Task 2: `SourceZcode` 常量

**Files:**
- Modify: `internal/transcript/types.go`（`Source` 常量块与 `Valid()`）
- Test: `internal/transcript/types_test.go`

- [ ] **Step 1: 写失败测试**

在 `internal/transcript/types_test.go` 末尾追加：

```go
func TestZcodeSourceRoundtrip(t *testing.T) {
	var tr UnifiedTranscript
	raw := `{"v":1,"id":"x","source":"zcode","timestamp":"2026-11-26T10:00:00Z","messages":[]}`
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		t.Fatalf("zcode source rejected: %v", err)
	}
	if tr.Source != "zcode" {
		t.Fatalf("source = %q", tr.Source)
	}
	out, err := json.Marshal(tr)
	if err != nil || !strings.Contains(string(out), `"source":"zcode"`) {
		t.Fatalf("marshal = %s, %v", out, err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/ -run TestZcodeSourceRoundtrip -count=1`
Expected: FAIL，输出含 `invalid source "zcode"`。

- [ ] **Step 3: 实现**

`internal/transcript/types.go`：

```go
const (
	SourceClaudeCode Source = "claude-code"
	SourceCodex      Source = "codex"
	SourceZcode      Source = "zcode"
)

func (s Source) Valid() bool {
	return s == SourceClaudeCode || s == SourceCodex || s == SourceZcode
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/transcript/ -count=1`
Expected: `ok`。`TestRejectUnknownSource` 仍通过（`nonsense` 仍被拒）。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/types.go internal/transcript/types_test.go
git commit -m "feat(transcript): accept zcode as a transcript source"
```

---

### Task 3: 合成会话库构造器 `zcodetest`

后续所有 zcode 测试都需要一个结构与真实 ZCode 一致的 SQLite 库。真实库里有 51248 条消息、176750 个 part，`sequence` 列无 NULL、无重复，由插入触发器自动编号——构造器照搬这三张表的 DDL 与两个触发器。

**Files:**
- Create: `internal/transcript/zcode/zcodetest/db.go`
- Create: `internal/transcript/zcode/zcodetest/db_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/zcodetest/db_test.go`：

```go
package zcodetest

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestNewDBCreatesZcodeLayout(t *testing.T) {
	root, dbPath := NewDB(t)
	if _, err := os.Stat(filepath.Join(root, "cli", "artifacts")); err != nil {
		t.Fatalf("artifacts dir: %v", err)
	}
	if filepath.Base(dbPath) != "db.sqlite" {
		t.Fatalf("dbPath = %q", dbPath)
	}

	InsertSession(t, dbPath, "s1", "interactive", `C:\work`, 1, 2, false)
	InsertMessage(t, dbPath, "m1", "s1", 1, `{"role":"user"}`)
	InsertMessage(t, dbPath, "m2", "s1", 2, `{"role":"assistant"}`)
	InsertPart(t, dbPath, "p1", "m1", "s1", 1, `{"type":"text","text":"hi"}`)
	InsertPart(t, dbPath, "p2", "m1", "s1", 1, `{"type":"text","text":"there"}`)
	InsertSession(t, dbPath, "s-gone", "interactive", `C:\work`, 3, 4, true)
	Exec(t, dbPath, `DELETE FROM session WHERE id = ?`, "s-gone")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM session`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sessions = %d, %v; want 1", n, err)
	}
	// sequence 由触发器按插入顺序自动编号：消息在会话内、part 在消息内。
	var m1Seq, m2Seq, p1Seq, p2Seq int
	db.QueryRow(`SELECT sequence FROM message WHERE id='m1'`).Scan(&m1Seq)
	db.QueryRow(`SELECT sequence FROM message WHERE id='m2'`).Scan(&m2Seq)
	db.QueryRow(`SELECT sequence FROM part WHERE id='p1'`).Scan(&p1Seq)
	db.QueryRow(`SELECT sequence FROM part WHERE id='p2'`).Scan(&p2Seq)
	if m1Seq != 0 || m2Seq != 1 || p1Seq != 0 || p2Seq != 1 {
		t.Fatalf("sequences = msg(%d,%d) part(%d,%d); want msg(0,1) part(0,1)", m1Seq, m2Seq, p1Seq, p2Seq)
	}
}

func TestNewDBAtAcceptsArbitraryRoot(t *testing.T) {
	base := filepath.Join(t.TempDir(), "root with spaces")
	root, dbPath := NewDBAt(t, base)
	if root != base {
		t.Fatalf("root = %q, want %q", root, base)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatal(err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/zcodetest/ -count=1`
Expected: 构建失败（目录里没有非测试的 Go 文件，`no non-test Go files` 或 `undefined: NewDB`）。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/zcodetest/db.go`：

```go
// Package zcodetest 为测试构造与 ZCode 真实结构一致的合成会话库。
// 只应被测试导入：生产代码不依赖它。
package zcodetest

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// schema 是真实库三张表的子集：表名、列名、索引、触发器与
// ~/.zcode/cli/db/db.sqlite 一致（触发器照搬原定义，sequence 自动编号）。
var schema = []string{
	`CREATE TABLE session (
		id text primary key,
		parent_id text,
		directory text not null,
		title text not null default '',
		time_created integer not null,
		time_updated integer not null,
		time_archived integer,
		task_type text not null default 'interactive',
		time_deleted integer
	)`,
	`CREATE INDEX session_task_type_idx ON session(task_type)`,
	`CREATE TABLE message (
		id text primary key,
		session_id text not null references session(id) on delete cascade,
		time_created integer not null,
		time_updated integer not null,
		data text not null,
		sequence integer
	)`,
	`CREATE INDEX message_session_sequence_idx ON message(session_id, sequence, time_created, id)`,
	`CREATE TABLE part (
		id text primary key,
		message_id text not null references message(id) on delete cascade,
		session_id text not null,
		time_created integer not null,
		time_updated integer not null,
		data text not null,
		sequence integer
	)`,
	`CREATE INDEX part_session_idx ON part(session_id)`,
	`CREATE INDEX part_session_message_sequence_idx ON part(session_id, message_id, sequence)`,
	`CREATE TRIGGER message_sequence_autofill
	      after insert on message
	      when new.sequence is null
	      begin
	        update message
	        set sequence = (
	          select coalesce(max(sequence), -1) + 1
	          from message
	          where session_id = new.session_id
	        )
	        where id = new.id;
	      end`,
	`CREATE TRIGGER part_sequence_autofill
	      after insert on part
	      when new.sequence is null
	      begin
	        update part
	        set sequence = (
	          select coalesce(max(sequence), -1) + 1
	          from part
	          where message_id = new.message_id
	        )
	        where id = new.id;
	      end`,
}

// NewDBAt 在 base 下建出 ZCode 的目录骨架并返回 (zcodeRoot, dbPath)：
//
//	base/cli/db/db.sqlite     会话库（WAL 模式）
//	base/cli/artifacts/       图片 artifact
//
// base 不存在会被创建。
func NewDBAt(t testing.TB, base string) (string, string) {
	t.Helper()
	dbDir := filepath.Join(base, "cli", "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "cli", "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "db.sqlite")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("create schema: %v\n%s", err, stmt)
		}
	}
	return base, dbPath
}

// NewDB 等价于 NewDBAt(t, t.TempDir())。
func NewDB(t testing.TB) (string, string) { return NewDBAt(t, t.TempDir()) }

// Exec 在库上执行一条写语句（独立开关一个连接），供造数与破坏结构用。
func Exec(t testing.TB, dbPath, stmt string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt, args...); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

// InsertSession 插入一个会话行。deleted 为 true 时把 time_deleted 置为 updated。
func InsertSession(t testing.TB, dbPath, id, taskType, dir string, created, updated int64, deleted bool) {
	t.Helper()
	var deletedAt any
	if deleted {
		deletedAt = updated
	}
	Exec(t, dbPath, `INSERT INTO session (id, directory, time_created, time_updated, task_type, time_deleted)
		VALUES (?,?,?,?,?,?)`, id, dir, created, updated, taskType, deletedAt)
}

// InsertMessage 插入一条消息行（sequence 由触发器自动编号）。data 是 message.data 的 JSON 原文。
func InsertMessage(t testing.TB, dbPath, id, sessionID string, created int64, data string) {
	t.Helper()
	Exec(t, dbPath, `INSERT INTO message (id, session_id, time_created, time_updated, data)
		VALUES (?,?,?,?,?)`, id, sessionID, created, created, data)
}

// InsertPart 插入一个 part 行（sequence 由触发器在消息内自动编号）。
func InsertPart(t testing.TB, dbPath, id, messageID, sessionID string, created int64, data string) {
	t.Helper()
	Exec(t, dbPath, `INSERT INTO part (id, message_id, session_id, time_created, time_updated, data)
		VALUES (?,?,?,?,?,?)`, id, messageID, sessionID, created, created, data)
}

// WriteArtifact 写一个图片 artifact 文件：content 为文件内容，落盘名
// <prefix>-<name>.txt，位于 artifacts/<sess>/（ZCode 的真实命名形态）。
func WriteArtifact(t testing.TB, zcodeRoot, sess, prefix, name, content string) string {
	t.Helper()
	dir := filepath.Join(zcodeRoot, "cli", "artifacts", sess)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, prefix+"-"+name+".txt")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// DataURL 生成 base64 data URL（ZCode 把图片存成这种文本）。
func DataURL(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// PNG 返回一段带合法 PNG 文件头的字节。
func PNG() []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x42}, 64)...)
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/zcodetest/ && go test ./internal/transcript/zcode/zcodetest/ -count=1`
Expected: `ok lumen/internal/transcript/zcode/zcodetest`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/zcodetest/
git commit -m "test(zcode): synthetic ZCode session database builder"
```

---

### Task 4: 只读打开与结构自检

lumen 绝不写 ZCode 的库。打开用 `mode=ro` + `query_only(1)` 双保险，并用测试锁住"写入必被拒"。结构自检区分必需列（缺失即不可用）与可选列（缺失则降级），以承受 ZCode 升级。

**Files:**
- Create: `internal/transcript/zcode/open.go`
- Create: `internal/transcript/zcode/open_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/open_test.go`：

```go
package zcode

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

// 核心保证：经 zcode 包的连接写入必须被 SQLite 拒绝。
func TestOpenRORejectsWrites(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	db, err := openRO(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO session (id, directory, time_created, time_updated) VALUES ('x','d',1,1)`); err == nil {
		t.Fatal("write through read-only handle succeeded")
	}
	var qo int
	if err := db.QueryRow(`PRAGMA query_only`).Scan(&qo); err != nil || qo != 1 {
		t.Fatalf("query_only = %d, %v; want 1", qo, err)
	}
}

// 家目录路径可能含空格或中文：DSN 必须正确转义。
func TestOpenROHandlesSpacesAndUnicodeInPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "带 空格 #1")
	_, dbPath := zcodetest.NewDBAt(t, root)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\w`, 1, 2, false)

	db, err := openRO(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM session`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sessions = %d, %v; want 1", n, err)
	}
}

// 库文件不存在不是错误：调用方据此把 zcode 来源视为空。
func TestOpenCheckedMissingFileIsEmpty(t *testing.T) {
	db, sch, err := openChecked(filepath.Join(t.TempDir(), "nope.sqlite"))
	if db != nil || sch != nil || err != nil {
		t.Fatalf("got db=%v sch=%v err=%v; want all nil", db, sch, err)
	}
}

func TestOpenCheckedReportsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mini.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE session (id text primary key)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	got, _, err := openChecked(path)
	if got != nil {
		got.Close()
	}
	var se *ErrSchema
	if !errors.As(err, &se) {
		t.Fatalf("want *ErrSchema, got %v", err)
	}
	want := []string{"session.time_created", "session.time_updated", "table message", "table part"}
	if !slices.Equal(se.Missing, want) {
		t.Fatalf("Missing = %v, want %v", se.Missing, want)
	}
}

func TestLoadSchemaDetectsOptionalColumns(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	db, err := openRO(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sch, err := loadSchema(db)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !sch.hasDirectory || !sch.hasTaskType || !sch.hasTimeDeleted || !sch.hasMsgSequence || !sch.hasPartSequence {
		t.Fatalf("current schema flags = %+v; want all true", *sch)
	}

	legacy := writeLegacyDB(t)
	db, err = openRO(legacy)
	if err != nil {
		t.Fatal(err)
	}
	sch, err = loadSchema(db)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if sch.hasDirectory || sch.hasTaskType || sch.hasTimeDeleted || sch.hasMsgSequence || sch.hasPartSequence {
		t.Fatalf("legacy schema flags = %+v; want all false", *sch)
	}
}

// writeLegacyDB 建一个"旧版结构"的库：session 没有 directory / task_type /
// time_deleted，message 与 part 没有 sequence。供降级路径的测试使用。
func writeLegacyDB(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE session (id text primary key, time_created integer not null, time_updated integer not null)`,
		`CREATE TABLE message (id text primary key, session_id text not null, time_created integer not null, data text not null)`,
		`CREATE TABLE part (id text primary key, message_id text not null, session_id text not null, time_created integer not null, data text not null)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -count=1`
Expected: 构建失败，`undefined: openRO`。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/open.go`：

```go
// Package zcode 从 ZCode 的本地会话库（~/.zcode/cli/db/db.sqlite）发现会话并
// 转换为 UnifiedTranscript。库以只读方式打开——lumen 绝不写 ZCode 的数据。
// 设计文档：docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md
package zcode

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// ErrSchema 表示库结构不符合预期（通常是 ZCode 升级后表或列缺失）。
// Missing 按字典序列出缺失的列（"<表>.<列>"）与表（"table <名>"）。
type ErrSchema struct{ Missing []string }

func (e *ErrSchema) Error() string {
	return "zcode: unsupported schema, missing " + strings.Join(e.Missing, ", ")
}

// DBPath 返回 ZCode 根目录对应的会话库路径。
func DBPath(zcodeRoot string) string {
	return filepath.Join(zcodeRoot, "cli", "db", "db.sqlite")
}

// dsnFor 构造只读 DSN。路径逐段做 URL 转义以容忍空格、中文、# 等字符；
// mode=ro 让 SQLite 拒绝一切写入，query_only(1) 是第二道闸。
func dsnFor(dbPath string) string {
	vol := filepath.VolumeName(dbPath)
	parts := strings.Split(filepath.ToSlash(dbPath[len(vol):]), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "file:" + vol + strings.Join(parts, "/") + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
}

// openRO 只读打开库并验证可连。单连接：每次操作自成一个快照，也避免
// 在 ZCode 的 WAL 上多开读标记。
func openRO(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsnFor(dbPath))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", dbPath, err)
	}
	return db, nil
}

// openChecked 打开库并做结构自检。库文件不存在时返回 (nil, nil, nil)——
// 调用方据此把 zcode 来源视为空（同 codex/claude 目录缺失的语义）。
func openChecked(dbPath string) (*sql.DB, *schema, error) {
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	db, err := openRO(dbPath)
	if err != nil {
		return nil, nil, err
	}
	sch, err := loadSchema(db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return db, sch, nil
}

// schema 是结构自检的结果。必需列缺失即不可用；可选列的存在性决定 SQL 写法。
type schema struct {
	hasDirectory    bool // session.directory
	hasTaskType     bool // session.task_type
	hasTimeDeleted  bool // session.time_deleted
	hasMsgSequence  bool // message.sequence
	hasPartSequence bool // part.sequence
}

// requiredColumns 列出三张表里本包依赖的列；表本身不存在时记作 "table <名>"。
var requiredColumns = map[string][]string{
	"session": {"id", "time_updated", "time_created"},
	"message": {"id", "session_id", "time_created", "data"},
	"part":    {"message_id", "session_id", "time_created", "data"},
}

// optionalColumns 是可选列：缺失时降级而不是报错（见 discover / convert 里的分支）。
var optionalColumns = []struct {
	table, column string
	set           func(s *schema)
}{
	{"session", "directory", func(s *schema) { s.hasDirectory = true }},
	{"session", "task_type", func(s *schema) { s.hasTaskType = true }},
	{"session", "time_deleted", func(s *schema) { s.hasTimeDeleted = true }},
	{"message", "sequence", func(s *schema) { s.hasMsgSequence = true }},
	{"part", "sequence", func(s *schema) { s.hasPartSequence = true }},
}

// loadSchema 读取三张表的列集合，校验必需项并记录可选列。
func loadSchema(db *sql.DB) (*schema, error) {
	cols := make(map[string]map[string]bool, len(requiredColumns))
	for table := range requiredColumns {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for rows.Next() {
			var cid, notNull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				return nil, err
			}
			set[strings.ToLower(name)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		cols[table] = set
	}

	var missing []string
	for table, want := range requiredColumns {
		if len(cols[table]) == 0 {
			missing = append(missing, "table "+table)
			continue
		}
		for _, c := range want {
			if !cols[table][c] {
				missing = append(missing, table+"."+c)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, &ErrSchema{Missing: missing}
	}

	sch := &schema{}
	for _, oc := range optionalColumns {
		if cols[oc.table][oc.column] {
			oc.set(sch)
		}
	}
	return sch, nil
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok lumen/internal/transcript/zcode`。

如果 `TestOpenROHandlesSpacesAndUnicodeInPath` 失败并报 `unable to open database file`，说明 DSN 转义方式与驱动不兼容。**停下来把这个结果报告给用户**，不要自行改成不转义的写法——那会在家目录含空格的机器上静默采不到。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/open.go internal/transcript/zcode/open_test.go
git commit -m "feat(zcode): read-only open with schema self-check"
```

---

### Task 5: 发现

**Files:**
- Create: `internal/transcript/zcode/discover.go`
- Create: `internal/transcript/zcode/discover_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/discover_test.go`：

```go
package zcode

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

const ts = int64(1_795_600_000_000)

// 只采 interactive 与 fork；未删除；归档的仍采；子会话与已删除的不采。
// 指纹的两个值取自会话行：time_updated 与消息数。
func TestDiscoverFiltersSessions(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s-interactive", "interactive", `C:\work\a`, ts-5000, ts, false)
	zcodetest.InsertSession(t, dbPath, "s-fork", "fork", `C:\work\a`, ts-4000, ts-1000, false)
	zcodetest.InsertSession(t, dbPath, "s-archived", "interactive", `C:\work\b`, ts-6000, ts-2000, false)
	zcodetest.Exec(t, dbPath, `UPDATE session SET time_archived = ? WHERE id = ?`, ts-2500, "s-archived")
	zcodetest.InsertSession(t, dbPath, "s-subagent", "subagent_child", `C:\work\b`, ts-3000, ts-500, false)
	zcodetest.InsertSession(t, dbPath, "s-sidechat", "selection_side_chat", `C:\work\b`, ts-3000, ts-400, false)
	zcodetest.InsertSession(t, dbPath, "s-deleted", "interactive", `C:\work\b`, ts-3000, ts-300, true)

	zcodetest.InsertMessage(t, dbPath, "m1", "s-interactive", ts-5000, `{"role":"user"}`)
	zcodetest.InsertMessage(t, dbPath, "m2", "s-interactive", ts-4900, `{"role":"assistant"}`)
	zcodetest.InsertMessage(t, dbPath, "m3", "s-fork", ts-3900, `{"role":"user"}`)

	got, err := Discover(dbPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"s-interactive", "s-fork", "s-archived"}
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d sessions, want %d: %+v", len(got), len(wantIDs), got)
	}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("got[%d].ID = %q, want %q", i, got[i].ID, want)
		}
	}
	first := got[0]
	if first.Dir != `C:\work\a` || first.TimeUpdated != ts || first.MsgCount != 2 {
		t.Fatalf("first = %+v; want Dir=C:\\work\\a TimeUpdated=%d MsgCount=2", first, ts)
	}
}

func TestDiscoverLimit(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	for i, id := range []string{"s-old", "s-mid", "s-new"} {
		zcodetest.InsertSession(t, dbPath, id, "interactive", `C:\w`, ts, ts+int64(i)*1000, false)
	}
	got, err := Discover(dbPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "s-new" || got[1].ID != "s-mid" {
		t.Fatalf("limit 2 = %+v; want [s-new s-mid]", got)
	}
}

// 库文件不存在返回空且无错误（干净机器上没装 ZCode）。
func TestDiscoverMissingFileIsEmpty(t *testing.T) {
	got, err := Discover(filepath.Join(t.TempDir(), "nope.sqlite"), 10)
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
}

// ZCode 运行时数据先进 WAL、尚未合并进主库文件：只读连接必须看得到 WAL 里的内容，
// 否则正在使用的 ZCode 的最新会话会采不到。
func TestDiscoverSeesUncheckpointedWAL(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	writer, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint=0")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`INSERT INTO session (id, directory, time_created, time_updated) VALUES ('s-live','C:\w',1,2)`); err != nil {
		t.Fatal(err)
	}
	// 确认这行数据确实只存在于 WAL 里（写入连接保持打开、自动 checkpoint 关闭）
	if info, err := os.Stat(dbPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("wal file: err=%v size=%v; want a non-empty WAL", err, info)
	}

	got, err := Discover(dbPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "s-live" {
		t.Fatalf("got %+v; want s-live read from the WAL", got)
	}
}

// 库在但结构不符：返回 *ErrSchema。
func TestDiscoverSchemaError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE something (x text)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	got, err := Discover(path, 10)
	var se *ErrSchema
	if got != nil || !errors.As(err, &se) {
		t.Fatalf("got %+v, %v; want nil, *ErrSchema", got, err)
	}
}

// 旧版结构没有 task_type / time_deleted / directory：不过滤照常发现，Dir 为空。
func TestDiscoverLegacySchema(t *testing.T) {
	path := writeLegacyDB(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO session (id, time_created, time_updated) VALUES ('s-old', 10, 20)`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m1', 's-old', 11, '{"role":"user"}')`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m2', 's-old', 12, '{"role":"user"}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	got, err := Discover(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "s-old" || got[0].Dir != "" || got[0].MsgCount != 2 {
		t.Fatalf("legacy: %+v, %v; want one session with Dir=\"\" MsgCount=2", got, err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -run TestDiscover -count=1`
Expected: 构建失败，`undefined: Discover`。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/discover.go`：

```go
package zcode

import (
	"database/sql"
	"strings"
)

// Session 是发现到的一个可采集会话。
type Session struct {
	ID          string
	Dir         string // session.directory（工作目录）；旧版库无此列时为空
	TimeUpdated int64  // 毫秒；watcher 用它作指纹的主信号
	MsgCount    int
}

// Discover 按更新时间倒序返回可采集的会话：interactive 与 fork，且未被删除
// （归档的仍算——它还是真实会话，只是不在主列表）。limit <= 0 表示不限。
// 库文件不存在返回 (nil, nil)；打不开或结构不符返回错误。
func Discover(dbPath string, limit int) ([]Session, error) {
	db, sch, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()

	dirCol := "''"
	if sch.hasDirectory {
		dirCol = "s.directory"
	}
	var conds []string
	if sch.hasTaskType {
		conds = append(conds, "s.task_type IN ('interactive', 'fork')")
	}
	if sch.hasTimeDeleted {
		conds = append(conds, "s.time_deleted IS NULL")
	}
	q := `SELECT s.id, ` + dirCol + `, s.time_updated,
		(SELECT count(*) FROM message m WHERE m.session_id = s.id)
		FROM session s`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY s.time_updated DESC, s.id"
	var args []any
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		var dir sql.NullString
		if err := rows.Scan(&s.ID, &dir, &s.TimeUpdated, &s.MsgCount); err != nil {
			return nil, err
		}
		s.Dir = dir.String
		out = append(out, s)
	}
	return out, rows.Err()
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/discover.go internal/transcript/zcode/discover_test.go
git commit -m "feat(zcode): discover interactive and fork sessions"
```

---

### Task 6: 图片引用解析

ZCode 的图片有两处存放位置，都是 `zcode-artifact://<会话id>/<名>` 引用，字节以 data-URL 文本存在 `cli/artifacts/<会话id>/<前缀>-<名>.<扩展名>`。`StoreImage` 只信调用方给的类型、不校验字节，而这里的字节来自本地文件，所以解析器必须自己校验文件头。

**Files:**
- Create: `internal/transcript/zcode/artifacts.go`
- Create: `internal/transcript/zcode/artifacts_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/artifacts_test.go`：

```go
package zcode

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// 两种引用形态都能取到字节：artifact URI（data-URL 文本）与根目录内的绝对路径（原始字节）。
// 同一字节被引用两次只存一份 blob。
func TestImageLoaderResolvesArtifactAndRawFile(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	img := zcodetest.PNG()
	want := shaOf(img)
	// URI 里的会话 id 不是当前会话：fork 会话引用父会话的图片
	zcodetest.WriteArtifact(t, root, "s-parent", "call_01c41e71", "tool-result-9f", zcodetest.DataURL("image/png", img))
	rawPath := filepath.Join(root, "tmp", "paste.png")
	if err := os.MkdirAll(filepath.Dir(rawPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawPath, img, 0o644); err != nil {
		t.Fatal(err)
	}

	l := newImageLoader(root)
	for _, u := range []string{"zcode-artifact://s-parent/tool-result-9f", rawPath} {
		refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: u})
		if len(refs) != 1 || refs[0].Sha256 != want || refs[0].MediaType != "image/png" {
			t.Fatalf("store(%q) = %+v", u, refs)
		}
	}
	if len(l.blobs) != 1 {
		t.Fatalf("blobs = %d, want 1 (same bytes referenced twice)", len(l.blobs))
	}
	if _, ok := l.blobs[want]; !ok {
		t.Fatalf("blob key mismatch; want %s", want)
	}
}

// 落盘名的前缀不可预知：按后缀匹配，多命中取字典序最小；非法 token（含路径穿越）被拒。
func TestArtifactPathMatching(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	zcodetest.WriteArtifact(t, root, "s1", "b-prefix", "x", "data:")
	zcodetest.WriteArtifact(t, root, "s1", "a-prefix", "x", "data:")

	l := newImageLoader(root)
	p, ok := l.artifactPath("s1/x")
	if !ok || filepath.Base(p) != "a-prefix-x.txt" {
		t.Fatalf("artifactPath = %q, %v; want a-prefix-x.txt", p, ok)
	}
	for _, bad := range []string{"../s1/x", "s1/..", "s1", "s1/", "s 1/x", ""} {
		if _, ok := l.artifactPath(bad); ok {
			t.Errorf("artifactPath(%q) accepted", bad)
		}
	}
	if _, ok := l.artifactPath("s1/no-such-name"); ok {
		t.Error("missing artifact accepted")
	}
}

// 取不到、类型不符、越界的图片只跳过并计数，不产生 blob。
func TestImageLoaderRejectsBadImages(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	// 声明 png，内容不是图片
	zcodetest.WriteArtifact(t, root, "s1", "p", "not-image", zcodetest.DataURL("image/png", []byte("hello")))
	// data URL 自己声明 bmp（白名单外），内容其实是 PNG → 与文件头不符
	zcodetest.WriteArtifact(t, root, "s1", "p", "bmp", zcodetest.DataURL("image/bmp", zcodetest.PNG()))
	// 超过读取上限的文件
	bigPath := filepath.Join(root, "tmp", "big.png")
	if err := os.MkdirAll(filepath.Dir(bigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigPath, make([]byte, maxArtifactFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	// ZCode 根目录之外的绝对路径
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, zcodetest.PNG(), 0o644); err != nil {
		t.Fatal(err)
	}

	l := newImageLoader(root)
	cases := map[string]string{
		"missing":    "zcode-artifact://s1/missing",
		"not image":  "zcode-artifact://s1/not-image",
		"wrong type": "zcode-artifact://s1/bmp",
		"too large":  bigPath,
		"outside":    outside,
		"relative":   "relative/path.png",
	}
	for name, u := range cases {
		if refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: u}); refs != nil {
			t.Errorf("%s: store(%q) = %+v, want nil", name, u, refs)
		}
	}
	if len(l.blobs) != 0 {
		t.Fatalf("blobs = %d, want 0", len(l.blobs))
	}
	// missing 与 too large 归"取不到"；其余四个归"被拒"
	if l.stats.missing != 2 || l.stats.rejected != 4 {
		t.Fatalf("stats = %+v; want missing=2 rejected=4", l.stats)
	}
}

// ZcodeDir 未配置时不采集图片，也不计失败。
func TestImageLoaderWithoutZcodeDir(t *testing.T) {
	l := newImageLoader("")
	if refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: "zcode-artifact://s1/x"}); refs != nil {
		t.Fatalf("refs = %+v, want nil", refs)
	}
	if l.stats != (imageStats{}) {
		t.Fatalf("stats = %+v, want zero", l.stats)
	}
}

func TestDecodeDataURL(t *testing.T) {
	mt, data, ok := decodeDataURL([]byte("data:image/jpeg;base64,/9j/AAQ="))
	if !ok || mt != "image/jpeg" || string(data) != "\xff\xd8\xff\x00\x04" {
		t.Fatalf("got %q %x %v", mt, data, ok)
	}
	// 文件末尾的换行不影响
	if _, data, ok := decodeDataURL([]byte("data:image/png;base64,iVBORw0K\r\n")); !ok || len(data) != 6 {
		t.Fatalf("trailing newline: %x %v", data, ok)
	}
	for _, bad := range []string{"data:image/png,rawbytes", "not a data url", "data:;base64,!!!"} {
		if _, _, ok := decodeDataURL([]byte(bad)); ok {
			t.Errorf("decodeDataURL(%q) accepted", bad)
		}
	}
}

func TestSniffImage(t *testing.T) {
	cases := map[string]string{
		"png":  "\x89PNG\r\n\x1a\n" + "00000000",
		"jpeg": "\xff\xd8\xff\xe0" + "00000000",
		"gif":  "GIF89a00000000",
		"webp": "RIFF0000WEBP0000",
	}
	for want, b := range cases {
		if got := sniffImage([]byte(b)); got != "image/"+want {
			t.Errorf("sniffImage(%s) = %q", want, got)
		}
	}
	for _, b := range []string{"", "hello world", "RIFF0000XXXX"} {
		if got := sniffImage([]byte(b)); got != "" {
			t.Errorf("sniffImage(%q) = %q, want empty", b, got)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -run 'TestImageLoader|TestArtifactPath|TestDecodeDataURL|TestSniffImage' -count=1`
Expected: 构建失败，`undefined: newImageLoader`。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/artifacts.go`：

```go
package zcode

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"lumen/internal/transcript"
)

const (
	// maxArtifactFileBytes 是 artifact 文件的读取上限：10MB 图片的 base64 约 13.3MB，
	// 留余量到 15MB；超过直接跳过，不把大文件读进内存。
	maxArtifactFileBytes = 15 << 20
	artifactScheme       = "zcode-artifact://"
)

// reArtifactToken 约束 URI 里的会话 id 与 artifact 名：只允许字母数字下划线连字符，
// 从源头排除路径分隔符与 ".."。
var reArtifactToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// zcFile 是图片引用：part 表的 file 行，或 tool.state.attachments 数组的元素。
type zcFile struct {
	Type     string `json:"type"`
	Mime     string `json:"mime"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
}

// imageStats 统计没能入库的图片：missing 是取不到（文件不存在、过大），
// rejected 是取到了但不合规（类型不符、越界路径、不支持的引用形态）。
type imageStats struct{ missing, rejected int }

// imageLoader 解析 ZCode 的图片引用并写入 blobs（内容寻址，同内容只存一份）。
type imageLoader struct {
	zcodeDir string
	blobs    map[string][]byte
	stats    imageStats
}

func newImageLoader(zcodeDir string) *imageLoader {
	return &imageLoader{zcodeDir: zcodeDir, blobs: map[string][]byte{}}
}

func isImageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}

// store 解析一个图片引用。成功返回单元素切片；任何失败返回 nil 并计数——
// 图片问题绝不影响会话本身的上传。
func (l *imageLoader) store(f zcFile) []transcript.ImageRef {
	if l.zcodeDir == "" {
		return nil // 未配置 ZCode 根目录：不采集图片
	}
	raw, ok := l.read(f.URL)
	if !ok {
		return nil
	}
	mediaType, data := f.Mime, raw
	if bytes.HasPrefix(raw, []byte("data:")) {
		declared, decoded, ok := decodeDataURL(raw)
		if !ok {
			l.stats.rejected++
			return nil
		}
		if declared != "" {
			mediaType = declared // data URL 自己声明的类型优先
		}
		data = decoded
	}
	// 必须校验文件头：StoreImage 只信 mediaType，而字节来自本地文件。
	if sniffImage(data) != strings.ToLower(strings.TrimSpace(mediaType)) {
		l.stats.rejected++
		return nil
	}
	ref, ok := transcript.StoreImage(l.blobs, data, mediaType)
	if !ok {
		l.stats.rejected++
		return nil
	}
	return []transcript.ImageRef{ref}
}

// read 按 url 取回文件内容：zcode-artifact://<会话>/<名> 或 ZCode 根目录内的绝对路径。
func (l *imageLoader) read(rawURL string) ([]byte, bool) {
	var path string
	switch {
	case strings.HasPrefix(rawURL, artifactScheme):
		p, ok := l.artifactPath(strings.TrimPrefix(rawURL, artifactScheme))
		if !ok {
			l.stats.missing++
			return nil, false
		}
		path = p
	case filepath.IsAbs(rawURL):
		// 旧版粘贴附件：只读 ZCode 根目录之内的文件
		if !underDir(l.zcodeDir, rawURL) {
			l.stats.rejected++
			return nil, false
		}
		path = rawURL
	default:
		l.stats.rejected++
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxArtifactFileBytes {
		l.stats.missing++
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		l.stats.missing++
		return nil, false
	}
	return data, true
}

// artifactPath 把 zcode-artifact:// 后的部分映射到磁盘。落盘名是
// <前缀>-<名>.<扩展名>，前缀不可预知，按后缀匹配；会话 id 取 URI 里的
// （fork 会话会引用父会话 id 下的图片，与当前会话不同）。
func (l *imageLoader) artifactPath(rest string) (string, bool) {
	sess, name, ok := strings.Cut(rest, "/")
	if !ok || !reArtifactToken.MatchString(sess) || !reArtifactToken.MatchString(name) {
		return "", false
	}
	matches, err := filepath.Glob(filepath.Join(l.zcodeDir, "cli", "artifacts", sess, "*-"+name+".*"))
	if err != nil || len(matches) == 0 {
		return "", false
	}
	return matches[0], true // Glob 结果已按字典序排序：多命中取最小
}

// underDir 报告 path 是否位于 root 之内（防越界读取）。
func underDir(root, path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// decodeDataURL 解析 "data:<类型>;base64,<数据>"。非 base64 或解码失败返回 ok=false。
func decodeDataURL(s []byte) (mediaType string, data []byte, ok bool) {
	if !bytes.HasPrefix(s, []byte("data:")) {
		return "", nil, false
	}
	comma := bytes.IndexByte(s, ',')
	if comma < 0 {
		return "", nil, false
	}
	params := strings.Split(string(s[len("data:"):comma]), ";")
	base64Encoded := false
	for _, p := range params[1:] {
		if strings.EqualFold(p, "base64") {
			base64Encoded = true
		}
	}
	if !base64Encoded {
		return "", nil, false
	}
	payload := strings.TrimSpace(string(s[comma+1:]))
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
	}
	if err != nil {
		return "", nil, false
	}
	return params[0], decoded, true
}

// sniffImage 按文件头识别图片类型；不认识返回空串。
func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/artifacts.go internal/transcript/zcode/artifacts_test.go
git commit -m "feat(zcode): resolve artifact and file image references with magic-byte check"
```

---

### Task 7: 转换（消息映射）

**Files:**
- Create: `internal/transcript/zcode/convert.go`
- Create: `internal/transcript/zcode/convert_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/convert_test.go`：

```go
package zcode

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode/zcodetest"
)

// seedRichSession 造一个覆盖各种消息形态的会话 s1，返回 (zcodeRoot, dbPath)。
// 每种形态对应设计文档 §6.3 的一条规则。
func seedRichSession(t *testing.T) (string, string) {
	t.Helper()
	root, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts+9000, false)

	add := func(id, role string, offset int64, extra string, parts ...string) {
		zcodetest.InsertMessage(t, dbPath, id, "s1", ts+offset,
			`{"role":"`+role+`","time":{"created":`+strconv.FormatInt(ts+offset, 10)+`}`+extra+`}`)
		for i, p := range parts {
			zcodetest.InsertPart(t, dbPath, fmt.Sprintf("%s-p%d", id, i+1), id, "s1", ts+offset, p)
		}
	}

	// 真实提问：正文保留，宿主注入的合成文本丢弃
	add("m1", "user", 100, `,"semantics":{"origin":"real_user","kind":"user_prompt","transcriptVisibility":"visible"}`,
		`{"type":"text","text":"你好"}`,
		`{"type":"text","text":"The user hasn't heard from you in a while.","synthetic":true}`)
	// 新版 assistant：步进事件丢弃；思考 / 文本 / 工具按顺序产出
	add("m2", "assistant", 200, `,"modelID":"GLM-5.3","providerID":"p","tokens":{"total":115733,"input":113820,"output":1913,"reasoning":0,"cache":{"read":112384,"write":0}}`,
		`{"type":"step-start"}`,
		`{"type":"reasoning","text":"想一想"}`,
		`{"type":"text","text":"好的"}`,
		`{"type":"tool","callID":"c1","tool":"Bash","state":{"status":"completed","input":{"command":"ls"},"output":"a.txt"}}`,
		`{"type":"step-finish","tokens":{"total":115733}}`)
	// 错误态的 Edit：带 Error；没有输出，输入保持原样
	add("m3", "assistant", 300, `,"modelID":"GLM-5.3","tokens":{"total":0,"input":0,"output":0,"cache":{"read":0}}`,
		`{"type":"tool","tool":"Edit","state":{"status":"error","input":{"file_path":"a.go","old_string":"x","new_string":"y"},"error":"File has not been read yet."}}`)
	// 隐藏的系统提醒：内容全部丢弃
	add("m4", "user", 400, `,"semantics":{"origin":"agent_runtime","kind":"system_reminder","transcriptVisibility":"hidden"}`,
		`{"type":"text","text":"<system-reminder>hidden</system-reminder>"}`)
	// 旧版消息：没有 semantics，模型名是小写 d 的 modelId
	add("m5", "user", 500, "", `{"type":"text","text":"旧版提问"}`)
	add("m6", "assistant", 600, `,"modelId":"GLM-5.2","tokens":{"total":100,"input":100,"output":10,"reasoning":0,"cache":{"read":80,"write":0}}`,
		`{"type":"text","text":"旧版回答"}`)
	// 同一次压缩挂在一条可见的 timeline 消息和一条隐藏的 compact_summary 上：只出一个标记
	add("m7", "assistant", 700, `,"semantics":{"origin":"system","kind":"timeline_event","transcriptVisibility":"visible"}`,
		`{"type":"compaction","operationId":"op1","compactReason":"auto"}`,
		`{"type":"timeline","timelineType":"model_change"}`)
	add("m8", "user", 710, `,"semantics":{"origin":"agent_runtime","kind":"compact_summary","transcriptVisibility":"hidden"}`,
		`{"type":"compaction","operationId":"op1","compactReason":"auto"}`,
		`{"type":"text","text":"summary that must not appear"}`)
	// 未知 part 类型与坏 JSON 跳过；成功的 Edit 被改写为 diff 形态
	add("m9", "assistant", 800, `,"modelID":"GLM-5.3"`,
		`{"type":"brand-new","x":1}`,
		`{not json`,
		`{"type":"text","text":"结束"}`,
		`{"type":"tool","tool":"Edit","state":{"status":"completed","input":{"file_path":"b.go","old_string":"x","new_string":"y"},"output":"ok"}}`)
	// 坏 JSON 的消息行与未知 role：跳过
	zcodetest.InsertMessage(t, dbPath, "bad-json", "s1", ts+850, `{not json`)
	zcodetest.InsertMessage(t, dbPath, "bad-role", "s1", ts+860, `{"role":"system"}`)
	return root, dbPath
}

func TestConvertMapsMessages(t *testing.T) {
	_, dbPath := seedRichSession(t)

	res, err := Convert(dbPath, "s1", Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := res.Transcript.Messages
	wantTypes := []transcript.MessageType{
		transcript.MsgUser, transcript.MsgThinking, transcript.MsgAgent,
		transcript.MsgToolCall, transcript.MsgToolCall,
		transcript.MsgUser, transcript.MsgAgent,
		transcript.MsgCompactionSummary, transcript.MsgAgent, transcript.MsgToolCall,
	}
	if len(got) != len(wantTypes) {
		for i, m := range got {
			t.Logf("got[%d] = %s %q", i, m.Type, m.Text)
		}
		t.Fatalf("got %d messages, want %d", len(got), len(wantTypes))
	}
	for i, want := range wantTypes {
		if got[i].Type != want {
			t.Fatalf("got[%d].Type = %s, want %s", i, got[i].Type, want)
		}
	}

	if got[0].Text != "你好" {
		t.Errorf("user text = %q; synthetic text must be dropped", got[0].Text)
	}
	if got[1].Text != "想一想" || got[2].Text != "好的" || got[5].Text != "旧版提问" || got[6].Text != "旧版回答" || got[8].Text != "结束" {
		t.Errorf("texts = %q %q %q %q %q", got[1].Text, got[2].Text, got[5].Text, got[6].Text, got[8].Text)
	}
	// Bash：输入原样、输出是 JSON 字符串
	if *got[3].ToolName != "Bash" || string(got[3].Input) != `{"command":"ls"}` || string(got[3].Output) != `"a.txt"` {
		t.Errorf("bash call = %s / %s / %s", *got[3].ToolName, got[3].Input, got[3].Output)
	}
	// 错误态的 Edit：Error 写入，输入未被改写
	if got[4].Error == nil || *got[4].Error != "File has not been read yet." || !strings.Contains(string(got[4].Input), `"old_string":"x"`) {
		t.Errorf("failed edit = %+v", got[4])
	}
	// 成功的 Edit：输入改写为 diff 形态（前端 DiffView 只认这个）
	if string(got[9].Input) != `{"file_path":"b.go","diff":"-x\n+y\n"}` {
		t.Errorf("edit input = %s", got[9].Input)
	}
	if got[7].Text != "上下文已压缩（auto）" {
		t.Errorf("compaction text = %q", got[7].Text)
	}
	// 隐藏的 compact_summary 的正文绝不能出现
	for i, m := range got {
		if strings.Contains(m.Text, "must not appear") || strings.Contains(m.Text, "system-reminder") {
			t.Errorf("got[%d] leaked hidden content: %q", i, m.Text)
		}
	}
	// 消息时间取 data.time.created
	if got[0].Timestamp == nil || got[0].Timestamp.UnixMilli() != ts+100 {
		t.Errorf("timestamp = %v", got[0].Timestamp)
	}
	// 模型名两套键都要认
	if got[2].Model == nil || *got[2].Model != "GLM-5.3" || got[6].Model == nil || *got[6].Model != "GLM-5.2" {
		t.Errorf("models = %v / %v", got[2].Model, got[6].Model)
	}

	tr := res.Transcript
	if tr.ID != "s1" || tr.Source != transcript.SourceZcode || tr.V != 1 {
		t.Errorf("header = id:%s source:%s v:%d", tr.ID, tr.Source, tr.V)
	}
	if tr.Cwd == nil || *tr.Cwd != `C:\work\repo` {
		t.Errorf("cwd = %v", tr.Cwd)
	}
	if tr.MessageCount != 10 || tr.ToolCount != 3 || tr.UserMsgCount != 2 {
		t.Errorf("counts = %d / %d / %d; want 10 / 3 / 2", tr.MessageCount, tr.ToolCount, tr.UserMsgCount)
	}
}

// 跳过项非零时打一条汇总日志（便于发现 ZCode 新版本带来的未知形态）。
func TestConvertLogsSkipSummary(t *testing.T) {
	_, dbPath := seedRichSession(t)
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }

	if _, err := Convert(dbPath, "s1", Options{Logf: logf}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	for _, want := range []string{"zcode s1", "2 bad json rows", "1 unknown roles", "1 unknown part types"} {
		if !strings.Contains(joined, want) {
			t.Errorf("log missing %q:\n%s", want, joined)
		}
	}
}

// 图片有两个入口（part 表的 file 行、tool.state.attachments），共用一套解析；
// 同一字节只存一份 blob。
func TestConvertResolvesImagesFromBothEntrances(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	img := zcodetest.PNG()
	want := shaOf(img)
	dataURL := zcodetest.DataURL("image/png", img)
	// 入口 A 的 artifact 在当前会话 s1 下；入口 B 的在父会话 s-parent 下
	zcodetest.WriteArtifact(t, root, "s1", "prompt-attachment-1-95d0f3f5", "att-1", dataURL)
	zcodetest.WriteArtifact(t, root, "s-parent", "call_01c41e71", "tool-result-9f", dataURL)

	zcodetest.InsertSession(t, dbPath, "s1", "fork", `C:\work\repo`, ts+10000, ts+20000, false)
	zcodetest.InsertMessage(t, dbPath, "m-user", "s1", ts+15000, `{"role":"user"}`)
	zcodetest.InsertPart(t, dbPath, "p-text", "m-user", "s1", ts+15000, `{"type":"text","text":"看这张图"}`)
	zcodetest.InsertPart(t, dbPath, "p-att", "m-user", "s1", ts+15000,
		`{"type":"file","mime":"image/png","filename":"a.png","url":"zcode-artifact://s1/att-1"}`)
	zcodetest.InsertPart(t, dbPath, "p-note", "m-user", "s1", ts+15000,
		`{"type":"file","mime":"text/plain","filename":"notes.txt","url":"C:\\Users\\nobody\\notes.txt"}`)
	zcodetest.InsertMessage(t, dbPath, "m-tool", "s1", ts+16000, `{"role":"assistant","modelID":"GLM-5.3"}`)
	zcodetest.InsertPart(t, dbPath, "p-tool", "m-tool", "s1", ts+16000,
		`{"type":"tool","tool":"Read","state":{"status":"completed","input":{"file_path":"shot.png"},"output":"[image]","attachments":[{"type":"file","mime":"image/png","filename":"Read image","url":"zcode-artifact://s-parent/tool-result-9f"}]}}`)

	res, err := Convert(dbPath, "s1", Options{ZcodeDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Blobs) != 1 {
		t.Fatalf("blobs = %d, want 1", len(res.Blobs))
	}
	if _, ok := res.Blobs[want]; !ok {
		t.Fatalf("blob sha mismatch; want %s", want)
	}
	got := res.Transcript.Messages
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2 (user + tool call)", len(got))
	}
	wantRef := []transcript.ImageRef{{Sha256: want, MediaType: "image/png"}}
	if len(got[0].Images) != 1 || got[0].Images[0] != wantRef[0] {
		t.Errorf("user images = %+v", got[0].Images)
	}
	if len(got[1].Images) != 1 || got[1].Images[0] != wantRef[0] {
		t.Errorf("tool images = %+v", got[1].Images)
	}
	// 文本附件只留一行引用，不读内容
	if !strings.Contains(got[0].Text, "看这张图") || !strings.Contains(got[0].Text, "附件：notes.txt（内容未采集）") {
		t.Errorf("user text = %q", got[0].Text)
	}
}

func TestConvertNoRecords(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s-empty", "interactive", `C:\w`, ts, ts, false)
	// 只有一条隐藏消息的会话同样算"无可映射内容"
	zcodetest.InsertSession(t, dbPath, "s-hidden", "interactive", `C:\w`, ts, ts, false)
	zcodetest.InsertMessage(t, dbPath, "h1", "s-hidden", ts, `{"role":"user","semantics":{"transcriptVisibility":"hidden"}}`)

	for _, id := range []string{"s-empty", "s-hidden"} {
		if _, err := Convert(dbPath, id, Options{}); !errors.Is(err, ErrNoRecords) {
			t.Errorf("Convert(%s) err = %v, want ErrNoRecords", id, err)
		}
	}
}

func TestConvertSessionNotFound(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	if _, err := Convert(dbPath, "no-such-session", Options{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestConvertMissingDBIsNotFound(t *testing.T) {
	if _, err := Convert(filepath.Join(t.TempDir(), "nope.sqlite"), "s1", Options{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestConvertSchemaError(t *testing.T) {
	// 有 session 与 message、没有 part 表的库
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.Exec(t, dbPath, `DROP TABLE part`)
	_, err := Convert(dbPath, "s1", Options{})
	var se *ErrSchema
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *ErrSchema", err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -run TestConvert -count=1`
Expected: 构建失败，`undefined: Convert`。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/convert.go`：

```go
package zcode

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lumen/internal/transcript"
)

// Options 是调用方对转换的可选覆盖。
type Options struct {
	// ZcodeDir 是 ZCode 根目录（~/.zcode），只用于解析图片（cli/artifacts/）。
	// 为空时不采集图片。
	ZcodeDir string
	// Logf 输出跳过项汇总；nil 表示不输出。
	Logf func(format string, args ...any)
}

var (
	// ErrNoRecords 表示会话还没有可映射的内容（如刚创建的空会话）。
	ErrNoRecords = errors.New("zcode: no mappable records")
	// ErrNotFound 表示会话不存在，或库文件本身不存在。
	ErrNotFound = errors.New("zcode: session not found")
)

// Convert 把一个 ZCode 会话转换为 UnifiedTranscript（含图片 blob）。
// 映射规则见设计文档 §6.3：消息级只排除明确标记为隐藏的，其余按 role 映射。
func Convert(dbPath, sessionID string, opts Options) (*transcript.ConversionResult, error) {
	db, sch, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, ErrNotFound
	}
	defer db.Close()

	dirCol := "''"
	if sch.hasDirectory {
		dirCol = "directory"
	}
	var created int64
	var dir sql.NullString
	err = db.QueryRow(`SELECT time_created, `+dirCol+` FROM session WHERE id = ?`, sessionID).Scan(&created, &dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	msgs, err := loadMessages(db, sch, sessionID)
	if err != nil {
		return nil, err
	}
	parts, err := loadParts(db, sch, sessionID)
	if err != nil {
		return nil, err
	}

	c := &converter{
		created:     created,
		images:      newImageLoader(opts.ZcodeDir),
		seenCompact: map[string]bool{},
	}
	messages := c.build(msgs, parts)
	if len(messages) == 0 {
		return nil, ErrNoRecords
	}
	c.skipped.images = c.images.stats
	c.skipped.logf(opts.Logf, sessionID)

	tr := &transcript.UnifiedTranscript{
		V:            1,
		ID:           sessionID,
		Source:       transcript.SourceZcode,
		Timestamp:    time.UnixMilli(created).UTC(),
		Git:          &transcript.GitContext{},
		MessageCount: len(messages),
		Messages:     messages,
	}
	for i := range messages {
		switch messages[i].Type {
		case transcript.MsgToolCall:
			tr.ToolCount++
		case transcript.MsgUser:
			tr.UserMsgCount++
		}
	}
	if dir.Valid && dir.String != "" {
		formatted := transcript.FormatCwdWithTilde(dir.String)
		tr.Cwd = &formatted
	}
	return &transcript.ConversionResult{Transcript: tr, Blobs: c.images.blobs}, nil
}

// ---------------------------------------------------------------------------
// 加载

// msgRow 与 partRow 是库行的最小投影。
type msgRow struct {
	id      string
	created int64
	data    []byte
}

type partRow struct {
	messageID string
	data      []byte
}

// msgOrder / partOrder：有 sequence 列（当前结构）按它排，否则退到时间序。
// 真实库里 sequence 无 NULL、无重复，是 ZCode 自己的排序键。
func msgOrder(sch *schema) string {
	if sch.hasMsgSequence {
		return "sequence, time_created, id"
	}
	return "time_created, id"
}

func partOrder(sch *schema) string {
	if sch.hasPartSequence {
		return "sequence, time_created, id"
	}
	return "time_created, id"
}

func loadMessages(db *sql.DB, sch *schema, sessionID string) ([]msgRow, error) {
	rows, err := db.Query(`SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY `+msgOrder(sch), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var r msgRow
		if err := rows.Scan(&r.id, &r.created, &r.data); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// loadParts 按 message_id 归组返回 part 原文（组内按 ZCode 的顺序键排）。
func loadParts(db *sql.DB, sch *schema, sessionID string) (map[string][]json.RawMessage, error) {
	rows, err := db.Query(`SELECT message_id, data FROM part WHERE session_id = ? ORDER BY message_id, `+partOrder(sch), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]json.RawMessage{}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[id] = append(out[id], json.RawMessage(data))
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// JSON 投影

// zcMessage 是 message.data 的投影。键名有新旧两套，读的时候两个都要认：
// 只认新版的 modelID 会让 58% 的消息归不到模型。
type zcMessage struct {
	Role       string       `json:"role"`
	Time       *zcTime      `json:"time"`
	ModelNew   string       `json:"modelID"` // 新版键
	ModelOld   string       `json:"modelId"` // 旧版键（小写 d）
	Tokens     *zcTokens    `json:"tokens"`
	Semantics  *zcSemantics `json:"semantics"`
	Synthetic  bool         `json:"synthetic"`
	Metadata   *zcMetadata  `json:"metadata"`
	Visibility string       `json:"visibility"`
}

type zcTime struct {
	Created int64 `json:"created"`
}

// zcTokens 是 assistant 消息自带的用量。input 含 cache.read（与 Codex 的 OpenAI
// 口径相同）；全版本都有，而 model_usage 表是 ZCode 后来才加的。
type zcTokens struct {
	Total     int64   `json:"total"`
	Input     int64   `json:"input"`
	Output    int64   `json:"output"`
	Reasoning int64   `json:"reasoning"`
	Cache     zcCache `json:"cache"`
}

type zcCache struct {
	Read  int64 `json:"read"`
	Write int64 `json:"write"`
}

type zcSemantics struct {
	Kind                 string `json:"kind"`
	TranscriptVisibility string `json:"transcriptVisibility"`
}

type zcMetadata struct {
	Visibility string `json:"visibility"`
}

// modelName 取模型名：新版键优先，其次旧版键。
func (m *zcMessage) modelName() string {
	if m.ModelNew != "" {
		return m.ModelNew
	}
	return m.ModelOld
}

// hidden 报告消息的内容部分是否应整体丢弃。只认明确的隐藏标记——没有
// semantics 字段的旧版消息必须保留，它们是真实用户提问。
func (m *zcMessage) hidden() bool {
	if m.Semantics != nil && m.Semantics.TranscriptVisibility == "hidden" {
		return true
	}
	return m.Visibility == "model-only" ||
		(m.Metadata != nil && m.Metadata.Visibility == "model-only") ||
		m.Synthetic
}

// zcPart 是 part.data 的投影。
type zcPart struct {
	Type          string       `json:"type"`
	Text          string       `json:"text"`
	Synthetic     bool         `json:"synthetic"`
	Visibility    string       `json:"visibility"`
	Tool          string       `json:"tool"`
	State         *zcToolState `json:"state"`
	OperationID   string       `json:"operationId"`
	CompactReason string       `json:"compactReason"`
	// 以下三个是 part 表 file 行的顶层字段
	Mime     string `json:"mime"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
}

type zcToolState struct {
	Status      string          `json:"status"`
	Input       json.RawMessage `json:"input"`
	Output      json.RawMessage `json:"output"`
	Error       string          `json:"error"`
	Attachments []zcFile        `json:"attachments"`
}

// ---------------------------------------------------------------------------
// 映射

// converter 承载单次转换的状态。
type converter struct {
	created     int64 // 会话创建时间（毫秒）
	images      *imageLoader
	seenCompact map[string]bool
	skipped     skipStats
}

// skipStats 统计被跳过的项。只统计不中断：个别坏行不能让整个会话采不到。
type skipStats struct {
	badJSON     int
	badRole     int
	unknownPart int
	images      imageStats
}

// build 把消息与 part 行映射为统一消息。
func (c *converter) build(msgs []msgRow, parts map[string][]json.RawMessage) []transcript.Message {
	var out []transcript.Message
	for i := range msgs {
		var m zcMessage
		if err := json.Unmarshal(msgs[i].data, &m); err != nil {
			c.skipped.badJSON++
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			c.skipped.badRole++
			continue
		}
		ts := msgTimestamp(m.Time, msgs[i].created)
		hidden := m.hidden()
		last := -1 // 本条消息内最近产出的消息下标（assistant 图片的并入目标）
		var userTexts, userRefs []string
		var userImages []transcript.ImageRef

		for _, raw := range parts[msgs[i].id] {
			var p zcPart
			if err := json.Unmarshal(raw, &p); err != nil {
				c.skipped.badJSON++
				continue
			}
			if p.Type == "compaction" {
				c.compact(&out, p, ts) // 标记不受隐藏规则影响
				continue
			}
			if hidden {
				continue
			}
			switch p.Type {
			case "text":
				if p.Synthetic || p.Visibility == "model-only" || strings.TrimSpace(p.Text) == "" {
					continue
				}
				if m.Role == "user" {
					userTexts = append(userTexts, p.Text)
				} else {
					out = append(out, transcript.Message{
						Type: transcript.MsgAgent, Text: p.Text,
						Model: modelPtr(m.modelName()), Timestamp: ts,
					})
					last = len(out) - 1
				}
			case "reasoning":
				if m.Role != "assistant" || strings.TrimSpace(p.Text) == "" {
					continue
				}
				out = append(out, transcript.Message{
					Type: transcript.MsgThinking, Text: p.Text,
					Model: modelPtr(m.modelName()), Timestamp: ts,
				})
				last = len(out) - 1
			case "tool":
				if m.Role != "assistant" || p.State == nil {
					continue
				}
				out = append(out, c.toolCall(m, p, ts))
				last = len(out) - 1
			case "file":
				if !isImageMime(p.Mime) {
					if m.Role == "user" {
						// 文本附件只留引用，不读内容（可能含任意 token，密钥正则兜不住）
						userRefs = append(userRefs, "附件："+attachmentName(p)+"（内容未采集）")
					}
					continue
				}
				refs := c.images.store(zcFile{Type: "file", Mime: p.Mime, Filename: p.Filename, URL: p.URL})
				if len(refs) == 0 {
					continue
				}
				if m.Role == "user" {
					userImages = append(userImages, refs...)
				} else if last >= 0 {
					out[last].Images = append(out[last].Images, refs...)
				} else {
					out = append(out, transcript.Message{Type: transcript.MsgAgent, Images: refs, Timestamp: ts})
					last = len(out) - 1
				}
			case "step-start", "step-finish", "timeline":
				// 计量与步进事件：不映射为消息（用量另取，见 addUsage）
			default:
				c.skipped.unknownPart++
			}
		}

		if m.Role == "user" {
			if msg, ok := userMessage(userTexts, userRefs, userImages, ts); ok {
				out = append(out, msg)
			}
		}
	}
	return out
}

// toolCall 构造一条工具调用消息，并把工具结果里的图片并入。
func (c *converter) toolCall(m zcMessage, p zcPart, ts *time.Time) transcript.Message {
	tc := transcript.Message{
		Type:      transcript.MsgToolCall,
		ToolName:  &p.Tool,
		Input:     p.State.Input,
		Output:    toolOutput(p.State.Output),
		Model:     modelPtr(m.modelName()),
		Timestamp: ts,
	}
	if e := strings.TrimSpace(p.State.Error); e != "" {
		tc.Error = &e
	}
	for _, f := range p.State.Attachments {
		if f.Type == "file" && isImageMime(f.Mime) {
			tc.Images = append(tc.Images, c.images.store(f)...)
		}
	}
	// Edit 的 old_string/new_string 改写为前端 DiffView 认的 diff 形态（同 claudecode）。
	transcript.NormalizeEditInput(&tc)
	return tc
}

// toolOutput 归一化 state.output：实测恒为字符串，原样保留；防御性兼容对象/数组。
// 缺失或 JSON null 时返回 nil。
func toolOutput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// compact 产出上下文压缩标记。同一 operationId 只产出一次：同一次压缩常同时
// 挂在一条隐藏的 compact_summary 与一条可见的 timeline 消息上。
func (c *converter) compact(out *[]transcript.Message, p zcPart, ts *time.Time) {
	if p.OperationID != "" {
		if c.seenCompact[p.OperationID] {
			return
		}
		c.seenCompact[p.OperationID] = true
	}
	text := "上下文已压缩"
	if p.CompactReason != "" {
		text += "（" + p.CompactReason + "）"
	}
	*out = append(*out, transcript.Message{
		Type: transcript.MsgCompactionSummary, Text: text, Timestamp: ts,
	})
}

// userMessage 把一条 user 消息的文本、附件引用与图片合成一条消息；三者皆无则不产出。
func userMessage(texts, refs []string, images []transcript.ImageRef, ts *time.Time) (transcript.Message, bool) {
	text := strings.Join(texts, "\n\n")
	if len(refs) > 0 {
		if text != "" {
			text += "\n\n"
		}
		text += strings.Join(refs, "\n")
	}
	if text == "" && len(images) == 0 {
		return transcript.Message{}, false
	}
	return transcript.Message{Type: transcript.MsgUser, Text: text, Images: images, Timestamp: ts}, true
}

// attachmentName 取附件显示名：有 filename 用它，否则用 URL。
func attachmentName(p zcPart) string {
	if p.Filename != "" {
		return p.Filename
	}
	return p.URL
}

// msgTimestamp 取消息时间：优先 data.time.created，缺失或非正时用行的 time_created。
func msgTimestamp(t *zcTime, rowCreated int64) *time.Time {
	ms := rowCreated
	if t != nil && t.Created > 0 {
		ms = t.Created
	}
	at := time.UnixMilli(ms).UTC()
	return &at
}

func modelPtr(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

// logf 在有跳过项时输出一条汇总。
func (s skipStats) logf(logf func(string, ...any), sessionID string) {
	if logf == nil {
		return
	}
	var items []string
	if s.badJSON > 0 {
		items = append(items, fmt.Sprintf("%d bad json rows", s.badJSON))
	}
	if s.badRole > 0 {
		items = append(items, fmt.Sprintf("%d unknown roles", s.badRole))
	}
	if s.unknownPart > 0 {
		items = append(items, fmt.Sprintf("%d unknown part types", s.unknownPart))
	}
	if s.images.missing > 0 {
		items = append(items, fmt.Sprintf("%d missing images", s.images.missing))
	}
	if s.images.rejected > 0 {
		items = append(items, fmt.Sprintf("%d rejected images", s.images.rejected))
	}
	if len(items) == 0 {
		return
	}
	logf("zcode %s: skipped %s", sessionID, strings.Join(items, ", "))
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/convert.go internal/transcript/zcode/convert_test.go
git commit -m "feat(zcode): convert sessions to unified transcripts"
```

---

### Task 8: 用量与 transcript 头

用量取 assistant 消息自带的 `tokens`。fork 会话从父会话复制来的消息也带 tokens，父会话已经计过一次，所以只计创建时间不早于 fork 会话创建时间的消息。`input` 含 cache read，映射方式与 Codex 一致。

**Files:**
- Modify: `internal/transcript/zcode/convert.go`
- Test: `internal/transcript/zcode/convert_test.go`

- [ ] **Step 1: 写失败测试**

在 `internal/transcript/zcode/convert_test.go` 末尾追加：

```go
// 用量取自 assistant 消息的 tokens（合成库没有 model_usage 表，旧会话照样有用量）。
// input 含 cache read：非缓存输入 = input - cache.read。
func TestConvertUsageFromAssistantTokens(t *testing.T) {
	_, dbPath := seedRichSession(t)
	res, err := Convert(dbPath, "s1", Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	// m2: 113820 - 112384 = 1436 非缓存输入；m6: 100 - 80 = 20
	want := transcript.TokenUsage{
		InputTokens: 1456, CachedInputTokens: 112464, OutputTokens: 1923,
		ReasoningOutputTokens: 0, TotalTokens: 115833,
	}
	if tr.TokenUsage != want {
		t.Errorf("TokenUsage = %+v; want %+v", tr.TokenUsage, want)
	}
	if tr.BlendedTokens != 3379 { // 1456 + 1923
		t.Errorf("BlendedTokens = %d", tr.BlendedTokens)
	}
	if tr.CostUSD != 0 { // ZCode 的模型不在价目表
		t.Errorf("CostUSD = %v", tr.CostUSD)
	}
	// Model 取最近一条带模型名的 assistant 消息（m9）
	if tr.Model == nil || *tr.Model != "GLM-5.3" {
		t.Errorf("Model = %v", tr.Model)
	}
	if wantTS := time.UnixMilli(ts).UTC(); !tr.Timestamp.Equal(wantTS) {
		t.Errorf("Timestamp = %v, want %v", tr.Timestamp, wantTS)
	}
}

// fork 会话：继承来的消息照常显示，但其 tokens 不重复计入。
func TestConvertForkExcludesInheritedUsage(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	forkCreated := ts + 10000
	zcodetest.InsertSession(t, dbPath, "s-parent", "interactive", `C:\work\repo`, ts, ts+5000, false)
	zcodetest.InsertSession(t, dbPath, "s-fork", "fork", `C:\work\repo`, forkCreated, ts+20000, false)
	// 继承的消息保留原始创建时间（早于 fork 会话的创建时间）
	zcodetest.InsertMessage(t, dbPath, "m-inherited", "s-fork", ts+500,
		`{"role":"assistant","time":{"created":`+strconv.FormatInt(ts+500, 10)+`},"modelID":"GLM-5.3","tokens":{"total":1000,"input":1000,"output":10,"cache":{"read":0}}}`)
	zcodetest.InsertPart(t, dbPath, "p-inherited", "m-inherited", "s-fork", ts+500, `{"type":"text","text":"父会话里的回答"}`)
	// fork 之后新增的消息
	zcodetest.InsertMessage(t, dbPath, "m-native", "s-fork", forkCreated+500,
		`{"role":"assistant","time":{"created":`+strconv.FormatInt(forkCreated+500, 10)+`},"modelID":"GLM-5.3","tokens":{"total":300,"input":300,"output":5,"cache":{"read":100}}}`)
	zcodetest.InsertPart(t, dbPath, "p-native", "m-native", "s-fork", forkCreated+500, `{"type":"text","text":"fork 之后的回答"}`)

	res, err := Convert(dbPath, "s-fork", Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.MessageCount != 2 {
		t.Fatalf("MessageCount = %d, want 2 (inherited message is still shown)", tr.MessageCount)
	}
	want := transcript.TokenUsage{InputTokens: 200, CachedInputTokens: 100, OutputTokens: 5, TotalTokens: 300}
	if tr.TokenUsage != want {
		t.Errorf("TokenUsage = %+v; want %+v (inherited usage excluded)", tr.TokenUsage, want)
	}
}

// 旧版结构（无 sequence / task_type / directory）：按时间排序，cwd 为空，照常转换。
func TestConvertLegacySchema(t *testing.T) {
	path := writeLegacyDB(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO session (id, time_created, time_updated) VALUES ('s-old', 1000, 5000)`,
		// 乱序插入：晚的先插
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m-late', 's-old', 2000, '{"role":"user","time":{"created":2000}}')`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m-early', 's-old', 1500, '{"role":"user","time":{"created":1500}}')`,
		`INSERT INTO part (id, message_id, session_id, time_created, data) VALUES ('p-late', 'm-late', 's-old', 2000, '{"type":"text","text":"第二条"}')`,
		`INSERT INTO part (id, message_id, session_id, time_created, data) VALUES ('p-early', 'm-early', 's-old', 1500, '{"type":"text","text":"第一条"}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	res, err := Convert(path, "s-old", Options{})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.Cwd != nil {
		t.Errorf("Cwd = %v, want nil (no directory column)", tr.Cwd)
	}
	if len(tr.Messages) != 2 || tr.Messages[0].Text != "第一条" || tr.Messages[1].Text != "第二条" {
		t.Fatalf("messages out of chronological order: %+v", tr.Messages)
	}
}
```

该文件的 import 块补上 `"database/sql"` 与 `"time"`：

```go
import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode/zcodetest"
)
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -run 'TestConvertUsage|TestConvertFork|TestConvertLegacySchema' -count=1`
Expected: 前两个 FAIL（`TokenUsage` 全零），`TestConvertLegacySchema` 可能已经通过（降级路径在 Task 5/7 已实现）——确认它通过即可。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/convert.go` 三处改动。

(a) `converter` 结构体加用量累计字段：

```go
// converter 承载单次转换的状态。
type converter struct {
	created     int64 // 会话创建时间（毫秒）
	images      *imageLoader
	seenCompact map[string]bool
	usage       map[string]*transcript.TokenUsage // 模型 → 累计
	usageOrder  []string                          // 模型首次出现顺序（输出稳定）
	skipped     skipStats
}
```

(b) `Convert` 里构造 converter 的一行之后加上用量表初始化，并把 transcript 头补全。把 `Convert` 函数整体替换为：

```go
// Convert 把一个 ZCode 会话转换为 UnifiedTranscript（含图片 blob）。
// 映射规则见设计文档 §6.3：消息级只排除明确标记为隐藏的，其余按 role 映射。
func Convert(dbPath, sessionID string, opts Options) (*transcript.ConversionResult, error) {
	db, sch, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, ErrNotFound
	}
	defer db.Close()

	dirCol := "''"
	if sch.hasDirectory {
		dirCol = "directory"
	}
	var created int64
	var dir sql.NullString
	err = db.QueryRow(`SELECT time_created, `+dirCol+` FROM session WHERE id = ?`, sessionID).Scan(&created, &dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	msgs, err := loadMessages(db, sch, sessionID)
	if err != nil {
		return nil, err
	}
	parts, err := loadParts(db, sch, sessionID)
	if err != nil {
		return nil, err
	}

	c := &converter{
		created:     created,
		images:      newImageLoader(opts.ZcodeDir),
		seenCompact: map[string]bool{},
		usage:       map[string]*transcript.TokenUsage{},
	}
	messages := c.build(msgs, parts)
	if len(messages) == 0 {
		return nil, ErrNoRecords
	}
	c.skipped.images = c.images.stats
	c.skipped.logf(opts.Logf, sessionID)

	usages := c.modelUsages()
	tr := &transcript.UnifiedTranscript{
		V:            1,
		ID:           sessionID,
		Source:       transcript.SourceZcode,
		Timestamp:    time.UnixMilli(created).UTC(),
		Git:          &transcript.GitContext{},
		TokenUsage:   transcript.Aggregate(usages),
		CostUSD:      transcript.CostUSD(usages),
		MessageCount: len(messages),
		Messages:     messages,
	}
	tr.BlendedTokens = transcript.BlendedTokens(tr.TokenUsage)
	for i := range messages {
		switch messages[i].Type {
		case transcript.MsgToolCall:
			tr.ToolCount++
		case transcript.MsgUser:
			tr.UserMsgCount++
		}
		if name := messages[i].Model; name != nil && *name != "" {
			tr.Model = name // 最近一条带模型名的 assistant 消息
		}
	}
	if dir.Valid && dir.String != "" {
		formatted := transcript.FormatCwdWithTilde(dir.String)
		tr.Cwd = &formatted
	}
	return &transcript.ConversionResult{Transcript: tr, Blobs: c.images.blobs}, nil
}
```

(c) `build` 里，在 `if m.Role == "user" { ... }` 之后加上对 assistant 的用量累计。把 `build` 末尾的这段：

```go
		if m.Role == "user" {
			if msg, ok := userMessage(userTexts, userRefs, userImages, ts); ok {
				out = append(out, msg)
			}
		}
```

替换为：

```go
		if m.Role == "user" {
			if msg, ok := userMessage(userTexts, userRefs, userImages, ts); ok {
				out = append(out, msg)
			}
		} else {
			c.addUsage(&m, msgs[i].created)
		}
```

并在文件末尾追加两个函数：

```go
// addUsage 把一条 assistant 消息的 tokens 累计到对应模型。
//
// 纳入条件：tokens.total > 0，且消息创建时间不早于会话创建时间。后一条是为
// fork 准备的：fork 从父会话复制来的消息自带 tokens，父会话已经计过一次。
//
// 字段映射（input 含 cache.read，与 Codex 的 OpenAI 口径相同）：
//
//	InputTokens       += input - cache.read
//	CachedInputTokens += cache.read
func (c *converter) addUsage(m *zcMessage, rowCreated int64) {
	u := m.Tokens
	if u == nil || u.Total <= 0 {
		return
	}
	created := rowCreated
	if m.Time != nil && m.Time.Created > 0 {
		created = m.Time.Created
	}
	if created < c.created {
		return
	}
	name := m.modelName()
	if name == "" {
		name = "unknown"
	}
	if _, ok := c.usage[name]; !ok {
		c.usage[name] = &transcript.TokenUsage{}
		c.usageOrder = append(c.usageOrder, name)
	}
	cached := min(u.Cache.Read, u.Input) // 防御：cache.read 不应超过 input
	acc := c.usage[name]
	acc.InputTokens += u.Input - cached
	acc.CachedInputTokens += cached
	acc.OutputTokens += u.Output
	acc.ReasoningOutputTokens += u.Reasoning
	acc.TotalTokens += u.Total
}

// modelUsages 按首次出现顺序输出逐模型用量（交给 transcript 的聚合与计价单点）。
func (c *converter) modelUsages() []transcript.ModelUsage {
	out := make([]transcript.ModelUsage, 0, len(c.usageOrder))
	for _, name := range c.usageOrder {
		out = append(out, transcript.ModelUsage{Model: name, Usage: *c.usage[name]})
	}
	return out
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/convert.go internal/transcript/zcode/convert_test.go
git commit -m "feat(zcode): token usage from assistant messages, fork-aware"
```

---

### Task 9: commit 回读的数据源

commit 的解析与上报逻辑已经在 watcher 里，zcode 只负责把会话里的 Bash 调用取出来。

**Files:**
- Create: `internal/transcript/zcode/bash.go`
- Create: `internal/transcript/zcode/bash_test.go`

- [ ] **Step 1: 写失败测试**

`internal/transcript/zcode/bash_test.go`：

```go
package zcode

import (
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

// 只取状态为 completed 的 Bash 调用：错误态与其他工具都不算。
func TestBashOutputs(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", ts, `{"role":"assistant"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", ts+1000,
		`{"type":"tool","tool":"Bash","state":{"status":"completed","input":{"command":"git commit -m \"feat: x\""},"output":"[main abc1234] feat: x\n 1 file changed"}}`)
	zcodetest.InsertPart(t, dbPath, "p2", "m1", "s1", ts+2000,
		`{"type":"tool","tool":"Bash","state":{"status":"error","input":{"command":"git commit -m \"nope\""},"error":"boom"}}`)
	zcodetest.InsertPart(t, dbPath, "p3", "m1", "s1", ts+3000,
		`{"type":"tool","tool":"Read","state":{"status":"completed","input":{"file_path":"a"},"output":"[main deadbee] not a commit"}}`)

	got, err := BashOutputs(dbPath, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d calls, want 1: %+v", len(got), got)
	}
	if got[0].Command != `git commit -m "feat: x"` || got[0].Output != "[main abc1234] feat: x\n 1 file changed" {
		t.Errorf("call = %+v", got[0])
	}
	if want := ts + 1000; got[0].Time != want {
		t.Errorf("Time = %d, want %d", got[0].Time, want)
	}
}

func TestBashOutputsMissingDBIsEmpty(t *testing.T) {
	got, err := BashOutputs(filepath.Join(t.TempDir(), "nope.sqlite"), "s1")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/zcode/ -run TestBashOutputs -count=1`
Expected: 构建失败，`undefined: BashOutputs`。

- [ ] **Step 3: 实现**

`internal/transcript/zcode/bash.go`：

```go
package zcode

import "encoding/json"

// BashCall 是一个已完成的 Bash 工具调用，供 watcher 做 commit 回读。
type BashCall struct {
	Command string
	Output  string
	Time    int64 // part 的 time_created，毫秒
}

// BashOutputs 按时间顺序返回会话里状态为 completed 的 Bash 调用。
// 只取成功的：失败的 commit 不会产生 "[branch sha] title"。
// 库文件不存在返回 (nil, nil)。
func BashOutputs(dbPath, sessionID string) ([]BashCall, error) {
	db, _, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()

	rows, err := db.Query(`SELECT data, time_created FROM part WHERE session_id = ? ORDER BY time_created, id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BashCall
	for rows.Next() {
		var raw []byte
		var created int64
		if err := rows.Scan(&raw, &created); err != nil {
			return nil, err
		}
		var p zcPart
		if json.Unmarshal(raw, &p) != nil ||
			p.Type != "tool" || p.Tool != "Bash" || p.State == nil || p.State.Status != "completed" {
			continue
		}
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(p.State.Input, &in)
		out = append(out, BashCall{Command: in.Command, Output: outputText(p.State.Output), Time: created})
	}
	return out, rows.Err()
}

// outputText 取字符串形态的 output；其他形态忽略。
func outputText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/transcript/zcode/ && go test ./internal/transcript/zcode/ -count=1`
Expected: `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/transcript/zcode/bash.go internal/transcript/zcode/bash_test.go
git commit -m "feat(zcode): extract completed Bash calls for commit tracking"
```

---

### Task 10: watcher 发现接线

zcode 的"文件"是整库单文件，任何一个会话变动，库文件的 mtime 都会变——按文件做指纹没有意义。改为：`DiscoveredFile` 带一个可选的指纹状态，zcode 用会话行的 `time_updated:消息数`；状态键和日志名按来源区分。来源级错误不计入退避，否则 ZCode 库一旦长期不可用会拖慢 codex / claude。

**Files:**
- Modify: `internal/watcher/discover.go`
- Modify: `internal/watcher/watch.go`（`Config`、`fillHomeDirs`、`Run`、`runPass`、`processFile`、`skippedBySettings`）
- Modify: `cmd/lumen/cmd_watch.go`
- Test: `internal/watcher/discover_test.go`、`internal/watcher/watch_test.go`

- [ ] **Step 1: 更新现有测试的调用方式**

`Discover` 将多返回一个 error。`internal/watcher/discover_test.go` 里四处调用改为：

```go
	files, err := Discover(DiscoverConfig{CodexDir: codexDir, ClaudeDir: claudeDir})
	if err != nil {
		t.Fatal(err)
	}
```

```go
	files, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
```

```go
	all, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, Limit: 2, All: true})
	if err != nil {
		t.Fatal(err)
	}
```

```go
	files, err := Discover(DiscoverConfig{
		CodexDir:  filepath.Join(t.TempDir(), "nope-codex"),
		ClaudeDir: filepath.Join(t.TempDir(), "nope-claude"),
		ZcodeDir:  filepath.Join(t.TempDir(), "nope-zcode"),
	})
	if err != nil {
		t.Fatalf("missing dirs must not be an error: %v", err)
	}
```

- [ ] **Step 2: 写新的失败测试**

在 `internal/watcher/discover_test.go` 末尾追加：

```go
// zcode 来源：Path 指向库文件，SessionID / Cwd / 指纹来自会话行；
// 状态键与日志名用会话 id，不与文件来源的路径键冲突。
func TestDiscoverZcodeSource(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	const base = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s-new", "interactive", `C:\work\repo`, base, base+2000, false)
	zcodetest.InsertSession(t, dbPath, "s-old", "fork", `C:\work\other`, base, base+1000, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s-new", base+10, `{"role":"user"}`)
	zcodetest.InsertMessage(t, dbPath, "m2", "s-new", base+20, `{"role":"assistant"}`)
	zcodetest.InsertMessage(t, dbPath, "m3", "s-old", base+10, `{"role":"user"}`)

	files, err := Discover(DiscoverConfig{ZcodeDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	first := files[0]
	if first.Source != transcript.SourceZcode || first.SessionID != "s-new" ||
		first.Cwd != `C:\work\repo` || first.Path != zcode.DBPath(root) {
		t.Fatalf("first = %+v", first)
	}
	if first.State == nil || first.State.MtimeMs != base+2000 || first.State.Size != 2 {
		t.Fatalf("first.State = %+v; want {MtimeMs:%d Size:2}", first.State, base+2000)
	}
	if got := first.Key(); got != "zcode:s-new" {
		t.Errorf("Key = %q", got)
	}
	if got := first.Label(); got != "zcode:s-new" {
		t.Errorf("Label = %q", got)
	}
	if files[1].SessionID != "s-old" {
		t.Errorf("second = %q, want s-old", files[1].SessionID)
	}

	// 每轮上限沿用 Limit；backfill（All）对 zcode 同样不截断
	one, err := Discover(DiscoverConfig{ZcodeDir: root, Limit: 1})
	if err != nil || len(one) != 1 {
		t.Fatalf("limit 1: got %d, %v", len(one), err)
	}
	all, err := Discover(DiscoverConfig{ZcodeDir: root, Limit: 1, All: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("backfill: got %d, %v; want 2", len(all), err)
	}

	// 文件来源的键与日志名保持原样
	f := DiscoveredFile{Path: filepath.Join("a", "b.jsonl"), Source: transcript.SourceClaudeCode}
	if f.Key() != f.Path || f.Label() != "b.jsonl" {
		t.Errorf("file source: Key=%q Label=%q", f.Key(), f.Label())
	}
}

// zcode 来源出错（库不是 ZCode 的结构）时：其余来源照常返回，同时带回错误。
func TestDiscoverZcodeErrorKeepsOtherSources(t *testing.T) {
	dir := t.TempDir()
	claudeDir := filepath.Join(dir, "claude")
	projDir := filepath.Join(claudeDir, "projects", "P")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "s.jsonl"), []byte(`{"type":"user","cwd":"."}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(dir, "zcode")
	if err := os.MkdirAll(filepath.Join(root, "cli", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", zcode.DBPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`CREATE TABLE something (x text)`); err != nil {
		t.Fatal(err)
	}
	other.Close()

	files, err := Discover(DiscoverConfig{ClaudeDir: claudeDir, ZcodeDir: root})
	var se *zcode.ErrSchema
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *zcode.ErrSchema", err)
	}
	if len(files) != 1 || files[0].Source != transcript.SourceClaudeCode {
		t.Fatalf("files = %+v; want the claude file only", files)
	}
}
```

该文件的 import 块替换为：

```go
import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)
```

在 `internal/watcher/watch_test.go` 末尾追加：

```go
// codex 与 claude 都显式配置时，zcode 目录仍要补默认值（原实现在这种情况下提前返回）。
func TestFillHomeDirsFillsZcodeIndependently(t *testing.T) {
	cfg := Config{CodexDir: "c", ClaudeDir: "l"}
	if err := fillHomeDirs(&cfg); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if want := filepath.Join(home, ".zcode"); cfg.ZcodeDir != want {
		t.Fatalf("ZcodeDir = %q, want %q", cfg.ZcodeDir, want)
	}
}

// 来源级错误不计入失败数：ZCode 库不可用时 watcher 不能进入退避，
// 否则 codex / claude 的采集会跟着变慢。
func TestRunPassSourceErrorIsNotAFailure(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "zcode")
	if err := os.MkdirAll(filepath.Join(root, "cli", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", zcode.DBPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`CREATE TABLE something (x text)`); err != nil {
		t.Fatal(err)
	}
	other.Close()

	store := openTestStore(t)
	cfg := Config{
		CodexDir:  filepath.Join(dir, "no-codex"),
		ClaudeDir: filepath.Join(dir, "no-claude"),
		ZcodeDir:  root,
		Quiet:     true,
	}
	seen := ""
	failures := runPass(context.Background(), cfg, store, map[string]FileState{}, map[string]bool{}, &seen)
	if failures != 0 {
		t.Fatalf("failures = %d, want 0 (a source error must not trigger backoff)", failures)
	}
	if seen == "" {
		t.Fatal("source error was not recorded for dedup")
	}
}
```

`internal/watcher/watch_test.go` 的 import 块替换为（新增 `database/sql`、`os`、`path/filepath` 与 zcode）：

```go
import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
)
```

- [ ] **Step 3: 跑测试确认失败**

Run: `go test ./internal/watcher/ -run 'TestDiscover|TestFillHomeDirs' -count=1`
Expected: 构建失败（`Discover` 的返回值数量不对；`ZcodeDir` / `State` / `Key` / `Label` 未定义）。

- [ ] **Step 4: discover.go**

(1) import 块加 `"lumen/internal/transcript/zcode"`，替换为：

```go
import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
)
```

(2) `DiscoverConfig` 与 `DiscoveredFile` 两个类型整体替换为：

```go
// DiscoveredFile 是发现到的一个会话文件，或一个 zcode 会话。
type DiscoveredFile struct {
	Path      string
	Source    transcript.Source
	SessionID string
	Cwd       string
	// State 是非文件来源自带的指纹状态（zcode 用会话的更新时间与消息数）；
	// nil 表示来源是文件，按 Path 做 os.Stat 取 mtime/size。
	State *FileState
}

// Key 是去抖状态与指纹持久化的键。文件来源用路径（已有指纹的键不能变）；
// zcode 的 Path 是同一个库文件，必须用会话 id 区分。
func (f DiscoveredFile) Key() string {
	if f.Source == transcript.SourceZcode {
		return "zcode:" + f.SessionID
	}
	return f.Path
}

// Label 是日志里的显示名：文件用文件名，zcode 用会话 id。
func (f DiscoveredFile) Label() string {
	if f.Source == transcript.SourceZcode {
		return "zcode:" + f.SessionID
	}
	return filepath.Base(f.Path)
}

// currentState 取本轮的指纹状态：文件来源 stat，其余用自带的 State。
func (f DiscoveredFile) currentState() (FileState, error) {
	if f.State != nil {
		return *f.State, nil
	}
	info, err := os.Stat(f.Path)
	if err != nil {
		return FileState{}, err
	}
	return FileState{MtimeMs: info.ModTime().UnixMilli(), Size: info.Size()}, nil
}

// DiscoverConfig 用显式目录配置发现（不读环境变量，测试无需覆盖 HOME）。
// CodexDir/ClaudeDir 分别是 ~/.codex / ~/.claude 的根，实际扫描其下
// sessions/ 与 projects/ 子树；ZcodeDir 是 ~/.zcode 的根，读其下的会话库。
type DiscoverConfig struct {
	CodexDir  string
	ClaudeDir string
	ZcodeDir  string
	// Limit 是每个来源返回的最大数量（mtime 倒序截断）；<=0 用默认 100。
	Limit int
	// All 为 backfill 模式：忽略 Limit 全量返回。
	All bool
}
```

(3) `Discover` 函数整体替换为下面两个函数（`Discover` 与新增的 `discoverZcode`）：

```go
// Discover 扫描三家会话来源，按 mtime 倒序返回（新文件优先）。
// Codex 只收集 rollout-*.jsonl（.zst 压缩归档自然被后缀过滤排除）；
// Claude 收集 projects 下全部 *.jsonl。目录不存在或不可读返回空结果。
// zcode 来源出错时（库打不开、结构不符），其余来源的结果照常返回，
// 同时把错误带回——由调用方决定如何记录。
func Discover(cfg DiscoverConfig) ([]DiscoveredFile, error) {
	limit := cfg.Limit
	if limit <= 0 && !cfg.All {
		limit = defaultDiscoverLimit
	}

	var found []fileWithMtime
	discoverCodex(cfg.CodexDir, limit, cfg.All, &found)
	discoverClaude(cfg.ClaudeDir, limit, cfg.All, &found)
	zcodeErr := discoverZcode(cfg.ZcodeDir, limit, cfg.All, &found)

	sort.SliceStable(found, func(i, j int) bool { return found[i].mtimeMs > found[j].mtimeMs })
	out := make([]DiscoveredFile, len(found))
	for i, f := range found {
		out[i] = f.DiscoveredFile
	}
	return out, zcodeErr
}

// discoverZcode 把 ZCode 会话库里的会话加入 found。指纹状态取会话的
// time_updated（实测零滞后于最后一条内容）与消息数，放进 State；
// 库文件不存在视为该来源为空。
func discoverZcode(zcodeDir string, limit int, all bool, out *[]fileWithMtime) error {
	if zcodeDir == "" {
		return nil
	}
	n := limit
	if all {
		n = 0 // 不限
	}
	dbPath := zcode.DBPath(zcodeDir)
	sessions, err := zcode.Discover(dbPath, n)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      dbPath,
				Source:    transcript.SourceZcode,
				SessionID: s.ID,
				Cwd:       s.Dir,
				State:     &FileState{MtimeMs: s.TimeUpdated, Size: int64(s.MsgCount)},
			},
			mtimeMs: s.TimeUpdated,
		})
	}
	return nil
}
```

其余函数（`discoverCodex`、`discoverClaude`、`walkJSONL` 等）不动。

- [ ] **Step 5: watch.go**

(1) `Config` 加字段（放在 `ClaudeDir` 之后）：

```go
	ZcodeDir  string // ~/.zcode；空则按家目录推导
```

(2) `fillHomeDirs` 整体替换为：

```go
// fillHomeDirs 为空的会话目录逐个补默认值。zcode 目录必须独立判断：
// codex 与 claude 都已显式配置时，原实现会提前返回而漏掉 zcode。
func fillHomeDirs(cfg *Config) error {
	if cfg.CodexDir != "" && cfg.ClaudeDir != "" && cfg.ZcodeDir != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		if cfg.CodexDir == "" || cfg.ClaudeDir == "" {
			return fmt.Errorf("resolve home dir: %w", err)
		}
		return nil // codex/claude 已显式配置；zcode 来源不可用但不致命
	}
	if cfg.CodexDir == "" {
		cfg.CodexDir = filepath.Join(home, ".codex")
	}
	if cfg.ClaudeDir == "" {
		cfg.ClaudeDir = filepath.Join(home, ".claude")
	}
	if cfg.ZcodeDir == "" {
		cfg.ZcodeDir = filepath.Join(home, ".zcode")
	}
	return nil
}
```

(3) `Run` 里三处改动。

启动日志替换为：

```go
	cfg.logf("watching codex=%s claude=%s zcode=%s server=%s interval=%s (once=%v backfill=%v)",
		cfg.CodexDir, cfg.ClaudeDir, cfg.ZcodeDir, cfg.ServerURL, cfg.Interval, cfg.Once, cfg.Backfill)
```

状态声明处（`failStreak := 0` 那一行之后）加一行：

```go
	srcErrSeen := ""                    // 来源级错误按消息去重，只告警一次
```

调用处改为：

```go
		errCount := runPass(ctx, cfg, store, states, deniedSeen, &srcErrSeen)
```

(4) `runPass` 整体替换为：

```go
// runPass 跑一轮：发现 → 逐文件 processFile，返回本轮失败数。
// 来源级错误（目前只有 zcode：库打不开、结构不符）不计入失败——否则 ZCode 库
// 一旦长期不可用，整个 watcher 会被拖进退避，codex/claude 跟着变慢。
func runPass(ctx context.Context, cfg Config, store *LocalStore, states map[string]FileState, deniedSeen map[string]bool, srcErrSeen *string) int {
	files, srcErr := Discover(DiscoverConfig{
		CodexDir:  cfg.CodexDir,
		ClaudeDir: cfg.ClaudeDir,
		ZcodeDir:  cfg.ZcodeDir,
		Limit:     discoverLimit,
		All:       cfg.Backfill,
	})
	if srcErr != nil {
		if msg := srcErr.Error(); msg != *srcErrSeen {
			*srcErrSeen = msg
			cfg.logErrf("zcode source unavailable, will keep retrying (codex/claude unaffected): %v", srcErr)
		}
	}
	failures := 0
	for _, f := range files {
		if ctx.Err() != nil {
			return failures
		}
		if err := processFile(ctx, cfg, store, states, f, deniedSeen); err != nil {
			failures++
			cfg.logErrf("%v", err)
		}
	}
	return failures
}
```

(5) `processFile` 整体替换为：

```go
// processFile 对单个来源条目执行去抖决策与（就绪时的）上传管线。
// 指纹只在成功上传后记录；失败时保持未标记，下一轮重试（退避保护）。
// 状态键按来源区分：文件用路径，zcode 用会话 id（见 DiscoveredFile.Key）。
func processFile(ctx context.Context, cfg Config, store *LocalStore, states map[string]FileState, f DiscoveredFile, deniedSeen map[string]bool) error {
	cur, err := f.currentState()
	if err != nil {
		return fmt.Errorf("stat %s: %w", f.Key(), err)
	}
	key := f.Key()

	var prev *FileState
	if st, ok := states[key]; ok {
		prev = &st
	}
	persistedFp, err := store.GetFingerprint(key)
	if err != nil {
		return fmt.Errorf("read fingerprint %s: %w", key, err)
	}
	d := DecideFileAction(prev, cur, persistedFp)
	states[key] = d.State

	switch d.Action {
	case Record, Wait, Reset, SkipUploaded:
		return nil
	case Ready:
		// deny 跳过不记指纹：之后 lumen allow 无需等文件变动即可恢复上传。
		if skippedBySettings(cfg, f, deniedSeen) {
			return nil
		}
		if err := processReady(ctx, cfg, store, f); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return store.SetFingerprint(key, Fingerprint(d.State))
	default:
		return nil
	}
}
```

(6) `skippedBySettings` 里 `deniedSeen[f.Path]` 改为 `deniedSeen[f.Key()]`，日志里的 `filepath.Base(f.Path)` 改为 `f.Label()`。

- [ ] **Step 6: cmd/lumen/cmd_watch.go**

`watcher.Config{...}` 字面量里 `ClaudeDir` 之后加一行：

```go
		ZcodeDir:  filepath.Join(home, ".zcode"),
```

- [ ] **Step 7: 跑测试确认通过**

Run: `gofmt -w internal/watcher/ cmd/lumen/ && go test ./internal/watcher/ -count=1`
Expected: `ok lumen/internal/watcher`。

- [ ] **Step 8: 提交**

```bash
git add internal/watcher/discover.go internal/watcher/watch.go internal/watcher/discover_test.go internal/watcher/watch_test.go cmd/lumen/cmd_watch.go
git commit -m "feat(watcher): discover ZCode sessions with per-session fingerprints"
```

---

### Task 11: watcher 转换、commit 回读接线

**Files:**
- Modify: `internal/watcher/watch.go`（`processReady`、`convert`、`scanAndReportCommits`）
- Modify: `internal/watcher/commit.go`（新增 `scanZcodeCommits`）
- Test: `internal/watcher/commit_test.go`、`internal/watcher/watch_test.go`

- [ ] **Step 1: 写失败测试**

`internal/watcher/commit_test.go` 的 import 块加 `"time"` 与 `"lumen/internal/transcript/zcode/zcodetest"`，替换为：

```go
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript/zcode/zcodetest"
)
```

在文件末尾追加：

```go
// zcode 会话的 commit 回读：取已完成的 Bash 调用，输出能解析出 [branch sha] title 的记为一条。
func TestScanZcodeCommits(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	const base = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, base, base, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", base, `{"role":"assistant"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", base+1000,
		`{"type":"tool","tool":"Bash","state":{"status":"completed","input":{"command":"git commit -m \"feat: x\""},"output":"[main abc1234] feat: x\n 1 file changed"}}`)
	zcodetest.InsertPart(t, dbPath, "p2", "m1", "s1", base+2000,
		`{"type":"tool","tool":"Bash","state":{"status":"error","input":{"command":"git commit -m \"nope\""},"error":"boom"}}`)

	commits, err := scanZcodeCommits(root, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Fatalf("got %d commits, want 1: %+v", len(commits), commits)
	}
	c := commits[0]
	wantTime := time.UnixMilli(base + 1000).UTC().Format(time.RFC3339)
	if c.Sha != "abc1234" || c.Title != "feat: x" || c.Branch != "main" || c.Timestamp != wantTime {
		t.Errorf("commit = %+v", c)
	}
}
```

`internal/watcher/watch_test.go` 的 import 块再加 `"strings"` 与 zcodetest，替换为：

```go
import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)
```

在文件末尾追加：

```go
// zcode 会话走同一套去抖状态机：指纹来自会话行（经 DiscoveredFile.State 带入），
// 持久化键为 "zcode:<会话id>"；会话更新后重新上传。
func TestProcessFileZcodeDebounceAndUpload(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	root, dbPath := zcodetest.NewDB(t)
	const created = int64(1_795_600_000_000)
	// Cwd 留空：不触碰 allow/deny 设置，也不依赖文件系统上的 git 仓库
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", "", created, created+100, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", created+50, `{"role":"user"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", created+50, `{"type":"text","text":"你好"}`)

	var uploads int
	var lastBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ingest" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		lastBody = r.FormValue("unifiedTranscript")
		uploads++
		_, _ = w.Write([]byte(`{"id":"z1","status":"created"}`))
	}))
	defer srv.Close()

	store := openTestStore(t)
	cfg := Config{ServerURL: srv.URL, Token: "tok", ZcodeDir: root, Quiet: true}
	states := map[string]FileState{}
	denied := map[string]bool{}
	ctx := context.Background()
	f := DiscoveredFile{Path: dbPath, Source: transcript.SourceZcode, SessionID: "s1",
		State: &FileState{MtimeMs: created + 100, Size: 1}}
	run := func() {
		t.Helper()
		if err := processFile(ctx, cfg, store, states, f, denied); err != nil {
			t.Fatal(err)
		}
	}

	run() // 第 1 轮 Record
	run() // 第 2 轮 Wait
	if uploads != 0 {
		t.Fatalf("uploaded during debounce: %d", uploads)
	}
	run() // 第 3 轮 Ready → 上传并记指纹
	if uploads != 1 {
		t.Fatalf("uploads = %d, want 1", uploads)
	}
	if !strings.Contains(lastBody, `"source":"zcode"`) || !strings.Contains(lastBody, `"text":"你好"`) {
		t.Errorf("uploaded body = %s", lastBody)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000100:1" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}
	run() // 未变化：SkipUploaded
	if uploads != 1 {
		t.Fatalf("unchanged session re-uploaded: %d", uploads)
	}

	// 会话有新内容（time_updated 变化）→ Reset → Wait → 重新上传
	f.State = &FileState{MtimeMs: created + 500, Size: 2}
	run()
	run()
	if uploads != 1 {
		t.Fatalf("uploaded before stable: %d", uploads)
	}
	run()
	if uploads != 2 {
		t.Fatalf("uploads = %d, want 2 after update", uploads)
	}
	if fp, err := store.GetFingerprint("zcode:s1"); err != nil || fp != "1795600000500:2" {
		t.Fatalf("fingerprint = %q, %v", fp, err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/watcher/ -run 'TestScanZcodeCommits|TestProcessFileZcode' -count=1`
Expected: 构建失败，`undefined: scanZcodeCommits`。

- [ ] **Step 3: commit.go 新增 scanZcodeCommits**

`internal/watcher/commit.go` 的 import 块加 `"lumen/internal/transcript/zcode"`（放在标准库之后的 lumen 分组里）：

```go
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"lumen/internal/transcript/zcode"
)
```

在 `ReportCommits` 之前追加：

```go
// scanZcodeCommits 从 ZCode 会话库回读成功的 git commit：取已完成的 Bash 调用，
// 命令含 git commit 且输出能解析出 [branch sha] title 的记为一条。
func scanZcodeCommits(zcodeDir, sessionID string) ([]Commit, error) {
	calls, err := zcode.BashOutputs(zcode.DBPath(zcodeDir), sessionID)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, call := range calls {
		if !reGitCommitCmd.MatchString(call.Command) {
			continue
		}
		if c, ok := parseCommitFromOutput(call.Output, time.UnixMilli(call.Time).UTC().Format(time.RFC3339)); ok {
			commits = append(commits, c)
		}
	}
	return commits, nil
}
```

- [ ] **Step 4: watch.go 的 processReady**

把函数开头读取文件的这段：

```go
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	converted, err := convert(f, data)
	if err != nil {
		// 尚无可转换内容（新会话文件只有 meta 等）不算失败：下轮文件增长后自然重评。
		if errors.Is(err, claudecode.ErrNoRecords) || errors.Is(err, codex.ErrNoRecords) {
			cfg.logf("no records yet in %s, skipping", filepath.Base(f.Path))
			return nil
		}
		return fmt.Errorf("convert: %w", err)
	}
```

整体替换为：

```go
	converted, err := convert(cfg, f)
	if err != nil {
		// 尚无可转换内容（新会话文件只有 meta 等）不算失败：下轮内容增长后自然重评。
		if errors.Is(err, claudecode.ErrNoRecords) || errors.Is(err, codex.ErrNoRecords) || errors.Is(err, zcode.ErrNoRecords) {
			cfg.logf("no records yet in %s, skipping", f.Label())
			return nil
		}
		// 发现之后会话在 ZCode 里被删了：它不会再出现，无需重试。
		if errors.Is(err, zcode.ErrNotFound) {
			cfg.logf("session %s no longer exists, skipping", f.Label())
			return nil
		}
		return fmt.Errorf("convert: %w", err)
	}
```

上传成功后的进度日志里的 `filepath.Base(f.Path)` 改为 `f.Label()`：

```go
	cfg.logf("uploaded %s [%s] id=%s status=%s (%d messages)",
		f.Label(), f.Source, res.ID, res.Status, tr.MessageCount)
```

- [ ] **Step 5: watch.go 的 convert**

整体替换为：

```go
// convert 按来源加载并转换（含图片 blob 提取）。文件来源读文件；zcode 查库。
func convert(cfg Config, f DiscoveredFile) (*transcript.ConversionResult, error) {
	switch f.Source {
	case transcript.SourceClaudeCode, transcript.SourceCodex:
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("read: %w", err)
		}
		if f.Source == transcript.SourceClaudeCode {
			return claudecode.Convert(data, claudecode.Options{})
		}
		return codex.Convert(data, codex.Options{})
	case transcript.SourceZcode:
		return zcode.Convert(zcode.DBPath(cfg.ZcodeDir), f.SessionID, zcode.Options{
			ZcodeDir: cfg.ZcodeDir,
			Logf:     cfg.logf,
		})
	default:
		return nil, fmt.Errorf("unknown source %q", f.Source)
	}
}
```

- [ ] **Step 6: watch.go 的 scanAndReportCommits**

把 `switch f.Source { ... }` 替换为：

```go
	switch f.Source {
	case transcript.SourceClaudeCode:
		commits, err = ScanClaudeCommits(f.Path)
	case transcript.SourceCodex:
		commits, err = ScanCodexCommits(f.Path)
	case transcript.SourceZcode:
		commits, err = scanZcodeCommits(cfg.ZcodeDir, f.SessionID)
	}
```

该函数里扫描失败时的日志 `filepath.Base(f.Path)` 改为 `f.Label()`。

- [ ] **Step 7: watch.go 的 import**

加 `"lumen/internal/transcript/zcode"`，import 块的 lumen 分组为：

```go
	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/transcript"
	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
	"lumen/internal/transcript/zcode"
```

- [ ] **Step 8: 跑测试确认通过**

Run: `gofmt -w internal/watcher/ && go test ./internal/watcher/ -count=1`
Expected: `ok lumen/internal/watcher`。

- [ ] **Step 9: 提交**

```bash
git add internal/watcher/watch.go internal/watcher/commit.go internal/watcher/commit_test.go internal/watcher/watch_test.go
git commit -m "feat(watcher): route ZCode sessions through convert, upload and commit tracking"
```

---

### Task 12: 上传超时按体积放宽

现在的上传超时是固定 10s，与体积无关。zcode 最大会话映射后约 23.5MB，在 Wi-Fi 上 10s 传不完的概率不低；一旦持续超时，该会话永远传不上去，还会把整个 watcher 拖进退避。改为基础 10s、超过 5MB 的部分每 MB 加 1s、上限 120s。小请求不受影响。

**Files:**
- Modify: `internal/watcher/upload.go`
- Test: `internal/watcher/upload_test.go`

- [ ] **Step 1: 写失败测试**

在 `internal/watcher/upload_test.go` 末尾追加：

```go
// 上传超时按请求体体积放宽：基础 10s；超过 5MB 的部分每 MB 加 1s；封顶 120s。
func TestUploadTimeoutForBodySize(t *testing.T) {
	cases := []struct {
		name  string
		bytes int
		want  time.Duration
	}{
		{"empty", 0, 10 * time.Second},
		{"5MB boundary", 5 << 20, 10 * time.Second},
		{"just over 5MB", 6<<20 + 1, 11 * time.Second},
		{"largest zcode session ~23.5MB", 23<<20 + 1<<19, 28 * time.Second},
		{"capped", 1 << 30, 120 * time.Second},
	}
	for _, c := range cases {
		if got := uploadTimeoutFor(c.bytes); got != c.want {
			t.Errorf("%s: uploadTimeoutFor(%d) = %s, want %s", c.name, c.bytes, got, c.want)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/watcher/ -run TestUploadTimeoutForBodySize -count=1`
Expected: 构建失败，`undefined: uploadTimeoutFor`。

- [ ] **Step 3: 实现**

`internal/watcher/upload.go` 的常量声明：

```go
// uploadTimeout 与 fork 对齐：上传请求硬超时 10s。
const uploadTimeout = 10 * time.Second
```

替换为：

```go
const (
	// uploadTimeout 是上传请求的基础超时，也是 blob HEAD 探测的超时；
	// 上传的实际超时按请求体体积放宽，见 uploadTimeoutFor。
	uploadTimeout = 10 * time.Second
	// maxUploadTimeout 是按体积放宽后的上限。
	maxUploadTimeout = 120 * time.Second
	// uploadTimeoutFreeBytes 以内的体积不额外加时。
	uploadTimeoutFreeBytes = 5 << 20
)
```

在 `Upload` 之前追加：

```go
// uploadTimeoutFor 按请求体体积给出上传超时：基础 uploadTimeout，超过
// uploadTimeoutFreeBytes 的部分每 MB 加 1s，封顶 maxUploadTimeout。
// 小请求与原先的固定 10s 一致；大体积（zcode 会话映射后可达 ~23MB）在较慢
// 链路上不再因固定超时而永远传不上去。
func uploadTimeoutFor(bodyBytes int) time.Duration {
	d := uploadTimeout
	if over := bodyBytes - uploadTimeoutFreeBytes; over > 0 {
		d += time.Duration(over>>20) * time.Second
	}
	if d > maxUploadTimeout {
		d = maxUploadTimeout
	}
	return d
}
```

`Upload` 里设置超时的一行：

```go
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
```

改为：

```go
	ctx, cancel := context.WithTimeout(ctx, uploadTimeoutFor(buf.Len()))
```

`probeBlobExists` 里的 `uploadTimeout` 不动。

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/watcher/ && go test ./internal/watcher/ -count=1`
Expected: `ok lumen/internal/watcher`。

- [ ] **Step 5: 提交**

```bash
git add internal/watcher/upload.go internal/watcher/upload_test.go
git commit -m "feat(watcher): scale upload timeout with request body size"
```

---

### Task 13: 服务端回归测试与前端

服务端不需要改代码：`transcripts.source` 列无约束，ingest 只经 `Source.UnmarshalJSON` 校验，Task 2 已放行。这里补一条回归测试锁住"zcode 会话可入库，且走同一个 ACL 谓词"。前端改两处来源标签，并放宽 Read 渲染器的行号剥离条件。

**Files:**
- Test: `internal/api/ingest_test.go`
- Modify: `web/src/pages/List.tsx`、`web/src/pages/Detail.tsx`、`web/src/components/renderers/file.tsx`

- [ ] **Step 1: 服务端回归测试**

`internal/api/ingest_test.go` 的 import 块加 `"strings"`（当前没有）。在文件末尾追加：

```go
// source=zcode 的会话可入库；可见性走同一个 ACL 谓词：
// 上传者自己与 admin 可见，未被授权的其他成员不可见。
func TestIngestAcceptsZcodeSource(t *testing.T) {
	s, tsrv := newTestServer(t)
	admin := mustCreateUser(t, s, "bob") // 库里的首个用户自动成为 admin
	alice := mustCreateUser(t, s, "alice")
	carol := mustCreateUser(t, s, "carol")
	adminToken := loginAs(t, tsrv, admin)
	aliceToken := loginAs(t, tsrv, alice)
	carolToken := loginAs(t, tsrv, carol)

	tr := strings.Replace(sampleTranscript, `"source":"codex"`, `"source":"zcode"`, 1)
	body, ctype := ingestBody(t, tr, "")
	resp := postIngest(t, tsrv.URL, aliceToken, body, ctype)
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("ingest zcode: status %q", out.Status)
	}

	status, body2, _ := authedDo(t, tsrv, "GET", aliceToken, "/api/transcripts")
	if status != 200 || !strings.Contains(string(body2), `"source":"zcode"`) {
		t.Fatalf("owner cannot see own zcode session: %d %s", status, body2)
	}
	status, body3, _ := authedDo(t, tsrv, "GET", carolToken, "/api/transcripts")
	if status != 200 || strings.Contains(string(body3), `"source":"zcode"`) {
		t.Fatalf("unauthorized member sees zcode session: %d %s", status, body3)
	}
	status, body4, _ := authedDo(t, tsrv, "GET", adminToken, "/api/transcripts")
	if status != 200 || !strings.Contains(string(body4), `"source":"zcode"`) {
		t.Fatalf("admin cannot see zcode session: %d %s", status, body4)
	}
}
```

Run: `gofmt -w internal/api/ && go test ./internal/api/ -run TestIngestAcceptsZcodeSource -count=1`
Expected: `ok`。这个测试写出来就是通过的——它是回归保护，不是先红后绿的测试。

- [ ] **Step 2: 前端来源标签**

`web/src/pages/List.tsx` 的 `SourceBadge` 整体替换为：

```tsx
function SourceBadge({ source }: { source: string }) {
  const cls =
    source === "claude-code"
      ? "border-sky-800 bg-sky-950/60 text-sky-300"
      : source === "codex"
        ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
        : source === "zcode"
          ? "border-violet-800 bg-violet-950/60 text-violet-300"
          : "border-zinc-700 bg-zinc-800 text-zinc-400";
  return (
    <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${cls}`}>
      {source === "zcode" ? "ZCode" : source}
    </span>
  );
}
```

`web/src/pages/Detail.tsx` 里头部元信息的来源标签 `<span className={...}>{d.source}</span>` 整体替换为：

```tsx
          <span
            className={`rounded border px-1.5 py-0.5 text-[10px] font-medium ${
              d.source === "claude-code"
                ? "border-sky-800 bg-sky-950/60 text-sky-300"
                : d.source === "codex"
                  ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
                  : d.source === "zcode"
                    ? "border-violet-800 bg-violet-950/60 text-violet-300"
                    : "border-zinc-700 bg-zinc-800 text-zinc-400"
            }`}
          >
            {d.source === "zcode" ? "ZCode" : d.source}
          </span>
```

- [ ] **Step 3: Read 渲染器的行号剥离**

ZCode 的 Read 输出是带 `cat -n` 行号的纯文本（形如 `     1\t内容`）。`file.tsx` 现有的剥离条件只对结构化输出生效，纯文本会被再编一遍号。把 `renderLines` 里的条件：

```ts
  if (fc && numbered >= Math.max(1, Math.floor(lines.length * 0.8))) {
```

替换为：

```ts
  // 纯字符串输出同样适用：ZCode 的 Read 输出是带 "     1\t" 前缀的纯文本，不剥离会与
  // 行号槽形成双重编号。Claude Code 的纯文本输出用 "→" 分隔，不匹配 NUM_PREFIX_RE，行为不变。
  if (numbered >= Math.max(1, Math.floor(lines.length * 0.8))) {
```

- [ ] **Step 4: 构建前端**

Run:
```bash
cd web && bun install && bun run build && cd ..
```
（依赖已装过可跳过 `bun install`；npm 源慢时先 `export NPM_CONFIG_REGISTRY=https://registry.npmmirror.com`。）

Expected: `tsc --noEmit` 无报错，Vite 输出 `✓ built in`。

构建会改写 `internal/api/webdist/`（git 里是占位页）。确认它没被加入暂存区：

Run: `git status --short`
Expected: 只出现 ` M internal/api/webdist/index.html`（不提交）以及本任务改的三个 `web/src` 文件。

- [ ] **Step 5: 提交**

只加显式路径，不要带 webdist：

```bash
git add internal/api/ingest_test.go web/src/pages/List.tsx web/src/pages/Detail.tsx web/src/components/renderers/file.tsx
git commit -m "feat(web): ZCode source badge and line-number stripping for plain Read output"
```

---

### Task 14: 全量门禁、发行包与验收交接

**Files:**
- Create: `docs/superpowers/notes/zcode-acceptance.md`
- Modify（lumen 仓库之外）: 工作区根目录的 `AGENTS.md`

- [ ] **Step 1: 全量门禁**

Run: `go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 无 vet 输出、`gofmt -l` 无输出、所有包 `ok`。记下测试总数备用。

- [ ] **Step 2: 恢复 webdist 占位页**

Task 13 的前端构建改写了占位页，把它还原（发行包由下一步重新构建后嵌入）：

Run: `git checkout -- internal/api/webdist/index.html && git status --short`
Expected: 工作区干净（无输出），或只剩与本功能无关的文件。

- [ ] **Step 3: 构建发行包**

Run: `bash scripts/release.sh`
Expected: 脚本依次输出 `==> tests`、`==> web build`、`==> build binaries`、`==> zips + checksums`、`==> done:`，并在 `dist/` 下列出 `lumen-<版本>-win64.zip`（含 `lumen.exe`、`lumen-server.exe`、`DEPLOY.md`）、`lumen-server-<版本>-linux64.zip` 与校验和文件。脚本会再次改写 `internal/api/webdist/index.html`，结束后再执行一次 `git checkout -- internal/api/webdist/index.html`。

如果脚本在 `tests` 阶段失败，回到 Step 1 的输出修问题，不要跳过测试。

- [ ] **Step 4: 写验收清单**

新建 `docs/superpowers/notes/zcode-acceptance.md`，内容如下：

````markdown
# Lumen ZCode 会话采集：实机验收清单

**状态**：待用户在真机上执行。自动化测试已全绿（`go test ./...`），下面是自动化覆盖不到、需要在真实 ZCode 环境确认的项。

**设计文档**：`docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md` §11

## 0. 隔离环境（必须）

验收会把本机全部 ZCode 会话（约 349 个，含隐私内容）上传到一个临时服务端。**不要指向团队正式服务端。**

- `LUMEN_CONFIG_DIR` 指向临时目录：watcher 的指纹库与 `server.json` 都写在这里，不影响正式配置。
- `LUMEN_DATA` 指向临时目录：服务端的 SQLite 与图片 blob 都落在这里，验收完整个删除。
- 登录临时服务器会在系统凭据管理器里多一条 host 为临时地址的记录。凭据按 host 区分，不影响正式服务器的那条。
- 本机 3000 端口被占用时，服务端加 `-addr 127.0.0.1:3999`，下文地址同步替换。

```bash
# 两个终端都要执行
export LUMEN_CONFIG_DIR="$(mktemp -d)"
export LUMEN_DATA="$(mktemp -d)"
export LUMEN_SECRET=acceptance-only-secret

# 终端 1：临时服务端（先预置测试账号，再常驻）
./lumen-server.exe -seed-admin tester:tester12345
./lumen-server.exe

# 终端 2：登录后回填历史
./lumen.exe login http://127.0.0.1:3000     # 浏览器里用 tester / tester12345 授权
./lumen.exe watch --once --backfill         # 验收项 A1
```

## 1. 验收项

| # | 场景 | 预期 | 结果 |
|---|---|---|---|
| A1 | ZCode 运行中，`lumen watch --once --backfill` | 本机 349 个会话全部入库（327 interactive + 22 fork），subagent 为 0 | 待填 |
| A2 | 新建 ZCode 会话发一条消息 | 3 轮（约 30 秒）内出现在服务端列表 | 待填 |
| A3 | 打开一个 ZCode 会话详情 | 用户 / 助手 / 思考 / 工具调用渲染正常；来源标签为 ZCode；图片可见；Edit 有 diff；Read 行号不重复 | 待填 |
| A4 | 用量 | token 与 ZCode 显示同量级且非 0；费用为 0 | 待填 |
| A5 | 最大会话（约 23.5MB） | 上传成功，记录耗时 | 待填 |
| A6 | 关闭 ZCode，跑一轮 watcher，再启动 ZCode | ZCode 正常打开、正常对话（验证旁路文件无害） | 待填 |
| A7 | watcher 运行期间正常使用 ZCode | 无卡顿、无报错 | 待填 |
| A8 | 回填一个 2026-08 的旧会话 | 用户提问齐全，token 非 0 | 待填 |
| A9 | `lumen watch` 持续运行 10 分钟 | codex / claude 的会话照常上传，未因 zcode 变慢 | 待填 |

A5 的耗时看 watcher 日志里该会话 `uploaded zcode:<id> …` 前后的时间；A8 可在列表里按时间翻到 8 月的会话，对照 ZCode 里同一个会话。

## 2. 验收后清理

```bash
# 停掉终端 1 的服务端与 watcher 后
rm -rf "$LUMEN_CONFIG_DIR" "$LUMEN_DATA"
unset LUMEN_CONFIG_DIR LUMEN_DATA LUMEN_SECRET
```

真实会话数据只存在于上面两个临时目录里，删除即清理完毕。
````

- [ ] **Step 5: 更新工作区 AGENTS.md**

这是 lumen 仓库**之外**的文件：工作区根目录的 `AGENTS.md`（与 `lumen/`、`Atlas/` 同级）。四处改动：

(1) `lumen` 一节的 `**状态**` 那一段（以 `**状态**：M1 服务端骨架` 开头、以 `各里程碑的 spec / plan / 验收记录都在 `lumen/docs/superpowers/`。` 结尾的那一行）末尾，紧接着追加一句：

```
ZCode 会话采集已在分支 `zcode-source` 实现（spec 与计划在 `lumen/docs/superpowers/`），待真机验收，清单见 `lumen/docs/superpowers/notes/zcode-acceptance.md`。
```

(2) 分层代码块里，这一行：

```
internal/transcript/      ★两端共享：UnifiedTranscript + claudecode/codex 解析器 + usage 聚合 + pricing.json
```

之后插入一行：

```
internal/transcript/zcode/ ZCode 会话库（~/.zcode/cli/db/db.sqlite，只读打开）的发现与转换；子包 zcodetest 是合成库测试工具
```

(3) 数据流代码块里，这两行：

```
  → 轮询 ~/.codex/sessions + ~/.claude/projects（排除 .zst 归档）
  → mtime/size 指纹 + 2 轮稳定去抖 → 解析 UnifiedTranscript → 脱敏
```

替换为：

```
  → 轮询 ~/.codex/sessions + ~/.claude/projects（排除 .zst 归档）+ ~/.zcode/cli/db/db.sqlite（只读查会话行）
  → 指纹（文件 mtime/size；zcode 会话 time_updated:消息数）+ 2 轮稳定去抖 → 解析 UnifiedTranscript → 脱敏
```

(4) `## Gotchas` 一节末尾追加两条：

```
- **ZCode 会话库只读打开会留下旁路文件**：watcher 以 `mode=ro` 打开 `~/.zcode/cli/db/db.sqlite`，SQLite 会在同目录留下 `-wal` / `-shm`（主库文件不变）。不要删它们——删别的应用可能正在用的 WAL 有竞态风险。
- **ZCode 的 JSON 有新旧两套键名，图片有两个存放位置**：模型名 `modelID`（新）/ `modelId`（旧，约 58% 的消息只有它）；工具结果图片在 `tool.state.attachments`，不在 `part` 表。改 zcode 转换器前先读 `lumen/docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md` §4。
```

- [ ] **Step 6: 提交**

```bash
git add docs/superpowers/notes/zcode-acceptance.md
git commit -m "docs: ZCode capture acceptance checklist"
git status --short
```

Expected: 最后一条命令无输出（`internal/api/webdist/index.html` 已在 Step 3 还原）。

- [ ] **Step 7: 汇报**

向用户汇报：各任务提交列表、测试总数、发行包路径（`dist/` 下的两个 zip 与校验和文件），以及验收清单的路径。**不要合并到 `main`**——合并与否由用户在验收后决定。
