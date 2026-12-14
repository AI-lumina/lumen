# 协作 C1「后端」实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把协作 spec（`docs/superpowers/specs/2026-12-03-lumen-collaboration-design.md`）的服务端部分做齐：迁移 0003、项目谓词与会话谓词的「关联即同意」分支、项目 / 成员 / 仓库 / 任务 / 评论 / 附件 / 关联 / 动态的 HTTP 端点、任务简报、任务标记识别与 ingest 之后的自动关联。做完后用 curl 就能走通「建项目 → 建任务 → 取简报 → 改状态 → 传附件 → 带标记的会话自动挂上任务」。

**Architecture:** 新增叶子包 `internal/task`（wire 类型、校验、标记语法、简报），`internal/transcript` 引用它做标记识别。`internal/db` 加迁移 0003 与两份查询文件（`collab.go` 项目侧、`tasks.go` 任务侧）：读接口全部带谓词，写接口在事务里先判定再写，并落一行 `project_events`。`internal/api` 加六个 handler 文件，挂在现有 `requireAuth` 组里。标记关联放在 `handleIngest` 提交成功之后、尽力而为，不进采集的事务。

**Tech Stack:** Go 1.27 标准库 + 既有的 chi、modernc.org/sqlite、`internal/redact`；零新依赖。网页与 `lumen mcp` 不在本计划内（各有计划）。

---

## 0. 事实源与执行纪律

**本计划引用的现有代码锚点**（写代码时以仓库为准，这里是入口）：

| 事实 | 位置 |
|---|---|
| 迁移：`NNNN_描述.sql`，`//go:embed migrations/*.sql`，每个文件一个事务，版本号不大于当前值的跳过；现有 `0001_init.sql`、`0002_shares.sql` | `internal/db/db.go:14-78` |
| 连接串带 `foreign_keys(1)`、`busy_timeout(5000)`、WAL；主键是 `NewID()` 的 128-bit 随机 hex；时间戳是毫秒 | `internal/db/db.go:22`、`user.go:32` |
| `TranscriptCanSeeSQL`（三个占位符）、`CanSeeArgs`、`CanSeeTranscript`；6 处生产调用点全部经 `CanSeeArgs` 展开 | `internal/db/acl.go:15-32`、`queries.go:90,125,146`、`internal/api/blob_handlers.go:64`、`stats_handlers.go:97` |
| keyset 游标 `"<created_at 毫秒>.<rowID>"` 与 `decodeTranscriptCursor` | `internal/db/queries.go:63-78` |
| `ListVisibleTranscripts` 只有一个调用方 | `internal/db/queries.go:83`、`internal/api/read_handlers.go:47` |
| `requireAuth` 同时接受 Bearer 与 cookie；`UserFrom(r)` | `internal/api/middleware.go:20-53` |
| 响应辅助：`writeJSON`、`writeErr`（`{"error":"<code>"}`）、`maxJSONBody = 1<<20`、`publicUser` | `internal/api/auth_handlers.go:142-161` |
| ingest 三态；created / updated 的提交点与随后的 `writeJSON` | `internal/api/ingest.go:102-144` |
| blob：`storeBlobBytes`、`normalizeBlobMediaType`、`blobInlineMediaTypes`、`handleBlobServe` 的响应头策略 | `internal/api/blob_handlers.go:23-110` |
| `redact.MatchFileBytes(name, data) []Hit`，`Hit{Line, Reason}`；文件名命中时 `Line == 0` 且 `Reason` 含「敏感文件」；**`internal/redact` 依赖 `internal/transcript`** | `internal/redact/scan.go:13-20`、`sensitive_files.go:9` |
| `parseRemoteURL` 与两个正则在 watcher 里，只有一个调用方，没有测试直接引用 | `internal/watcher/upload.go:226-229,341-355` |
| `Message{Type, Text, Variant, ToolName, Input, Output, Error, Images, Timestamp, Model}`；`MsgCommand` 的 `Text` 是命令名、`Input` 是 `{"name","args"}` | `internal/transcript/types.go:77-88` |
| 解析器签名：`claudecode.Convert(data, Options{})`、`codex.Convert(data, Options{})`、`zcode.Convert(dbPath, sessionID, Options{})`；夹具 `internal/transcript/testdata/{crud,codex-crud}.jsonl` | `internal/transcript/{claudecode,codex,zcode}/convert.go` |
| zcode 合成库：`zcodetest.NewDB(t)`、`InsertSession`、`InsertMessage`、`InsertPart` 的用法范本 `seedRichSession` | `internal/transcript/zcode/convert_test.go:19-62` |
| db 测试：`newTestDB(t)`、`d.mustCreateRepo(t, repo)`、`d.mustCreateTranscript(t, repoID, userID)` | `internal/db/user_test.go:8`、`acl_test.go:9,20` |
| api 测试：`newTestServer(t)`、`mustCreateUser(t, s, username)`（第一个用户是站点 admin）、`loginAs(t, ts, u)`、`authedGet`；ingest 辅助 `ingestBody`、`postIngest`、`sampleTranscript` | `internal/api/server_test.go:15`、`read_test.go:28,81`、`ingest_test.go:17-50` |
| `commitJSON` 与 `listCommits` 的扫描方式 | `internal/api/read_handlers.go:64-120` |

**硬约束**（冲突时以 spec 与 `AGENTS.md` 为准）：

1. **可见性只有三条谓词**：`TranscriptCanSeeSQL`、`ProjectCanSeeSQL`、`TaskCanSeeSQL`。新查询不得另写条件；参数一律经 `CanSeeArgs` / `ProjectCanSeeArgs` / `TaskCanSeeArgs` 展开。
2. **采集不受影响**：`handleIngest` 的事务里不加任何协作逻辑；标记关联在提交之后，失败只记日志。
3. **关联不扩大可见范围**（D12）：`TranscriptCanSeeSQL` 的第四分支只经项目成员身份生效，没有 admin 分支；任务页里的每条会话、每条提交都要再过一遍会话谓词。
4. **测试隔离**：本计划不启动 watcher 与客户端，不读真实的 HOME、登录态与 agent 配置；服务端测试全部用 `t.TempDir()`。
5. **提交纪律**：只 `git add` 任务里列出的文件，禁止 `git add -A`。本计划不 build web，`internal/api/webdist/index.html` 不会变；万一变了，提交前 `git checkout -- internal/api/webdist/index.html`。
6. **门禁**：`go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`（`gofmt -l` 退出码恒 0，必须看输出是否为空）。计划里的代码若被 `gofmt -l` 列出（多半是表格字面量的对齐），运行 `gofmt -w` 后继续，这不算偏离计划。
7. **包名**：`internal/db` 与 `internal/api` 会 `import "lumen/internal/task"`，包名就是 `task`——局部变量不要叫 `task`，否则遮住包名。
8. **提交步骤**只在用户选择执行方式并同意提交之后才做；没有同意时把所有「Commit」步骤换成跑一次门禁。

**环境**：Git Bash 下先 `cd lumen && export PATH="$PATH:/c/Program Files/Go/bin"`。在分支 `collab-c1` 上工作：`git checkout -b collab-c1`。

**与 spec 初稿的三处出入**（spec 正文已同步改过；全部 10 条及理由见 spec §22「计划阶段的修订」，这里只列对写代码影响最大的三条）：

| # | spec 初稿 | 本计划 | 原因 |
|---|---|---|---|
| 1 | 任务号在写事务里取 `MAX+1`，冲突重试 | `counters` 表原子自增（迁移里第九张表） | `Begin()` 是延迟事务，两个并发创建都读到同一个 MAX 后，后写者拿到 `SQLITE_BUSY_SNAPSHOT`，重试一次不够 |
| 2 | `StripTaskMarkers` 在 `internal/transcript` | 标记语法定义在 `internal/task`（`MarkerRe` / `ValidID` / `Neutralize`），`transcript.TaskMarkers` 引用它；附件闸门是 `redact.CheckAttachment` | `internal/redact` 依赖 `internal/transcript`。语法定义在 transcript 的话，task 为了闸门依赖 redact、transcript 为了检测依赖 task，成环 |
| 3 | 校验失败返回 `{"detail":{"字段":"原因"}}` | `{"detail":[{"field","reason"}]}` | 一个字段可以有多条错误（例如多个标签不合法），数组装得下 |

**本计划已整份预演过**（2026-12-03）：在仓库外的临时副本上（`git archive HEAD` 解开后，按本文件逐任务落代码）18 个任务逐个做完，每个任务做完时 `gofmt -l` 无输出、`go vet ./...` 干净、`go test ./...` 全过；`scripts/collab-c1-smoke.sh` 在副本上跑通。预演中改掉的东西记在附录 B。所以执行时如果某一步的 Expected 对不上，先查环境与既有代码相对 `749573d` 的变化，再怀疑计划；确认是计划的问题就按附录 B 的格式记下来。

---

### Task 1: 迁移 0003（九张表）

**Files:**
- Create: `internal/db/migrations/0003_collab.sql`
- Test: `internal/db/collab_test.go`
- Modify: `internal/db/shares_test.go`（现有断言里的 schema 版本号 2 → 3）

- [ ] **Step 1: 写失败的测试**

`internal/db/collab_test.go`（新文件；本文件后续任务会继续追加测试）：

```go
package db

import "testing"

func TestCollabMigrationCreatesTables(t *testing.T) {
	d := newTestDB(t)
	for _, table := range []string{"counters", "projects", "project_members", "project_repos",
		"tasks", "task_sessions", "task_comments", "task_attachments", "project_events"} {
		var name string
		err := d.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
	// 约束是真的生效的，不只是写在 DDL 里：CHECK 挡住非法状态，外键挡住悬空引用。
	if _, err := d.Exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p1', '项目', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	const newTask = `INSERT INTO tasks (id, project_id, title, status, priority, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`
	if _, err := d.Exec(newTask, "T-1", "p1", "任务", "bogus", "normal", 1, 1); err == nil {
		t.Error("CHECK on tasks.status must reject an unknown status")
	}
	if _, err := d.Exec(newTask, "T-1", "no-such-project", "任务", "todo", "normal", 1, 1); err == nil {
		t.Error("foreign key on tasks.project_id must reject a dangling reference")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run TestCollabMigrationCreatesTables -count=1`
Expected: FAIL，`table counters missing`

- [ ] **Step 3: 写迁移**

`internal/db/migrations/0003_collab.sql`：

```sql
-- 协作子系统（设计文档 2026-12-03-lumen-collaboration-design.md §6）。
-- 八张业务表加一张取号表。时间戳为毫秒；枚举用 CHECK；JSON 放 TEXT 列。

-- 任务号取号：单行原子自增，保证任务号不复用（任务只软删除）。
CREATE TABLE counters (
  name  TEXT PRIMARY KEY,
  value INTEGER NOT NULL
);

CREATE TABLE projects (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  description  TEXT NOT NULL DEFAULT '',
  goal         TEXT NOT NULL DEFAULT '',     -- 项目目标与共享上下文（Markdown）
  link_consent INTEGER NOT NULL DEFAULT 0,   -- D12：「关联即视为成员同意」，默认关
  created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  archived_at  INTEGER
);

CREATE TABLE project_members (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role       TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin','member')),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, user_id)
);
CREATE INDEX idx_project_members_user ON project_members(user_id);

CREATE TABLE project_repos (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  PRIMARY KEY (project_id, repo_id)
);

CREATE TABLE tasks (
  id           TEXT PRIMARY KEY,             -- 'T-<n>'，全局单调
  project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title        TEXT NOT NULL,
  body         TEXT NOT NULL DEFAULT '',     -- 背景、输入资料、依赖（Markdown）
  acceptance   TEXT NOT NULL DEFAULT '',     -- 验收标准（Markdown）
  deliverables TEXT NOT NULL DEFAULT '[]',   -- JSON：[{"path","note"}]
  status       TEXT NOT NULL DEFAULT 'todo'
               CHECK (status IN ('todo','doing','paused','done')),
  priority     TEXT NOT NULL DEFAULT 'normal'
               CHECK (priority IN ('low','normal','high','urgent')),
  labels       TEXT NOT NULL DEFAULT '[]',   -- JSON：string[]
  assignee_id  TEXT REFERENCES users(id) ON DELETE SET NULL,
  repo_id      TEXT REFERENCES repos(id) ON DELETE SET NULL,
  branch       TEXT NOT NULL DEFAULT '',
  due_at       INTEGER,
  created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  done_at      INTEGER,
  deleted_at   INTEGER                       -- 软删除；回收站
);
CREATE INDEX idx_tasks_project ON tasks(project_id, status, priority, created_at);
CREATE INDEX idx_tasks_assignee ON tasks(assignee_id, status);

-- 任务 ↔ 会话。解除关联不删行，写 removed_at（墓碑）：标记不会把解除掉的关联再加回来。
CREATE TABLE task_sessions (
  task_id       TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  how           TEXT NOT NULL CHECK (how IN ('marker','manual','mcp')),
  linked_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL,
  removed_at    INTEGER,
  PRIMARY KEY (task_id, transcript_id)
);
CREATE INDEX idx_task_sessions_transcript ON task_sessions(transcript_id);

CREATE TABLE task_comments (
  id         TEXT PRIMARY KEY,
  task_id    TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  author_id  TEXT REFERENCES users(id) ON DELETE SET NULL,
  body       TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  edited_at  INTEGER
);
CREATE INDEX idx_task_comments_task ON task_comments(task_id, created_at);

CREATE TABLE task_attachments (
  id          TEXT PRIMARY KEY,
  task_id     TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  sha256      TEXT NOT NULL REFERENCES blobs(sha256) ON DELETE CASCADE,
  name        TEXT NOT NULL,                 -- 原文件名，仅展示
  media_type  TEXT NOT NULL,                 -- 写入前经 api 包的 normalizeBlobMediaType 白名单收口
  size        INTEGER NOT NULL,
  uploader_id TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  INTEGER NOT NULL
);
CREATE INDEX idx_task_attachments_task ON task_attachments(task_id, created_at);

-- 动态只读这一张表。task_id 可空：项目级事件（成员、仓库、设置）。
CREATE TABLE project_events (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  task_id    TEXT REFERENCES tasks(id) ON DELETE CASCADE,
  actor_id   TEXT REFERENCES users(id) ON DELETE SET NULL,
  kind       TEXT NOT NULL,
  data       TEXT NOT NULL DEFAULT '{}',     -- JSON，按 kind 不同
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_project_events_project ON project_events(project_id, created_at DESC);
CREATE INDEX idx_project_events_task ON project_events(task_id, created_at);
```

- [ ] **Step 4: 跟着改一个现有测试的版本号**

`internal/db/shares_test.go` 的 `TestShareMigrationCreatesTables` 断言 `schema_migrations` 的最大版本是 2；迁移 0003 落地后它是 3。函数上方的注释改为：

```go
// 迁移 0002 建了七张表；之后每加一个迁移，这里的版本号都要跟着改（现在是 0003）。
```

函数末尾的断言改为：

```go
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 3 {
		t.Errorf("schema 版本 = %d, %v；want 3", version, err)
	}
```

- [ ] **Step 5: 跑测试确认通过**

Run: `go test ./internal/db/ -run 'TestCollabMigration|TestMigrate|TestShareMigration' -count=1`
Expected: PASS（三组迁移测试都过：新表在、重复执行幂等、分享七表不受影响）

- [ ] **Step 6: Commit**

```bash
git add internal/db/migrations/0003_collab.sql internal/db/collab_test.go internal/db/shares_test.go
git commit -m "feat(collab): migration 0003 — projects, tasks, sessions, comments, attachments, events"
```

---

### Task 2: 项目谓词与会话谓词的第四分支

**Files:**
- Modify: `internal/db/acl.go`
- Test: `internal/db/collab_test.go`（追加）

- [ ] **Step 1: 写失败的测试**

追加到 `internal/db/collab_test.go`（import 改为 `"strings"`、`"testing"`、`"time"`）：

```go
// 占位符个数必须等于 Args 函数展开后的参数个数——否则运行时才报错。
// 三条谓词各一条断言，改了 SQL 忘了改 Args 会在这里先红。
func TestPredicatePlaceholdersMatchArgs(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		args func(string) []any
	}{
		{"TranscriptCanSeeSQL", TranscriptCanSeeSQL, CanSeeArgs},
		{"ProjectCanSeeSQL", ProjectCanSeeSQL, ProjectCanSeeArgs},
		{"TaskCanSeeSQL", TaskCanSeeSQL, TaskCanSeeArgs},
		{"taskAdminSQL", taskAdminSQL, taskAdminArgs},
	}
	for _, c := range cases {
		if got, want := strings.Count(c.sql, "?"), len(c.args("u")); got != want {
			t.Errorf("%s: %d placeholders, %d args", c.name, got, want)
		}
	}
}

// TestConsentBranch 是 D12 的契约：会话关联到任务不扩大可见范围；项目开了「关联即同意」后
// 只对项目成员生效，移出项目或关联被解除即失效；上传者本人与站点 admin 不依赖这个分支。
func TestConsentBranch(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 第一个用户 = 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	peer, _ := d.CreateUser(CreateUserParams{Username: "peer"})
	outsider, _ := d.CreateUser(CreateUserParams{Username: "outsider"})
	now := time.Now().UnixMilli()
	const projectID = "proj-1"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES (?,?,?,?)`, projectID, "门户", now, now)
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, owner.ID, now)
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, peer.ID, now)
	exec(`INSERT INTO tasks (id, project_id, title, created_at, updated_at) VALUES (?,?,?,?,?)`, "T-1", projectID, "任务", now, now)
	repo := d.mustCreateRepo(t, "github.com/o/r")
	tid := d.mustCreateTranscript(t, repo, owner.ID)
	exec(`INSERT INTO task_sessions (task_id, transcript_id, how, created_at) VALUES (?,?,'marker',?)`, "T-1", tid, now)

	sees := func(user string) bool {
		_, err := d.GetTranscriptForUser(user, tid)
		return err == nil
	}
	if sees(peer.ID) {
		t.Fatal("consent off: peer has no repo ACL and must not see")
	}
	if !sees(owner.ID) || !sees(root.ID) {
		t.Fatal("owner and site admin always see")
	}
	exec(`UPDATE projects SET link_consent = 1 WHERE id = ?`, projectID)
	if !sees(peer.ID) {
		t.Fatal("consent on: project member sees")
	}
	if sees(outsider.ID) {
		t.Fatal("consent on: non-member still denied")
	}
	exec(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, peer.ID)
	if sees(peer.ID) {
		t.Fatal("removed from project: must not see")
	}
	exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, projectID, peer.ID, now)
	// 任务被软删除也不收回可见性：SQL 故意没有 k.deleted_at IS NULL（协作设计 §7.2），
	// 收回只靠解除关联。把这条取舍钉死——将来有人「补安全」加过滤，这里先红。
	// 断言时关联必须完好（墓碑会把第四分支整个杀掉，测不到 deleted_at），所以排在墓碑之前。
	exec(`UPDATE tasks SET deleted_at = ? WHERE id = ?`, now, "T-1")
	if !sees(peer.ID) {
		t.Fatal("task recycled must NOT revoke consent-branch visibility (spec §7.2)")
	}
	exec(`UPDATE tasks SET deleted_at = NULL WHERE id = ?`, "T-1")
	exec(`UPDATE task_sessions SET removed_at = ? WHERE task_id = ? AND transcript_id = ?`, now, "T-1", tid)
	if sees(peer.ID) {
		t.Fatal("link removed (tombstone): must not see")
	}
}

func TestProjectRole(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	member, _ := d.CreateUser(CreateUserParams{Username: "member"})
	now := time.Now().UnixMilli()
	const projectID = "proj-1"
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, name, created_at, updated_at) VALUES (?,?,?,?)`, []any{projectID, "门户", now, now}},
		{`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'admin',?)`, []any{projectID, owner.ID, now}},
		{`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'member',?)`, []any{projectID, member.ID, now}},
	} {
		if _, err := d.Exec(stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		user, wantRole string
		wantOK         bool
	}{
		{owner.ID, "admin", true},
		{member.ID, "member", true},
		{root.ID, "admin", true}, // 站点 admin 不是成员，也按 admin 对待（D22）
		{"no-such-user", "", false},
	}
	for _, c := range cases {
		role, ok, err := d.ProjectRole(c.user, projectID)
		if err != nil || role != c.wantRole || ok != c.wantOK {
			t.Errorf("ProjectRole(%s) = %q,%v,%v; want %q,%v", c.user, role, ok, err, c.wantRole, c.wantOK)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run 'TestPredicatePlaceholders|TestConsentBranch|TestProjectRole' -count=1`
Expected: 编译失败，`undefined: ProjectCanSeeSQL`、`undefined: ProjectCanSeeArgs`、`undefined: TaskCanSeeSQL`

- [ ] **Step 3: 改 `internal/db/acl.go`**

把 `TranscriptCanSeeSQL` 与 `CanSeeArgs` 两段整体替换，并在文件末尾追加项目谓词与 `ProjectRole`（`GrantRepoAccess`、`RevokeRepoAccess`、`CanSeeTranscript` 不动）：

```go
// TranscriptCanSeeSQL 是会话可见性的唯一谓词（设计 §5.2）的 WHERE 片段，
// 作用于别名为 t 的 transcripts 表；占位符依次为 userID 四次（用 CanSeeArgs 展开）。
// 本人 || 站点 admin || repo_acl 命中 || 「关联即同意」。
//
// 第四分支（协作设计 §7.2，D12）：会话关联到某个开了 link_consent 的项目的任务，且观看者是
// 该项目的成员。项目没开时它恒为假，行为与加入协作之前完全一致。它只经成员身份生效，
// 没有 admin 分支——admin 已经在第二分支里。
const TranscriptCanSeeSQL = `(t.user_id = ?
	OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin')
	OR EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = ? AND a.repo_id = t.repo_id)
	OR EXISTS (SELECT 1 FROM task_sessions ts
		JOIN tasks k ON k.id = ts.task_id
		JOIN projects p ON p.id = k.project_id AND p.link_consent = 1
		JOIN project_members pm ON pm.project_id = p.id
		WHERE ts.transcript_id = t.id AND ts.removed_at IS NULL AND pm.user_id = ?))`

// CanSeeArgs 展开谓词占位符。
func CanSeeArgs(userID string) []any { return []any{userID, userID, userID, userID} }
```

```go
// ProjectCanSeeSQL 是项目维度的唯一可见性谓词（协作设计 §7.1），作用于别名为 p 的 projects 表。
// 项目成员 || 站点 admin（D22）。新增查询不得另写条件。
const ProjectCanSeeSQL = `(EXISTS (SELECT 1 FROM project_members pm
		WHERE pm.user_id = ? AND pm.project_id = p.id)
 OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin'))`

// ProjectCanSeeArgs 展开 ProjectCanSeeSQL 的占位符。
func ProjectCanSeeArgs(userID string) []any { return []any{userID, userID} }

// TaskCanSeeSQL 是任务维度的唯一可见性谓词：把任务（别名为 k 的 tasks 表）归到项目，
// 再套项目谓词。「谁能看项目」只在 ProjectCanSeeSQL 里定义一次。
const TaskCanSeeSQL = `EXISTS (SELECT 1 FROM projects p
	WHERE p.id = k.project_id AND ` + ProjectCanSeeSQL + `)`

// TaskCanSeeArgs 展开 TaskCanSeeSQL 的占位符。
func TaskCanSeeArgs(userID string) []any { return ProjectCanSeeArgs(userID) }

// taskAdminSQL 是「对任务有管理权」的条件，叠在 TaskCanSeeSQL 之上，不是另一条可见性谓词：
// 任务的创建者、所在项目的管理员、站点 admin。删任务、恢复任务、回收站可见性、删他人的评论
// 与附件、解除他人的关联都用它。
const taskAdminSQL = `(k.created_by = ?
 OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.user_id = ? AND pm.project_id = k.project_id AND pm.role = 'admin')
 OR EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin'))`

// taskAdminArgs 展开 taskAdminSQL 的占位符。
func taskAdminArgs(userID string) []any { return []any{userID, userID, userID} }

// ProjectRole 返回 userID 对项目的管理角色：项目管理员与站点 admin 都是 "admin"，普通成员
// "member"。ok 为 false 表示两者都不是（不是成员，或项目不存在）。站点 admin 的判定与项目
// 是否存在无关（不查 projects 表）；调用方必须已解析过项目（例如先过 GetProjectForUser）。
func (d *DB) ProjectRole(userID, projectID string) (role string, ok bool, err error) {
	var siteRole string
	err = d.QueryRow(`SELECT role FROM users WHERE id = ?`, userID).Scan(&siteRole)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if err == nil && siteRole == "admin" {
		return "admin", true, nil
	}
	var memberRole string
	err = d.QueryRow(`SELECT role FROM project_members WHERE user_id = ? AND project_id = ?`, userID, projectID).Scan(&memberRole)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return memberRole, true, nil
}
```

`acl.go` 现在没有 import 块。在 `package db` 之后、第一个函数之前加上：

```go
import (
	"database/sql"
	"errors"
)
```

- [ ] **Step 4: 跑数据层全部测试确认通过**

Run: `go test ./internal/db/ -count=1`
Expected: PASS。重点是 `TestCanSee`（原有 ACL 行为不变）与三个新测试。如果 `TestCanSee` 之外的现有测试有编译错误指向 `CanSeeArgs` 的调用，说明那里手写了参数——改成经 `CanSeeArgs` 展开，不要在别处补第四个参数。

- [ ] **Step 5: 跑 API 包确认 6 处调用点自动跟上**

Run: `go test ./internal/api/ -run 'TestListTranscriptsACL|TestStatsOverview|TestBlobMediaTypeHardening|TestIngest' -count=1`
Expected: PASS（调用点都经 `CanSeeArgs` 展开，不需要改）

- [ ] **Step 6: Commit**

```bash
git add internal/db/acl.go internal/db/collab_test.go
git commit -m "feat(collab): project predicates and consent branch of TranscriptCanSeeSQL"
```

---

### Task 3: `internal/task` 的 wire 类型与校验

**Files:**
- Create: `internal/task/types.go`、`internal/task/validate.go`
- Test: `internal/task/validate_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/task/validate_test.go`：

```go
package task

import (
	"strings"
	"testing"
)

func pstr(s string) *string         { return &s }
func pstatus(s Status) *Status      { return &s }
func pprio(p Priority) *Priority    { return &p }
func plabels(ls []string) *[]string { return &ls }

func TestStatusAndPriority(t *testing.T) {
	if len(Statuses) != 4 || Statuses[0] != StatusTodo || Statuses[3] != StatusDone {
		t.Fatalf("Statuses = %v", Statuses)
	}
	for _, s := range Statuses {
		if !s.Valid() {
			t.Errorf("%q should be valid", s)
		}
	}
	if Status("later").Valid() || Priority("top").Valid() {
		t.Error("unknown values must be invalid")
	}
	for _, p := range []Priority{PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent} {
		if !p.Valid() {
			t.Errorf("%q should be valid", p)
		}
	}
}

func TestTaskUpdateValidate(t *testing.T) {
	long := strings.Repeat("字", MaxBodyLen+1)
	cases := []struct {
		name      string
		in        TaskUpdate
		required  bool
		wantField string // 第一个错误所在的字段；空串表示应通过
	}{
		{"ok", TaskUpdate{Title: pstr("标题")}, true, ""},
		{"title required on create", TaskUpdate{}, true, "title"},
		{"title blank", TaskUpdate{Title: pstr("  ")}, true, "title"},
		{"title too long", TaskUpdate{Title: pstr(strings.Repeat("字", MaxTitleLen+1))}, true, "title"},
		{"title counts runes not bytes", TaskUpdate{Title: pstr(strings.Repeat("字", MaxTitleLen))}, true, ""},
		{"body too long", TaskUpdate{Title: pstr("t"), Body: &long}, true, "body"},
		{"acceptance too long", TaskUpdate{Title: pstr("t"), Acceptance: &long}, true, "acceptance"},
		{"unknown status", TaskUpdate{Title: pstr("t"), Status: pstatus("later")}, true, "status"},
		{"unknown priority", TaskUpdate{Title: pstr("t"), Priority: pprio("top")}, true, "priority"},
		{"too many labels", TaskUpdate{Title: pstr("t"), Labels: plabels(make([]string, MaxLabels+1))}, true, "labels"},
		{"empty label", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{" ", "x"})}, true, "labels"},
		{"duplicate label", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{"a", "a"})}, true, "labels"},
		{"label too long", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{strings.Repeat("l", MaxLabelLen+1)})}, true, "labels"},
		{"deliverable without path", TaskUpdate{Title: pstr("t"), Deliverables: &[]Deliverable{{Note: "只有说明"}}}, true, "deliverables"},
		{"branch too long", TaskUpdate{Title: pstr("t"), Branch: pstr(strings.Repeat("b", MaxBranchLen+1))}, true, "branch"},
		{"patch without title is fine", TaskUpdate{Branch: pstr("main")}, false, ""},
	}
	for _, c := range cases {
		errs := c.in.Validate(c.required)
		if c.wantField == "" {
			if len(errs) != 0 {
				t.Errorf("%s: unexpected errors %+v", c.name, errs)
			}
			continue
		}
		if len(errs) == 0 || errs[0].Field != c.wantField {
			t.Errorf("%s: got %+v, want first error on %q", c.name, errs, c.wantField)
		}
	}
}

func TestTaskUpdateDeliverableCount(t *testing.T) {
	many := make([]Deliverable, MaxDeliverables+1)
	in := TaskUpdate{Title: pstr("t"), Deliverables: &many} // Validate 是指针方法，不能直接在字面量上调用
	errs := in.Validate(true)
	if len(errs) == 0 || errs[0].Field != "deliverables" {
		t.Errorf("got %+v", errs)
	}
}

func TestProjectUpdateValidate(t *testing.T) {
	cases := []struct {
		name      string
		in        ProjectUpdate
		required  bool
		wantField string
	}{
		{"ok", ProjectUpdate{Name: pstr("门户")}, true, ""},
		{"name required on create", ProjectUpdate{}, true, "name"},
		{"name blank", ProjectUpdate{Name: pstr(" ")}, true, "name"},
		{"name too long", ProjectUpdate{Name: pstr(strings.Repeat("n", MaxProjectNameLen+1))}, true, "name"},
		{"goal too long", ProjectUpdate{Name: pstr("p"), Goal: pstr(strings.Repeat("g", MaxGoalLen+1))}, true, "goal"},
		{"patch only consent", ProjectUpdate{LinkConsent: pbool(true)}, false, ""},
	}
	for _, c := range cases {
		errs := c.in.Validate(c.required)
		if c.wantField == "" {
			if len(errs) != 0 {
				t.Errorf("%s: unexpected errors %+v", c.name, errs)
			}
			continue
		}
		if len(errs) == 0 || errs[0].Field != c.wantField {
			t.Errorf("%s: got %+v, want first error on %q", c.name, errs, c.wantField)
		}
	}
}

func pbool(b bool) *bool { return &b }

func TestValidateCommentAndRoleAndLabels(t *testing.T) {
	if errs := ValidateComment("好的"); len(errs) != 0 {
		t.Errorf("plain comment: %+v", errs)
	}
	if errs := ValidateComment("  "); len(errs) == 0 {
		t.Error("blank comment must fail")
	}
	if errs := ValidateComment(strings.Repeat("c", MaxCommentLen+1)); len(errs) == 0 || errs[0].Field != "body" {
		t.Errorf("long comment: %+v", errs)
	}
	if !ValidRole("member") || !ValidRole("admin") || ValidRole("owner") {
		t.Error("ValidRole")
	}
	got := NormalizeLabels([]string{" a ", "", "b", "a", "b "})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("NormalizeLabels = %q", got)
	}
	if got := NormalizeLabels(nil); got == nil || len(got) != 0 {
		t.Errorf("NormalizeLabels(nil) = %q, want empty non-nil slice", got)
	}
}

func TestValidationErrorsImplementsError(t *testing.T) {
	var err error = ValidationErrors{{Field: "title", Reason: "required"}}
	if err == nil || err.Error() != "task: title: required" {
		t.Errorf("Error() = %v", err)
	}
	if len(ValidationErrors{}.Error()) == 0 {
		t.Error("empty errors should still produce a message")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/task/ -count=1`
Expected: FAIL，`could not import lumen/internal/task`（包还不存在）或 `undefined: Status`

- [ ] **Step 3: 写类型**

`internal/task/types.go`：

```go
// Package task 是协作子系统 wire 类型的唯一来源（设计文档 2026-12-03-lumen-collaboration-design.md
// §5.2），并承载不依赖数据库的纯逻辑：字段校验、任务标记语法、简报渲染。
//
// 它是叶子包，只依赖标准库：internal/transcript 为了识别任务标记要引用它，不能再反过来。
package task

import "encoding/json"

type Status string

const (
	StatusTodo   Status = "todo"
	StatusDoing  Status = "doing"
	StatusPaused Status = "paused"
	StatusDone   Status = "done"
)

// Statuses 是流转状态的固定顺序（看板的四列）。
var Statuses = []Status{StatusTodo, StatusDoing, StatusPaused, StatusDone}

func (s Status) Valid() bool {
	return s == StatusTodo || s == StatusDoing || s == StatusPaused || s == StatusDone
}

type Priority string

const (
	PriorityLow    Priority = "low"
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
	PriorityUrgent Priority = "urgent"
)

func (p Priority) Valid() bool {
	return p == PriorityLow || p == PriorityNormal || p == PriorityHigh || p == PriorityUrgent
}

// Deliverable 是声明的交付物：路径与命名必须写明（设计文档 §9.2）。
type Deliverable struct {
	Path string `json:"path"`
	Note string `json:"note,omitempty"`
}

// UserRef 是对用户的公开引用，项目成员之间可见（处理人、创建者、评论作者）。
// 会话的 owner 不走它——那边按惯例不外露内部 id。
type UserRef struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

type RepoRef struct {
	ID   string `json:"id"`
	Repo string `json:"repo"`
}

// TaskSummary 是列表与看板用的摘要：不含正文、验收标准与交付物声明。
// SessionCount / LastActivityAt / Sources 是读取时算出来的派生字段，不落列。
type TaskSummary struct {
	ID             string   `json:"id"`
	ProjectID      string   `json:"projectId"`
	ProjectName    string   `json:"projectName"`
	Title          string   `json:"title"`
	Status         Status   `json:"status"`
	Priority       Priority `json:"priority"`
	Labels         []string `json:"labels"`
	Assignee       *UserRef `json:"assignee"`
	Repo           *RepoRef `json:"repo"`
	Branch         string   `json:"branch"`
	DueAt          *int64   `json:"dueAt"`
	CreatedBy      *UserRef `json:"createdBy"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
	DoneAt         *int64   `json:"doneAt"`
	DeletedAt      *int64   `json:"deletedAt"`
	SessionCount   int      `json:"sessionCount"`
	LastActivityAt int64    `json:"lastActivityAt"`
	Sources        []string `json:"sources"`
}

// Task 是任务全文：摘要加正文三字段。
type Task struct {
	TaskSummary
	Body         string        `json:"body"`
	Acceptance   string        `json:"acceptance"`
	Deliverables []Deliverable `json:"deliverables"`
}

type Comment struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"taskId"`
	Author    *UserRef `json:"author"`
	Body      string   `json:"body"`
	CreatedAt int64    `json:"createdAt"`
	EditedAt  *int64   `json:"editedAt"`
}

type Attachment struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"taskId"`
	SHA256    string   `json:"sha256"`
	Name      string   `json:"name"`
	MediaType string   `json:"mediaType"`
	Size      int64    `json:"size"`
	Uploader  *UserRef `json:"uploader"`
	CreatedAt int64    `json:"createdAt"`
}

// SessionLink 是任务页里一条关联会话的摘要。TranscriptID 是 transcripts 的行 id（详情页路径
// /t/<id>），SessionID 是 agent 自己的会话 id。How 取 marker / manual / mcp。
type SessionLink struct {
	TranscriptID string  `json:"transcriptId"`
	SessionID    string  `json:"sessionId"`
	Source       string  `json:"source"`
	Username     string  `json:"username"`
	Model        *string `json:"model"`
	Cwd          *string `json:"cwd"`
	MessageCount int     `json:"messageCount"`
	CreatedAt    int64   `json:"createdAt"`
	UpdatedAt    int64   `json:"updatedAt"`
	How          string  `json:"how"`
	LinkedAt     int64   `json:"linkedAt"`
}

// Event 是动态的一行。Data 按 Kind 不同（设计文档 §6.3），前端按需解析。
type Event struct {
	ID        string          `json:"id"`
	ProjectID string          `json:"projectId"`
	TaskID    *string         `json:"taskId"`
	TaskTitle *string         `json:"taskTitle"`
	Actor     *UserRef        `json:"actor"`
	Kind      string          `json:"kind"`
	Data      json.RawMessage `json:"data"`
	CreatedAt int64           `json:"createdAt"`
}

// ACLGap 告诉项目管理员：这个成员对这个项目仓库有没有仓库 ACL。D12 默认下，没有 ACL 的成员
// 看不到关联会话的内容——不摆出来，成员会以为功能坏了（设计文档 §7.6）。
type ACLGap struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Repo     string `json:"repo"`
	HasACL   bool   `json:"hasAcl"`
}

type Member struct {
	UserRef
	Role    string `json:"role"` // admin / member
	AddedAt int64  `json:"addedAt"`
}

type ProjectSummary struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Role        string         `json:"role"` // admin / member / site_admin
	Counts      map[Status]int `json:"counts"`
	ArchivedAt  *int64         `json:"archivedAt"`
	UpdatedAt   int64          `json:"updatedAt"`
}

type Project struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Goal        string         `json:"goal"`
	LinkConsent bool           `json:"linkConsent"`
	Role        string         `json:"role"` // 调用者的角色：admin / member
	Members     []Member       `json:"members"`
	Repos       []RepoRef      `json:"repos"`
	Counts      map[Status]int `json:"counts"`
	ACLGaps     []ACLGap       `json:"aclGaps,omitempty"` // 只给项目管理员与站点 admin
	CreatedAt   int64          `json:"createdAt"`
	UpdatedAt   int64          `json:"updatedAt"`
	ArchivedAt  *int64         `json:"archivedAt"`
}

// ProjectUpdate 是创建与修改项目共用的输入：缺省（nil）不改，创建时 Name 必填。
type ProjectUpdate struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Goal        *string `json:"goal"`
	LinkConsent *bool   `json:"linkConsent"`
}

// TaskUpdate 是创建与修改任务共用的输入：缺省（nil）不改；AssigneeID / RepoID / Branch /
// DueAt 传空值（空串或 0）表示清空。经 lumen mcp 只允许改 Status / AssigneeID / Priority /
// DueAt / Branch，其余字段走网页——那是 MCP 计划里的限制，这里不设。
type TaskUpdate struct {
	Title        *string        `json:"title"`
	Body         *string        `json:"body"`
	Acceptance   *string        `json:"acceptance"`
	Deliverables *[]Deliverable `json:"deliverables"`
	Status       *Status        `json:"status"`
	Priority     *Priority      `json:"priority"`
	Labels       *[]string      `json:"labels"`
	AssigneeID   *string        `json:"assigneeId"`
	RepoID       *string        `json:"repoId"`
	Branch       *string        `json:"branch"`
	DueAt        *int64         `json:"dueAt"`
}
```

- [ ] **Step 4: 写校验**

`internal/task/validate.go`：

```go
package task

import (
	"strings"
	"unicode/utf8"
)

// 字段上限（协作设计 §14）。长度一律按字符数（rune）算，不按字节。
const (
	MaxTitleLen       = 200
	MaxBodyLen        = 20000
	MaxCommentLen     = 10000
	MaxLabels         = 10
	MaxLabelLen       = 30
	MaxDeliverables   = 50
	MaxDeliverableLen = 500
	MaxBranchLen      = 200
	MaxProjectNameLen = 100
	MaxGoalLen        = 20000
)

// ValidationError 指出一个字段的问题。Reason 是给开发者看的英文短句，界面按 Field 定位。
type ValidationError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type ValidationErrors []ValidationError

func (e ValidationErrors) Error() string {
	if len(e) == 0 {
		return "task: validation failed"
	}
	return "task: " + e[0].Field + ": " + e[0].Reason
}

type validator struct{ errs ValidationErrors }

func (v *validator) add(field, reason string) {
	v.errs = append(v.errs, ValidationError{Field: field, Reason: reason})
}

// checkLen：min > 0 时空白串算缺失。
func (v *validator) checkLen(field, s string, min, max int) {
	if min > 0 && strings.TrimSpace(s) == "" {
		v.add(field, "required")
		return
	}
	if n := utf8.RuneCountInString(s); n < min {
		v.add(field, "too short")
	} else if n > max {
		v.add(field, "too long")
	}
}

func (v *validator) labels(labels []string) {
	if len(labels) > MaxLabels {
		v.add("labels", "too many")
	}
	seen := map[string]bool{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			v.add("labels", "empty label")
		case utf8.RuneCountInString(l) > MaxLabelLen:
			v.add("labels", "label too long")
		case seen[l]:
			v.add("labels", "duplicate label")
		}
		seen[l] = true
	}
}

func (v *validator) deliverables(ds []Deliverable) {
	if len(ds) > MaxDeliverables {
		v.add("deliverables", "too many")
	}
	for _, d := range ds {
		v.checkLen("deliverables", d.Path, 1, MaxDeliverableLen)
		v.checkLen("deliverables", d.Note, 0, MaxDeliverableLen)
	}
}

// Validate 校验被设置的字段。required 为 true（创建）时 Title 必填。
func (u *TaskUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Title != nil {
		v.checkLen("title", *u.Title, 1, MaxTitleLen)
	} else if required {
		v.add("title", "required")
	}
	if u.Body != nil {
		v.checkLen("body", *u.Body, 0, MaxBodyLen)
	}
	if u.Acceptance != nil {
		v.checkLen("acceptance", *u.Acceptance, 0, MaxBodyLen)
	}
	if u.Deliverables != nil {
		v.deliverables(*u.Deliverables)
	}
	if u.Status != nil && !u.Status.Valid() {
		v.add("status", "unknown status")
	}
	if u.Priority != nil && !u.Priority.Valid() {
		v.add("priority", "unknown priority")
	}
	if u.Labels != nil {
		v.labels(*u.Labels)
	}
	if u.Branch != nil {
		v.checkLen("branch", *u.Branch, 0, MaxBranchLen)
	}
	return v.errs
}

// Validate 校验被设置的字段。required 为 true（创建）时 Name 必填。
func (u *ProjectUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxProjectNameLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxGoalLen)
	}
	if u.Goal != nil {
		v.checkLen("goal", *u.Goal, 0, MaxGoalLen)
	}
	return v.errs
}

// ValidateComment 校验评论正文。
func ValidateComment(body string) ValidationErrors {
	v := &validator{}
	v.checkLen("body", body, 1, MaxCommentLen)
	return v.errs
}

// ValidRole 判断是不是项目成员角色的合法取值。
func ValidRole(role string) bool { return role == "admin" || role == "member" }

// NormalizeLabels 去空白、去空、去重，保持首次出现的顺序；结果永不为 nil，便于序列化成 []。
func NormalizeLabels(labels []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}
```

- [ ] **Step 5: 跑测试确认通过**

Run: `gofmt -l internal/task && go vet ./internal/task/ && go test ./internal/task/ -count=1`
Expected: `gofmt -l` 无输出；PASS

`types.go` 里结构体字段的对齐交给 gofmt。如果 `gofmt -l` 列出了文件，运行 `gofmt -w internal/task` 后重跑。

- [ ] **Step 6: Commit**

```bash
git add internal/task/types.go internal/task/validate.go internal/task/validate_test.go
git commit -m "feat(collab): internal/task wire types and validation"
```

---

### Task 4: 标记语法、附件上限与文件名清理、附件闸门

标记的语法定义在 `internal/task`（叶子包），`internal/transcript` 在下一个任务里引用它。附件闸门只有一份实现，放在规则的所在地 `internal/redact`。

**Files:**
- Create: `internal/task/marker.go`、`internal/task/attach.go`
- Create: `internal/redact/attach.go`
- Test: `internal/task/marker_test.go`、`internal/task/attach_test.go`、`internal/redact/attach_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/task/marker_test.go`：

```go
package task

import (
	"testing"
)

func TestValidID(t *testing.T) {
	cases := map[string]bool{
		"T-1": true, "T-123": true, "T-999999999": true,
		"t-1": false, "T-0": false, "T-01": false, "T-1234567890": false,
		"T-": false, "T-1a": false, " T-1": false, "": false,
	}
	for id, want := range cases {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestNeutralize(t *testing.T) {
	got := Neutralize("参考 [lumen-task:T-5] 与 [lumen-task:T-6]")
	if got != "参考 [lumen task:T-5] 与 [lumen task:T-6]" {
		t.Errorf("Neutralize = %q", got)
	}
	if MarkerRe.MatchString(got) {
		t.Error("neutralized text must not match MarkerRe")
	}
	if got := Neutralize("没有标记"); got != "没有标记" {
		t.Errorf("text without markers changed: %q", got)
	}
	if again := Neutralize(got); again != got {
		t.Errorf("Neutralize must be idempotent: %q -> %q", got, again)
	}
}

func TestMarker(t *testing.T) {
	if got := Marker("T-5"); got != "[lumen-task:T-5]" {
		t.Errorf("Marker = %q", got)
	}
	m := MarkerRe.FindStringSubmatch("前言 [lumen-task:T-5] 后记")
	if len(m) != 2 || m[1] != "T-5" {
		t.Errorf("capture = %q", m)
	}
	if MarkerRe.MatchString("[LUMEN-TASK:T-5]") {
		t.Error("marker matching is case-sensitive")
	}
	if !MarkerRe.MatchString("第一行\n[lumen-task:T-5]\n下一行") {
		t.Error("marker must match on any line")
	}
}
```

`internal/task/attach_test.go`：

```go
package task

import (
	"strings"
	"testing"
)

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		"report.pdf":                      "report.pdf",
		`C:\Users\x\报告.pdf`:               "报告.pdf",
		"../../etc/passwd":                "passwd",
		"a\x00b.txt":                      "ab.txt",
		"":                                "attachment",
		".":                               "attachment",
		"..":                              "attachment",
		"...":                             "attachment",
		"///":                             "attachment",
		"   ":                             "attachment",
		"\x00\t":                          "attachment",
		strings.Repeat("长", 300) + ".txt": strings.Repeat("长", 200),
	}
	for in, want := range cases {
		if got := CleanFileName(in); got != want {
			t.Errorf("CleanFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
```

`internal/redact/attach_test.go`：

```go
package redact

import (
	"strings"
	"testing"
)

func TestCheckAttachment(t *testing.T) {
	if r := CheckAttachment("prod/.env", []byte("x\n")); r == nil || r.Line != 0 {
		t.Fatalf("sensitive file name: %+v", r)
	}
	r := CheckAttachment("notes.md", []byte("line1\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\n"))
	if r == nil || r.Line != 2 {
		t.Fatalf("secret pattern: %+v", r)
	}
	if strings.Contains(r.Reason, "sk-ant") {
		t.Fatalf("reason leaks the secret value: %q", r.Reason)
	}
	// 两处命中时报告第一处
	r = CheckAttachment("notes.md", []byte("api_key = \"sk-ant-abcdefghijklmnopqrst\"\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\n"))
	if r == nil || r.Line != 1 {
		t.Fatalf("first hit wins: %+v", r)
	}
	if r := CheckAttachment("main.go", []byte("package main\n")); r != nil {
		t.Fatalf("clean file rejected: %+v", r)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/task/ ./internal/redact/ -run 'TestValidID|TestNeutralize|TestMarker|TestCleanFileName|TestCheckAttachment' -count=1`
Expected: 编译失败，`undefined: ValidID`、`undefined: CleanFileName`、`undefined: CheckAttachment`

- [ ] **Step 3: 写标记语法**

`internal/task/marker.go`：

```go
package task

import "regexp"

// MarkerRe 匹配任务标记 [lumen-task:T-<n>]（协作设计 §8.1）。区分大小写。
// 捕获组比 ValidID 宽（`T-0`、`T-01` 也匹配）——它是自由文本的扫描器；凡是从标记或
// 外部输入里取出 id 使用的代码，必须再过一次 ValidID。
//
// 标记必须单行、自身完整、不依赖所在位置——Codex 会折叠用户消息里的空白，Claude Code 的
// 斜杠命令消息可能排在会话末尾（阶段 0 的 S-A 验证）。语法定义在这里、只此一份：
// transcript.TaskMarkers 用它识别，Brief 用 Marker 生成、用 Neutralize 中和。
var MarkerRe = regexp.MustCompile(`\[lumen-task:(T-[0-9]{1,9})\]`)

var idRe = regexp.MustCompile(`^T-[1-9][0-9]{0,8}$`)

// ValidID 判断字符串是不是一个合法的任务 id（`T-` 加一个不超过 9 位、不带前导零的数）。
func ValidID(id string) bool { return idRe.MatchString(id) }

// Marker 返回任务 id 对应的标记：简报的首行、lumen mcp 写操作的返回文本都用它。
func Marker(id string) string { return "[lumen-task:" + id + "]" }

// Neutralize 把文本里的标记改成无法匹配的写法，用于简报渲染：成员在标题或正文里引用了
// 另一个任务，一份简报不能连到两个任务。
func Neutralize(s string) string {
	return MarkerRe.ReplaceAllString(s, "[lumen task:$1]")
}
```

- [ ] **Step 4: 写附件上限与文件名清理**

`internal/task/attach.go`：

```go
package task

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// 附件上限（协作设计 §10.3）。网页上传与 lumen mcp 的 task_attach 两端共用。
const (
	MaxAttachmentBytes = 10 << 20 // 单个文件
	MaxAttachmentTotal = 50 << 20 // 单个任务合计
	MaxAttachments     = 100      // 单个任务最多几个
)

// CleanFileName 得到一个可以安全展示与下载的文件名：去掉路径部分与控制字符，限制长度。
// 反斜杠先换成斜杠，Windows 与 Unix 的路径写法都能剥干净。
// 只做路径层的安全。Windows 保留设备名（CON、NUL）、结尾的点与空格、RTL 控制字符都保留：
// 这个名字只用于展示与下载（Content-Disposition 带引号、界面经 React 转义），不参与拼路径。
func CleanFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	// 剩下的全是分隔符、点或空白也算「没有可用名字」（`///`、`   `、`...`）。
	if strings.Trim(name, " ./\\") == "" {
		return "attachment"
	}
	return name
}
```

- [ ] **Step 5: 写附件闸门**

`internal/redact/attach.go`：

```go
package redact

// AttachmentRejection 是附件被闸门拒绝的原因。只报规则与行号，绝不回显内容。
type AttachmentRejection struct {
	Reason string `json:"reason"`
	Line   int    `json:"line,omitempty"`
}

// CheckAttachment 是任务附件的脱敏闸门（协作设计 §10.3）：文件名命中敏感文件规则时整个文件
// 拒绝（Line 为 0），否则按行跑密钥正则，报告第一处命中的行号。
//
// 两处调用、一份实现：网页上传在服务端过；lumen mcp 的 task_attach 在客户端先过一遍，
// 密钥不离开本机。通过时返回 nil。
func CheckAttachment(name string, data []byte) *AttachmentRejection {
	hits := MatchFileBytes(name, data)
	if len(hits) == 0 {
		return nil
	}
	return &AttachmentRejection{Reason: hits[0].Reason, Line: hits[0].Line}
}
```

- [ ] **Step 6: 跑测试确认通过**

Run: `gofmt -l internal/task internal/redact && go vet ./internal/task/ ./internal/redact/ && go test ./internal/task/ ./internal/redact/ -count=1`
Expected: `gofmt -l` 无输出；两个包全部 PASS（redact 的现有测试不受影响——闸门只是包了一层）

- [ ] **Step 7: Commit**

```bash
git add internal/task/marker.go internal/task/attach.go internal/task/marker_test.go internal/task/attach_test.go internal/redact/attach.go internal/redact/attach_test.go
git commit -m "feat(collab): task marker grammar, attachment limits, attachment redact gate"
```

---

### Task 5: `transcript.TaskMarkers` 与三家解析器的夹具测试

这是 spec §17 的 T2，也是把 S-A 的结论固化成永久测试。S-A 当时只验证了「标记在用户消息里」；本任务补上另一半——agent 回复里的标记。

**Files:**
- Create: `internal/transcript/taskmarker.go`
- Test: `internal/transcript/taskmarker_test.go`（外部测试包 `transcript_test`，才能 import 三个解析器子包）

- [ ] **Step 1: 写失败的测试**

`internal/transcript/taskmarker_test.go`：

```go
package transcript_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
	"lumen/internal/transcript/zcode"
	"lumen/internal/transcript/zcode/zcodetest"
)

const marker = "[lumen-task:T-123]"

// ---- 单元：直接喂 []Message ----

func TestTaskMarkersUnit(t *testing.T) {
	msg := func(ty transcript.MessageType, text string) transcript.Message {
		return transcript.Message{Type: ty, Text: text}
	}
	cases := []struct {
		name string
		msgs []transcript.Message
		want []string
	}{
		{"empty", nil, nil},
		{"user text", []transcript.Message{msg(transcript.MsgUser, marker+" 做这个")}, []string{"T-123"}},
		{"agent text", []transcript.Message{msg(transcript.MsgAgent, "已完成 "+marker)}, []string{"T-123"}},
		{
			"command carrying the marker",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "run",
				Input: json.RawMessage(`{"name":"run","args":"` + marker + `"}`)}},
			[]string{"T-123"},
		},
		{
			"reserved lumen-task command takes a bare id",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "lumen-task",
				Input: json.RawMessage(`{"name":"lumen-task","args":"T-123"}`)}},
			[]string{"T-123"},
		},
		{
			"other command with a bare id is ignored",
			[]transcript.Message{{Type: transcript.MsgCommand, Text: "deploy",
				Input: json.RawMessage(`{"name":"deploy","args":"T-123"}`)}},
			nil,
		},
		{"thinking is ignored", []transcript.Message{msg(transcript.MsgThinking, marker)}, nil},
		{
			"tool input and output are ignored",
			[]transcript.Message{{Type: transcript.MsgToolCall,
				Input:  json.RawMessage(`{"content":"` + marker + `"}`),
				Output: json.RawMessage(`"` + marker + `"}`)}},
			nil,
		},
		{"compaction summary is ignored", []transcript.Message{msg(transcript.MsgCompactionSummary, marker)}, nil},
		{
			"ordered by first appearance and deduped",
			[]transcript.Message{msg(transcript.MsgUser, "[lumen-task:T-2] 然后 [lumen-task:T-1] 再 [lumen-task:T-2]")},
			[]string{"T-2", "T-1"},
		},
		{"case variant is ignored", []transcript.Message{msg(transcript.MsgUser, "[LUMEN-TASK:T-1]")}, nil},
		{"leading zero is ignored", []transcript.Message{msg(transcript.MsgUser, "[lumen-task:T-01]")}, nil},
		{"marker in the middle of a long message", []transcript.Message{msg(transcript.MsgUser, strings.Repeat("闲聊。\n", 40)+marker)}, []string{"T-123"}},
		{
			"same id in user and agent counts once",
			[]transcript.Message{msg(transcript.MsgUser, marker), msg(transcript.MsgAgent, marker)},
			[]string{"T-123"},
		},
	}
	for _, c := range cases {
		if got := transcript.TaskMarkers(c.msgs); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: TaskMarkers = %q, want %q", c.name, got, c.want)
		}
	}
}

// ---- 夹具：标记经三家解析器后仍读得到 ----

// withFixtureLines 读夹具并逐行交给 edit；edit 返回 true 的行用改过的对象重新编码，其余行原样保留。
func withFixtureLines(t *testing.T, name string, edit func(line map[string]any) bool) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if edit(obj) {
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			line = b
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func convertClaude(t *testing.T, data []byte) []transcript.Message {
	t.Helper()
	res, err := claudecode.Convert(data, claudecode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func convertCodex(t *testing.T, data []byte) []transcript.Message {
	t.Helper()
	res, err := codex.Convert(data, codex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func assertMarked(t *testing.T, msgs []transcript.Message, want string) {
	t.Helper()
	if got := transcript.TaskMarkers(msgs); len(got) != 1 || got[0] != want {
		t.Fatalf("TaskMarkers = %q, want [%s]", got, want)
	}
}

// codexIgnorable 是 Codex 解析器会整条丢弃的用户消息前缀；标记不能放在这些消息里。
var codexIgnorable = []string{"<user_instructions", "<environment_context", "# AGENTS.md instructions for"}

func TestTaskMarkersClaudeCodeUser(t *testing.T) {
	done := false
	data := withFixtureLines(t, "crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "user" {
			return false
		}
		m, _ := obj["message"].(map[string]any)
		content, _ := m["content"].(string)
		if content == "" {
			return false
		}
		m["content"] = marker + " " + content
		done = true
		return true
	})
	if !done {
		t.Fatal("crud.jsonl has no user message with string content")
	}
	assertMarked(t, convertClaude(t, data), "T-123")
}

func TestTaskMarkersClaudeCodeAgent(t *testing.T) {
	done := false
	data := withFixtureLines(t, "crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "assistant" {
			return false
		}
		m, _ := obj["message"].(map[string]any)
		blocks, _ := m["content"].([]any)
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if text, _ := block["text"].(string); text != "" {
				block["text"] = marker + " 我开始处理。"
				done = true
				return true
			}
		}
		return false
	})
	if !done {
		t.Fatal("crud.jsonl has no assistant text block")
	}
	assertMarked(t, convertClaude(t, data), "T-123")
}

func TestTaskMarkersCodexUser(t *testing.T) {
	done := false
	data := withFixtureLines(t, "codex-crud.jsonl", func(obj map[string]any) bool {
		if done || obj["type"] != "response_item" {
			return false
		}
		payload, _ := obj["payload"].(map[string]any)
		if payload["type"] != "message" || payload["role"] != "user" {
			return false
		}
		content, _ := payload["content"].([]any)
		if len(content) == 0 {
			return false
		}
		first, _ := content[0].(map[string]any)
		text, _ := first["text"].(string)
		for _, prefix := range codexIgnorable {
			if strings.HasPrefix(text, prefix) {
				return false
			}
		}
		first["text"] = marker + " " + text
		done = true
		return true
	})
	if !done {
		t.Fatal("codex-crud.jsonl has no real user message")
	}
	assertMarked(t, convertCodex(t, data), "T-123")
}

// agent 的回复在 Codex 的夹具里有两种落点（event_msg 的 agent_message、response_item 的
// assistant message）。解析器读哪一种以实现为准，所以两处都写上标记。
func TestTaskMarkersCodexAgent(t *testing.T) {
	changed := 0
	data := withFixtureLines(t, "codex-crud.jsonl", func(obj map[string]any) bool {
		payload, _ := obj["payload"].(map[string]any)
		switch {
		case obj["type"] == "event_msg" && payload["type"] == "agent_message":
			if text, _ := payload["message"].(string); text != "" {
				payload["message"] = marker + " " + text
				changed++
				return true
			}
		case obj["type"] == "response_item" && payload["type"] == "message" && payload["role"] == "assistant":
			content, _ := payload["content"].([]any)
			for _, b := range content {
				block, _ := b.(map[string]any)
				if text, _ := block["text"].(string); text != "" {
					block["text"] = marker + " " + text
					changed++
				}
			}
			if len(content) > 0 {
				return true
			}
		}
		return false
	})
	if changed == 0 {
		t.Fatal("codex-crud.jsonl has no agent text to mark")
	}
	msgs := convertCodex(t, data)
	assertMarked(t, msgs, "T-123")
	for _, m := range msgs {
		if m.Type == transcript.MsgAgent {
			return // 夹具里确实有 agent 正文，不是靠别的消息类型蒙对的
		}
	}
	t.Fatal("converted transcript has no agent message")
}

// zcodeMarked 用合成库造一个会话：一条真实提问、一条 agent 回复。
func zcodeMarked(t *testing.T, userText, agentText string) []transcript.Message {
	t.Helper()
	const ts = int64(1_700_000_000_000)
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts+9000, false)
	add := func(id, role string, offset int64, extra string, parts ...string) {
		zcodetest.InsertMessage(t, dbPath, id, "s1", ts+offset,
			`{"role":"`+role+`","time":{"created":`+strconv.FormatInt(ts+offset, 10)+`}`+extra+`}`)
		for i, p := range parts {
			zcodetest.InsertPart(t, dbPath, id+"-p"+strconv.Itoa(i+1), id, "s1", ts+offset, p)
		}
	}
	add("m1", "user", 100, `,"semantics":{"origin":"real_user","kind":"user_prompt","transcriptVisibility":"visible"}`,
		`{"type":"text","text":`+strconv.Quote(userText)+`}`)
	add("m2", "assistant", 200, `,"modelID":"GLM-5.3","tokens":{"total":1,"input":1,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}`,
		`{"type":"text","text":`+strconv.Quote(agentText)+`}`)
	res, err := zcode.Convert(dbPath, "s1", zcode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transcript.Messages
}

func TestTaskMarkersZCode(t *testing.T) {
	assertMarked(t, zcodeMarked(t, marker+" 做这个", "好的"), "T-123")
	assertMarked(t, zcodeMarked(t, "做 T-123 那个任务", "开始处理 "+marker), "T-123")
	// 只有裸的任务号、没有标记：不关联（ZCode 会丢掉合成文本，这里确认真实提问里的裸号也不算）
	if got := transcript.TaskMarkers(zcodeMarked(t, "做 T-123 那个任务", "好的")); got != nil {
		t.Fatalf("bare id must not link: %q", got)
	}
}

// 原始夹具本身不含标记：确保上面的测试是真的靠改写生效，而不是夹具里本来就有。
func TestFixturesHaveNoMarker(t *testing.T) {
	for _, name := range []string{"crud.jsonl", "codex-crud.jsonl"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("[lumen-task:")) {
			t.Errorf("%s already contains a task marker", name)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/ -run 'TestTaskMarkers|TestFixturesHaveNoMarker' -count=1`
Expected: 编译失败，`undefined: transcript.TaskMarkers`（`TestFixturesHaveNoMarker` 本身会过，它不依赖新函数）

- [ ] **Step 3: 写实现**

`internal/transcript/taskmarker.go`：

```go
package transcript

import (
	"encoding/json"
	"regexp"

	"lumen/internal/task"
)

// bareIDRe 匹配裸的任务号，只用于预留的 lumen-task 斜杠命令的参数。
var bareIDRe = regexp.MustCompile(`\b(T-[1-9][0-9]{0,8})\b`) // 带捕获组：TaskMarkers 统一取 m[1]

// TaskMarkers 返回消息里出现的任务 id，去重，按首次出现的顺序（协作设计 §8.2）。
//
// 只看三类：用户说的话、斜杠命令（名字与参数）、agent 回复的正文。思考、工具的输入输出、
// 压缩摘要一律不看——交接简报与任务文档会引用旧任务的标记，agent 读到后引用它，不代表这个
// 会话在做那个任务。
//
// 识别放在这一层，对所有解析器（包括将来新增的）一次生效；调用点在服务端的 ingest，
// 设备端不做（D18）。语法的定义在 internal/task（task.MarkerRe / task.ValidID）。
func TaskMarkers(msgs []Message) []string {
	var out []string
	seen := map[string]bool{}
	add := func(re *regexp.Regexp, text string) {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			id := m[1]
			if seen[id] || !task.ValidID(id) {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	for i := range msgs {
		switch msgs[i].Type {
		case MsgUser, MsgAgent:
			add(task.MarkerRe, msgs[i].Text)
		case MsgCommand:
			add(task.MarkerRe, msgs[i].Text)
			add(task.MarkerRe, string(msgs[i].Input))
			if msgs[i].Text == "lumen-task" {
				var in struct {
					Args string `json:"args"`
				}
				if json.Unmarshal(msgs[i].Input, &in) == nil {
					add(bareIDRe, in.Args)
				}
			}
		}
	}
	return out
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -l internal/transcript && go vet ./internal/transcript/ && go test ./internal/transcript/ -count=1`
Expected: 全部 PASS。如果 `TestTaskMarkersCodexAgent` 失败且提示没有 agent 消息，说明 Codex 解析器读的是第三种落点——查 `internal/transcript/codex/convert.go` 里产出 `MsgAgent` 的分支，把那种行也加进改写函数；**不要**为了让测试过而去放宽 `TaskMarkers` 的识别范围。

- [ ] **Step 5: Commit**

```bash
git add internal/transcript/taskmarker.go internal/transcript/taskmarker_test.go
git commit -m "feat(collab): transcript.TaskMarkers — marker detection on the unified transcript, pinned by three parsers"
```

---

### Task 6: 把 remote URL 归一化上移到 `internal/transcript`

服务端添加项目仓库时要用与 watcher 相同的归一化（小写 `host/owner/repo`、去 `.git`）。现有实现是 `internal/watcher` 里的未导出函数，服务端不能引用 watcher，也不能抄第二份——挪到两端都引用的 `internal/transcript`。

**Files:**
- Create: `internal/transcript/repo.go`
- Modify: `internal/watcher/upload.go`（`226-229` 的 var 块、`245` 的调用、`341-355` 的函数）
- Modify: `internal/transcript/codex/convert.go:545`（一句注释）
- Test: `internal/transcript/repo_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/transcript/repo_test.go`：

```go
package transcript

import "testing"

func TestParseRemoteURL(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Owner/Repo.git":     "github.com/owner/repo",
		"git@gitlab.com:group/sub/repo":     "gitlab.com/group/sub/repo",
		"https://GitHub.com/Owner/Repo.git": "github.com/owner/repo",
		" https://github.com/o/r ":          "github.com/o/r",
		"GitHub.com/Owner/Repo":             "", // 没有协议头，不是 remote URL
		"":                                  "",
		"not a url":                         "",
	}
	for in, want := range cases {
		if got := ParseRemoteURL(in); got != want {
			t.Errorf("ParseRemoteURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeRepo(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Owner/Repo.git": "github.com/owner/repo",
		"https://GitHub.com/Owner/Repo": "github.com/owner/repo",
		"GitHub.com/Owner/Repo":         "github.com/owner/repo",
		"github.com/o/r.git":            "github.com/o/r",
		"github.com/o/r":                "github.com/o/r",
		"gitlab.com/group/sub/repo":     "gitlab.com/group/sub/repo", // 子组可以嵌套
		"github.com/o":                  "",                          // 少一段
		"":                              "",
		"ssh://x":                       "",
		"github.com/a b/c":              "",
	}
	for in, want := range cases {
		if got := NormalizeRepo(in); got != want {
			t.Errorf("NormalizeRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/transcript/ -run 'TestParseRemoteURL|TestNormalizeRepo' -count=1`
Expected: 编译失败，`undefined: ParseRemoteURL`

- [ ] **Step 3: 新建 `internal/transcript/repo.go`**

```go
package transcript

import (
	"regexp"
	"strings"
)

var (
	reRemoteSSH   = regexp.MustCompile(`git@([^:]+):(.+?)(?:\.git)?$`)
	reRemoteHTTPS = regexp.MustCompile(`https?://([^/]+)/(.+?)(?:\.git)?$`)
	reHostPath    = regexp.MustCompile(`^[a-z0-9.-]+(/[a-z0-9._-]+){2,}$`) // 两段以上：GitLab 有子组
)

// ParseRemoteURL 把 SSH / HTTPS remote URL 归一化为小写 host/owner/repo（如 "github.com/owner/repo"）；
// 无法识别时返回空串。
//
// 原先在 internal/watcher。现在 watcher（采集时决定会话归到哪个仓库）与服务端（添加项目仓库）
// 共用这一份：服务端 repos.repo 是 UNIQUE BINARY，两边在大小写或 .git 后缀上有分歧，
// 就会把一个仓库裂成两个。
func ParseRemoteURL(url string) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ""
	}
	if m := reRemoteSSH.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	if m := reRemoteHTTPS.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	return ""
}

// NormalizeRepo 接受 remote URL 或 host/owner/repo 两种写法，返回与 ParseRemoteURL 相同的形态。
// 服务端添加项目仓库时用它；无法识别返回空串。
func NormalizeRepo(raw string) string {
	raw = strings.TrimSpace(raw)
	if s := ParseRemoteURL(raw); s != "" {
		return s
	}
	s := strings.ToLower(strings.TrimSuffix(raw, ".git"))
	if !reHostPath.MatchString(s) {
		return ""
	}
	return s
}
```

- [ ] **Step 4: 让 watcher 改用它**

`internal/watcher/upload.go`，三处：

1. var 块里删掉两行，只留：

```go
var reGitdirLine = regexp.MustCompile(`(?m)^gitdir:\s*(.+)$`)
```

2. `ResolveRepoID` 里的调用改为：

```go
	id := transcript.ParseRemoteURL(readOriginURL(root))
```

3. 删掉文件末尾的 `parseRemoteURL` 函数及其上方那行注释。

`internal/transcript/codex/convert.go:545` 的注释里「watcher parseRemoteURL」改成「`transcript.ParseRemoteURL`」。

- [ ] **Step 5: 跑测试确认通过**

Run: `gofmt -l internal/transcript internal/watcher && go vet ./internal/transcript/... ./internal/watcher/ && go test ./internal/transcript/... ./internal/watcher/ -count=1`
Expected: 全部 PASS。`internal/watcher` 的 `TestResolveRepoID` 继续覆盖挪走的函数（它经 `ResolveRepoID` 间接调用）。

- [ ] **Step 6: Commit**

```bash
git add internal/transcript/repo.go internal/transcript/repo_test.go internal/watcher/upload.go internal/transcript/codex/convert.go
git commit -m "refactor(transcript): move ParseRemoteURL out of watcher so the server shares one normalizer"
```

---

### Task 7: 任务简报 `task.Brief`

**Files:**
- Create: `internal/task/brief.go`
- Test: `internal/task/brief_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/task/brief_test.go`：

```go
package task

import (
	"strings"
	"testing"
)

// due 是 2025-12-10T00:00:00Z 的毫秒时间戳；简报里的日期按 UTC 算，测试才不受时区影响。
const due = int64(1765324800000)

func TestBriefGolden(t *testing.T) {
	d := due
	tk := &Task{
		TaskSummary: TaskSummary{
			ID: "T-5", ProjectName: "门户站点",
			Title:    "实现登录页的表单校验 [lumen-task:T-9]",
			Status:   StatusTodo,
			Priority: PriorityHigh,
			Labels:   []string{},
			Sources:  []string{},
			Assignee: &UserRef{Username: "alice"},
			Repo:     &RepoRef{Repo: "github.com/acme/portal"},
			Branch:   "feature/login",
			DueAt:    &d,
		},
		Body:         "背景见 `docs/prd.md`。\n依赖 [lumen-task:T-4]。",
		Acceptance:   "提交成功时给出提示。",
		Deliverables: []Deliverable{{Path: "docs/review-final.md", Note: "评审结论"}},
	}
	want := strings.Join([]string{
		"[lumen-task:T-5] 实现登录页的表单校验 [lumen task:T-9]",
		"项目：门户站点 · 状态：待开始 · 优先级：高 · 截止：2025-12-10",
		"处理人：alice",
		"",
		"## 背景与目标",
		"背景见 `docs/prd.md`。",
		"依赖 [lumen task:T-4]。",
		"",
		"## 工作空间",
		"仓库 github.com/acme/portal，分支 feature/login",
		"",
		"## 交付物",
		"- `docs/review-final.md` — 评审结论",
		"",
		"## 验收标准",
		"提交成功时给出提示。",
		"",
		"## 完成后",
		"- 有 lumen 的 MCP 工具：`task_update` 把状态改为 done，`task_attach` 上传交付物，`task_comment` 留下说明。",
		"- 没有：请成员在网页上改状态、传文件。",
		"- 第一行的 `[lumen-task:T-5]` 是任务标记：执行期间保持原样，并在回复里带上它。",
		"",
	}, "\n")
	if got := Brief(tk); got != want {
		t.Fatalf("Brief =\n---\n%s\n---\nwant\n---\n%s\n---", got, want)
	}
}

func TestBriefSparseTask(t *testing.T) {
	tk := &Task{TaskSummary: TaskSummary{
		ID: "T-1", ProjectName: "p", Title: "只有标题", Status: StatusDoing, Priority: PriorityNormal,
		Labels: []string{}, Sources: []string{},
	}}
	got := Brief(tk)
	if !strings.HasPrefix(got, "[lumen-task:T-1] 只有标题\n") {
		t.Errorf("first line = %q", strings.SplitN(got, "\n", 2)[0])
	}
	for _, want := range []string{"处理人：未指派", "（未填写）", "（未指定仓库", "（未声明；完成后请上传实际产物）"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "截止：") {
		t.Error("no due date should print no due date")
	}
	if n := strings.Count(got, "[lumen-task:T-1]"); n != 2 {
		t.Errorf("marker appears %d times, want 2 (first line + the closing instruction)", n)
	}
}

func TestBriefDeliverableWithoutNote(t *testing.T) {
	tk := &Task{TaskSummary: TaskSummary{ID: "T-1", ProjectName: "p", Title: "t", Status: StatusTodo,
		Priority: PriorityNormal, Labels: []string{}, Sources: []string{}},
		Deliverables: []Deliverable{{Path: "out/report.pdf"}}}
	if !strings.Contains(Brief(tk), "- `out/report.pdf`\n") {
		t.Error("deliverable without note should print the path alone")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/task/ -run TestBrief -count=1`
Expected: 编译失败，`undefined: Brief`

- [ ] **Step 3: 写实现**

`internal/task/brief.go`：

```go
package task

import (
	"strings"
	"time"
)

var statusCN = map[Status]string{
	StatusTodo: "待开始", StatusDoing: "进行中", StatusPaused: "已暂停", StatusDone: "已完成",
}

var priorityCN = map[Priority]string{
	PriorityLow: "低", PriorityNormal: "普通", PriorityHigh: "高", PriorityUrgent: "紧急",
}

// Brief 渲染任务简报（协作设计 §9）。服务端是唯一的渲染点：网页的「复制简报」与 lumen mcp 的
// task_get 取的都是这里的结果，客户端不渲染。
//
// 首行是标记，后面紧跟标题。标题、正文、验收标准、交付物说明里的标记一律中和（Neutralize），
// 否则成员在标题里写了另一个任务的标记，一份简报会连到两个任务。
func Brief(t *Task) string {
	var b strings.Builder
	b.WriteString(Marker(t.ID) + " " + Neutralize(t.Title) + "\n")

	line := "项目：" + t.ProjectName + " · 状态：" + statusCN[t.Status] + " · 优先级：" + priorityCN[t.Priority]
	if t.DueAt != nil {
		line += " · 截止：" + time.UnixMilli(*t.DueAt).UTC().Format("2006-01-02")
	}
	b.WriteString(line + "\n")

	assignee := "未指派"
	if t.Assignee != nil {
		assignee = t.Assignee.Username
	}
	b.WriteString("处理人：" + assignee + "\n")

	b.WriteString("\n## 背景与目标\n" + section(t.Body) + "\n")
	b.WriteString("\n## 工作空间\n" + workspace(t) + "\n")
	b.WriteString("\n## 交付物\n" + deliverableList(t.Deliverables) + "\n")
	b.WriteString("\n## 验收标准\n" + section(t.Acceptance) + "\n")
	b.WriteString("\n## 完成后\n" +
		"- 有 lumen 的 MCP 工具：`task_update` 把状态改为 done，`task_attach` 上传交付物，`task_comment` 留下说明。\n" +
		"- 没有：请成员在网页上改状态、传文件。\n" +
		"- 第一行的 `" + Marker(t.ID) + "` 是任务标记：执行期间保持原样，并在回复里带上它。\n")
	return b.String()
}

func section(s string) string {
	s = strings.TrimSpace(Neutralize(s))
	if s == "" {
		return "（未填写）"
	}
	return s
}

func workspace(t *Task) string {
	if t.Repo == nil {
		return "（未指定仓库；需要改代码时请先向成员确认仓库与分支）"
	}
	s := "仓库 " + t.Repo.Repo
	if t.Branch != "" {
		s += "，分支 " + t.Branch
	} else {
		s += "，分支未指定"
	}
	return s
}

func deliverableList(ds []Deliverable) string {
	if len(ds) == 0 {
		return "（未声明；完成后请上传实际产物）"
	}
	var b strings.Builder
	for _, d := range ds {
		b.WriteString("- `" + Neutralize(strings.TrimSpace(d.Path)) + "`")
		if note := strings.TrimSpace(d.Note); note != "" {
			b.WriteString(" — " + Neutralize(note))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -l internal/task && go vet ./internal/task/ && go test ./internal/task/ -count=1`
Expected: 全部 PASS

- [ ] **Step 5: Commit**

```bash
git add internal/task/brief.go internal/task/brief_test.go
git commit -m "feat(collab): task brief rendered in one place"
```

---

### Task 8: 数据层——项目、成员、仓库、事件

**Files:**
- Create: `internal/db/collab.go`
- Test: `internal/db/collab_test.go`（追加）

- [ ] **Step 1: 写失败的测试**

追加到 `internal/db/collab_test.go`（import 改为 `"errors"`、`"strings"`、`"testing"`、`"time"` 与 `"lumen/internal/task"`）。先放后面所有数据层测试都要用的辅助函数：

```go
// collabUsers 造四个用户：root 是站点 admin（第一个用户），其余是普通成员。
func collabUsers(t *testing.T, d *DB) (root, owner, peer, outsider *User) {
	t.Helper()
	root, _ = d.CreateUser(CreateUserParams{Username: "root"})
	owner, _ = d.CreateUser(CreateUserParams{Username: "owner"})
	peer, _ = d.CreateUser(CreateUserParams{Username: "peer"})
	outsider, _ = d.CreateUser(CreateUserParams{Username: "outsider"})
	return root, owner, peer, outsider
}

// mustProject 造一个项目：owner 是项目管理员，members 是普通成员。
func mustProject(t *testing.T, d *DB, owner *User, members ...*User) *task.Project {
	t.Helper()
	pr, err := d.CreateProject(CreateProjectParams{Name: "项目-" + owner.Username, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if err := d.SetProjectMember(pr.ID, m.ID, "member", owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	return pr
}

// 指针辅助：TaskUpdate / ProjectUpdate 的字段都是指针（nil = 不改）。
func pbool(b bool) *bool    { return &b }
func pstr(s string) *string { return &s }

func mustExec(t *testing.T, d *DB, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}
```

然后是测试本身：

```go
func TestProjectCRUD(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr, err := d.CreateProject(CreateProjectParams{Name: "门户", Description: "一句话", CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Role != "admin" || len(pr.Members) != 1 || pr.Counts[task.StatusTodo] != 0 {
		t.Fatalf("fresh project = %+v", pr)
	}
	if _, err := d.GetProjectForUser(peer.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member should get ErrNotFound, got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "member", owner.ID); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetProjectForUser(peer.ID, pr.ID)
	if err != nil || got.Role != "member" || len(got.Members) != 2 || got.ACLGaps != nil {
		t.Fatalf("member view = %+v, err = %v", got, err)
	}
	// 站点 admin 不是成员：能看，按 admin 对待（D22）
	if got, err = d.GetProjectForUser(root.ID, pr.ID); err != nil || got.Role != "admin" {
		t.Fatalf("site admin view = %+v, err = %v", got, err)
	}
	if _, err := d.GetProjectForUser(outsider.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider should get ErrNotFound, got %v", err)
	}

	mine, err := d.ListProjectsForUser(owner.ID)
	if err != nil || len(mine) != 1 || mine[0].Role != "admin" || len(mine[0].Counts) != 4 {
		t.Fatalf("owner list = %+v, err = %v", mine, err)
	}
	if theirs, err := d.ListProjectsForUser(outsider.ID); err != nil || len(theirs) != 0 {
		t.Fatalf("outsider list = %+v, err = %v", theirs, err)
	}
	if all, err := d.ListProjectsForUser(root.ID); err != nil || len(all) != 1 || all[0].Role != "site_admin" {
		t.Fatalf("site admin list = %+v, err = %v", all, err)
	}

	fields, err := d.UpdateProjectFields(pr.ID, task.ProjectUpdate{Name: pstr("新名字"), LinkConsent: pbool(true)}, owner.ID)
	if err != nil || strings.Join(fields, ",") != "name,linkConsent" {
		t.Fatalf("UpdateProjectFields = %v, %v", fields, err)
	}
	if got, err = d.GetProjectForUser(owner.ID, pr.ID); err != nil || got.Name != "新名字" || !got.LinkConsent {
		t.Fatalf("after update = %+v, err = %v", got, err)
	}
	if fields, err = d.UpdateProjectFields(pr.ID, task.ProjectUpdate{}, owner.ID); err != nil || fields != nil {
		t.Fatalf("empty update should be a no-op, got %v, %v", fields, err)
	}

	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = d.GetProjectForUser(owner.ID, pr.ID); err != nil || got.ArchivedAt == nil {
		t.Fatalf("archived = %+v, err = %v", got, err)
	}
	if err := d.DeleteProject(pr.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := d.GetProjectForUser(owner.ID, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted project should be gone, got %v", err)
	}
}

func TestProjectDeleteWithTasks(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	now := time.Now().UnixMilli()
	mustExec(t, d, `INSERT INTO tasks (id, project_id, title, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"T-1", pr.ID, "有历史的任务", now, now)
	if err := d.DeleteProject(pr.ID); !errors.Is(err, ErrProjectHasTasks) {
		t.Fatalf("want ErrProjectHasTasks, got %v", err)
	}
}

func TestProjectMemberRules(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	// 最后一名项目管理员不能被移除或降级
	if err := d.RemoveProjectMember(pr.ID, owner.ID, peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("remove last admin: got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "admin", owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProjectMember(pr.ID, owner.ID, peer.ID); err != nil {
		t.Fatalf("remove one of two admins: %v", err)
	}
	if err := d.RemoveProjectMember(pr.ID, peer.ID, peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("remove the remaining admin: got %v", err)
	}
	if err := d.SetProjectMember(pr.ID, peer.ID, "member", peer.ID); !errors.Is(err, ErrLastProjectAdmin) {
		t.Fatalf("demote the remaining admin: got %v", err)
	}
	if err := d.RemoveProjectMember(pr.ID, outsider.ID, peer.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove a non-member: got %v", err)
	}
}

func TestProjectReposAndACLGap(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	repoID, err := d.EnsureRepo("github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := d.EnsureRepo("github.com/o/r"); err != nil || again != repoID {
		t.Fatalf("EnsureRepo is not idempotent: %q vs %q, %v", again, repoID, err)
	}
	if err := d.AddProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.AddProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatalf("AddProjectRepo is not idempotent: %v", err)
	}
	got, err := d.GetProjectForUser(owner.ID, pr.ID)
	if err != nil || len(got.Repos) != 1 || got.Repos[0].Repo != "github.com/o/r" {
		t.Fatalf("repos = %+v, err = %v", got.Repos, err)
	}
	// 缺口报告：owner 与 peer 都还没有这个仓库的 ACL
	if len(got.ACLGaps) != 2 || got.ACLGaps[0].HasACL || got.ACLGaps[1].HasACL {
		t.Fatalf("acl gaps = %+v", got.ACLGaps)
	}
	if err := d.GrantRepoAccess(peer.ID, repoID); err != nil {
		t.Fatal(err)
	}
	got, _ = d.GetProjectForUser(owner.ID, pr.ID)
	for _, g := range got.ACLGaps {
		if g.Username == "peer" && !g.HasACL {
			t.Errorf("peer has ACL now: %+v", got.ACLGaps)
		}
	}
	has, err := d.ProjectHasRepo(pr.ID, repoID)
	if err != nil || !has {
		t.Fatalf("ProjectHasRepo = %v, %v", has, err)
	}
	if has, err := d.ProjectHasMember(pr.ID, peer.ID); err != nil || !has {
		t.Fatalf("ProjectHasMember = %v, %v", has, err)
	}
	if has, _ := d.ProjectHasMember(pr.ID, outsider.ID); has {
		t.Error("outsider is not a member")
	}
	if err := d.RemoveProjectRepo(pr.ID, repoID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProjectRepo(pr.ID, repoID, owner.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing twice: got %v", err)
	}
	if has, _ := d.ProjectHasRepo(pr.ID, repoID); has {
		t.Error("repo should be detached")
	}
}

func TestListEventsVisibilityAndScope(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	mine := mustProject(t, d, owner, peer) // 产生一条 project_member_added
	theirs := mustProject(t, d, outsider)
	now := time.Now().UnixMilli()
	// 任务要有创建人：「与我有关」按任务的负责人与创建人筛
	mustExec(t, d, `INSERT INTO tasks (id, project_id, title, created_by, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		"T-1", mine.ID, "任务", owner.ID, now, now)
	taskID := "T-1"
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := insertEvent(tx, mine.ID, &taskID, owner.ID, "task_created", map[string]any{"title": "任务"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// 可见性：peer 看得到 mine 的事件，看不到 theirs 的
	events, _, err := d.ListEvents(EventQuery{UserID: peer.ID})
	if err != nil || len(events) != 2 {
		t.Fatalf("peer events = %+v, err = %v", events, err)
	}
	for _, e := range events {
		if e.ProjectID != mine.ID {
			t.Errorf("peer sees event of another project: %+v", e)
		}
	}
	if events, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: theirs.ID}); len(events) != 0 {
		t.Errorf("owner must not see events of outsider's project: %+v", events)
	}
	// 与我有关 = 我负责的或我创建的任务上的事件
	if events, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, Scope: "me"}); len(events) != 1 || events[0].Kind != "task_created" {
		t.Errorf("owner scope=me = %+v", events)
	}
	if events, _, _ := d.ListEvents(EventQuery{UserID: peer.ID, Scope: "me"}); len(events) != 0 {
		t.Errorf("peer scope=me = %+v", events)
	}
	// 按任务过滤，actor 与任务标题被填充
	events, _, err = d.ListEvents(EventQuery{UserID: peer.ID, TaskID: "T-1"})
	if err != nil || len(events) != 1 {
		t.Fatalf("task events = %+v, err = %v", events, err)
	}
	if e := events[0]; e.Kind != "task_created" || e.Actor == nil || e.Actor.Username != "owner" || e.TaskTitle == nil || *e.TaskTitle != "任务" {
		t.Errorf("event = %+v", e)
	}
	// keyset 游标。项目里有两件事：project_member_added 与 task_created，每页一条。
	// 页满就带游标（与会话列表同一约定）：第二页虽已是最后一条，next 也不为空；第三页为空、没有游标。
	page1, next, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1})
	if err != nil || len(page1) != 1 || next == "" {
		t.Fatalf("page1 = %+v, next = %q, err = %v", page1, next, err)
	}
	page2, next2, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1, Cursor: next})
	if err != nil || len(page2) != 1 || next2 == "" || page2[0].ID == page1[0].ID {
		t.Fatalf("page2 = %+v, next = %q, err = %v", page2, next2, err)
	}
	if page1[0].CreatedAt < page2[0].CreatedAt {
		t.Errorf("events must be newest first: %d then %d", page1[0].CreatedAt, page2[0].CreatedAt)
	}
	if page3, next3, err := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: mine.ID, Limit: 1, Cursor: next2}); err != nil || len(page3) != 0 || next3 != "" {
		t.Errorf("page3 = %+v, next = %q, err = %v", page3, next3, err)
	}
	if _, _, err := d.ListEvents(EventQuery{UserID: owner.ID, Cursor: "bad"}); !errors.Is(err, ErrBadCursor) {
		t.Errorf("bad cursor: got %v", err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run 'TestProject|TestListEvents' -count=1`
Expected: 编译失败，`undefined: CreateProjectParams`

- [ ] **Step 3: 写实现**

`internal/db/collab.go`：

```go
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"lumen/internal/task"
)

var (
	// ErrLastProjectAdmin：要移除或降级的是最后一名项目管理员。
	ErrLastProjectAdmin = errors.New("db: last project admin")
	// ErrProjectHasTasks：还有任务的项目不能删除，只能归档。
	ErrProjectHasTasks = errors.New("db: project has tasks")
)

// ---- 项目 ----

const projectCols = `p.id, p.name, p.description, p.goal, p.link_consent, p.archived_at, p.created_at, p.updated_at`

type CreateProjectParams struct {
	Name, Description, Goal, CreatedBy string
}

// CreateProject 建项目，创建者成为项目管理员；两步在同一事务里。
func (d *DB) CreateProject(p CreateProjectParams) (*task.Project, error) {
	id := NewID()
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO projects (id, name, description, goal, link_consent, created_by, created_at, updated_at)
		VALUES (?,?,?,?,0,?,?,?)`, id, p.Name, p.Description, p.Goal, p.CreatedBy, now, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,'admin',?)`,
		id, p.CreatedBy, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetProjectForUser(p.CreatedBy, id)
}

// GetProjectForUser 按 ProjectCanSeeSQL 取项目；不可见与不存在均返回 ErrNotFound。
// 成员、仓库、状态计数总是带；acl_gaps 只给项目管理员与站点 admin。
func (d *DB) GetProjectForUser(userID, projectID string) (*task.Project, error) {
	args := append([]any{projectID}, ProjectCanSeeArgs(userID)...)
	var pr task.Project
	var archived sql.NullInt64
	err := d.QueryRow(`SELECT `+projectCols+` FROM projects p WHERE p.id = ? AND `+ProjectCanSeeSQL, args...).
		Scan(&pr.ID, &pr.Name, &pr.Description, &pr.Goal, &pr.LinkConsent, &archived, &pr.CreatedAt, &pr.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if archived.Valid {
		pr.ArchivedAt = &archived.Int64
	}
	if pr.Role, _, err = d.ProjectRole(userID, projectID); err != nil {
		return nil, err
	}
	if pr.Members, err = d.listMembers(projectID); err != nil {
		return nil, err
	}
	if pr.Repos, err = d.listProjectRepos(projectID); err != nil {
		return nil, err
	}
	if pr.Counts, err = d.taskCounts(projectID); err != nil {
		return nil, err
	}
	if pr.Role == "admin" {
		if pr.ACLGaps, err = d.listACLGaps(projectID); err != nil {
			return nil, err
		}
	}
	return &pr, nil
}

func (d *DB) listMembers(projectID string) ([]task.Member, error) {
	rows, err := d.Query(`SELECT u.id, u.username, u.display_name, m.role, m.created_at
		FROM project_members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = ? ORDER BY m.created_at, u.username`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Member{}
	for rows.Next() {
		var m task.Member
		if err := rows.Scan(&m.ID, &m.Username, &m.DisplayName, &m.Role, &m.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *DB) listProjectRepos(projectID string) ([]task.RepoRef, error) {
	rows, err := d.Query(`SELECT r.id, r.repo FROM project_repos pr JOIN repos r ON r.id = pr.repo_id
		WHERE pr.project_id = ? ORDER BY r.repo`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.RepoRef{}
	for rows.Next() {
		var r task.RepoRef
		if err := rows.Scan(&r.ID, &r.Repo); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// taskCounts 返回四个流转状态各有多少个未删除的任务。零也占位，前端直接取下标。
func (d *DB) taskCounts(projectID string) (map[task.Status]int, error) {
	counts := map[task.Status]int{task.StatusTodo: 0, task.StatusDoing: 0, task.StatusPaused: 0, task.StatusDone: 0}
	rows, err := d.Query(`SELECT status, COUNT(*) FROM tasks
		WHERE project_id = ? AND deleted_at IS NULL GROUP BY status`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		counts[task.Status(status)] = n
	}
	return counts, rows.Err()
}

// listACLGaps 列出每个成员 × 每个项目仓库有没有仓库 ACL（站点 admin 恒为有）。
// D12 默认下，没有 ACL 的成员看不到关联会话的内容——项目管理员得看见这个缺口（协作设计 §7.6）。
// 这是对事实的查询，不是授权判定：真正的判定永远在 TranscriptCanSeeSQL 里。
func (d *DB) listACLGaps(projectID string) ([]task.ACLGap, error) {
	rows, err := d.Query(`SELECT u.id, u.username, r.repo,
		EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = u.id AND a.repo_id = r.id) OR u.role = 'admin'
		FROM project_members m
		JOIN users u ON u.id = m.user_id
		JOIN project_repos pr ON pr.project_id = m.project_id
		JOIN repos r ON r.id = pr.repo_id
		WHERE m.project_id = ? ORDER BY u.username, r.repo`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.ACLGap{}
	for rows.Next() {
		var g task.ACLGap
		if err := rows.Scan(&g.UserID, &g.Username, &g.Repo, &g.HasACL); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ListProjectsForUser 列出我可见的项目（我参加的，加上站点 admin 能看的全部），带四个状态的计数。
// 已归档的排在后面。
func (d *DB) ListProjectsForUser(userID string) ([]task.ProjectSummary, error) {
	args := append([]any{userID, userID}, ProjectCanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT p.id, p.name, p.description, COALESCE(m.role, ''), u.role, p.archived_at, p.updated_at,
		(SELECT COUNT(*) FROM tasks k WHERE k.project_id = p.id AND k.deleted_at IS NULL AND k.status = 'todo'),
		(SELECT COUNT(*) FROM tasks k WHERE k.project_id = p.id AND k.deleted_at IS NULL AND k.status = 'doing'),
		(SELECT COUNT(*) FROM tasks k WHERE k.project_id = p.id AND k.deleted_at IS NULL AND k.status = 'paused'),
		(SELECT COUNT(*) FROM tasks k WHERE k.project_id = p.id AND k.deleted_at IS NULL AND k.status = 'done')
		FROM projects p
		LEFT JOIN project_members m ON m.project_id = p.id AND m.user_id = ?
		LEFT JOIN users u ON u.id = ?
		WHERE `+ProjectCanSeeSQL+`
		ORDER BY p.archived_at IS NOT NULL, p.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.ProjectSummary{}
	for rows.Next() {
		var p task.ProjectSummary
		var role, siteRole sql.NullString
		var todo, doing, paused, done int
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &role, &siteRole, &p.ArchivedAt, &p.UpdatedAt,
			&todo, &doing, &paused, &done); err != nil {
			return nil, err
		}
		p.Role = role.String
		if p.Role == "" && siteRole.String == "admin" {
			p.Role = "site_admin" // 站点 admin 不是成员也看得到全部项目（D22）
		}
		p.Counts = map[task.Status]int{task.StatusTodo: todo, task.StatusDoing: doing,
			task.StatusPaused: paused, task.StatusDone: done}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateProjectFields 改项目的基本字段与「关联即同意」开关，返回改动过的字段名（nil 表示没有字段要改）。
// 调用前 handler 已确认调用者是项目管理员且项目未归档。
func (d *DB) UpdateProjectFields(projectID string, p task.ProjectUpdate, actorID string) ([]string, error) {
	set := "updated_at = ?"
	args := []any{time.Now().UnixMilli()}
	var fields []string
	add := func(col string, v any, field string) {
		set += ", " + col + " = ?"
		args = append(args, v)
		fields = append(fields, field)
	}
	if p.Name != nil {
		add("name", *p.Name, "name")
	}
	if p.Description != nil {
		add("description", *p.Description, "description")
	}
	if p.Goal != nil {
		add("goal", *p.Goal, "goal")
	}
	if p.LinkConsent != nil {
		add("link_consent", *p.LinkConsent, "linkConsent")
	}
	if len(fields) == 0 {
		return nil, nil
	}
	args = append(args, projectID)
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE projects SET `+set+` WHERE id = ?`, args...); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, nil, actorID, "project_updated", map[string]any{"fields": fields}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fields, nil
}

// ---- 成员 ----

// SetProjectMember 加成员；已是成员时改角色，角色没变则什么都不做。
// 把最后一名项目管理员降为成员时返回 ErrLastProjectAdmin。
func (d *DB) SetProjectMember(projectID, userID, role, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old sql.NullString
	err = tx.QueryRow(`SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old.Valid && old.String == role {
		return tx.Rollback()
	}
	if old.Valid && old.String == "admin" && role != "admin" {
		if err := guardLastProjectAdmin(tx, projectID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO project_members (project_id, user_id, role, created_at) VALUES (?,?,?,?)
		ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`,
		projectID, userID, role, time.Now().UnixMilli()); err != nil {
		return err
	}
	kind := "project_member_added"
	if old.Valid {
		kind = "project_role_changed"
	}
	if err := insertEvent(tx, projectID, nil, actorID, kind, map[string]any{"user_id": userID, "role": role}); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveProjectMember 移除成员。不是成员返回 ErrNotFound；
// 移掉的是最后一名项目管理员返回 ErrLastProjectAdmin。
func (d *DB) RemoveProjectMember(projectID, userID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role sql.NullString
	err = tx.QueryRow(`SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role.String == "admin" {
		if err := guardLastProjectAdmin(tx, projectID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, nil, actorID, "project_member_removed", map[string]any{"user_id": userID}); err != nil {
		return err
	}
	return tx.Commit()
}

// guardLastProjectAdmin 在事务里数项目管理员，只剩一名时返回 ErrLastProjectAdmin。
// 站点 admin 不受此限——那是项目之外的兜底。
func guardLastProjectAdmin(tx *sql.Tx, projectID string) error {
	var admins int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND role = 'admin'`,
		projectID).Scan(&admins); err != nil {
		return err
	}
	if admins <= 1 {
		return ErrLastProjectAdmin
	}
	return nil
}

// ---- 仓库 ----

// EnsureRepo 保证 repos 里有 repo 这一行，返回它的 id；已存在时不改动 last_activity。
// 今天的 repos 行只在 ingest 时由 upsertRepo 创建；项目先于会话存在时这一行还没有。
func (d *DB) EnsureRepo(repo string) (string, error) {
	if _, err := d.Exec(`INSERT INTO repos (id, repo, created_at) VALUES (?,?,?) ON CONFLICT(repo) DO NOTHING`,
		NewID(), repo, time.Now().UnixMilli()); err != nil {
		return "", err
	}
	var id string
	err := d.QueryRow(`SELECT id FROM repos WHERE repo = ?`, repo).Scan(&id)
	return id, err
}

// ProjectHasMember 判断用户是不是项目成员（不含只凭站点 admin 身份的人）。
func (d *DB) ProjectHasMember(projectID, userID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ProjectHasRepo 判断仓库是不是挂在项目上。
func (d *DB) ProjectHasRepo(projectID, repoID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM project_repos WHERE project_id = ? AND repo_id = ?`, projectID, repoID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddProjectRepo 把仓库挂到项目上；已经挂过则什么都不做。
func (d *DB) AddProjectRepo(projectID, repoID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO project_repos (project_id, repo_id) VALUES (?,?) ON CONFLICT DO NOTHING`, projectID, repoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertRepoEvent(tx, projectID, repoID, actorID, "project_repo_added"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveProjectRepo 把仓库从项目上摘掉；没挂过返回 ErrNotFound。任务上已填的仓库不受影响。
func (d *DB) RemoveProjectRepo(projectID, repoID, actorID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM project_repos WHERE project_id = ? AND repo_id = ?`, projectID, repoID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := insertRepoEvent(tx, projectID, repoID, actorID, "project_repo_removed"); err != nil {
		return err
	}
	return tx.Commit()
}

func insertRepoEvent(tx *sql.Tx, projectID, repoID, actorID, kind string) error {
	var repo string
	if err := tx.QueryRow(`SELECT repo FROM repos WHERE id = ?`, repoID).Scan(&repo); err != nil {
		return err
	}
	return insertEvent(tx, projectID, nil, actorID, kind, map[string]any{"repo": repo})
}

// ---- 归档与删除 ----

// ArchiveProject 归档项目：之后只读。
func (d *DB) ArchiveProject(projectID, actorID string) error {
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE projects SET archived_at = ?, updated_at = ? WHERE id = ? AND archived_at IS NULL`,
		now, now, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if err := insertEvent(tx, projectID, nil, actorID, "project_updated",
			map[string]any{"fields": []string{"archivedAt"}}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteProject 删除没有任何任务的项目。调用前 handler 已确认项目可见、调用者是项目管理员。
// 还有任务（含回收站里的）时返回 ErrProjectHasTasks——有历史的项目只能归档。
func (d *DB) DeleteProject(projectID string) error {
	res, err := d.Exec(`DELETE FROM projects WHERE id = ? AND NOT EXISTS (SELECT 1 FROM tasks WHERE project_id = ?)`,
		projectID, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProjectHasTasks
	}
	return nil
}

// ---- 事件 ----

// insertEvent 在事务里写一行事件。taskID 为 nil 表示项目级事件；data 为 nil 时存 "{}"。
// 每次变更恰好写一行：动态只读 project_events 这一张表，评论事件只存评论的 id，不复制正文。
func insertEvent(tx *sql.Tx, projectID string, taskID *string, actorID, kind string, data any) error {
	raw := []byte("{}")
	var err error
	if data != nil {
		if raw, err = json.Marshal(data); err != nil {
			return err
		}
	}
	var actor any
	if actorID != "" {
		actor = actorID
	}
	_, err = tx.Exec(`INSERT INTO project_events (id, project_id, task_id, actor_id, kind, data, created_at)
		VALUES (?,?,?,?,?,?,?)`, NewID(), projectID, taskID, actor, kind, string(raw), time.Now().UnixMilli())
	return err
}

// EventQuery 是动态列表的查询条件。
type EventQuery struct {
	UserID    string
	ProjectID string // 空 = 我可见的全部项目
	TaskID    string // 非 nil 的 TaskID 优先于 Scope
	Scope     string // "all"（缺省）或 "me"：我负责的或我创建的任务上的事件
	Cursor    string
	Limit     int
}

const eventCols = `e.id, e.project_id, e.task_id, k.title, e.actor_id, u.username, u.display_name, e.kind, e.data, e.created_at`

// ListEvents 按项目谓词列出调用者可见的事件，(created_at,id) DESC keyset 分页，最新在前。
func (d *DB) ListEvents(q EventQuery) ([]task.Event, string, error) {
	if q.Limit <= 0 {
		q.Limit = 30
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	where := `EXISTS (SELECT 1 FROM projects p WHERE p.id = e.project_id AND ` + ProjectCanSeeSQL + `)`
	args := ProjectCanSeeArgs(q.UserID)
	if q.ProjectID != "" {
		where += ` AND e.project_id = ?`
		args = append(args, q.ProjectID)
	}
	if q.TaskID != "" {
		where += ` AND e.task_id = ?`
		args = append(args, q.TaskID)
	}
	if q.Scope == "me" {
		where += ` AND e.task_id IN (SELECT k.id FROM tasks k WHERE k.assignee_id = ? OR k.created_by = ?)`
		args = append(args, q.UserID, q.UserID)
	}
	if q.Cursor != "" {
		ms, id, err := decodeTranscriptCursor(q.Cursor)
		if err != nil {
			return nil, "", err
		}
		where += ` AND (e.created_at < ? OR (e.created_at = ? AND e.id < ?))`
		args = append(args, ms, ms, id)
	}
	rows, err := d.Query(`SELECT `+eventCols+` FROM project_events e
		LEFT JOIN tasks k ON k.id = e.task_id
		LEFT JOIN users u ON u.id = e.actor_id
		WHERE `+where+` ORDER BY e.created_at DESC, e.id DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []task.Event{}
	for rows.Next() {
		var e task.Event
		var taskID, taskTitle, actorID, username, displayName sql.NullString
		var data string
		if err := rows.Scan(&e.ID, &e.ProjectID, &taskID, &taskTitle, &actorID, &username, &displayName,
			&e.Kind, &data, &e.CreatedAt); err != nil {
			return nil, "", err
		}
		if taskID.Valid {
			e.TaskID = &taskID.String
		}
		if taskTitle.Valid {
			e.TaskTitle = &taskTitle.String
		}
		if actorID.Valid {
			e.Actor = &task.UserRef{ID: actorID.String, Username: username.String, DisplayName: displayName.String}
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) == q.Limit {
		last := out[len(out)-1]
		next = fmt.Sprintf("%d.%s", last.CreatedAt, last.ID)
	}
	return out, next, nil
}
```

`ListEvents` 的 `data` 列先扫进 `string` 再转 `json.RawMessage`：`database/sql` 只认精确的 `[]byte` / `string`，直接扫进 `json.RawMessage` 会在运行期报 `unsupported Scan`。

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -l internal/db && go vet ./internal/db/ && go test ./internal/db/ -count=1`
Expected: 全部 PASS（含分享的现有测试——它们不碰新表）

- [ ] **Step 5: Commit**

```bash
git add internal/db/collab.go internal/db/collab_test.go
git commit -m "feat(collab): projects, members, repos and events in the data layer"
```

---

### Task 9: 数据层——任务

**Files:**
- Create: `internal/db/tasks.go`
- Test: `internal/db/tasks_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/db/tasks_test.go`：

```go
package db

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"lumen/internal/task"
)

func pstatus(s task.Status) *task.Status { return &s }
func pint64(n int64) *int64              { return &n }

func mustTask(t *testing.T, d *DB, projectID, createdBy, title string) *task.Task {
	t.Helper()
	tk, err := d.CreateTask(NewTask{ProjectID: projectID, CreatedBy: createdBy, Fields: task.TaskUpdate{Title: pstr(title)}})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestCreateTaskNumbersAndDefaults(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	repoID, err := d.EnsureRepo("github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	first, err := d.CreateTask(NewTask{ProjectID: pr.ID, CreatedBy: owner.ID,
		Fields: task.TaskUpdate{Title: pstr("第一个"), Labels: plabels([]string{" a ", "a", ""}), AssigneeID: pstr(peer.ID),
			RepoID: pstr(repoID), Branch: pstr("main"), DueAt: pint64(1765324800000),
			Deliverables: &[]task.Deliverable{{Path: "out/report.md"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "T-1" || first.Status != task.StatusTodo || first.Priority != task.PriorityNormal {
		t.Fatalf("first = %+v", first.TaskSummary)
	}
	if len(first.Labels) != 1 || first.Labels[0] != "a" {
		t.Errorf("labels should be trimmed and deduped, got %q", first.Labels)
	}
	if first.Assignee == nil || first.Assignee.Username != "peer" || first.Repo == nil || first.Repo.ID != repoID {
		t.Errorf("refs = %+v / %+v", first.Assignee, first.Repo)
	}
	if first.CreatedBy == nil || first.CreatedBy.Username != "owner" || first.ProjectName != pr.Name {
		t.Errorf("creator / project = %+v / %q", first.CreatedBy, first.ProjectName)
	}
	if first.DueAt == nil || *first.DueAt != 1765324800000 || first.Branch != "main" {
		t.Errorf("due / branch = %v / %q", first.DueAt, first.Branch)
	}
	if len(first.Deliverables) != 1 || first.Sources == nil || first.SessionCount != 0 || first.DoneAt != nil {
		t.Errorf("defaults = %+v", first)
	}
	second := mustTask(t, d, pr.ID, owner.ID, "第二个")
	if second.ID != "T-2" || second.Assignee != nil || second.Repo != nil || second.DueAt != nil || len(second.Labels) != 0 {
		t.Errorf("second = %+v", second.TaskSummary)
	}
}

// 任务号全局单调、互不相同（T10）。并发创建走 8 个 goroutine。
func TestCreateTaskConcurrentNumbers(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tk, err := d.CreateTask(NewTask{ProjectID: pr.ID, CreatedBy: owner.ID,
				Fields: task.TaskUpdate{Title: pstr("并发")}})
			ids[i], errs[i] = tk.ID, err
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if seen[ids[i]] || !strings.HasPrefix(ids[i], "T-") {
			t.Errorf("duplicate or malformed id %q (all: %q)", ids[i], ids)
		}
		seen[ids[i]] = true
	}
}
```

其余测试：

```go
func TestTaskVisibility(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "可见性")
	for _, uid := range []string{owner.ID, peer.ID, root.ID} {
		if _, err := d.GetTaskForUser(uid, tk.ID); err != nil {
			t.Errorf("%s should see %s: %v", uid, tk.ID, err)
		}
	}
	if _, err := d.GetTaskForUser(outsider.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider: got %v", err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: outsider.ID}); len(list) != 0 {
		t.Errorf("outsider list = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 1 {
		t.Errorf("peer list = %+v", list)
	}

	// 回收站：只有创建者与有管理权的人看得到；peer 两者都不是
	if err := d.DeleteTaskForUser(owner.ID, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GetTaskForUser(owner.ID, tk.ID); got == nil || got.DeletedAt == nil {
		t.Fatal("deleted task should carry deletedAt")
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 0 {
		t.Errorf("deleted task must leave the board: %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Deleted: true}); len(list) != 0 {
		t.Errorf("peer must not see the recycle bin of someone else's task: %+v", list)
	}
	for _, uid := range []string{owner.ID, root.ID} {
		if list, _ := d.ListTasksForUser(TaskFilter{UserID: uid, Deleted: true}); len(list) != 1 {
			t.Errorf("%s should see the recycle bin", uid)
		}
	}
	if err := d.DeleteTaskForUser(peer.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer must not delete: got %v", err)
	}
	if err := d.RestoreTaskForUser(peer.ID, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer must not restore: got %v", err)
	}
	if err := d.RestoreTaskForUser(owner.ID, tk.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID}); len(list) != 1 {
		t.Errorf("restored task should be back: %+v", list)
	}

	// 普通成员删得掉、恢复得了自己建的任务；而且只动这一个——同项目里别人建的任务留在原地
	mine := mustTask(t, d, pr.ID, peer.ID, "peer 建的")
	theirs := mustTask(t, d, pr.ID, owner.ID, "owner 建的")
	if err := d.DeleteTaskForUser(peer.ID, mine.ID); err != nil {
		t.Fatalf("creator delete: %v", err)
	}
	if got, _ := d.GetTaskForUser(owner.ID, theirs.ID); got == nil || got.DeletedAt != nil {
		t.Errorf("deleting one task must not touch its neighbours: %+v", got)
	}
	if err := d.RestoreTaskForUser(peer.ID, mine.ID); err != nil {
		t.Fatalf("creator restore: %v", err)
	}
	if got, _ := d.GetTaskForUser(peer.ID, theirs.ID); got == nil || got.DeletedAt != nil {
		t.Errorf("restoring one task must not touch its neighbours: %+v", got)
	}
}

func TestListTasksFilters(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	a := mustTask(t, d, pr.ID, owner.ID, "甲")
	b := mustTask(t, d, pr.ID, owner.ID, "乙")
	if _, _, err := d.UpdateTaskForUser(owner.ID, a.ID, task.TaskUpdate{Status: pstatus(task.StatusDone),
		AssigneeID: pstr(peer.ID), Labels: plabels([]string{"前端"})}); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Status: task.StatusDone})
	if err != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("status filter = %+v, %v", list, err)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Assignee: peer.ID}); len(list) != 1 || list[0].ID != a.ID {
		t.Errorf("assignee filter = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Label: "前端"}); len(list) != 1 || list[0].ID != a.ID {
		t.Errorf("label filter = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Label: "后端"}); len(list) != 0 {
		t.Errorf("label filter miss = %+v", list)
	}
	if list, _ := d.ListTasksForUser(TaskFilter{UserID: peer.ID, Status: task.StatusTodo}); len(list) != 1 || list[0].ID != b.ID {
		t.Errorf("todo filter = %+v", list)
	}
}

func TestUpdateTaskFieldsAndEvents(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "原始标题")

	got, ch, err := d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusDoing),
		Branch: pstr("feat"), AssigneeID: pstr(peer.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != task.StatusDoing || got.Branch != "feat" || got.Assignee == nil || got.Assignee.Username != "peer" {
		t.Fatalf("after update = %+v", got.TaskSummary)
	}
	if ch.StatusFrom != task.StatusTodo || ch.StatusTo != task.StatusDoing || ch.AssigneeTo == nil || *ch.AssigneeTo != peer.ID {
		t.Errorf("change = %+v", ch)
	}
	if strings.Join(ch.Fields, ",") != "branch" {
		t.Errorf("fields = %q", ch.Fields)
	}

	// done_at 随状态走
	if got, _, err = d.UpdateTaskForUser(peer.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusDone)}); err != nil || got.DoneAt == nil {
		t.Fatalf("done: %+v, %v", got, err)
	}
	if got, _, _ = d.UpdateTaskForUser(peer.ID, tk.ID, task.TaskUpdate{Status: pstatus(task.StatusTodo)}); got.DoneAt != nil {
		t.Errorf("leaving done should clear done_at: %+v", got)
	}
	// 清空处理人、截止日期
	if got, ch, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{AssigneeID: pstr("")}); got.Assignee != nil || ch.AssigneeTo == nil || *ch.AssigneeTo != "" {
		t.Errorf("clear assignee = %+v, %+v", got.TaskSummary, ch)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{DueAt: pint64(5)}); got.DueAt == nil || *got.DueAt != 5 {
		t.Errorf("due = %v", got.DueAt)
	}
	if got, _, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{DueAt: pint64(0)}); got.DueAt != nil {
		t.Errorf("zero due should clear: %v", got.DueAt)
	}
	// 没有实际变化的修改：不更新、不记事件
	before, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID, Limit: 100})
	if _, ch, _ = d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Branch: pstr("feat")}); len(ch.Fields) != 0 {
		t.Errorf("no-op patch reported changes: %+v", ch)
	}
	after, _, _ := d.ListEvents(EventQuery{UserID: owner.ID, ProjectID: pr.ID, Limit: 100})
	if len(after) != len(before) {
		t.Errorf("no-op patch wrote events: %d -> %d", len(before), len(after))
	}
	// 圈外人改不了
	if _, _, err = d.UpdateTaskForUser(outsider.ID, tk.ID, task.TaskUpdate{Title: pstr("x")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider: got %v", err)
	}
	// 事件种类齐全
	kinds := map[string]int{}
	for _, e := range after {
		kinds[e.Kind]++
	}
	if kinds["task_status"] != 3 || kinds["task_assigned"] != 2 || kinds["task_updated"] < 1 {
		t.Errorf("events = %v", kinds)
	}
}

func TestTaskWriteStateSentinels(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	tk := mustTask(t, d, pr.ID, owner.ID, "哨兵")
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.UpdateTaskForUser(owner.ID, tk.ID, task.TaskUpdate{Title: pstr("x")}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("archived project: got %v", err)
	}
	if err := d.DeleteTaskForUser(owner.ID, tk.ID); !errors.Is(err, ErrReadOnly) {
		t.Errorf("deleting in an archived project: got %v", err)
	}
	if err := d.RestoreTaskForUser(owner.ID, tk.ID); !errors.Is(err, ErrReadOnly) {
		t.Errorf("restoring in an archived project: got %v", err)
	}
}

// 落库的是空切片而不是 NULL 的 JSON 文本 "null"：前端拿到的永远是数组。
func TestTaskJSONColumnsAreArrays(t *testing.T) {
	d := newTestDB(t)
	_, owner, _, _ := collabUsers(t, d)
	pr := mustProject(t, d, owner)
	tk := mustTask(t, d, pr.ID, owner.ID, "数组")
	var labels, dels string
	if err := d.QueryRow(`SELECT labels, deliverables FROM tasks WHERE id = ?`, tk.ID).Scan(&labels, &dels); err != nil {
		t.Fatal(err)
	}
	if labels != "[]" || dels != "[]" {
		t.Errorf("labels = %q, deliverables = %q", labels, dels)
	}
}
```

`plabels` 辅助函数在 Task 3 属于 `internal/task` 的测试，不在这个包里——在 `collab_test.go` 末尾补上：

```go
func plabels(ls []string) *[]string { return &ls }
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run 'TestCreateTask|TestTask|TestListTasks|TestUpdateTask' -count=1`
Expected: 编译失败，`undefined: NewTask`

- [ ] **Step 3: 写实现**

`internal/db/tasks.go`：

```go
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"lumen/internal/task"
)

var (
	// ErrTaskDeleted：任务在回收站里，对写操作而言视同不存在。
	ErrTaskDeleted = errors.New("db: task deleted")
	// ErrReadOnly：任务所在的项目已归档，只读。
	ErrReadOnly = errors.New("db: project archived")
)

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// taskSeqMu 串行化本进程的取号：counters 的自增与读取是两条语句，中间不能被本进程的另一次
// 取号插队。lumen-server 是单进程，进程内互斥足够；跨连接的写锁由 SQLite 的 busy_timeout 负责。
var taskSeqMu sync.Mutex

// nextTaskID 取下一个任务号。counters 行不存在时插入 1，存在则自增。
// 任务只软删除，号一旦用掉就不会再发给别的任务——已经写进会话文件的标记永远指向原来的任务。
func (d *DB) nextTaskID() (string, error) {
	taskSeqMu.Lock()
	defer taskSeqMu.Unlock()
	if _, err := d.Exec(`INSERT INTO counters (name, value) VALUES ('task', 1)
		ON CONFLICT(name) DO UPDATE SET value = value + 1`); err != nil {
		return "", err
	}
	var n int
	if err := d.QueryRow(`SELECT value FROM counters WHERE name = 'task'`).Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("T-%d", n), nil
}

type NewTask struct {
	ProjectID string
	CreatedBy string
	Fields    task.TaskUpdate // 已校验；处理人与仓库已确认落在项目范围内
}

// strOr 返回指针指向的值，nil 时为空串。
func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// nullable 把「空值表示不设」的字段转成可以落库的参数：空 → NULL。
func nullable[T string | int64](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// CreateTask 建任务。处理人与仓库为空串表示不设；状态缺省 todo、优先级缺省 normal。
// labels 与 deliverables 落库为 JSON 数组（缺省是 []，不是 null）。
func (d *DB) CreateTask(p NewTask) (*task.Task, error) {
	id, err := d.nextTaskID()
	if err != nil {
		return nil, err
	}
	f := p.Fields
	status, prio := task.StatusTodo, task.PriorityNormal
	if f.Status != nil {
		status = *f.Status
	}
	if f.Priority != nil {
		prio = *f.Priority
	}
	labels := []string{}
	if f.Labels != nil {
		labels = task.NormalizeLabels(*f.Labels)
	}
	dels := []task.Deliverable{}
	if f.Deliverables != nil {
		dels = *f.Deliverables
	}
	labelsJSON, _ := json.Marshal(labels)
	delsJSON, _ := json.Marshal(dels)
	now := time.Now().UnixMilli()
	var doneAt any
	if status == task.StatusDone {
		doneAt = now
	}
	assignee, repo, due := strOr(f.AssigneeID), strOr(f.RepoID), int64(0)
	if f.DueAt != nil {
		due = *f.DueAt
	}

	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO tasks (id, project_id, title, body, acceptance, deliverables, status, priority, labels,
		assignee_id, repo_id, branch, due_at, created_by, created_at, updated_at, done_at)
	VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, p.ProjectID, strOr(f.Title), strOr(f.Body), strOr(f.Acceptance), string(delsJSON), status, prio, string(labelsJSON),
		nullable(assignee), nullable(repo), strOr(f.Branch), nullable(due), p.CreatedBy, now, now, doneAt); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_created", map[string]any{"title": strOr(f.Title)}); err != nil {
		return nil, err
	}
	if assignee != "" {
		if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_assigned", map[string]any{"to": assignee}); err != nil {
			return nil, err
		}
	}
	if status != task.StatusTodo {
		if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_status",
			map[string]any{"from": task.StatusTodo, "to": status}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTaskForUser(p.CreatedBy, id)
}

// taskCols 是任务查询的列序：连接出项目名、处理人、创建者、仓库，再带三个读取时算的派生字段
// （未解除的关联会话数、最近活动时间、关联会话的 agent 去重）。查询必须是 taskJoins 的形态。
const taskCols = `k.id, k.project_id, p.name, k.title, k.status, k.priority, k.labels,
	k.assignee_id, a.username, a.display_name,
	k.repo_id, r.repo,
	k.branch, k.due_at,
	k.created_by, c.username, c.display_name,
	k.created_at, k.updated_at, k.done_at, k.deleted_at,
	(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL),
	MAX(k.updated_at,
		COALESCE((SELECT MAX(t.updated_at) FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
			WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL), 0),
		COALESCE((SELECT MAX(cm.created_at) FROM task_comments cm WHERE cm.task_id = k.id), 0)),
	COALESCE((SELECT GROUP_CONCAT(DISTINCT t.source) FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
		WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL), '')`

const taskJoins = ` FROM tasks k
	LEFT JOIN projects p ON p.id = k.project_id
	LEFT JOIN users a ON a.id = k.assignee_id
	LEFT JOIN repos r ON r.id = k.repo_id
	LEFT JOIN users c ON c.id = k.created_by`

// scanTask 按 taskCols 扫描一行；full 为 true 时后面还跟着 body、acceptance、deliverables 三列。
// JSON 列与可空的连接列都先扫进 string / NullString 再组装——database/sql 不往自定义类型里扫。
func scanTask(sc func(...any) error, full bool) (*task.Task, error) {
	tk := &task.Task{}
	var assigneeID, assigneeName, assigneeDisplay sql.NullString
	var repoID, repoName sql.NullString
	var creatorID, creatorName, creatorDisplay sql.NullString
	var labels, sources string
	dest := []any{
		&tk.ID, &tk.ProjectID, &tk.ProjectName, &tk.Title, &tk.Status, &tk.Priority, &labels,
		&assigneeID, &assigneeName, &assigneeDisplay,
		&repoID, &repoName,
		&tk.Branch, &tk.DueAt,
		&creatorID, &creatorName, &creatorDisplay,
		&tk.CreatedAt, &tk.UpdatedAt, &tk.DoneAt, &tk.DeletedAt,
		&tk.SessionCount, &tk.LastActivityAt, &sources,
	}
	var dels string
	if full {
		dest = append(dest, &tk.Body, &tk.Acceptance, &dels)
	}
	err := sc(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(labels), &tk.Labels); err != nil {
		return nil, err
	}
	if full {
		tk.Deliverables = []task.Deliverable{}
		if err := json.Unmarshal([]byte(dels), &tk.Deliverables); err != nil {
			return nil, err
		}
	}
	if assigneeID.Valid {
		tk.Assignee = &task.UserRef{ID: assigneeID.String, Username: assigneeName.String, DisplayName: assigneeDisplay.String}
	}
	if repoID.Valid {
		tk.Repo = &task.RepoRef{ID: repoID.String, Repo: repoName.String}
	}
	if creatorID.Valid {
		tk.CreatedBy = &task.UserRef{ID: creatorID.String, Username: creatorName.String, DisplayName: creatorDisplay.String}
	}
	tk.Sources = []string{}
	if sources != "" {
		tk.Sources = strings.Split(sources, ",")
	}
	return tk, nil
}

// GetTaskForUser 按 TaskCanSeeSQL 取任务全文；不可见与不存在均返回 ErrNotFound。
// 回收站里的任务也返回（带 deletedAt），恢复与回收站视图要用。
func (d *DB) GetTaskForUser(userID, taskID string) (*task.Task, error) {
	args := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	return scanTask(d.QueryRow(`SELECT `+taskCols+`, k.body, k.acceptance, k.deliverables`+taskJoins+`
		WHERE k.id = ? AND `+TaskCanSeeSQL, args...).Scan, true)
}

// TaskFilter 是任务列表的过滤条件。
type TaskFilter struct {
	UserID    string
	ProjectID string
	Status    task.Status
	Assignee  string // 用户 id
	Label     string
	Deleted   bool // true = 回收站：只有任务的创建者与有管理权的人看得到
	Limit     int
}

// ListTasksForUser 按 TaskCanSeeSQL 列出任务摘要，先按优先级、再按创建时间排序。
// 回收站视图在谓词之上再叠 taskAdminSQL。不传 Limit 时 200 条，最多 500 条。
func (d *DB) ListTasksForUser(f TaskFilter) ([]task.TaskSummary, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	where := TaskCanSeeSQL
	args := TaskCanSeeArgs(f.UserID)
	if f.Deleted {
		where += ` AND k.deleted_at IS NOT NULL AND (` + taskAdminSQL + `)`
		args = append(args, taskAdminArgs(f.UserID)...)
	} else {
		where += ` AND k.deleted_at IS NULL`
	}
	if f.ProjectID != "" {
		where += ` AND k.project_id = ?`
		args = append(args, f.ProjectID)
	}
	if f.Status != "" {
		where += ` AND k.status = ?`
		args = append(args, string(f.Status))
	}
	if f.Assignee != "" {
		where += ` AND k.assignee_id = ?`
		args = append(args, f.Assignee)
	}
	if f.Label != "" {
		where += ` AND EXISTS (SELECT 1 FROM json_each(k.labels) je WHERE je.value = ?)`
		args = append(args, f.Label)
	}
	rows, err := d.Query(`SELECT `+taskCols+taskJoins+` WHERE `+where+`
		ORDER BY CASE k.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
			k.created_at, k.id
		LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.TaskSummary{}
	for rows.Next() {
		tk, err := scanTask(rows.Scan, false)
		if err != nil {
			return nil, err
		}
		out = append(out, tk.TaskSummary)
	}
	return out, rows.Err()
}

// taskProjectForWrite 是对任务做写操作之前的统一判定，返回任务所在的项目。
//
//	ErrNotFound    任务不可见或不存在（同一个响应，不泄露存在性）
//	ErrTaskDeleted 任务在回收站
//	ErrReadOnly    所在项目已归档
func taskProjectForWrite(q rowQuerier, userID, taskID string) (string, error) {
	var projectID string
	var deleted, archived sql.NullInt64
	args := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	err := q.QueryRow(`SELECT k.project_id, k.deleted_at, p.archived_at FROM tasks k
		JOIN projects p ON p.id = k.project_id
		WHERE k.id = ? AND `+TaskCanSeeSQL, args...).Scan(&projectID, &deleted, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch {
	case deleted.Valid:
		return "", ErrTaskDeleted
	case archived.Valid:
		return "", ErrReadOnly
	}
	return projectID, nil
}

// TaskChange 是一次修改里值得记事件的变化。
type TaskChange struct {
	Fields     []string    // 改动过的普通字段名（处理人与状态各有自己的事件）
	StatusFrom task.Status // 空串表示状态没变
	StatusTo   task.Status
	AssigneeTo *string // 非 nil 表示处理人变了；指向空串表示清空
}

// UpdateTaskForUser 改任务：只动被设置的字段；读旧值、更新、写事件在同一事务里。
// 任务不可见、在回收站、所在项目已归档时返回对应哨兵，不做任何修改。
func (d *DB) UpdateTaskForUser(userID, taskID string, u task.TaskUpdate) (*task.Task, TaskChange, error) {
	var ch TaskChange
	tx, err := d.Begin()
	if err != nil {
		return nil, ch, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return nil, ch, err
	}
	old, err := scanTask(tx.QueryRow(`SELECT `+taskCols+`, k.body, k.acceptance, k.deliverables`+taskJoins+`
		WHERE k.id = ?`, taskID).Scan, true)
	if err != nil {
		return nil, ch, err
	}

	now := time.Now().UnixMilli()
	set := []string{"updated_at = ?"}
	args := []any{now}
	setStr := func(col, field string, p *string, oldVal string) {
		if p == nil || *p == oldVal {
			return
		}
		set = append(set, col+" = ?")
		args = append(args, *p)
		ch.Fields = append(ch.Fields, field)
	}
	setJSON := func(col, field string, newVal []byte, oldVal any) {
		oldJSON, _ := json.Marshal(oldVal)
		if string(newVal) == string(oldJSON) {
			return
		}
		set = append(set, col+" = ?")
		args = append(args, string(newVal))
		ch.Fields = append(ch.Fields, field)
	}
	setStr("title", "title", u.Title, old.Title)
	setStr("body", "body", u.Body, old.Body)
	setStr("acceptance", "acceptance", u.Acceptance, old.Acceptance)
	setStr("branch", "branch", u.Branch, old.Branch)
	if u.Deliverables != nil {
		newJSON, _ := json.Marshal(*u.Deliverables)
		setJSON("deliverables", "deliverables", newJSON, old.Deliverables)
	}
	if u.Priority != nil && *u.Priority != old.Priority {
		set = append(set, "priority = ?")
		args = append(args, *u.Priority)
		ch.Fields = append(ch.Fields, "priority")
	}
	if u.Labels != nil {
		newJSON, _ := json.Marshal(task.NormalizeLabels(*u.Labels))
		setJSON("labels", "labels", newJSON, old.Labels)
	}
	if u.AssigneeID != nil {
		from := ""
		if old.Assignee != nil {
			from = old.Assignee.ID
		}
		if to := *u.AssigneeID; to != from {
			if to == "" {
				set = append(set, "assignee_id = NULL")
			} else {
				set = append(set, "assignee_id = ?")
				args = append(args, to)
			}
			ch.AssigneeTo = &to
		}
	}
	if u.RepoID != nil {
		from := ""
		if old.Repo != nil {
			from = old.Repo.ID
		}
		if to := *u.RepoID; to != from {
			if to == "" {
				set = append(set, "repo_id = NULL")
			} else {
				set = append(set, "repo_id = ?")
				args = append(args, to)
			}
			ch.Fields = append(ch.Fields, "repo")
		}
	}
	if u.DueAt != nil {
		var from int64
		if old.DueAt != nil {
			from = *old.DueAt
		}
		if to := *u.DueAt; to != from {
			if to == 0 {
				set = append(set, "due_at = NULL")
			} else {
				set = append(set, "due_at = ?")
				args = append(args, to)
			}
			ch.Fields = append(ch.Fields, "dueAt")
		}
	}
	status := old.Status
	if u.Status != nil && *u.Status != old.Status {
		status = *u.Status
		set = append(set, "status = ?")
		args = append(args, status)
		ch.StatusFrom, ch.StatusTo = old.Status, status
	}
	if status == task.StatusDone && old.DoneAt == nil {
		set = append(set, "done_at = ?")
		args = append(args, now)
	}
	if status != task.StatusDone && old.DoneAt != nil {
		set = append(set, "done_at = NULL")
	}

	if len(set) == 1 { // 只有 updated_at：没有任何字段变化，不更新也不记事件
		return old, ch, tx.Commit()
	}
	args = append(args, taskID)
	if _, err := tx.Exec(`UPDATE tasks SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, ch, err
	}
	if len(ch.Fields) > 0 {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_updated", map[string]any{"fields": ch.Fields}); err != nil {
			return nil, ch, err
		}
	}
	if ch.StatusTo != "" {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_status",
			map[string]any{"from": ch.StatusFrom, "to": ch.StatusTo}); err != nil {
			return nil, ch, err
		}
	}
	if ch.AssigneeTo != nil {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_assigned",
			map[string]any{"to": nullable(*ch.AssigneeTo)}); err != nil {
			return nil, ch, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, ch, err
	}
	tk, err := d.GetTaskForUser(userID, taskID)
	return tk, ch, err
}

// DeleteTaskForUser 把任务移入回收站；RestoreTaskForUser 把它取回来。
// 都只允许有管理权的人做（taskAdminSQL）；已归档的项目里不能删。
func (d *DB) DeleteTaskForUser(userID, taskID string) error {
	return d.setTaskDeleted(userID, taskID, true)
}

func (d *DB) RestoreTaskForUser(userID, taskID string) error {
	return d.setTaskDeleted(userID, taskID, false)
}

func (d *DB) setTaskDeleted(userID, taskID string, del bool) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 先判可见性与归档，再谈权限：不可见是 404，归档是只读——回收站也冻结。
	var archived sql.NullInt64
	seen := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	err = tx.QueryRow(`SELECT p.archived_at FROM tasks k JOIN projects p ON p.id = k.project_id
		WHERE k.id = ? AND `+TaskCanSeeSQL, seen...).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if archived.Valid {
		return ErrReadOnly
	}
	// cond 必须以 k.id = ? 开头：下面的参数是 [新值, taskID, 管理权三参]，少了这一项参数就整体错位，
	// 而且有管理权的人会把项目里的任务全部删掉（TestTaskVisibility 专门盯这一点）。
	cond := `k.id = ? AND k.deleted_at IS NOT NULL`
	var value any
	kind := "task_restored"
	if del {
		cond = `k.id = ? AND k.deleted_at IS NULL AND EXISTS (SELECT 1 FROM projects p WHERE p.id = k.project_id AND p.archived_at IS NULL)`
		value = time.Now().UnixMilli()
		kind = "task_deleted"
	}
	args := []any{value, taskID}
	args = append(args, taskAdminArgs(userID)...)
	res, err := tx.Exec(`UPDATE tasks AS k SET deleted_at = ? WHERE `+cond+` AND `+taskAdminSQL, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, taskID).Scan(&projectID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, kind, nil); err != nil {
		return err
	}
	return tx.Commit()
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -l internal/db && go vet ./internal/db/ && go test ./internal/db/ -count=1`
Expected: 全部 PASS。`TestCreateTaskConcurrentNumbers` 偶发失败且错误里带 `database is locked` 的话，把发现记进本文件的「计划级修订记录」——那说明 busy_timeout 在这条路径上不够，不要靠加大重试掩盖。

- [ ] **Step 5: Commit**

```bash
git add internal/db/tasks.go internal/db/tasks_test.go internal/db/collab_test.go
git commit -m "feat(collab): tasks in the data layer — monotonic ids, predicate-guarded reads, event-tracked updates"
```

---

### Task 10: 数据层——评论、附件、关联与标记关联

**Files:**
- Create: `internal/db/comments.go`、`internal/db/attachments.go`、`internal/db/task_sessions.go`
- Test: `internal/db/comments_test.go`、`internal/db/attachments_test.go`、`internal/db/task_sessions_test.go`
- Modify: `internal/db/tasks_test.go`（补上 Task 9 留到现在的两行）

- [ ] **Step 1: 写失败的测试**

`internal/db/comments_test.go`：

```go
package db

import (
	"errors"
	"testing"
)

func TestComments(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "评论")

	first, err := d.AddComment(peer.ID, tk.ID, "第一条")
	if err != nil || first.Author == nil || first.Author.Username != "peer" || first.TaskID != tk.ID {
		t.Fatalf("AddComment = %+v, %v", first, err)
	}
	if _, err := d.AddComment(owner.ID, tk.ID, "第二条"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddComment(outsider.ID, tk.ID, "圈外人也想评论"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider comment: got %v", err)
	}
	list, err := d.ListComments(tk.ID, 50)
	if err != nil || len(list) != 2 || list[0].Body != "第一条" || list[1].Body != "第二条" {
		t.Fatalf("ListComments = %+v, %v", list, err)
	}

	// 作者本人可以改；项目管理员也可以改别人的；圈外人不行
	if err := d.EditCommentForUser(peer.ID, first.ID, "改过了"); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListComments(tk.ID, 50); list[0].Body != "改过了" || list[0].EditedAt == nil || list[1].EditedAt != nil {
		t.Errorf("after edit = %+v", list)
	}
	if err := d.EditCommentForUser(outsider.ID, first.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider edit: got %v", err)
	}
	if err := d.EditCommentForUser(owner.ID, first.ID, "项目管理员也能改"); err != nil {
		t.Errorf("project admin edit: %v", err)
	}
	if err := d.DeleteCommentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider delete: got %v", err)
	}
	if err := d.DeleteCommentForUser(peer.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListComments(tk.ID, 50); len(list) != 1 {
		t.Errorf("after delete = %+v", list)
	}
	// 动态里有一条 task_commented 指向被删掉的评论——事件不跟着删，界面要能显示「评论已删除」
	events, _, _ := d.ListEvents(EventQuery{UserID: peer.ID, TaskID: tk.ID})
	commented := 0
	for _, e := range events {
		if e.Kind == "task_commented" {
			commented++
		}
	}
	if commented != 2 {
		t.Errorf("task_commented events = %d, want 2", commented)
	}
}
```

`internal/db/attachments_test.go`：

```go
package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"lumen/internal/task"
)

// newAttachment 造一个内容各不相同的附件（sha 由 i 决定）。
func newAttachment(taskID, uploaderID string, i int) NewAttachment {
	return NewAttachment{TaskID: taskID, SHA256: fmt.Sprintf("%064x", i), Name: "a.txt",
		MediaType: "text/plain", Size: 1, UploaderID: uploaderID}
}

func TestAttachments(t *testing.T) {
	d := newTestDB(t)
	_, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "附件")

	first, err := d.AddAttachment(newAttachment(tk.ID, owner.ID, 1))
	if err != nil || first.Uploader == nil || first.Uploader.Username != "owner" || first.ID == "" {
		t.Fatalf("AddAttachment = %+v, %v", first, err)
	}
	if _, err := d.AddAttachment(newAttachment(tk.ID, peer.ID, 2)); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListAttachments(tk.ID); err != nil || len(list) != 2 {
		t.Fatalf("ListAttachments = %+v, %v", list, err)
	}
	// 可见性跟着任务走：成员看得到，圈外人不行
	if got, err := d.GetAttachmentForUser(peer.ID, first.ID); err != nil || got.ID != first.ID {
		t.Errorf("member get = %+v, %v", got, err)
	}
	if _, err := d.GetAttachmentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider get: got %v", err)
	}
	// 总量上限：已有 2 字节，再放一个贴着上限的文件就超了
	big := NewAttachment{TaskID: tk.ID, SHA256: strings.Repeat("c", 64), Name: "big.bin",
		MediaType: "application/octet-stream", Size: task.MaxAttachmentTotal, UploaderID: owner.ID}
	if _, err := d.AddAttachment(big); !errors.Is(err, ErrAttachmentTooLarge) {
		t.Errorf("total limit: got %v", err)
	}
	// 数量上限：用一个新任务贴着上限加
	full := mustTask(t, d, pr.ID, owner.ID, "附件数量上限")
	for i := 0; i < task.MaxAttachments; i++ {
		if _, err := d.AddAttachment(newAttachment(full.ID, owner.ID, i)); err != nil {
			t.Fatalf("attachment %d: %v", i, err)
		}
	}
	if _, err := d.AddAttachment(newAttachment(full.ID, owner.ID, task.MaxAttachments)); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("count limit: got %v", err)
	}
	// 删除：上传者，或对该任务有管理权的人；peer 对 first 两者都不是
	if err := d.DeleteAttachmentForUser(peer.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("peer delete: got %v", err)
	}
	if err := d.DeleteAttachmentForUser(outsider.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider delete: got %v", err)
	}
	if err := d.DeleteAttachmentForUser(owner.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := d.ListAttachments(tk.ID); len(list) != 1 {
		t.Errorf("after delete = %+v", list)
	}
	// 圈外人不能往别人的任务上传
	if _, err := d.AddAttachment(newAttachment(tk.ID, outsider.ID, 9)); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider upload: got %v", err)
	}
}
```

`internal/db/task_sessions_test.go`：

```go
package db

import (
	"errors"
	"testing"
)

func TestSessionLinksManual(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	tk := mustTask(t, d, pr.ID, owner.ID, "关联")
	repo := d.mustCreateRepo(t, "github.com/o/r")
	peerTr := d.mustCreateTranscript(t, repo, peer.ID)
	outsiderTr := d.mustCreateTranscript(t, repo, outsider.ID)

	// 只有上传者本人能关联，而且必须是项目成员
	if _, err := d.LinkSessionForUser(owner.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("linking someone else's session: got %v", err)
	}
	if _, err := d.LinkSessionForUser(outsider.ID, tk.ID, outsiderTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-member link: got %v", err)
	}
	created, err := d.LinkSessionForUser(peer.ID, tk.ID, peerTr)
	if err != nil || !created {
		t.Fatalf("LinkSessionForUser = %v, %v", created, err)
	}
	if created, err = d.LinkSessionForUser(peer.ID, tk.ID, peerTr); err != nil || created {
		t.Fatalf("second link should be a no-op: %v, %v", created, err)
	}

	// D12 默认：owner 是项目管理员，但没有这个仓库的 ACL，看得到「另有 1 个」，看不到内容
	visible, hidden, err := d.ListTaskSessionsForUser(owner.ID, tk.ID)
	if err != nil || len(visible) != 0 || hidden != 1 {
		t.Fatalf("owner without consent: %d visible, %d hidden, %v", len(visible), hidden, err)
	}
	if visible, _, _ = d.ListTaskSessionsForUser(root.ID, tk.ID); len(visible) != 1 || visible[0].TranscriptID != peerTr || visible[0].How != "manual" {
		t.Errorf("site admin sees: %+v", visible)
	}
	mustExec(t, d, `UPDATE projects SET link_consent = 1 WHERE id = ?`, pr.ID)
	if visible, hidden, _ = d.ListTaskSessionsForUser(owner.ID, tk.ID); len(visible) != 1 || hidden != 0 {
		t.Errorf("owner with consent: %d visible, %d hidden", len(visible), hidden)
	}

	// 解除：上传者本人或项目管理员；写墓碑
	if err := d.UnlinkSessionForUser(outsider.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("outsider unlink: got %v", err)
	}
	if err := d.UnlinkSessionForUser(owner.ID, tk.ID, peerTr); err != nil {
		t.Fatal(err)
	}
	if visible, hidden, _ = d.ListTaskSessionsForUser(peer.ID, tk.ID); len(visible) != 0 || hidden != 0 {
		t.Errorf("after unlink: %d visible, %d hidden", len(visible), hidden)
	}
	if err := d.UnlinkSessionForUser(peer.ID, tk.ID, peerTr); !errors.Is(err, ErrNotFound) {
		t.Errorf("unlinking twice: got %v", err)
	}
	// 重新关联会清掉墓碑
	if created, err = d.LinkSessionForUser(peer.ID, tk.ID, peerTr); err != nil || !created {
		t.Errorf("re-link after unlink = %v, %v", created, err)
	}
}

func TestLinkTaskMarkers(t *testing.T) {
	d := newTestDB(t)
	root, owner, peer, outsider := collabUsers(t, d)
	pr := mustProject(t, d, owner, peer)
	mustTask(t, d, pr.ID, owner.ID, "标记关联") // T-1
	theirs := mustProject(t, d, outsider)
	mustTask(t, d, theirs.ID, outsider.ID, "圈外人的任务") // T-2
	repo := d.mustCreateRepo(t, "github.com/o/r")
	ownerTr := d.mustCreateTranscript(t, repo, owner.ID)
	peerTr := d.mustCreateTranscript(t, repo, peer.ID)
	outsiderTr := d.mustCreateTranscript(t, repo, outsider.ID)
	rootTr := d.mustCreateTranscript(t, repo, root.ID)

	linked, err := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"})
	if err != nil || len(linked) != 1 || linked[0] != "T-1" {
		t.Fatalf("LinkTaskMarkers = %q, %v", linked, err)
	}
	if linked, _ = d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("re-upload must not link twice: %q", linked)
	}
	// 上传者是成员才关联；站点 admin 不算成员
	if linked, _ := d.LinkTaskMarkers(peer.ID, peerTr, []string{"T-1"}); len(linked) != 1 {
		t.Errorf("member: %q", linked)
	}
	if linked, _ := d.LinkTaskMarkers(outsider.ID, outsiderTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("non-member: %q", linked)
	}
	if linked, _ := d.LinkTaskMarkers(root.ID, rootTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("site admin who is not a member: %q", linked)
	}
	// 不存在的任务、非法的 id：静默忽略
	if linked, _ := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-999", "bad"}); len(linked) != 0 {
		t.Errorf("unknown ids: %q", linked)
	}
	// 墓碑：解除过的关联不会被同一条标记加回来
	if err := d.UnlinkSessionForUser(owner.ID, "T-1", ownerTr); err != nil {
		t.Fatal(err)
	}
	if linked, _ := d.LinkTaskMarkers(owner.ID, ownerTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("tombstone must be respected: %q", linked)
	}
	// 已归档的项目不再接受关联
	if err := d.ArchiveProject(pr.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	lateTr := d.mustCreateTranscript(t, repo, peer.ID)
	if linked, _ := d.LinkTaskMarkers(peer.ID, lateTr, []string{"T-1"}); len(linked) != 0 {
		t.Errorf("archived project: %q", linked)
	}
	// 一个会话里有两个标记：各挂各的
	bothTr := d.mustCreateTranscript(t, repo, outsider.ID)
	if linked, _ := d.LinkTaskMarkers(outsider.ID, bothTr, []string{"T-1", "T-2"}); len(linked) != 1 || linked[0] != "T-2" {
		t.Errorf("two markers, one project is not ours: %q", linked)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run 'TestComments|TestAttachments|TestSessionLinks|TestLinkTaskMarkers' -count=1`
Expected: 编译失败，`undefined: AddComment`

- [ ] **Step 3: 写评论**

`internal/db/comments.go`：

```go
package db

import (
	"database/sql"
	"time"

	"lumen/internal/task"
)

// userRef 把用户行转成公开引用。
func userRef(u *User) *task.UserRef {
	return &task.UserRef{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName}
}

// AddComment 给任务加评论。任务不可写时返回 taskProjectForWrite 的哨兵。
func (d *DB) AddComment(userID, taskID, body string) (*task.Comment, error) {
	id := NewID()
	now := time.Now().UnixMilli()
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO task_comments (id, task_id, author_id, body, created_at) VALUES (?,?,?,?,?)`,
		id, taskID, userID, body, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_commented", map[string]any{"comment_id": id}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	author, err := d.GetUser(userID)
	if err != nil {
		return nil, err
	}
	return &task.Comment{ID: id, TaskID: taskID, Author: userRef(author), Body: body, CreatedAt: now}, nil
}

// ListComments 返回任务最近的 limit 条评论，按时间正序（界面从上往下读）。
// 不带可见性判定——调用前 handler 已经确认调用者能看见任务。
func (d *DB) ListComments(taskID string, limit int) ([]task.Comment, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.Query(`SELECT cm.id, cm.task_id, cm.author_id, u.username, u.display_name, cm.body, cm.created_at, cm.edited_at
		FROM task_comments cm LEFT JOIN users u ON u.id = cm.author_id
		WHERE cm.task_id = ? ORDER BY cm.created_at DESC, cm.id DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Comment{}
	for rows.Next() {
		var c task.Comment
		var authorID, username, displayName sql.NullString
		if err := rows.Scan(&c.ID, &c.TaskID, &authorID, &username, &displayName, &c.Body, &c.CreatedAt, &c.EditedAt); err != nil {
			return nil, err
		}
		if authorID.Valid {
			c.Author = &task.UserRef{ID: authorID.String, Username: username.String, DisplayName: displayName.String}
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 { // 最新在前取出来，界面要最旧在前
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// EditCommentForUser 改评论正文：作者，或对该任务有管理权的人。找不到或无权时返回 ErrNotFound。
func (d *DB) EditCommentForUser(userID, commentID, body string) error {
	args := append([]any{body, time.Now().UnixMilli(), commentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`UPDATE task_comments SET body = ?, edited_at = ? WHERE id = ? AND (author_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_comments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCommentForUser 删评论：作者，或对该任务有管理权的人。
// 事件不跟着删——动态里那条 task_commented 仍指向它，界面要能显示「评论已删除」。
func (d *DB) DeleteCommentForUser(userID, commentID string) error {
	args := append([]any{commentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`DELETE FROM task_comments WHERE id = ? AND (author_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_comments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
```

- [ ] **Step 4: 写附件**

`internal/db/attachments.go`：

```go
package db

import (
	"database/sql"
	"errors"
	"time"

	"lumen/internal/task"
)

var (
	// ErrAttachmentLimit：单个任务的附件数量到顶了。
	ErrAttachmentLimit = errors.New("db: too many attachments")
	// ErrAttachmentTooLarge：加上这个文件会超过单个任务的附件总量。
	ErrAttachmentTooLarge = errors.New("db: attachments total too large")
)

type NewAttachment struct {
	TaskID, SHA256, Name, MediaType string
	Size                            int64
	UploaderID                      string
}

// AddAttachment 记一个附件：blobs 行按内容寻址幂等，附件行与事件在同一事务里。
// 任务不可写时返回 taskProjectForWrite 的哨兵；数量或总量超限返回 ErrAttachmentLimit /
// ErrAttachmentTooLarge。文件本身由调用方先落到 BlobDir/blobs/<sha>。
func (d *DB) AddAttachment(a NewAttachment) (*task.Attachment, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, a.UploaderID, a.TaskID)
	if err != nil {
		return nil, err
	}
	var count int
	var total int64
	if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM task_attachments WHERE task_id = ?`,
		a.TaskID).Scan(&count, &total); err != nil {
		return nil, err
	}
	if count >= task.MaxAttachments {
		return nil, ErrAttachmentLimit
	}
	if total+a.Size > task.MaxAttachmentTotal {
		return nil, ErrAttachmentTooLarge
	}
	if _, err := tx.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)
		ON CONFLICT(sha256) DO NOTHING`, a.SHA256, a.MediaType, a.Size, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO task_attachments (id, task_id, sha256, name, media_type, size, uploader_id, created_at)
		VALUES (?,?,?,?,?,?,?,?)`, id, a.TaskID, a.SHA256, a.Name, a.MediaType, a.Size, a.UploaderID, now); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, projectID, &a.TaskID, a.UploaderID, "task_attachment",
		map[string]any{"attachment_id": id, "name": a.Name}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	uploader, err := d.GetUser(a.UploaderID)
	if err != nil {
		return nil, err
	}
	return &task.Attachment{ID: id, TaskID: a.TaskID, SHA256: a.SHA256, Name: a.Name, MediaType: a.MediaType,
		Size: a.Size, Uploader: userRef(uploader), CreatedAt: now}, nil
}

const attachmentCols = `a.id, a.task_id, a.sha256, a.name, a.media_type, a.size, a.uploader_id, u.username, u.display_name, a.created_at`

func scanAttachment(sc func(...any) error) (*task.Attachment, error) {
	att := &task.Attachment{}
	var uploaderID, username, displayName sql.NullString
	if err := sc(&att.ID, &att.TaskID, &att.SHA256, &att.Name, &att.MediaType, &att.Size,
		&uploaderID, &username, &displayName, &att.CreatedAt); err != nil {
		return nil, err
	}
	if uploaderID.Valid {
		att.Uploader = &task.UserRef{ID: uploaderID.String, Username: username.String, DisplayName: displayName.String}
	}
	return att, nil
}

// ListAttachments 列出任务的附件，新的在前。不带可见性判定——调用前 handler 已确认调用者能看见任务。
func (d *DB) ListAttachments(taskID string) ([]task.Attachment, error) {
	rows, err := d.Query(`SELECT `+attachmentCols+` FROM task_attachments a
		LEFT JOIN users u ON u.id = a.uploader_id
		WHERE a.task_id = ? ORDER BY a.created_at DESC, a.id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.Attachment{}
	for rows.Next() {
		att, err := scanAttachment(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *att)
	}
	return out, rows.Err()
}

// GetAttachmentForUser 按 TaskCanSeeSQL 取一个附件；回收站里的任务视同没有。
func (d *DB) GetAttachmentForUser(userID, attachmentID string) (*task.Attachment, error) {
	args := append([]any{attachmentID}, TaskCanSeeArgs(userID)...)
	att, err := scanAttachment(d.QueryRow(`SELECT `+attachmentCols+` FROM task_attachments a
		JOIN tasks k ON k.id = a.task_id
		LEFT JOIN users u ON u.id = a.uploader_id
		WHERE a.id = ? AND k.deleted_at IS NULL AND `+TaskCanSeeSQL, args...).Scan)
	if err != nil && err.Error() == sql.ErrNoRows.Error() {
		return nil, ErrNotFound
	}
	return att, err
}

// DeleteAttachmentForUser 删一个附件：上传者，或对该任务有管理权的人。
// 只删关联行，blob 文件保留——与 transcript blob 的现状一致，不做回收。
func (d *DB) DeleteAttachmentForUser(userID, attachmentID string) error {
	args := append([]any{attachmentID, userID}, taskAdminArgs(userID)...)
	res, err := d.Exec(`DELETE FROM task_attachments WHERE id = ? AND (uploader_id = ?
		OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_attachments.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
```

- [ ] **Step 5: 写关联**

`internal/db/task_sessions.go`：

```go
package db

import (
	"database/sql"
	"errors"
	"time"

	"lumen/internal/task"
)

// ListTaskSessionsForUser 返回任务的关联会话里调用者看得见的那部分，以及看不见的数量。
//
// 每一条都要再过一遍会话谓词（D12）：任务可见不等于会话可见，没有仓库 ACL 的项目成员
// 只看得到「另有 N 个」。调用前 handler 已确认调用者能看见任务。
func (d *DB) ListTaskSessionsForUser(userID, taskID string) ([]task.SessionLink, int, error) {
	args := append([]any{taskID}, CanSeeArgs(userID)...)
	rows, err := d.Query(`SELECT t.id, t.transcript_id, t.source, u.username, t.model, t.cwd, t.message_count,
		t.created_at, t.updated_at, lnk.how, lnk.created_at
		FROM task_sessions lnk
		JOIN tasks tk ON tk.id = lnk.task_id
		JOIN transcripts t ON t.id = lnk.transcript_id
		JOIN users u ON u.id = t.user_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND tk.deleted_at IS NULL AND `+TranscriptCanSeeSQL+`
		ORDER BY lnk.created_at DESC`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []task.SessionLink{}
	for rows.Next() {
		var l task.SessionLink
		if err := rows.Scan(&l.TranscriptID, &l.SessionID, &l.Source, &l.Username, &l.Model, &l.Cwd,
			&l.MessageCount, &l.CreatedAt, &l.UpdatedAt, &l.How, &l.LinkedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := d.QueryRow(`SELECT COUNT(*) FROM task_sessions lnk JOIN tasks tk ON tk.id = lnk.task_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND tk.deleted_at IS NULL`, taskID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total - len(out), nil
}

// linkable 判断调用者能不能把会话关联到任务：任务是项目成员可见范围内未删除的、项目未归档，
// 且会话是这个人的。调用方已经另外确认过调用者是项目成员（见各调用点）。
func linkable(q rowQuerier, userID, taskID, transcriptRowID string) (projectID string, err error) {
	args := []any{userID, taskID, transcriptRowID, userID}
	err = q.QueryRow(`SELECT k.project_id FROM tasks k
		JOIN project_members pm ON pm.project_id = k.project_id AND pm.user_id = ?
		JOIN projects p ON p.id = k.project_id AND p.archived_at IS NULL
		WHERE k.id = ? AND k.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM transcripts t WHERE t.id = ? AND t.user_id = ?)`, args...).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return projectID, err
}

// LinkSessionForUser 是网页手工关联：只有会话的上传者本人能做，且必须是任务所在项目的成员。
// 重新关联会清掉墓碑并把 how 记为 manual。返回是否产生了新的关联（已关联的再次调用是空操作）。
func (d *DB) LinkSessionForUser(userID, taskID, transcriptRowID string) (bool, error) {
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	projectID, err := linkable(tx, userID, taskID, transcriptRowID)
	if err != nil {
		return false, err
	}
	var removed sql.NullInt64
	err = tx.QueryRow(`SELECT removed_at FROM task_sessions WHERE task_id = ? AND transcript_id = ?`,
		taskID, transcriptRowID).Scan(&removed)
	switch {
	case err == nil && !removed.Valid: // 已经关联着
		return false, tx.Rollback()
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.Exec(`INSERT INTO task_sessions (task_id, transcript_id, how, linked_by, created_at)
			VALUES (?,?,'manual',?,?)`, taskID, transcriptRowID, userID, time.Now().UnixMilli()); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	default: // 墓碑：清掉
		if _, err := tx.Exec(`UPDATE task_sessions SET removed_at = NULL, how = 'manual', linked_by = ?
			WHERE task_id = ? AND transcript_id = ?`, userID, taskID, transcriptRowID); err != nil {
			return false, err
		}
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_session_linked",
		map[string]any{"transcript_id": transcriptRowID, "how": "manual"}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// UnlinkSessionForUser 解除关联：写墓碑而不是删行，标记不会把解除掉的关联再加回来（D25）。
// 会话的上传者、或对该任务有管理权的人可以。不存在、已解除、或无权时返回 ErrNotFound。
func (d *DB) UnlinkSessionForUser(userID, taskID, transcriptRowID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args := []any{time.Now().UnixMilli(), taskID, transcriptRowID, userID}
	args = append(args, taskAdminArgs(userID)...)
	res, err := tx.Exec(`UPDATE task_sessions SET removed_at = ?
		WHERE task_id = ? AND transcript_id = ? AND removed_at IS NULL
		  AND (EXISTS (SELECT 1 FROM transcripts t WHERE t.id = task_sessions.transcript_id AND t.user_id = ?)
		    OR EXISTS (SELECT 1 FROM tasks k WHERE k.id = task_sessions.task_id AND `+taskAdminSQL+`))`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, taskID).Scan(&projectID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, "task_session_unlinked",
		map[string]any{"transcript_id": transcriptRowID}); err != nil {
		return err
	}
	return tx.Commit()
}

// LinkTaskMarkers 把会话里的标记落成关联（ingest 提交之后调用，协作设计 §8.3）。
//
// 条件：任务存在、未删除、项目未归档，且上传者是该项目的成员。这里刻意不看站点 admin——
// 「关联即同意」的同意只能来自成员。已有的关联（含墓碑）不动。返回新建关联对应的任务 id。
func (d *DB) LinkTaskMarkers(userID, transcriptRowID string, ids []string) ([]string, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var linked []string
	for _, id := range ids {
		if !task.ValidID(id) {
			continue
		}
		res, err := tx.Exec(`INSERT INTO task_sessions (task_id, transcript_id, how, linked_by, created_at)
			SELECT k.id, ?, 'marker', ?, ? FROM tasks k
			JOIN project_members pm ON pm.project_id = k.project_id AND pm.user_id = ?
			JOIN projects p ON p.id = k.project_id AND p.archived_at IS NULL
			WHERE k.id = ? AND k.deleted_at IS NULL
			ON CONFLICT DO NOTHING`, transcriptRowID, userID, time.Now().UnixMilli(), userID, id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			var projectID string
			if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, id).Scan(&projectID); err != nil {
				return nil, err
			}
			if err := insertEvent(tx, projectID, &id, userID, "task_session_linked",
				map[string]any{"transcript_id": transcriptRowID, "how": "marker"}); err != nil {
				return nil, err
			}
			linked = append(linked, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return linked, nil
}
```

- [ ] **Step 6: 补上 Task 9 留到现在的断言，跑数据层全部测试**

在 `internal/db/tasks_test.go` 的 `TestTaskWriteStateSentinels` 函数末尾（该函数的最后一个 `}` 之前）追加：

```go
	if _, err := d.AddComment(owner.ID, tk.ID, "x"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("comment on archived project: got %v", err)
	}
```

Run: `gofmt -l internal/db && go vet ./internal/db/ && go test ./internal/db/ -count=1`
Expected: 全部 PASS

- [ ] **Step 7: Commit**

```bash
git add internal/db/comments.go internal/db/attachments.go internal/db/task_sessions.go internal/db/comments_test.go internal/db/attachments_test.go internal/db/task_sessions_test.go internal/db/tasks_test.go
git commit -m "feat(collab): comments, attachments and task-session links in the data layer"
```

---

### Task 11: API——辅助函数与项目端点

**Files:**
- Create: `internal/api/collab_helpers.go`、`internal/api/project_handlers.go`
- Modify: `internal/api/server.go`（路由）
- Test: `internal/api/collab_project_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_project_test.go`。先放后面所有 API 测试共用的夹具与请求辅助，再是项目端点的测试：

```go
package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"lumen/internal/db"
	"lumen/internal/task"
)

// collabFixture 是一组现成的协作数据：站点 admin root、项目管理员 owner、成员 peer、圈外人
// outsider，以及 owner 建的项目。tokens 的键是用户名。
type collabFixture struct {
	s        *Server
	ts       *httptest.Server
	root     *db.User
	owner    *db.User
	peer     *db.User
	outsider *db.User
	project  *task.Project
	tokens   map[string]string
}

func newCollabFixture(t *testing.T) *collabFixture {
	t.Helper()
	s, ts := newTestServer(t)
	f := &collabFixture{s: s, ts: ts, tokens: map[string]string{}}
	for _, name := range []string{"root", "owner", "peer", "outsider"} {
		u := mustCreateUser(t, s, name) // 第一个用户 root 是站点 admin
		f.tokens[name] = loginAs(t, ts, u)
		switch name {
		case "root":
			f.root = u
		case "owner":
			f.owner = u
		case "peer":
			f.peer = u
		case "outsider":
			f.outsider = u
		}
	}
	// 直接走 db 建项目，省得每个测试都先过一遍 API
	var err error
	if f.project, err = s.DB.CreateProject(db.CreateProjectParams{Name: "门户", CreatedBy: f.owner.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.SetProjectMember(f.project.ID, f.peer.ID, "member", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func pstr(s string) *string { return &s }

// do 以 user 的身份发请求；body 非 nil 时按 JSON 发送。返回状态码与响应体。
func (f *collabFixture) do(t *testing.T, user, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// ok 断言 2xx，并把响应体解码进 out（out 可以是 nil）。
func (f *collabFixture) ok(t *testing.T, user, method, path string, body, out any) {
	t.Helper()
	code, raw := f.do(t, user, method, path, body)
	if code < 200 || code > 299 {
		t.Fatalf("%s %s as %s: status %d, body %s", method, path, user, code, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: bad json: %v\n%s", method, path, err, raw)
		}
	}
}

// want 断言状态码与错误码，返回响应体。
func (f *collabFixture) want(t *testing.T, user, method, path string, body any, status int, errCode string) []byte {
	t.Helper()
	code, raw := f.do(t, user, method, path, body)
	if code != status {
		t.Fatalf("%s %s as %s: status %d, want %d, body %s", method, path, user, code, status, raw)
	}
	if errCode != "" {
		var got struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.Error != errCode {
			t.Fatalf("%s %s as %s: error = %q, want %q (body %s)", method, path, user, got.Error, errCode, raw)
		}
	}
	return raw
}

// mustCreateTask 直接走 db 建一个任务，返回它。
func (f *collabFixture) mustCreateTask(t *testing.T, title string) *task.Task {
	t.Helper()
	tk, err := f.s.DB.CreateTask(db.NewTask{ProjectID: f.project.ID, CreatedBy: f.owner.ID,
		Fields: task.TaskUpdate{Title: pstr(title)}})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestProjectEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID

	// 列表：成员看得到，圈外人看不到，站点 admin 全看
	var list struct {
		Projects []task.ProjectSummary `json:"projects"`
	}
	f.ok(t, "peer", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 1 || list.Projects[0].Role != "member" || len(list.Projects[0].Counts) != 4 {
		t.Fatalf("peer list = %+v", list.Projects)
	}
	f.ok(t, "outsider", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 0 {
		t.Errorf("outsider list = %+v", list.Projects)
	}
	f.ok(t, "root", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 1 || list.Projects[0].Role != "site_admin" {
		t.Errorf("site admin list = %+v", list.Projects)
	}
	f.want(t, "nobody", "GET", "/api/projects", nil, 401, "unauthorized")

	// 详情：不可见与不存在都是 404
	var pr task.Project
	f.ok(t, "owner", "GET", "/api/projects/"+id, nil, &pr)
	if pr.Role != "admin" || len(pr.Members) != 2 || pr.Name != "门户" {
		t.Errorf("owner view = %+v", pr)
	}
	f.want(t, "outsider", "GET", "/api/projects/"+id, nil, 404, "not_found")
	f.want(t, "peer", "GET", "/api/projects/no-such", nil, 404, "not_found")

	// 创建：任何登录用户都可以，创建者成为项目管理员；名字必填
	var created task.Project
	f.ok(t, "outsider", "POST", "/api/projects", map[string]any{"name": "另一个项目", "goal": "目标"}, &created)
	if created.Role != "admin" || len(created.Members) != 1 || created.Goal != "目标" {
		t.Errorf("created = %+v", created)
	}
	raw := f.want(t, "outsider", "POST", "/api/projects", map[string]any{"name": "  "}, 400, "validation_failed")
	var bad struct {
		Detail []task.ValidationError `json:"detail"`
	}
	if err := json.Unmarshal(raw, &bad); err != nil || len(bad.Detail) == 0 || bad.Detail[0].Field != "name" {
		t.Errorf("validation detail = %s", raw)
	}
	f.want(t, "outsider", "POST", "/api/projects", map[string]any{}, 400, "validation_failed")
	f.want(t, "outsider", "POST", "/api/projects", "not an object", 400, "bad_request")

	// 修改：只有项目管理员；「关联即同意」开关也在这里
	f.want(t, "peer", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 403, "forbidden")
	f.want(t, "outsider", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 404, "not_found")
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": true, "name": "门户 v2"}, &pr)
	if !pr.LinkConsent || pr.Name != "门户 v2" {
		t.Errorf("after patch = %+v", pr)
	}
	f.ok(t, "root", "PATCH", "/api/projects/"+id, map[string]any{"description": "一句话"}, &pr) // 站点 admin 不是成员也能管
	if pr.Description != "一句话" {
		t.Errorf("site admin patch = %+v", pr)
	}
	// 改动进了动态
	events, _, err := f.s.DB.ListEvents(db.EventQuery{UserID: f.owner.ID, ProjectID: id})
	if err != nil {
		t.Fatal(err)
	}
	updates := 0
	for _, e := range events {
		if e.Kind == "project_updated" {
			updates++
		}
	}
	if updates != 2 {
		t.Errorf("project_updated events = %d, want 2", updates)
	}

	// 有任务的项目不能删；没任务的可以，且只有项目管理员能删
	f.mustCreateTask(t, "有历史")
	f.want(t, "owner", "DELETE", "/api/projects/"+id, nil, 400, "project_has_tasks")
	f.want(t, "peer", "DELETE", "/api/projects/"+created.ID, nil, 404, "not_found")

	// 归档后只读：改不了，也删不了（对已归档项目的写操作一律 read_only，先于其它判断）
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/archive", nil, nil)
	f.ok(t, "owner", "GET", "/api/projects/"+id, nil, &pr)
	if pr.ArchivedAt == nil {
		t.Fatal("archive did not take effect")
	}
	f.want(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 403, "read_only")
	f.want(t, "owner", "DELETE", "/api/projects/"+id, nil, 403, "read_only")

	f.ok(t, "outsider", "DELETE", "/api/projects/"+created.ID, nil, nil)
	f.want(t, "outsider", "GET", "/api/projects/"+created.ID, nil, 404, "not_found")
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run TestProjectEndpoints -count=1`
Expected: FAIL，`/api/projects` 返回 404（路由还不存在），`peer list` 为空导致 `Fatalf`

- [ ] **Step 3: 写辅助函数**

`internal/api/collab_helpers.go`：

```go
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// decodeJSON 把请求体解到 v；失败时已写 400 bad_request，返回 false。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, 400, "bad_request")
		return false
	}
	return true
}

// writeValidation 写 400 validation_failed，detail 是 [{field, reason}]。
func writeValidation(w http.ResponseWriter, errs task.ValidationErrors) {
	writeJSON(w, 400, map[string]any{"error": "validation_failed", "detail": errs})
}

// writeCollabErr 把 db 层的哨兵错误映射成状态码；其余一律 500 internal。
func writeCollabErr(w http.ResponseWriter, err error) {
	code, errCode := 500, "internal"
	switch {
	case errors.Is(err, db.ErrNotFound), errors.Is(err, db.ErrTaskDeleted):
		code, errCode = 404, "not_found"
	case errors.Is(err, db.ErrBadCursor):
		code, errCode = 400, "bad_request"
	case errors.Is(err, db.ErrReadOnly):
		code, errCode = 403, "read_only"
	case errors.Is(err, db.ErrLastProjectAdmin):
		code, errCode = 400, "last_admin"
	case errors.Is(err, db.ErrProjectHasTasks):
		code, errCode = 400, "project_has_tasks"
	case errors.Is(err, db.ErrAttachmentLimit):
		code, errCode = 400, "attachment_limit"
	case errors.Is(err, db.ErrAttachmentTooLarge):
		code, errCode = 413, "body_too_large"
	}
	writeErr(w, code, errCode)
}

// requireProjectAdmin 取项目并确认调用者能管理它：项目管理员或站点 admin，且项目未归档。
// 失败时已写好响应，返回 nil。
func (s *Server) requireProjectAdmin(w http.ResponseWriter, userID, projectID string) *task.Project {
	pr, err := s.DB.GetProjectForUser(userID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return nil
	}
	if pr.Role != "admin" {
		writeErr(w, 403, "forbidden")
		return nil
	}
	if pr.ArchivedAt != nil {
		writeErr(w, 403, "read_only")
		return nil
	}
	return pr
}

// taskIDParam 取路径里的任务 id；格式不对的直接 404，不进数据库。
func taskIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !task.ValidID(id) {
		writeErr(w, 404, "not_found")
		return "", false
	}
	return id, true
}

// strOf 返回指针指向的值，nil 时为空串。
func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
```

- [ ] **Step 4: 写项目端点**

`internal/api/project_handlers.go`：

```go
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// handleProjectsList 列出我可见的项目。
func (s *Server) handleProjectsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.ListProjectsForUser(UserFrom(r).ID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"projects": rows})
}

// handleProjectCreate 建项目：任何登录用户都可以，创建者成为项目管理员。
// 项目不授予任何仓库可见性（D12 默认），所以放开创建不会暴露任何东西。
func (s *Server) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in task.ProjectUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	pr, err := s.DB.CreateProject(db.CreateProjectParams{
		Name: *in.Name, Description: strOf(in.Description), Goal: strOf(in.Goal), CreatedBy: user.ID})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, pr)
}

// handleProjectGet 取项目。不可见与不存在同一个 404。
func (s *Server) handleProjectGet(w http.ResponseWriter, r *http.Request) {
	pr, err := s.DB.GetProjectForUser(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectUpdate 改项目的基本字段与「关联即同意」开关（项目管理员）。
func (s *Server) handleProjectUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in task.ProjectUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if _, err := s.DB.UpdateProjectFields(id, in, user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectArchive 归档项目，之后只读（项目管理员）。
func (s *Server) handleProjectArchive(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.ArchiveProject(id, user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleProjectDelete 删除项目。还有任务时返回 400 project_has_tasks——有历史的项目只能归档。
func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.DeleteProject(id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

- [ ] **Step 5: 挂路由**

`internal/api/server.go`，在 `prot.Post("/commit-track", s.handleCommitTrack)` 之后插入：

```go
			// 协作：项目（设计文档 2026-12-03-lumen-collaboration-design.md §11）。
			prot.Get("/projects", s.handleProjectsList)
			prot.Post("/projects", s.handleProjectCreate)
			prot.Get("/projects/{id}", s.handleProjectGet)
			prot.Patch("/projects/{id}", s.handleProjectUpdate)
			prot.Post("/projects/{id}/archive", s.handleProjectArchive)
			prot.Delete("/projects/{id}", s.handleProjectDelete)
```

- [ ] **Step 6: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -run 'TestProjectEndpoints' -count=1`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/api/collab_helpers.go internal/api/project_handlers.go internal/api/server.go internal/api/collab_project_test.go
git commit -m "feat(collab): project endpoints"
```

---

### Task 12: API——成员与仓库

**Files:**
- Create: `internal/api/project_member_handlers.go`
- Modify: `internal/api/server.go`（路由）
- Test: `internal/api/collab_project_test.go`（追加）

- [ ] **Step 1: 写失败的测试**

追加到 `internal/api/collab_project_test.go`：

```go
func TestMemberAndRepoEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID

	// 只有项目管理员能动成员
	f.want(t, "peer", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, 403, "forbidden")
	f.want(t, "outsider", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, 404, "not_found")
	f.want(t, "owner", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "nobody"}, 404, "unknown_user")

	// 按用户名精确添加；加进来之后对方就能看见项目
	var pr task.Project
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, &pr)
	if len(pr.Members) != 3 {
		t.Fatalf("members = %+v", pr.Members)
	}
	f.ok(t, "outsider", "GET", "/api/projects/"+id, nil, &pr)
	if pr.Role != "member" {
		t.Errorf("outsider role = %q", pr.Role)
	}
	// 站点 admin 也能管；角色可以是 admin
	f.ok(t, "root", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider", "role": "admin"}, &pr)
	f.want(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.peer.ID, map[string]any{"role": "boss"}, 400, "validation_failed")
	f.ok(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.outsider.ID, map[string]any{"role": "member"}, &pr)

	// 最后一名项目管理员不能被移除
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.owner.ID, nil, 400, "last_admin")
	f.ok(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.outsider.ID, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.outsider.ID, nil, 404, "not_found")
	// 改一个不是成员的人的角色：404，不会顺手把人加进来
	f.want(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.outsider.ID, map[string]any{"role": "member"}, 404, "not_found")
	f.want(t, "outsider", "GET", "/api/projects/"+id, nil, 404, "not_found")

	// 仓库：remote URL 与 host/owner/repo 两种写法，统一成小写
	f.want(t, "peer", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "github.com/o/r"}, 403, "forbidden")
	f.want(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "not a repo"}, 400, "validation_failed")
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "https://GitHub.com/Owner/Repo.git"}, &pr)
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "gitlab.com/group/sub/repo"}, &pr)
	if len(pr.Repos) != 2 || pr.Repos[0].Repo != "github.com/owner/repo" || pr.Repos[1].Repo != "gitlab.com/group/sub/repo" {
		t.Fatalf("repos = %+v", pr.Repos)
	}
	// ACL 缺口：2 个成员 × 2 个仓库；站点 admin 的视图里也有
	if len(pr.ACLGaps) != 4 {
		t.Fatalf("acl gaps = %+v", pr.ACLGaps)
	}
	f.ok(t, "root", "GET", "/api/projects/"+id, nil, &pr)
	if len(pr.ACLGaps) != 4 {
		t.Errorf("site admin acl gaps = %+v", pr.ACLGaps)
	}
	// 普通成员拿不到缺口报告。aclGaps 是 omitempty，成员的响应里根本没有这个字段——
	// 必须用一个新的变量接，解码进上面那个 pr 会沿用管理员视图里的旧值。
	var memberView task.Project
	f.ok(t, "peer", "GET", "/api/projects/"+id, nil, &memberView)
	if memberView.ACLGaps != nil {
		t.Errorf("member must not get acl gaps: %+v", memberView.ACLGaps)
	}
	// 摘掉仓库
	first := pr.Repos[0].ID
	f.ok(t, "owner", "DELETE", "/api/projects/"+id+"/repos/"+first, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/repos/"+first, nil, 404, "not_found")
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run TestMemberAndRepoEndpoints -count=1`
Expected: FAIL，`POST /api/projects/<id>/members` 返回 404 路由不存在

- [ ] **Step 3: 写实现**

`internal/api/project_member_handlers.go`：

```go
package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
	"lumen/internal/transcript"
)

// handleMemberAdd 加成员；已是成员时改角色。body {"username": "...", "role": "member"}。
// 按用户名精确查找，不提供搜索接口。
func (s *Server) handleMemberAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Role == "" {
		in.Role = "member"
	}
	if !task.ValidRole(in.Role) {
		writeValidation(w, task.ValidationErrors{{Field: "role", Reason: "unknown role"}})
		return
	}
	target, err := s.DB.GetUserByLogin(strings.TrimSpace(in.Username))
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "unknown_user")
		return
	}
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	s.setMemberRole(w, user, id, target.ID, in.Role)
}

// handleMemberRole 改成员的角色：body {"role": "admin"}。
// 不是成员的返回 404——改角色不会顺手把人加进来。
func (s *Server) handleMemberRole(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	targetID := chi.URLParam(r, "userId")
	member, err := s.DB.ProjectHasMember(id, targetID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !member {
		writeErr(w, 404, "not_found")
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !task.ValidRole(in.Role) {
		writeValidation(w, task.ValidationErrors{{Field: "role", Reason: "unknown role"}})
		return
	}
	s.setMemberRole(w, user, id, targetID, in.Role)
}

// setMemberRole 写入角色并返回更新后的项目。
func (s *Server) setMemberRole(w http.ResponseWriter, actor *db.User, projectID, userID, role string) {
	if err := s.DB.SetProjectMember(projectID, userID, role, actor.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err := s.DB.GetProjectForUser(actor.ID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleMemberRemove 移除成员。移掉的是最后一名项目管理员时返回 400 last_admin。
func (s *Server) handleMemberRemove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.RemoveProjectMember(id, chi.URLParam(r, "userId"), user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleProjectRepoAdd 把仓库挂到项目上：body {"repo": "<remote URL 或 host/owner/repo>"}。
// 两种写法都归一成与 watcher 相同的小写 host/owner/repo——两边用同一个函数。
func (s *Server) handleProjectRepoAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	var in struct {
		Repo string `json:"repo"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	repo := transcript.NormalizeRepo(in.Repo)
	if repo == "" {
		writeValidation(w, task.ValidationErrors{{Field: "repo", Reason: "unrecognized remote"}})
		return
	}
	repoID, err := s.DB.EnsureRepo(repo)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if err := s.DB.AddProjectRepo(id, repoID, user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectRepoRemove 把仓库从项目上摘掉。
func (s *Server) handleProjectRepoRemove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if s.requireProjectAdmin(w, user.ID, id) == nil {
		return
	}
	if err := s.DB.RemoveProjectRepo(id, chi.URLParam(r, "repoId"), user.ID); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

- [ ] **Step 4: 挂路由**

`internal/api/server.go`，在 `prot.Delete("/projects/{id}", s.handleProjectDelete)` 之后插入：

```go
			// 协作：项目的成员与仓库。
			prot.Post("/projects/{id}/members", s.handleMemberAdd)
			prot.Patch("/projects/{id}/members/{userId}", s.handleMemberRole)
			prot.Delete("/projects/{id}/members/{userId}", s.handleMemberRemove)
			prot.Post("/projects/{id}/repos", s.handleProjectRepoAdd)
			prot.Delete("/projects/{id}/repos/{repoId}", s.handleProjectRepoRemove)
```

- [ ] **Step 5: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -run 'TestProjectEndpoints|TestMemberAndRepoEndpoints' -count=1`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/api/project_member_handlers.go internal/api/server.go internal/api/collab_project_test.go
git commit -m "feat(collab): project member and repo endpoints"
```

---

### Task 13: API——任务与简报

**Files:**
- Create: `internal/api/task_handlers.go`
- Modify: `internal/api/server.go`（路由）
- Test: `internal/api/collab_task_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_task_test.go`：

```go
package api

import (
	"strings"
	"testing"

	"lumen/internal/task"
)

type taskListResp struct {
	Tasks []task.TaskSummary `json:"tasks"`
}

// taskDetail 是 GET /api/tasks/{id} 的响应形态。
type taskDetail struct {
	task.Task
	Comments       []task.Comment     `json:"comments"`
	Attachments    []task.Attachment  `json:"attachments"`
	Sessions       []task.SessionLink `json:"sessions"`
	HiddenSessions int                `json:"hiddenSessions"`
	Commits        []commitJSON       `json:"commits"`
}

func TestTaskEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	repo := mustCreateRepo(t, f.s, "github.com/o/r")
	if err := f.s.DB.AddProjectRepo(id, repo, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	create := "/api/projects/" + id + "/tasks"

	// 建：成员可以，圈外人不行；处理人必须是成员，仓库必须是项目仓库
	f.want(t, "outsider", "POST", create, map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "owner", "POST", create, map[string]any{"title": " "}, 400, "validation_failed")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x", "assigneeId": f.outsider.ID}, 400, "validation_failed")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x", "repoId": "no-such-repo"}, 400, "validation_failed")
	var tk task.Task
	f.ok(t, "peer", "POST", create, map[string]any{
		"title": "实现登录", "body": "背景", "acceptance": "能登录",
		"deliverables": []map[string]any{{"path": "docs/x.md", "note": "说明"}},
		"labels":       []string{"前端", "登录"},
		"assigneeId":   f.peer.ID, "repoId": repo, "branch": "feat", "priority": "high",
	}, &tk)
	if tk.ID != "T-1" || tk.Status != task.StatusTodo || tk.Body != "背景" || tk.Acceptance != "能登录" {
		t.Fatalf("created = %+v", tk)
	}
	if tk.Assignee == nil || tk.Assignee.Username != "peer" || tk.Repo == nil || tk.Repo.Repo != "github.com/o/r" || tk.Branch != "feat" {
		t.Errorf("refs = %+v / %+v / %q", tk.Assignee, tk.Repo, tk.Branch)
	}
	if len(tk.Labels) != 2 || len(tk.Deliverables) != 1 || tk.Priority != task.PriorityHigh {
		t.Errorf("fields = %q %+v %q", tk.Labels, tk.Deliverables, tk.Priority)
	}
	if tk.CreatedBy == nil || tk.CreatedBy.Username != "peer" || tk.ProjectName != "门户" {
		t.Errorf("creator / project = %+v / %q", tk.CreatedBy, tk.ProjectName)
	}
	var second task.Task
	f.ok(t, "root", "POST", create, map[string]any{"title": "站点 admin 建的"}, &second) // 站点 admin 不是成员也能建
	if second.ID != "T-2" {
		t.Errorf("second id = %q", second.ID)
	}

	// 列表与过滤
	var list taskListResp
	f.ok(t, "outsider", "GET", "/api/tasks", nil, &list)
	if len(list.Tasks) != 0 {
		t.Errorf("outsider list = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 2 || list.Tasks[0].ID != "T-1" { // 高优先级排在前面
		t.Errorf("project list = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?assignee=me", nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-1" {
		t.Errorf("assignee=me = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?label=前端", nil, &list)
	if len(list.Tasks) != 1 {
		t.Errorf("label filter = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?status=done", nil, &list)
	if len(list.Tasks) != 0 {
		t.Errorf("status filter = %+v", list.Tasks)
	}
	f.want(t, "peer", "GET", "/api/tasks?status=later", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/tasks?assignee=someone", nil, 400, "bad_request")

	// 详情：全文，附带空的评论 / 附件 / 会话 / 提交
	var detail taskDetail
	f.ok(t, "peer", "GET", "/api/tasks/T-1", nil, &detail)
	if detail.Title != "实现登录" || detail.Comments == nil || detail.Attachments == nil || detail.Sessions == nil || detail.Commits == nil {
		t.Errorf("detail = %+v / %d %d %d %d", detail.Task, len(detail.Comments), len(detail.Attachments), len(detail.Sessions), len(detail.Commits))
	}
	f.want(t, "outsider", "GET", "/api/tasks/T-1", nil, 404, "not_found")
	f.want(t, "peer", "GET", "/api/tasks/nope", nil, 404, "not_found")

	// 改：成员可改；清空处理人用空串；状态变了会带出 done_at
	f.want(t, "outsider", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"assigneeId": f.outsider.ID}, 400, "validation_failed")
	f.ok(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "doing", "assigneeId": ""}, &tk)
	if tk.Status != task.StatusDoing || tk.Assignee != nil || tk.Title != "实现登录" {
		t.Errorf("after patch = %+v", tk.TaskSummary)
	}
	f.ok(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "done"}, &tk)
	if tk.DoneAt == nil {
		t.Error("done should set doneAt")
	}
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"status": "later"}, 400, "validation_failed")

	// 删除与恢复：创建者或项目管理员；回收站只对他们可见
	f.want(t, "outsider", "DELETE", "/api/tasks/T-1", nil, 404, "not_found")
	f.ok(t, "peer", "DELETE", "/api/tasks/T-1", nil, nil) // peer 是创建者
	f.ok(t, "peer", "GET", "/api/tasks?deleted=1", nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-1" {
		t.Errorf("recycle bin for creator = %+v", list.Tasks)
	}
	f.ok(t, "owner", "GET", "/api/tasks?deleted=1", nil, &list)
	if len(list.Tasks) != 1 {
		t.Errorf("recycle bin for project admin = %+v", list.Tasks)
	}
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].ID != "T-2" {
		t.Errorf("board after delete = %+v", list.Tasks)
	}
	f.want(t, "peer", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 404, "not_found")
	f.want(t, "outsider", "POST", "/api/tasks/T-1/restore", nil, 404, "not_found")
	f.ok(t, "owner", "POST", "/api/tasks/T-1/restore", nil, nil)
	f.ok(t, "peer", "GET", "/api/tasks?project="+id, nil, &list)
	if len(list.Tasks) != 2 {
		t.Errorf("board after restore = %+v", list.Tasks)
	}

	// 已归档的项目只读
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/archive", nil, nil)
	f.want(t, "owner", "PATCH", "/api/tasks/T-1", map[string]any{"title": "x"}, 403, "read_only")
	f.want(t, "owner", "POST", create, map[string]any{"title": "x"}, 403, "read_only")
	f.want(t, "owner", "DELETE", "/api/tasks/T-1", nil, 403, "read_only")
}

func TestTaskBriefEndpoint(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "实现登录页 [lumen-task:T-9]")
	var out struct {
		Brief string `json:"brief"`
	}
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID+"/brief", nil, &out)
	if !strings.HasPrefix(out.Brief, "[lumen-task:T-1] 实现登录页 [lumen task:T-9]\n") {
		t.Errorf("brief = %q", out.Brief)
	}
	if !strings.Contains(out.Brief, "## 完成后") {
		t.Errorf("brief is truncated: %q", out.Brief)
	}
	f.want(t, "outsider", "GET", "/api/tasks/"+tk.ID+"/brief", nil, 404, "not_found")
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run 'TestTaskEndpoints|TestTaskBriefEndpoint' -count=1`
Expected: FAIL，`POST /api/projects/<id>/tasks` 返回 404

- [ ] **Step 3: 写实现**

`internal/api/task_handlers.go`：

```go
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/task"
)

// handleTasksList 列出我可见的任务摘要。
// query: project、status、assignee=me、label、deleted=1（回收站）。
func (s *Server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	f := db.TaskFilter{UserID: user.ID, ProjectID: q.Get("project"), Label: q.Get("label"),
		Deleted: q.Get("deleted") == "1"}
	if v := q.Get("status"); v != "" {
		f.Status = task.Status(v)
		if !f.Status.Valid() {
			writeErr(w, 400, "bad_request")
			return
		}
	}
	if v := q.Get("assignee"); v != "" {
		if v != "me" {
			writeErr(w, 400, "bad_request")
			return
		}
		f.Assignee = user.ID
	}
	rows, err := s.DB.ListTasksForUser(f)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tasks": rows})
}

// handleTaskCreate 在项目里建任务：项目成员与站点 admin 都可以。
// 处理人必须是项目成员、仓库必须是项目仓库，否则 400 并指向对应字段。
func (s *Server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	projectID := chi.URLParam(r, "id")
	var in task.TaskUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if pr.ArchivedAt != nil {
		writeErr(w, 403, "read_only")
		return
	}
	errs, err := s.checkTaskRefs(projectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	tk, err := s.DB.CreateTask(db.NewTask{ProjectID: projectID, CreatedBy: user.ID, Fields: in})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, tk)
}

// checkTaskRefs 校验被设置的处理人是项目成员、仓库是项目仓库。
func (s *Server) checkTaskRefs(projectID string, in task.TaskUpdate) (task.ValidationErrors, error) {
	var errs task.ValidationErrors
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		member, err := s.DB.ProjectHasMember(projectID, *in.AssigneeID)
		if err != nil {
			return nil, err
		}
		if !member {
			errs = append(errs, task.ValidationError{Field: "assigneeId", Reason: "not a project member"})
		}
	}
	if in.RepoID != nil && *in.RepoID != "" {
		has, err := s.DB.ProjectHasRepo(projectID, *in.RepoID)
		if err != nil {
			return nil, err
		}
		if !has {
			errs = append(errs, task.ValidationError{Field: "repoId", Reason: "not a project repo"})
		}
	}
	return errs, nil
}

// handleTaskGet 返回任务全文与它的评论、附件、关联会话、提交。
// 关联会话与提交里的每一条都过了会话谓词：任务可见不等于会话可见（D12）。
func (s *Server) handleTaskGet(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	tk, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	comments, err := s.DB.ListComments(id, 50)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	attachments, err := s.DB.ListAttachments(id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	sessions, hidden, err := s.DB.ListTaskSessionsForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	commits, err := s.listTaskCommits(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, struct {
		*task.Task
		Comments       []task.Comment     `json:"comments"`
		Attachments    []task.Attachment  `json:"attachments"`
		Sessions       []task.SessionLink `json:"sessions"`
		HiddenSessions int                `json:"hiddenSessions"`
		Commits        []commitJSON       `json:"commits"`
	}{tk, comments, attachments, sessions, hidden, commits})
}

// listTaskCommits 列出关联会话回读到的提交。每条提交都要过会话谓词——提交标题来自会话输出，
// 没有仓库 ACL 的项目成员不能借任务页看到（D12）。
func (s *Server) listTaskCommits(userID, taskID string) ([]commitJSON, error) {
	args := append([]any{taskID}, db.CanSeeArgs(userID)...)
	rows, err := s.DB.Query(`SELECT c.id, c.repo_path, c.sha, c.title, c.branch, c.committed_at
		FROM commits c
		JOIN task_sessions lnk ON lnk.transcript_id = c.transcript_id
		JOIN transcripts t ON t.id = c.transcript_id
		WHERE lnk.task_id = ? AND lnk.removed_at IS NULL AND `+db.TranscriptCanSeeSQL+`
		ORDER BY COALESCE(c.committed_at, c.created_at), c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []commitJSON{}
	for rows.Next() {
		var c commitJSON
		if err := rows.Scan(&c.ID, &c.RepoPath, &c.Sha, &c.Title, &c.Branch, &c.CommittedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// handleTaskUpdate 改任务：缺省的字段不改，空值清空。任何项目成员都可以改。
func (s *Server) handleTaskUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in task.TaskUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	old, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	errs, err := s.checkTaskRefs(old.ProjectID, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	tk, _, err := s.DB.UpdateTaskForUser(user.ID, id, in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, tk)
}

// handleTaskDelete 把任务移进回收站；handleTaskRestore 取回来。创建者或项目管理员可以。
func (s *Server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTaskRestore(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.RestoreTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleTaskBrief 返回任务简报的文本。渲染只有 task.Brief 这一处，lumen mcp 以后也取同一个结果。
func (s *Server) handleTaskBrief(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	tk, err := s.DB.GetTaskForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"brief": task.Brief(tk)})
}
```

- [ ] **Step 4: 挂路由**

`internal/api/server.go`，在 `prot.Delete("/projects/{id}/repos/{repoId}", s.handleProjectRepoRemove)` 之后插入：

```go
			// 协作：任务与简报。
			prot.Get("/tasks", s.handleTasksList)
			prot.Post("/projects/{id}/tasks", s.handleTaskCreate)
			prot.Get("/tasks/{id}", s.handleTaskGet)
			prot.Patch("/tasks/{id}", s.handleTaskUpdate)
			prot.Delete("/tasks/{id}", s.handleTaskDelete)
			prot.Post("/tasks/{id}/restore", s.handleTaskRestore)
			prot.Get("/tasks/{id}/brief", s.handleTaskBrief)
```

- [ ] **Step 5: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -run 'TestTask|TestProject|TestMember' -count=1`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/api/task_handlers.go internal/api/server.go internal/api/collab_task_test.go
git commit -m "feat(collab): task endpoints and brief"
```

---

### Task 14: API——评论与动态

**Files:**
- Create: `internal/api/comment_handlers.go`、`internal/api/event_handlers.go`
- Modify: `internal/api/server.go`（路由）
- Test: `internal/api/collab_comment_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_comment_test.go`：

```go
package api

import (
	"reflect"
	"sort"
	"testing"

	"lumen/internal/task"
)

type eventListResp struct {
	Events     []task.Event `json:"events"`
	NextCursor string       `json:"nextCursor"`
}

func kinds(events []task.Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}

// newestFirst 断言事件按创建时间从新到旧。
func newestFirst(t *testing.T, events []task.Event) {
	t.Helper()
	for i := 1; i < len(events); i++ {
		if events[i-1].CreatedAt < events[i].CreatedAt {
			t.Fatalf("events are not newest first: %v", kinds(events))
		}
	}
}

func TestCommentEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "实现登录页")
	add := "/api/tasks/" + tk.ID + "/comments"

	f.want(t, "outsider", "POST", add, map[string]any{"body": "x"}, 404, "not_found")
	f.want(t, "peer", "POST", add, map[string]any{"body": "  "}, 400, "validation_failed")
	var c task.Comment
	f.ok(t, "peer", "POST", add, map[string]any{"body": "我来做"}, &c)
	if c.Author == nil || c.Author.Username != "peer" || c.TaskID != tk.ID {
		t.Fatalf("comment = %+v", c)
	}
	// 改：作者或项目管理员
	f.ok(t, "peer", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "改主意了"}, nil)
	f.want(t, "outsider", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "x"}, 404, "not_found")
	f.ok(t, "owner", "PATCH", "/api/comments/"+c.ID, map[string]any{"body": "项目管理员也能改"}, nil)
	var detail taskDetail
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Comments) != 1 || detail.Comments[0].Body != "项目管理员也能改" || detail.Comments[0].EditedAt == nil {
		t.Errorf("comments in detail = %+v", detail.Comments)
	}
	// 删
	f.want(t, "outsider", "DELETE", "/api/comments/"+c.ID, nil, 404, "not_found")
	f.ok(t, "peer", "DELETE", "/api/comments/"+c.ID, nil, nil)
	f.ok(t, "peer", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Comments) != 0 {
		t.Errorf("comments after delete = %+v", detail.Comments)
	}
	// 已归档的项目不能评论
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/archive", nil, nil)
	f.want(t, "owner", "POST", add, map[string]any{"body": "x"}, 403, "read_only")
}

func TestEventEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	tk := f.mustCreateTask(t, "实现登录页")
	f.ok(t, "peer", "POST", "/api/tasks/"+tk.ID+"/comments", map[string]any{"body": "我来做"}, nil)

	// 可见性跟着项目走。夹具本身会产生一条「成员加入」，所以这里一共三条
	var feed eventListResp
	f.ok(t, "peer", "GET", "/api/events?project="+id, nil, &feed)
	got := kinds(feed.Events)
	sort.Strings(got)
	if want := []string{"project_member_added", "task_commented", "task_created"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("feed = %v, want %v", got, want)
	}
	newestFirst(t, feed.Events)
	for _, e := range feed.Events {
		if e.Kind == "task_commented" && (e.Actor == nil || e.Actor.Username != "peer") {
			t.Errorf("actor = %+v", e.Actor)
		}
	}
	f.ok(t, "outsider", "GET", "/api/events?project="+id, nil, &feed)
	if len(feed.Events) != 0 {
		t.Errorf("outsider feed = %v", kinds(feed.Events))
	}
	f.want(t, "nobody", "GET", "/api/events", nil, 401, "unauthorized")

	// 与我有关 = 我负责的或我创建的任务上的事件（项目级的「成员加入」不算）
	f.ok(t, "peer", "GET", "/api/events?scope=me", nil, &feed)
	if len(feed.Events) != 0 {
		t.Errorf("peer scope=me = %v", kinds(feed.Events))
	}
	f.ok(t, "owner", "GET", "/api/events?scope=me", nil, &feed)
	if len(feed.Events) != 2 {
		t.Errorf("owner scope=me = %v", kinds(feed.Events))
	}
	f.ok(t, "peer", "GET", "/api/events?task="+tk.ID, nil, &feed)
	if len(feed.Events) != 2 {
		t.Errorf("task filter = %v", kinds(feed.Events))
	}

	// 参数校验与分页：三条事件，每页两条
	f.want(t, "peer", "GET", "/api/events?cursor=bad", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?limit=0", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?limit=101", nil, 400, "bad_request")
	f.want(t, "peer", "GET", "/api/events?scope=theirs", nil, 400, "bad_request")
	f.ok(t, "peer", "GET", "/api/events?project="+id+"&limit=2", nil, &feed)
	if len(feed.Events) != 2 || feed.NextCursor == "" {
		t.Fatalf("page1 = %v, cursor %q", kinds(feed.Events), feed.NextCursor)
	}
	newestFirst(t, feed.Events)
	f.ok(t, "peer", "GET", "/api/events?project="+id+"&limit=2&cursor="+feed.NextCursor, nil, &feed)
	if len(feed.Events) != 1 || feed.NextCursor != "" || feed.Events[0].Kind != "project_member_added" {
		t.Errorf("page2 = %v, cursor %q", kinds(feed.Events), feed.NextCursor)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run 'TestCommentEndpoints|TestEventEndpoints' -count=1`
Expected: FAIL，`POST /api/tasks/T-1/comments` 返回 404

- [ ] **Step 3: 写评论端点**

`internal/api/comment_handlers.go`：

```go
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/task"
)

// handleCommentAdd 给任务加评论：body {"body": "..."}。任何项目成员都可以。
func (s *Server) handleCommentAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := task.ValidateComment(in.Body); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	c, err := s.DB.AddComment(user.ID, id, in.Body)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, c)
}

// handleCommentEdit 改评论正文：作者，或对该任务有管理权的人。
func (s *Server) handleCommentEdit(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in struct {
		Body string `json:"body"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := task.ValidateComment(in.Body); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if err := s.DB.EditCommentForUser(user.ID, chi.URLParam(r, "id"), in.Body); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleCommentDelete 删评论：作者，或对该任务有管理权的人。
func (s *Server) handleCommentDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := s.DB.DeleteCommentForUser(user.ID, chi.URLParam(r, "id")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

- [ ] **Step 4: 写动态端点**

`internal/api/event_handlers.go`：

```go
package api

import (
	"net/http"
	"strconv"

	"lumen/internal/db"
)

// handleEventsList 列出我可见的动态，最新在前。
// query: project、task、scope=all|me、cursor、limit（1..100，缺省 30）。
func (s *Server) handleEventsList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	limit := 30
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeErr(w, 400, "bad_request")
			return
		}
		limit = n
	}
	scope := q.Get("scope")
	if scope != "" && scope != "all" && scope != "me" {
		writeErr(w, 400, "bad_request")
		return
	}
	events, next, err := s.DB.ListEvents(db.EventQuery{
		UserID: user.ID, ProjectID: q.Get("project"), TaskID: q.Get("task"),
		Scope: scope, Cursor: q.Get("cursor"), Limit: limit,
	})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"events": events, "nextCursor": next})
}
```

- [ ] **Step 5: 挂路由**

`internal/api/server.go`，在 `prot.Get("/tasks/{id}/brief", s.handleTaskBrief)` 之后插入：

```go
			// 协作：评论与动态。
			prot.Post("/tasks/{id}/comments", s.handleCommentAdd)
			prot.Patch("/comments/{id}", s.handleCommentEdit)
			prot.Delete("/comments/{id}", s.handleCommentDelete)
			prot.Get("/events", s.handleEventsList)
```

- [ ] **Step 6: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -count=1`
Expected: 整个 api 包 PASS（含现有的读端点、ingest、分享测试——它们不受新路由影响）

- [ ] **Step 7: Commit**

```bash
git add internal/api/comment_handlers.go internal/api/event_handlers.go internal/api/server.go internal/api/collab_comment_test.go
git commit -m "feat(collab): comment and event endpoints"
```

---

### Task 15: API——附件上传、下载、删除

**Files:**
- Create: `internal/api/attachment_handlers.go`
- Modify: `internal/api/server.go`（路由）
- Test: `internal/api/collab_attachment_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_attachment_test.go`：

```go
package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"lumen/internal/redact"
	"lumen/internal/task"
)

// upload 以 user 的身份给任务上传一个文件，返回状态码与响应体。
// displayName 非空时放进表单字段 name——网页上传走这条路，不受文件名编码的影响。
func (f *collabFixture) upload(t *testing.T, user, taskID, filename, contentType, displayName string, content []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if displayName != "" {
		if err := mw.WriteField("name", displayName); err != nil {
			t.Fatal(err)
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req, err := http.NewRequest("POST", f.ts.URL+"/api/tasks/"+taskID+"/attachments", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// uploadOK 上传并断言 201，把响应解码进 out。
func (f *collabFixture) uploadOK(t *testing.T, user, taskID, filename, contentType, displayName string, content []byte, out any) {
	t.Helper()
	code, raw := f.upload(t, user, taskID, filename, contentType, displayName, content)
	if code != 201 {
		t.Fatalf("upload %s as %s: status %d, body %s", filename, user, code, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("upload %s: bad json: %v\n%s", filename, err, raw)
	}
}

// getRaw 发 GET 并返回整个响应（读响应头用）。
func (f *collabFixture) getRaw(t *testing.T, user, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", f.ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAttachmentEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "带附件")

	// 干净的文本文件：收下
	var att task.Attachment
	f.uploadOK(t, "owner", tk.ID, "notes.txt", "text/plain", "", []byte("hello\n"), &att)
	first := att.ID
	if att.Name != "notes.txt" || att.MediaType != "text/plain" || att.Size != 6 ||
		att.Uploader == nil || att.Uploader.Username != "owner" {
		t.Fatalf("attachment = %+v", att)
	}
	// 下载：白名单内的文本按原类型回，但强制下载；与 blob 是同一套响应头
	resp := f.getRaw(t, "owner", "/api/attachments/"+first)
	body := readBody(t, resp)
	ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
	if resp.StatusCode != 200 || body != "hello\n" {
		t.Errorf("download = %d %q", resp.StatusCode, body)
	}
	if ct != "text/plain" {
		t.Errorf("Content-Type = %q", ct)
	}
	if want := mime.FormatMediaType("attachment", map[string]string{"filename": "notes.txt"}); cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff header missing")
	}

	// 图片内联（界面里直接预览）；成员可以下载别人的附件
	png := []byte("\x89PNG\r\n\x1a\n")
	f.uploadOK(t, "owner", tk.ID, "pixel.png", "image/png", "", png, &att)
	resp = f.getRaw(t, "peer", "/api/attachments/"+att.ID)
	cd = resp.Header.Get("Content-Disposition")
	readBody(t, resp)
	if want := mime.FormatMediaType("inline", map[string]string{"filename": "pixel.png"}); cd != want {
		t.Errorf("image should be inline: Content-Disposition = %q, want %q", cd, want)
	}

	// 伪装成 HTML 的脚本：白名单外的类型一律 octet-stream + 强制下载
	f.uploadOK(t, "owner", tk.ID, "evil.html", "text/html", "", []byte("<script>alert(1)</script>"), &att)
	if att.MediaType != "application/octet-stream" {
		t.Errorf("media type outside the whitelist must collapse, got %q", att.MediaType)
	}
	resp = f.getRaw(t, "peer", "/api/attachments/"+att.ID)
	ct, cd = resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
	readBody(t, resp)
	if ct != "application/octet-stream" || !strings.HasPrefix(cd, "attachment;") {
		t.Errorf("html upload: Content-Type %q, Content-Disposition %q", ct, cd)
	}

	// 闸门：敏感文件名整文件拒绝；密钥正则按行报告，不回显内容
	code, raw := f.upload(t, "owner", tk.ID, ".env", "text/plain", "", []byte("DATABASE_URL=postgres://x\n"))
	if code != 400 || !strings.Contains(string(raw), "attachment_rejected") {
		t.Errorf("sensitive file name: %d %s", code, raw)
	}
	secret := "sk-ant-abcdefghijklmnopqrst"
	code, raw = f.upload(t, "owner", tk.ID, "notes.md", "text/markdown", "", []byte("line1\napi_key = \""+secret+"\"\n"))
	var rejected struct {
		Error  string                     `json:"error"`
		Detail redact.AttachmentRejection `json:"detail"`
	}
	if code != 400 || json.Unmarshal(raw, &rejected) != nil || rejected.Error != "attachment_rejected" {
		t.Fatalf("secret pattern: %d %s", code, raw)
	}
	if rejected.Detail.Line != 2 || strings.Contains(string(raw), secret) {
		t.Errorf("rejection = %+v, body leaks the secret: %s", rejected.Detail, raw)
	}

	// 超限：单文件上限是 10 MiB
	if code, raw = f.upload(t, "owner", tk.ID, "big.bin", "application/octet-stream", "",
		make([]byte, task.MaxAttachmentBytes+1)); code != 413 || !strings.Contains(string(raw), "body_too_large") {
		t.Errorf("oversized: %d %s", code, raw)
	}

	// 展示名走表单字段 name：路径与控制字符被清掉
	f.uploadOK(t, "owner", tk.ID, "upload.bin", "application/octet-stream", `..\..\etc\passwd`+"\x00", []byte("x"), &att)
	if att.Name != "passwd" {
		t.Errorf("cleaned name = %q", att.Name)
	}

	// 权限跟着任务走
	if code, _ = f.upload(t, "outsider", tk.ID, "x.txt", "text/plain", "", []byte("x")); code != 404 {
		t.Errorf("outsider upload: %d", code)
	}
	f.want(t, "outsider", "GET", "/api/attachments/"+first, nil, 404, "not_found")
	f.want(t, "peer", "DELETE", "/api/attachments/"+first, nil, 404, "not_found") // peer 不是上传者，也不是项目管理员
	f.want(t, "outsider", "DELETE", "/api/attachments/"+first, nil, 404, "not_found")
	f.ok(t, "owner", "DELETE", "/api/attachments/"+first, nil, nil)
	f.want(t, "owner", "GET", "/api/attachments/"+first, nil, 404, "not_found")

	// 任务进回收站后，附件跟着不可见
	var detail taskDetail
	f.ok(t, "owner", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Attachments) != 3 {
		t.Fatalf("attachments in detail = %+v", detail.Attachments)
	}
	f.ok(t, "owner", "DELETE", "/api/tasks/"+tk.ID, nil, nil)
	f.want(t, "owner", "GET", "/api/attachments/"+detail.Attachments[0].ID, nil, 404, "not_found")
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run TestAttachmentEndpoints -count=1`
Expected: FAIL，上传返回 404（路由不存在），`upload notes.txt as owner: status 404`

- [ ] **Step 3: 写实现**

`internal/api/attachment_handlers.go`：

```go
package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/redact"
	"lumen/internal/task"
)

// maxAttachmentBody 是上传请求体的上限：单个文件的上限再加 multipart 的开销。
const maxAttachmentBody = task.MaxAttachmentBytes + (1 << 20)

// handleAttachmentUpload 上传一个附件（multipart，文件字段名 file）。
//
// 闸门与 lumen mcp 的 task_attach 是同一份实现 redact.CheckAttachment（协作设计 §10.3）：
// 任务正文是别人写的，agent 会照着执行，所以不能靠模型判断什么该上传。
// 展示名优先取表单字段 name（网页上传用），否则取 multipart 的文件名；两种都经过清理。
func (s *Server) handleAttachmentUpload(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBody)
	file, header, err := r.FormFile("file")
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, 413, "body_too_large")
			return
		}
		writeErr(w, 400, "bad_multipart")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, task.MaxAttachmentBytes+1))
	if err != nil {
		writeErr(w, 400, "bad_multipart")
		return
	}
	if len(data) > task.MaxAttachmentBytes {
		writeErr(w, 413, "body_too_large")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = header.Filename
	}
	name = task.CleanFileName(name)
	if rej := redact.CheckAttachment(name, data); rej != nil {
		writeJSON(w, 400, map[string]any{"error": "attachment_rejected", "detail": rej})
		return
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	// 文件先落盘再写库：写库失败时留下一个没有引用的 blob 文件，无害；反过来会出现有记录没文件。
	if err := s.storeBlobBytes(sha, data); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	att, err := s.DB.AddAttachment(db.NewAttachment{
		TaskID: id, SHA256: sha, Name: name,
		MediaType:  normalizeBlobMediaType(header.Header.Get("Content-Type")),
		Size:       int64(len(data)),
		UploaderID: user.ID,
	})
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, att)
}

// handleAttachmentDownload 按任务的可见性放行。附件不走 transcript_blobs，所以不看 blob 的
// 会话可见性。响应头与 handleBlobServe 同一套策略：白名单内的图片内联，其余强制下载。
func (s *Server) handleAttachmentDownload(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	att, err := s.DB.GetAttachmentForUser(user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", att.SHA256))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", att.MediaType)
	disposition := "attachment"
	if blobInlineMediaTypes[att.MediaType] && strings.HasPrefix(att.MediaType, "image/") {
		disposition = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": att.Name}))
	// ServeContent 自动处理 HEAD 与 Range / If-* 条件请求。
	http.ServeContent(w, r, att.Name, time.Time{}, f)
}

// handleAttachmentDelete 删一个附件：上传者，或对该任务有管理权的人。
func (s *Server) handleAttachmentDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := s.DB.DeleteAttachmentForUser(user.ID, chi.URLParam(r, "id")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

- [ ] **Step 4: 挂路由**

`internal/api/server.go`，在 `prot.Get("/events", s.handleEventsList)` 之后插入：

```go
			// 协作：附件。
			prot.Post("/tasks/{id}/attachments", s.handleAttachmentUpload)
			prot.Get("/attachments/{id}", s.handleAttachmentDownload)
			prot.Delete("/attachments/{id}", s.handleAttachmentDelete)
```

- [ ] **Step 5: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -run 'TestAttachmentEndpoints|TestBlobMediaTypeHardening' -count=1`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/api/attachment_handlers.go internal/api/server.go internal/api/collab_attachment_test.go
git commit -m "feat(collab): attachment endpoints behind the redact gate"
```

---

### Task 16: API——会话关联与 `mine=1`

**Files:**
- Create: `internal/api/task_session_handlers.go`
- Modify: `internal/api/server.go`（路由）、`internal/db/queries.go`（`ListVisibleTranscripts` 加 `mine`）、`internal/api/read_handlers.go`（调用处）
- Test: `internal/api/collab_session_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_session_test.go`：

```go
package api

import (
	"testing"

	"lumen/internal/task"
)

type sessionListResp struct {
	Sessions       []task.SessionLink `json:"sessions"`
	HiddenSessions int                `json:"hiddenSessions"`
}

func TestSessionLinkEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	tk := f.mustCreateTask(t, "关联会话")
	path := "/api/tasks/" + tk.ID + "/sessions"
	repo := mustCreateRepo(t, f.s, "github.com/o/r")
	peerTr := mustCreateTranscript(t, f.s, repo, f.peer.ID)
	outsiderTr := mustCreateTranscript(t, f.s, repo, f.outsider.ID)
	mustStoreTranscriptJSON(t, f.s, peerTr, f.peer.ID, sampleTranscript)

	// 手工关联：只能关联本人上传的会话，且必须是项目成员。不满足时与「不存在」同一个 404。
	f.want(t, "owner", "POST", path, map[string]any{"transcriptId": peerTr}, 404, "not_found")
	f.want(t, "outsider", "POST", path, map[string]any{"transcriptId": outsiderTr}, 404, "not_found")
	var list sessionListResp
	f.ok(t, "peer", "POST", path, map[string]any{"transcriptId": peerTr}, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].TranscriptID != peerTr || list.Sessions[0].How != "manual" || list.Sessions[0].Username != "peer" {
		t.Fatalf("after link = %+v", list.Sessions)
	}

	// D12 默认：owner 是项目管理员但没有这个仓库的 ACL——看得到数量，看不到内容
	f.ok(t, "owner", "GET", path, nil, &list)
	if len(list.Sessions) != 0 || list.HiddenSessions != 1 {
		t.Fatalf("owner without consent: %d visible, %d hidden", len(list.Sessions), list.HiddenSessions)
	}
	var detail taskDetail
	f.ok(t, "owner", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Sessions) != 0 || detail.HiddenSessions != 1 {
		t.Errorf("detail for owner = %d visible, %d hidden", len(detail.Sessions), detail.HiddenSessions)
	}
	// 任务页不是绕过 ACL 的后门：会话详情、列表仍然受会话谓词保护
	f.want(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, 404, "not_found")
	var transcripts listTranscriptsResp
	f.ok(t, "owner", "GET", "/api/transcripts", nil, &transcripts)
	for _, tr := range transcripts.Transcripts {
		if tr.ID == peerTr {
			t.Error("owner must not see peer's transcript in the list while consent is off")
		}
	}

	// 打开「关联即同意」：整个会话对项目成员可见
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": true}, nil)
	f.ok(t, "owner", "GET", path, nil, &list)
	if len(list.Sessions) != 1 || list.HiddenSessions != 0 {
		t.Errorf("owner with consent: %d visible, %d hidden", len(list.Sessions), list.HiddenSessions)
	}
	f.ok(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, nil)
	f.ok(t, "owner", "GET", "/api/transcripts", nil, &transcripts)
	found := false
	for _, tr := range transcripts.Transcripts {
		if tr.ID == peerTr {
			found = true
		}
	}
	if !found {
		t.Error("consent on: linked transcript must appear in the list")
	}
	// 站点 admin 与上传者本人不依赖这个开关
	f.ok(t, "root", "GET", "/api/transcripts/"+peerTr, nil, nil)
	f.ok(t, "peer", "GET", "/api/transcripts/"+peerTr, nil, nil)

	// 关掉开关，可见性立刻收回
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": false}, nil)
	f.want(t, "owner", "GET", "/api/transcripts/"+peerTr, nil, 404, "not_found")

	// 解除：上传者本人或项目管理员
	f.want(t, "outsider", "DELETE", path+"/"+peerTr, nil, 404, "not_found")
	f.ok(t, "owner", "DELETE", path+"/"+peerTr, nil, nil)
	f.ok(t, "peer", "GET", path, nil, &list)
	if len(list.Sessions) != 0 || list.HiddenSessions != 0 {
		t.Errorf("after unlink = %+v", list)
	}
	// 重新关联会清掉墓碑
	f.ok(t, "peer", "POST", path, map[string]any{"transcriptId": peerTr}, &list)
	if len(list.Sessions) != 1 {
		t.Errorf("re-link = %+v", list)
	}

	// mine=1：只列本人上传的会话，给手工关联的挑选列表用
	f.ok(t, "peer", "GET", "/api/transcripts?mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 1 || transcripts.Transcripts[0].ID != peerTr {
		t.Errorf("peer mine=1 = %+v", transcripts.Transcripts)
	}
	f.ok(t, "owner", "GET", "/api/transcripts?mine=1", nil, &transcripts)
	if len(transcripts.Transcripts) != 0 {
		t.Errorf("owner mine=1 = %+v", transcripts.Transcripts)
	}
	// 不带 mine：站点 admin 照旧看到全部
	f.ok(t, "root", "GET", "/api/transcripts", nil, &transcripts)
	if len(transcripts.Transcripts) != 2 {
		t.Errorf("root list = %+v", transcripts.Transcripts)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run TestSessionLinkEndpoints -count=1`
Expected: FAIL，`POST /api/tasks/T-1/sessions` 返回 404

- [ ] **Step 3: 给 `ListVisibleTranscripts` 加 `mine`**

`internal/db/queries.go`：签名与注释改为

```go
// ListVisibleTranscripts 按 CanSee 谓词列出 transcripts，(created_at,id) DESC keyset 分页。
// repoID 非 nil 时按 repo 过滤；mine 为 true 时只列本人上传的（手工关联的挑选列表用）；
// cursor 为上一页返回的 TranscriptCursor（空串 = 第一页）；limit<=0 视为 20。
// 谓词与 CanSeeTranscript 同构（acl.go 片段）。
func (d *DB) ListVisibleTranscripts(userID string, repoID *string, mine bool, cursor string, limit int) ([]TranscriptRow, error) {
```

函数体里 `args := CanSeeArgs(userID)` 之后插入：

```go
	if mine {
		q += ` AND t.user_id = ?`
		args = append(args, userID)
	}
```

`internal/api/read_handlers.go`：`handleListTranscripts` 的注释补一行 `mine=1`，调用改为

```go
	rows, err := s.DB.ListVisibleTranscripts(user.ID, repoID, q.Get("mine") == "1", q.Get("cursor"), limit)
```

注释那行写成：

```go
// mine（可选，值为 1 时只列本人上传的）。
```

- [ ] **Step 4: 写关联端点**

`internal/api/task_session_handlers.go`：

```go
package api

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"lumen/internal/transcript"
)

// handleTaskSessions 列出任务的关联会话——只含调用者看得见的——与看不见的数量。
func (s *Server) handleTaskSessions(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if _, err := s.DB.GetTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	s.writeSessionList(w, user.ID, id)
}

// handleTaskSessionLink 手工关联：body {"transcriptId": "<transcripts 的行 id>"}。
// 只有会话的上传者本人、且是任务所在项目的成员才能做；不满足时与「不存在」同一个 404。
func (s *Server) handleTaskSessionLink(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		TranscriptID string `json:"transcriptId"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if _, err := s.DB.GetTaskForUser(user.ID, id); err != nil {
		writeCollabErr(w, err)
		return
	}
	if _, err := s.DB.LinkSessionForUser(user.ID, id, in.TranscriptID); err != nil {
		writeCollabErr(w, err)
		return
	}
	s.writeSessionList(w, user.ID, id)
}

// handleTaskSessionUnlink 解除关联。写墓碑，不删行：标记不会把解除掉的关联再加回来（D25）。
func (s *Server) handleTaskSessionUnlink(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id, ok := taskIDParam(w, r)
	if !ok {
		return
	}
	if err := s.DB.UnlinkSessionForUser(user.ID, id, chi.URLParam(r, "transcriptId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) writeSessionList(w http.ResponseWriter, userID, taskID string) {
	sessions, hidden, err := s.DB.ListTaskSessionsForUser(userID, taskID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sessions": sessions, "hiddenSessions": hidden})
}

// linkTaskMarkers 在 ingest 提交之后把会话里的任务标记落成关联（协作设计 §8.3）。
// 尽力而为：任何错误只记日志，不影响已经成功的 ingest——新子系统的问题不能让会话传不上来。
func (s *Server) linkTaskMarkers(userID, transcriptRowID string, msgs []transcript.Message) {
	ids := transcript.TaskMarkers(msgs)
	if len(ids) == 0 {
		return
	}
	linked, err := s.DB.LinkTaskMarkers(userID, transcriptRowID, ids)
	if err != nil {
		log.Printf("task markers: link %s by %s: %v", transcriptRowID, userID, err)
		return
	}
	if len(linked) > 0 {
		log.Printf("task markers: linked %s to %v", transcriptRowID, linked)
	}
}
```

- [ ] **Step 5: 挂路由**

`internal/api/server.go`，在 `prot.Delete("/attachments/{id}", s.handleAttachmentDelete)` 之后插入：

```go
			// 协作：任务的关联会话。
			prot.Get("/tasks/{id}/sessions", s.handleTaskSessions)
			prot.Post("/tasks/{id}/sessions", s.handleTaskSessionLink)
			prot.Delete("/tasks/{id}/sessions/{transcriptId}", s.handleTaskSessionUnlink)
```

- [ ] **Step 6: 跑测试确认通过**

Run: `gofmt -l internal/api internal/db && go vet ./internal/api/ ./internal/db/ && go test ./internal/api/ ./internal/db/ -count=1`
Expected: 两个包全部 PASS（`TestListTranscriptsACL` 等现有测试不受 `mine` 参数影响）

- [ ] **Step 7: Commit**

```bash
git add internal/api/task_session_handlers.go internal/api/server.go internal/db/queries.go internal/api/read_handlers.go internal/api/collab_session_test.go
git commit -m "feat(collab): manual session linking, consent-aware session list, mine filter"
```

---

### Task 17: ingest 之后的标记关联

这是 spec §17 的 T3 与 §18 的 A6、A7。`handleIngest` 的事务一字不改，只在提交成功之后加一行调用。

**Files:**
- Modify: `internal/api/ingest.go:140-144`
- Test: `internal/api/collab_ingest_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/collab_ingest_test.go`：

```go
package api

import (
	"encoding/json"
	"testing"
	"time"

	"lumen/internal/db"
	"lumen/internal/task"
	"lumen/internal/transcript"
)

// markedTranscript 造一份带（或不带）任务标记的最小会话 JSON，序列化是确定的：
// 同样的参数得到同样的字节，重复上传会落到 unchanged 分支。
func markedTranscript(id, userText, agentText string) string {
	tr := transcript.UnifiedTranscript{V: 1, ID: id, Source: transcript.SourceClaudeCode,
		Timestamp: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	if userText != "" {
		tr.Messages = append(tr.Messages, transcript.Message{Type: transcript.MsgUser, Text: userText})
	}
	if agentText != "" {
		tr.Messages = append(tr.Messages, transcript.Message{Type: transcript.MsgAgent, Text: agentText})
	}
	tr.MessageCount = len(tr.Messages)
	if userText != "" {
		tr.UserMsgCount = 1
	}
	b, _ := json.Marshal(tr) // 这个结构体的序列化不会失败
	return string(b)
}

// ingest 以 user 的身份上传会话 JSON，返回 transcript 行 id 与三态之一。
func (f *collabFixture) ingest(t *testing.T, user, tr string) (string, string) {
	t.Helper()
	body, ctype := ingestBody(t, tr, "")
	resp := postIngest(t, f.ts.URL, f.tokens[user], body, ctype)
	defer resp.Body.Close()
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 {
		t.Fatalf("ingest as %s: status %d, err %v", user, resp.StatusCode, err)
	}
	return out.ID, out.Status
}

func TestIngestLinksTaskMarkers(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "贴了简报的任务") // T-1，owner 的项目
	// 圈外人自己的项目与任务 T-2
	other, err := f.s.DB.CreateProject(db.CreateProjectParams{Name: "别人的项目", CreatedBy: f.outsider.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.CreateTask(db.NewTask{ProjectID: other.ID, CreatedBy: f.outsider.ID,
		Fields: task.TaskUpdate{Title: pstr("别的任务")}}); err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + tk.ID + "/sessions"
	var list sessionListResp
	sessions := func(user string) int {
		t.Helper()
		f.ok(t, user, "GET", path, nil, &list)
		return len(list.Sessions)
	}

	// 成员贴了简报：created 之后自动关联
	row, status := f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 做这个", ""))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Fatalf("after first upload: %d sessions", n)
	}
	if list.Sessions[0].TranscriptID != row || list.Sessions[0].How != "marker" {
		t.Errorf("link = %+v", list.Sessions[0])
	}
	var feed eventListResp
	f.ok(t, "owner", "GET", "/api/events?task="+tk.ID, nil, &feed)
	found := false
	for _, e := range feed.Events {
		if e.Kind == "task_session_linked" {
			found = true
		}
	}
	if !found {
		t.Errorf("no task_session_linked event: %v", kinds(feed.Events))
	}

	// 圈外人也贴了同一个标记：不是成员，不关联，也不报错
	if _, status = f.ingest(t, "outsider", markedTranscript("sess-outsider", "[lumen-task:T-1] 我也想做", "")); status != "created" {
		t.Errorf("outsider ingest status = %q", status)
	}
	if n := sessions("root"); n != 1 {
		t.Errorf("outsider's marker must not link: %d sessions", n)
	}

	// 同一个会话内容变化后重新上传（updated）：不重复
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 继续", "")); status != "updated" {
		t.Errorf("second upload status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Errorf("after update: %d sessions", n)
	}
	// 内容没变的重传（unchanged）：不变
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner", "[lumen-task:T-1] 继续", "")); status != "unchanged" {
		t.Errorf("third upload status = %q", status)
	}
	if n := sessions("owner"); n != 1 {
		t.Errorf("after unchanged: %d sessions", n)
	}

	// agent 回复里的标记也算（D17）：这是「agent 自己经 MCP 领任务」的流程
	if _, status = f.ingest(t, "owner", markedTranscript("sess-owner-2", "开始处理 T-1", "[lumen-task:T-1] 我开始处理")); status != "created" {
		t.Errorf("agent-marker upload status = %q", status)
	}
	if n := sessions("owner"); n != 2 {
		t.Errorf("agent marker: %d sessions", n)
	}

	// 不存在的任务、没有标记的会话：静默
	f.ingest(t, "owner", markedTranscript("sess-owner-3", "[lumen-task:T-999] 不存在的任务", ""))
	f.ingest(t, "owner", markedTranscript("sess-owner-4", "随便聊聊", ""))
	if n := sessions("owner"); n != 2 {
		t.Errorf("unknown marker / no marker: %d sessions", n)
	}

	// 一个会话里有两个标记，分别属于两个项目：各挂各的
	if _, status = f.ingest(t, "outsider", markedTranscript("sess-outsider-2", "[lumen-task:T-1] 和 [lumen-task:T-2]", "")); status != "created" {
		t.Errorf("two-marker upload status = %q", status)
	}
	f.ok(t, "outsider", "GET", "/api/tasks/T-2/sessions", nil, &list)
	if len(list.Sessions) != 1 {
		t.Errorf("outsider's own task should get the link: %+v", list.Sessions)
	}
}

// A7：关联出错不能影响采集。用一个触发器让关联写入失败，会话必须照常落库。
func TestIngestSurvivesLinkFailure(t *testing.T) {
	f := newCollabFixture(t)
	f.mustCreateTask(t, "任务")
	if _, err := f.s.DB.Exec(`CREATE TRIGGER block_task_session BEFORE INSERT ON task_sessions
		BEGIN SELECT RAISE(ABORT, 'blocked by test'); END`); err != nil {
		t.Fatal(err)
	}
	row, status := f.ingest(t, "owner", markedTranscript("sess-1", "[lumen-task:T-1] 做这个", ""))
	if status != "created" {
		t.Fatalf("ingest status = %q, want created", status)
	}
	f.want(t, "owner", "GET", "/api/transcripts/"+row, nil, 200, "")
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run 'TestIngestLinksTaskMarkers|TestIngestSurvivesLinkFailure' -count=1`
Expected: `TestIngestLinksTaskMarkers` FAIL，`after first upload: 0 sessions`；`TestIngestSurvivesLinkFailure` PASS（它只要求 ingest 不受影响，关联本来就没接上）

- [ ] **Step 3: 在 ingest 提交之后接上关联**

`internal/api/ingest.go`，created / updated 路径的末尾。把

```go
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "status": status})
}
```

改成

```go
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 关联任务标记放在提交之后、尽力而为：采集是底座，新子系统的问题不能让会话传不上来
	// （协作设计 §8.3）。unchanged 分支在前面已经返回，不走到这里。
	s.linkTaskMarkers(user.ID, id, tr.Messages)
	writeJSON(w, 200, map[string]any{"id": id, "status": status})
}
```

文件里还有一处同样的 `tx.Commit()`（unchanged 分支，第 95–100 行），**不要动它**：靠上面的 `id, status := existingID, "updated"` 那一段定位，改的是函数末尾的这一处。

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -l internal/api && go vet ./internal/api/ && go test ./internal/api/ -count=1`
Expected: 整个 api 包 PASS。`TestIngestSurvivesLinkFailure` 通过时，服务端日志里会有一条 `task markers: link … blocked by test`——这是预期的。

- [ ] **Step 5: Commit**

```bash
git add internal/api/ingest.go internal/api/collab_ingest_test.go
git commit -m "feat(collab): link task markers after ingest commits — best effort, capture untouched"
```

---

### Task 18: 收尾——全量门禁、真实进程冒烟、文档

**Files:**
- Create: `scripts/collab-c1-smoke.sh`、`docs/superpowers/notes/collab-c1-acceptance.md`
- Modify: `DEPLOY.md`、`AGENTS.md`（工作区根目录那份，不在 git 里）

- [ ] **Step 1: 跑全量门禁**

Run: `go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 无输出异常，全部 `ok`。16 个原有的含测试包一个都不能红——它们证明了采集、ACL、分享没有被协作改动碰坏。

- [ ] **Step 2: 写真实进程冒烟脚本**

`scripts/collab-c1-smoke.sh`：

```bash
#!/usr/bin/env bash
# 协作 C1「后端」的进程级冒烟：起一个真实的 lumen-server，用 curl 走一遍最小闭环。
#
# 用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里。只起服务端，不起 watcher 与客户端，不读任何家目录，不碰 OS keyring。
# 不影响别的 lumen-server（端口用 PORT，默认 3981）。末行输出 ok = 通过。
set -euo pipefail

REPO="${1:?用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3981}"
# / 与各盘符根（C:、C:/、C:\）都不能当工作目录——后面有 rm -rf "$WORK"。
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"

rm -rf "$WORK"
mkdir -p "$WORK/data"
# curl 是原生程序，读不了 msys 的 /tmp 这类虚拟路径：给它的文件路径用 Windows 写法。
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
cd "$REPO"
go build -o "$WORK/lumen-server.exe" ./cmd/lumen-server

# 起服务端。users 表是空的，预置的管理员就是 admin。
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true' EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/api/me" && break
  sleep 0.2
done

TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回的是 {"error":"..."}，不校验就会把它当 token 用。
[[ "$TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "没拿到 token，得到：$TOKEN"; cat "$WORK/server.log"; exit 1; }

api() { # api <method> <path> [json body]
  if [ -n "${3:-}" ]; then
    curl -s -X "$1" "$BASE$2" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d "$3"
  else
    curl -s -X "$1" "$BASE$2" -H "Authorization: Bearer $TOKEN"
  fi
}
expect() { # expect <说明> <实际> <应当包含的子串>
  case "$2" in
    *"$3"*) ;;
    *) echo "FAIL：$1——期望包含 $3，得到：$2"; exit 1;;
  esac
}
# 响应里第一个 "id"（成员与创建者的 id 排在它后面）。
hex_id() { grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4; }

# 建项目 → 挂仓库 → 建任务。站点 admin 自己建的项目，它同时是项目管理员与成员。
PID_=$(api POST /api/projects '{"name":"smoke project","goal":"smoke goal"}' | hex_id)
[ -n "$PID_" ] || { echo "建项目失败"; cat "$WORK/server.log"; exit 1; }
expect "仓库归一化" "$(api POST "/api/projects/$PID_/repos" '{"repo":"https://github.com/Example/Repo.git"}')" \
  '"repo":"github.com/example/repo"'
TASK=$(api POST "/api/projects/$PID_/tasks" \
  '{"title":"smoke task","acceptance":"it works","deliverables":[{"path":"out/report.md","note":"the report"}]}' \
  | grep -o '"id":"T-[0-9]*"' | head -n1 | cut -d'"' -f4)
expect "任务号" "$TASK" "T-1"
expect "简报首行" "$(api GET "/api/tasks/$TASK/brief")" '\n项目：smoke project'
expect "流转" "$(api PATCH "/api/tasks/$TASK" '{"status":"doing"}')" '"status":"doing"'

# 附件：干净的收下，带密钥的拒绝。
printf 'clean notes\n' > "$WORK/notes.txt"
printf 'api_key = "sk-ant-abcdefghijklmnopqrst"\n' > "$WORK/secret.txt"
expect "上传附件" "$(curl -s -X POST "$BASE/api/tasks/$TASK/attachments" \
  -H "Authorization: Bearer $TOKEN" -F "file=@$NWORK/notes.txt")" '"name":"notes.txt"'
expect "带密钥的附件被拒" "$(curl -s -X POST "$BASE/api/tasks/$TASK/attachments" \
  -H "Authorization: Bearer $TOKEN" -F "file=@$NWORK/secret.txt")" 'attachment_rejected'

# 带标记的会话经 ingest 自动挂上任务。
printf '%s' '{"v":1,"id":"smoke-session","source":"claude-code","timestamp":"2026-12-03T10:00:00Z",'\
'"messageCount":1,"userMessageCount":1,"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,'\
'"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},'\
'"messages":[{"type":"user","text":"[lumen-task:T-1] do the smoke task"}]}' > "$WORK/transcript.json"
SHA=$(sha256sum "$WORK/transcript.json" | cut -d' ' -f1)
curl -s -o /dev/null -X POST "$BASE/api/ingest" -H "Authorization: Bearer $TOKEN" \
  -F "sha256=$SHA" -F "unifiedTranscript=<$NWORK/transcript.json"
expect "会话自动关联到任务" "$(api GET "/api/tasks/$TASK/sessions")" '"how":"marker"'
expect "动态" "$(api GET "/api/events?project=$PID_")" 'task_session_linked'

echo ok
```

- [ ] **Step 3: 跑冒烟**

Run: `bash scripts/collab-c1-smoke.sh . "$TEMP/lumen-c1-smoke"`
Expected: 末行 `ok`。脚本只起服务端，数据全在 `$TEMP/lumen-c1-smoke` 里，不读家目录。

- [ ] **Step 4: 写验收记录**

`docs/superpowers/notes/collab-c1-acceptance.md`：

```markdown
# 协作 C1「后端」验收记录

**日期**：（执行时填写）　**基线**：分支 `collab-c1`，提交（执行时填写）
**范围**：`docs/superpowers/plans/2026-12-03-lumen-collab-c1-backend.md` 的 Task 1–18。网页与 `lumen mcp` 不在本记录内。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `go vet ./...` | （执行时填写） |
| `gofmt -l .` | （执行时填写：应为空） |
| `go test ./... -count=1` | （执行时填写：含测试的包数，全部 ok） |
| `bash scripts/collab-c1-smoke.sh . "$TEMP/lumen-c1-smoke"` | （执行时填写：末行 ok） |

## 2. 对照 spec 的验收标准

spec §18 里由后端覆盖的条目；A16–A18 是真机项，留给 `lumen mcp` 里程碑。

| # | 场景 | 证据 | 结果 |
|---|---|---|---|
| A1 | 老库升级 | `TestCollabMigrationCreatesTables`、`TestMigrateIdempotent`、分享七表的迁移测试 | （执行时填写） |
| A2 | 项目与成员 | `TestProjectEndpoints`、`TestMemberAndRepoEndpoints` | |
| A6 | 标记关联 | `TestIngestLinksTaskMarkers`、`TestLinkTaskMarkers`、`TestTaskMarkers*` | |
| A7 | 采集不受影响 | `TestIngestSurvivesLinkFailure`；现有 ingest / ACL / 分享测试不改断言全绿 | |
| A8 | D12 默认 | `TestConsentBranch`、`TestSessionLinkEndpoints` | |
| A9 | 手工关联 | `TestSessionLinksManual`、`TestSessionLinkEndpoints` | |
| A10 | 附件 | `TestAttachmentEndpoints`、`TestAttachments`、`TestCheckAttachment` | |

## 3. 显式裁决（执行中做出的、spec 没写明的取舍）

（执行时填写；没有就写「无」。）

## 4. DEFERRED

| 项 | 归属 |
|---|---|
| A3、A4、A5 的界面部分、A14 | 网页计划 |
| A11–A13 | `lumen mcp` 计划 |
| A15 的体积断言 | `lumen mcp` 计划（后端不引入新依赖，二进制体积变化可忽略） |
| A16–A18 | 真机，`lumen mcp` 里程碑 |
```

- [ ] **Step 5: 文档**

`DEPLOY.md` 的「升级」一节加一段：

```markdown
升级到含协作子系统（迁移 `0003`）的版本后，首次启动会自动建九张新表（项目、任务、评论、附件、关联、动态、取号），不需要手工步骤。换回旧二进制不会报错，旧版本只是看不到这些表。
```

`AGENTS.md`（工作区根目录）同步三处：

1. `lumen` 的技术栈分层代码块里，`internal/share/` 一行之后加一行，并把 `internal/db`、`internal/api` 两行的描述补上协作：

```text
internal/task/            ★协作 wire 类型的唯一来源：状态与字段校验、任务标记语法（MarkerRe/ValidID/Neutralize）、简报渲染（Brief）；叶子包，只依赖标准库
```

`internal/db/` 一行末尾补「+ 协作：迁移 0003、`ProjectCanSeeSQL`/`TaskCanSeeSQL`、`TranscriptCanSeeSQL` 的关联即同意分支（`acl.go`）、项目与事件（`collab.go`）、任务（`tasks.go`）、评论 / 附件 / 关联」；`internal/api/` 一行末尾补「+ 协作端点（`collab_helpers.go`、`project_*_handlers.go`、`task_handlers.go`、`comment_handlers.go`、`event_handlers.go`、`attachment_handlers.go`、`task_session_handlers.go`）与 ingest 之后的标记关联」。

2. 「命令」代码块末尾加：

```bash
bash scripts/collab-c1-smoke.sh . "$TEMP/lumen-c1-smoke"     # 协作后端的真实进程冒烟（只起服务端；末行 ok = 通过）
```

3. 「三条不可动摇的架构约束」第 2 条末尾把「任务可见性谓词」从「落地时同样入列」改为已落地的名字：`db.ProjectCanSeeSQL` / `db.TaskCanSeeSQL`，并注明会话谓词已有第四分支（受项目的 `link_consent` 控制、只经成员身份生效）。文档索引里把本计划一行标成「已实施」，并加上验收记录 `notes/collab-c1-acceptance.md`。

- [ ] **Step 6: Commit**

```bash
git add scripts/collab-c1-smoke.sh docs/superpowers/notes/collab-c1-acceptance.md DEPLOY.md docs/superpowers/plans/2026-12-03-lumen-collab-c1-backend.md
git commit -m "docs(collab): C1 backend acceptance record, process smoke, deploy note"
```

（`AGENTS.md` 在工作区根目录，不在 git 里，改完即生效。）

---

## 附录 A：spec 覆盖对照

自检用：spec 里属于后端的每一条要求，都能指到一个任务。

| spec 章节 | 要求 | 任务 |
|---|---|---|
| §6 | 迁移 0003：八张业务表 + 取号表 | Task 1 |
| §6.2 | 任务号全局单调、不复用 | Task 9（`nextTaskID`、`TestCreateTaskConcurrentNumbers`） |
| §6.3 | 每次变更写一行 `project_events`，kind 与 data | Task 8–10 |
| §6.4 | 附件复用内容寻址 blob，不写 `transcript_blobs` | Task 10 |
| §6.5 | 项目仓库与 watcher 共用一份归一化 | Task 6、Task 12 |
| §7.1 | `ProjectCanSeeSQL` / `TaskCanSeeSQL`，任务谓词经项目谓词定义 | Task 2 |
| §7.2 | `TranscriptCanSeeSQL` 第四分支，`CanSeeArgs` 四个参数 | Task 2 |
| §7.3 | 只有上传者本人能关联；解除是上传者或项目管理员 | Task 10、Task 16 |
| §7.4 | 权限矩阵 | Task 8–10（db）、Task 11–16（端点） |
| §7.5 | 至少保留一名项目管理员；项目有任务不能删；归档只读 | Task 8、Task 9、Task 11、Task 12 |
| §7.6 | ACL 缺口报告；「另有 N 个」 | Task 8（`listACLGaps`）、Task 10（`hidden`） |
| §8.1–8.2 | 标记语法与识别范围 | Task 4、Task 5 |
| §8.3 | ingest 提交之后、尽力而为；updated 重扫；不满足条件静默 | Task 10（`LinkTaskMarkers`）、Task 17 |
| §8.4 | 解除留墓碑 | Task 10 |
| §9 | 简报只在一处渲染；标记中和 | Task 7、Task 13 |
| §10.3 | 附件闸门与上限（服务端部分） | Task 4、Task 10、Task 15 |
| §11 | 全部端点；`mine=1` | Task 11–16 |
| §15 | 错误码：`validation_failed`、`read_only`、`last_admin`、`project_has_tasks`、`attachment_rejected`、413 | Task 11–16 |
| §16 | 任务页里的会话与提交都过会话谓词 | Task 10（`ListTaskSessionsForUser`）、Task 13（`listTaskCommits`） |
| §17 | T1–T5、T9–T12 | 各任务的测试 |
| §18 | A1、A2、A6–A10 | 测试 + Task 18 的冒烟与验收记录 |

不在本计划里的 spec 条目（属于网页或 `lumen mcp`）：§10.1–10.2、§10.4、§12、§10.3 的客户端一侧、A3–A5、A11–A18。

## 附录 B：计划级修订记录

执行中发现计划本身要改时记在这里，编号不重排。

| # | 修订 | 原因 | 日期 |
|---|---|---|---|
| 1 | Task 1 的迁移测试补约束探针：往 `tasks` 插一条非法 `status`、一条悬空的 `project_id`，断言都被拒 | Task 1 质量审查的 Minor 1：只测「表存在」的话，CHECK 被误删或外键没生效都发现不了；也符合「接缝必须配 contract 测试」的约定 | 2026-12-03 |
| 2 | Task 1 迁移里 `task_attachments.media_type` 的注释补上函数所在的包 | Task 1 质量审查的 Minor 4：`normalizeBlobMediaType` 在 `internal/api`，在 db 包里找不到 | 2026-12-03 |
| 3 | 占位符绊线测试补 `taskAdminSQL`/`taskAdminArgs` 一行 | Task 2 质量审查的 Important 1：它也是「SQL 与 Args 必须成对改」的同类接缝，且后续任务把它嵌进子查询与位置参数交错展开 | 2026-12-03 |
| 4 | `TestConsentBranch` 钉住「软删除任务不收回可见性」的取舍：断言放在墓碑步骤**之前**（关联完好时），随后恢复 `deleted_at`，再做墓碑断言 | Task 2 质量审查的 Important 2：spec §7.2 的有意取舍最容易被静默「补安全」改掉。首版把断言放在墓碑之后，实现子 agent 指出墓碑已把第四分支杀掉、断言对任何正确实现必失败——顺序按其反馈修正 | 2026-12-03 |
| 5 | `ProjectRole` 的注释补一句「站点 admin 的判定与项目是否存在无关，调用方必须已解析过项目」 | Task 2 质量审查的 Minor 1：注释原措辞与 admin 短路路径的边界行为不完全一致 | 2026-12-03 |
| 6 | Task 4 四处小加固：`MarkerRe` 注释写明「捕获组比 ValidID 宽，取 id 必须再过 ValidID」；`CleanFileName` 的回退条件改为「剩下的全是分隔符、点或空白也算没有可用名字」，并注明范围排除（设备名/结尾点/RTL 不处理）；测试补 Neutralize 幂等、4 个回退用例、闸门两处命中报第一处 | Task 4 质量审查的 4 条 Minor，全部注释/测试级，签名与正则不动 | 2026-12-03 |
| 7 | 执行方式变更：Task 5–17 由控制器按计划逐字落地（任务 5 的实现子 agent 在收尾时撞上子 agent 用量上限），每个任务仍走「全树与计划逐字节比对 + gofmt/vet/test 门禁 + 控制器语义审查」；独立的子 agent 双审待额度恢复后补派，见 `notes/collab-c1-acceptance.md` §1 | 2026-12-03 16:36 起 5 小时用量上限，18:59 重置；保真度由逐字节比对保证，与预演同一条流水线 | 2026-12-03 |

### 预演记录（2026-12-03，执行之前）

计划初稿在仓库外的临时副本上整份落代码跑过一遍，下面是当时改掉的东西。留在这里是给后来的计划提个醒：这类问题单测「两边同错」时抓不住，只有真的编译、真的跑才露出来。

会进产品代码的（按严重程度）：

1. **`setTaskDeleted` 的 UPDATE 没有按任务 id 过滤**。参数因此整体错位一位：普通成员删不掉自己建的任务，项目管理员删一个任务会把项目里的任务全部移进回收站。db 层原有测试只用了「项目管理员删」这一条路径，所以是绿的；补了 `TestTaskVisibility` 末尾那段「成员删自己的、邻居不动」才红。写 `UPDATE … WHERE <谓词>` 时，谓词之外的定位条件（`k.id = ?`）必须显式写出来，并与参数逐个对上。
2. **`CreateTask` 的 INSERT 多了一个 `?`**（18 个占位符、17 列）。凡是手写的占位符串，数一遍列数。
3. **`TaskMarkers` 里 `bareIDRe` 没有捕获组**，`m[1]` 直接 panic。
4. **`brief.go` 的续行以 `+` 开头**。Go 的行尾是字符串字面量就自动补分号，运算符必须留在行尾。
5. **`ListProjectsForUser` 算错了站点 admin 的 `Role`**：`COALESCE(m.role, '')` 永远非空，原逻辑把 `site_admin` 覆盖成了空串。
6. **`NormalizeRepo` 只认两段路径**，GitLab 的子组加不进项目仓库。

计划自身的漏项：现有测试 `TestShareMigrationCreatesTables` 断言 schema 版本是 2，迁移 0003 之后必红——补了 Task 1 的 Step 4。另有两个多余的 import、db 测试缺 `pstr` 辅助函数、在字面量上调用指针接收者方法。

测试写错的（期望本身不对）：事件测试的任务没有创建人，「与我有关」筛不出来；分页测试以为最后一页不带游标（本仓库的约定是页满就带）；项目端点测试先归档再建任务；成员视图解码进了管理员视图用过的变量（`aclGaps` 是 `omitempty`，沿用旧值）。

另有十余处缩进与 gofmt 对齐的问题，已把 gofmt 的结果回填进计划——计划里的代码块现在本身就是 gofmt 干净的。

