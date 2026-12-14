# 会话页按工作目录归类 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 会话页左侧按工作目录（`cwd`）列出项目文件夹，点选后列表与统计跟随；保留「全部会话」全局时间线与仓库次级筛选。

**Architecture:** 后端新增 `GET /api/transcripts/folders` 聚合可见会话的 cwd 分组，并给列表/统计接口加 `folder` 过滤；前端用 URL `?folder=<cwd>` 保存选择，左栏 + 主列两栏布局，名称/父目录由 `web/src/lib/folder.ts` 纯函数派生。

**Tech Stack:** Go 1.27 + chi + modernc SQLite；React 19 + TanStack Query + Tailwind v4；bun test。

---

## 文件结构

| 文件 | 责任 |
|---|---|
| `internal/db/migrations/0008_folder_index.sql` | 新建 `idx_transcripts_cwd(cwd, updated_at DESC)` |
| `internal/db/folders.go` | `FolderGroup` 读模型 + `ListVisibleFolders` 聚合查询 |
| `internal/db/folders_test.go` | 分组、合并 NULL/''、排序、ACL 测试 |
| `internal/db/queries.go` | `ListVisibleTranscripts` 增加 `folder` 过滤 |
| `internal/api/read_handlers.go` | `handleListFolders` + 列表 handler 解析 `folder` |
| `internal/api/server.go` | 注册 `/transcripts/folders`（在 `/{id}` 之前） |
| `internal/api/folders_test.go` | folders 接口、列表 folder 过滤、repo 叠加测试 |
| `internal/api/stats_handlers.go` | 统计接口解析 `folder`，mine/team 都过滤 |
| `internal/api/stats_folder_test.go` | 统计 folder 过滤测试 |
| `web/src/types.ts` | `FolderGroup` wire 类型 |
| `web/src/lib/folder.ts` | `folderName` / `folderParent` 纯函数 |
| `web/test/folder.test.ts` | 名称/父目录 bun 单测 |
| `web/src/components/FolderSidebar.tsx` | 左侧项目文件夹栏 |
| `web/src/components/StatsCards.tsx` | 接收 `folder`，query/请求带上 |
| `web/src/pages/List.tsx` | 两栏布局、URL 状态、行内目录名、空状态 |
| `USAGE.md` | §4.3 文档与截图 |

---

### Task 1: 迁移 0008 + DB 文件夹聚合

**Files:**
- Create: `internal/db/migrations/0008_folder_index.sql`
- Create: `internal/db/folders.go`
- Create: `internal/db/folders_test.go`
- Modify: `internal/db/shares_test.go:51-63`

- [ ] **Step 1: 写失败测试**

Create `internal/db/folders_test.go`:

```go
package db

import "testing"

// mustCreateTranscriptInFolder 插入带 cwd 的最小 transcript 行（文件夹分组测试用）。
// cwd 为 nil 表示 SQL NULL；at 同时作为 created_at/updated_at。
func (d *DB) mustCreateTranscriptInFolder(t *testing.T, userID string, cwd *string, at int64) string {
	t.Helper()
	id := NewID()
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, cwd, total_tokens, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		id, userID, "tid-"+id, "zcode", "sha256-"+id, cwd, 10, at, at); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListVisibleFoldersGroupsCountsAndOrder(t *testing.T) {
	d := newTestDB(t)
	admin, err := d.CreateUser(CreateUserParams{Username: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := d.CreateUser(CreateUserParams{Username: "member"})
	if err != nil {
		t.Fatal(err)
	}

	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	empty := ""
	d.mustCreateTranscriptInFolder(t, admin.ID, &a, 1000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &a, 1100)
	d.mustCreateTranscriptInFolder(t, admin.ID, &b, 2000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &empty, 3000)
	d.mustCreateTranscriptInFolder(t, admin.ID, nil, 4000)
	// member 的 A 会话最后活动最新；admin 可见。
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 5000)

	got, err := d.ListVisibleFolders(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []FolderGroup{
		{Key: a, Path: a, Sessions: 3, Tokens: 30, LastActivity: 5000},
		{Key: "", Path: "", Sessions: 2, Tokens: 20, LastActivity: 4000},
		{Key: b, Path: b, Sessions: 1, Tokens: 10, LastActivity: 2000},
	}
	if len(got) != len(want) {
		t.Fatalf("folders = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("folders[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestListVisibleFoldersACL(t *testing.T) {
	d := newTestDB(t)
	admin, err := d.CreateUser(CreateUserParams{Username: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := d.CreateUser(CreateUserParams{Username: "member"})
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := d.CreateUser(CreateUserParams{Username: "outsider"})
	if err != nil {
		t.Fatal(err)
	}

	a := `~\IdeaProjects\A`
	c := `~\IdeaProjects\C`
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 1000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &c, 2000)

	memberFolders, err := d.ListVisibleFolders(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(memberFolders) != 1 || memberFolders[0].Path != a || memberFolders[0].Sessions != 1 {
		t.Fatalf("member folders = %+v", memberFolders)
	}
	outsiderFolders, err := d.ListVisibleFolders(outsider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(outsiderFolders) != 0 {
		t.Fatalf("outsider folders = %+v", outsiderFolders)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run:

```bash
go test ./internal/db/ -run 'TestListVisibleFolders' -count=1
```

Expected: FAIL，编译错误含 `undefined: d.ListVisibleFolders` 或 `undefined: FolderGroup`。

- [ ] **Step 3: 加迁移与聚合查询**

Create `internal/db/migrations/0008_folder_index.sql`:

```sql
-- 会话页按工作目录归类：文件夹列表按 cwd 分组，会话列表按 cwd 精确过滤。
-- 索引主要服务 folder 精确过滤；分组聚合走一次扫描。
CREATE INDEX IF NOT EXISTS idx_transcripts_cwd
  ON transcripts(cwd, updated_at DESC);
```

Create `internal/db/folders.go`:

```go
package db

// FolderGroup 是会话按工作目录归类的读模型（会话页左侧项目栏）。
// Key 是过滤值（v1 与 Path 相同；未归类为空串），Sessions/Tokens 为全时间聚合，
// LastActivity 为该目录最近一条会话的 updated_at。
type FolderGroup struct {
	Key          string `json:"key"`
	Path         string `json:"path"`
	Sessions     int64  `json:"sessions"`
	Tokens       int64  `json:"tokens"`
	LastActivity int64  `json:"lastActivity"`
}

// ListVisibleFolders 按 CanSee 谓词把可见会话按 cwd 分组，按最后活动倒序。
// NULL 与 '' 合并进「未归类」（Path/Key 均为空串）；分组表达式必须和过滤
// 条件一致，否则未归类会裂成两组。
func (d *DB) ListVisibleFolders(userID string) ([]FolderGroup, error) {
	rows, err := d.Query(`SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
		COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
		FROM transcripts t
		WHERE `+TranscriptCanSeeSQL+`
		GROUP BY COALESCE(t.cwd,'')
		ORDER BY MAX(t.updated_at) DESC, folder ASC`, CanSeeArgs(userID)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderGroup{}
	for rows.Next() {
		var f FolderGroup
		if err := rows.Scan(&f.Path, &f.Sessions, &f.Tokens, &f.LastActivity); err != nil {
			return nil, err
		}
		f.Key = f.Path
		out = append(out, f)
	}
	return out, rows.Err()
}
```

- [ ] **Step 4: 跑测试确认通过**

Run:

```bash
go test ./internal/db/ -run 'TestListVisibleFolders' -count=1
```

Expected: PASS。

- [ ] **Step 5: 更新迁移版本断言**

Modify `internal/db/shares_test.go` 的版本断言与注释：

```go
// 迁移 0002 建了七张表；之后每加一个迁移，这里的版本号都要跟着改（现在是 0008）。
func TestShareMigrationCreatesTables(t *testing.T) {
	d := openShareTestDB(t)
	for _, table := range []string{"devices", "device_catalog", "shares", "share_versions", "drafts", "jobs", "device_installs"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("表 %s 不存在：%d, %v", table, n, err)
		}
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 8 {
		t.Errorf("schema 版本 = %d, %v；want 8", version, err)
	}
}
```

- [ ] **Step 6: 跑 db 包全量测试**

Run:

```bash
go test ./internal/db/ -count=1
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/db/migrations/0008_folder_index.sql internal/db/folders.go internal/db/folders_test.go internal/db/shares_test.go
git commit -m "feat(db): 会话按工作目录分组的聚合查询与索引"
```

---

### Task 2: folders 接口 + 列表 folder 过滤

**Files:**
- Modify: `internal/db/queries.go:80-126`
- Modify: `internal/api/read_handlers.go:28-64`
- Modify: `internal/api/server.go:39-40`
- Create: `internal/api/folders_test.go`

- [ ] **Step 1: 写失败测试**

Create `internal/api/folders_test.go`:

```go
package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"lumen/internal/db"
)

// mustCreateTranscriptInFolder 插入带 cwd 的最小 transcript 行。
// repoID 为 nil 表示不关联仓库；at 同时作为 created_at/updated_at。
func mustCreateTranscriptInFolder(
	t *testing.T, s *Server, userID string, cwd *string, at int64, repoID *string,
) string {
	t.Helper()
	id := db.NewID()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, cwd, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		id, repoID, userID, "tid-"+id, "zcode", "sha256-"+id, cwd, at, at); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListFolders(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户 = admin
	member := mustCreateUser(t, s, "member")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustCreateTranscriptInFolder(t, s, member.ID, &a, 2900, nil)
	mustCreateTranscriptInFolder(t, s, member.ID, &a, 3000, nil)
	mustCreateTranscriptInFolder(t, s, member.ID, &b, 2000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, nil, 4000, nil)

	type folderWire struct {
		Key          string `json:"key"`
		Path         string `json:"path"`
		Sessions     int64  `json:"sessions"`
		Tokens       int64  `json:"tokens"`
		LastActivity int64  `json:"lastActivity"`
	}

	memberTok := loginAs(t, ts, member)
	code, body := authedGet(t, ts, memberTok, "/api/transcripts/folders")
	if code != 200 {
		t.Fatalf("member folders: status=%d body=%s", code, body)
	}
	var memberOut struct {
		Folders []folderWire `json:"folders"`
	}
	if err := json.Unmarshal([]byte(body), &memberOut); err != nil {
		t.Fatalf("bad member folders json: %v\n%s", err, body)
	}
	if len(memberOut.Folders) != 2 {
		t.Fatalf("member folders = %+v", memberOut.Folders)
	}
	if got := memberOut.Folders[0]; got.Path != a || got.Sessions != 2 || got.LastActivity != 3000 {
		t.Fatalf("member folder A = %+v", got)
	}
	if got := memberOut.Folders[0]; got.Key != got.Path {
		t.Fatalf("key/path mismatch: %+v", got)
	}

	adminTok := loginAs(t, ts, admin)
	code, body = authedGet(t, ts, adminTok, "/api/transcripts/folders")
	if code != 200 {
		t.Fatalf("admin folders: status=%d body=%s", code, body)
	}
	var adminOut struct {
		Folders []folderWire `json:"folders"`
	}
	if err := json.Unmarshal([]byte(body), &adminOut); err != nil {
		t.Fatalf("bad admin folders json: %v\n%s", err, body)
	}
	if len(adminOut.Folders) != 3 {
		t.Fatalf("admin folders = %+v", adminOut.Folders)
	}

	// 未登录 401
	resp, err := http.Get(ts.URL + "/api/transcripts/folders")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous folders want 401, got %d", resp.StatusCode)
	}
}

func TestListTranscriptsFolderFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1100, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, &b, 2000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, nil, 3000, nil)
	tok := loginAs(t, ts, admin)

	cases := []struct {
		name string
		path string
		want int
	}{
		{"all", "/api/transcripts", 4},
		{"folder A", "/api/transcripts?folder=" + url.QueryEscape(a), 2},
		{"folder B", "/api/transcripts?folder=" + url.QueryEscape(b), 1},
		{"uncategorized", "/api/transcripts?folder=", 1},
	}
	for _, c := range cases {
		code, body := authedGet(t, ts, tok, c.path)
		if code != 200 {
			t.Fatalf("%s: status=%d body=%s", c.name, code, body)
		}
		if got := len(decodeListTranscripts(t, body).Transcripts); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestListTranscriptsFolderWithRepoFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	repo := mustCreateRepo(t, s, "github.com/o/r")
	a := `~\IdeaProjects\A`
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1000, &repo)
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1100, nil)
	tok := loginAs(t, ts, admin)

	code, body := authedGet(t, ts, tok,
		"/api/transcripts?folder="+url.QueryEscape(a)+"&repo="+repo)
	if code != 200 {
		t.Fatalf("folder+repo: status=%d body=%s", code, body)
	}
	if got := len(decodeListTranscripts(t, body).Transcripts); got != 1 {
		t.Fatalf("folder+repo got %d, want 1", got)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run:

```bash
go test ./internal/api/ -run 'TestListFolders|TestListTranscriptsFolder' -count=1
```

Expected: FAIL。`/api/transcripts/folders` 返回 404（路由不存在）；`?folder=A` 返回全部 4 条而不是 2 条。

- [ ] **Step 3: 给列表查询加 folder 过滤**

Replace `ListVisibleTranscripts` in `internal/db/queries.go`:

```go
// ListVisibleTranscripts 按 CanSee 谓词列出 transcripts，(created_at,id) DESC keyset 分页。
// repoID 非 nil 时按 repo 过滤；folder 非 nil 时按 cwd 过滤（空串 = 未归类，即 NULL 或 ''）；
// mine 为 true 时只列本人上传的；cursor 为上一页返回的 TranscriptCursor（空串 = 第一页）；
// limit<=0 视为 20。谓词与 CanSeeTranscript 同构（acl.go 片段）。
func (d *DB) ListVisibleTranscripts(userID string, repoID *string, folder *string, mine bool, cursor string, limit int) ([]TranscriptRow, error) {
	if limit <= 0 {
		limit = 20
	}
	q := `SELECT ` + transcriptCols + `, u.username
		FROM transcripts t
		JOIN users u ON u.id = t.user_id
		WHERE ` + TranscriptCanSeeSQL
	args := CanSeeArgs(userID)
	if mine {
		q += ` AND t.user_id = ?`
		args = append(args, userID)
	}
	if repoID != nil {
		q += ` AND t.repo_id = ?`
		args = append(args, *repoID)
	}
	if folder != nil {
		if *folder == "" {
			q += ` AND (t.cwd IS NULL OR t.cwd = '')`
		} else {
			q += ` AND t.cwd = ?`
			args = append(args, *folder)
		}
	}
	if cursor != "" {
		ms, id, err := decodeTranscriptCursor(cursor)
		if err != nil {
			return nil, err
		}
		q += ` AND (t.created_at < ? OR (t.created_at = ? AND t.id < ?))`
		args = append(args, ms, ms, id)
	}
	q += ` ORDER BY t.created_at DESC, t.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TranscriptRow{}
	for rows.Next() {
		tr, err := scanTranscriptRowWithUser(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *tr)
	}
	return out, rows.Err()
}
```

- [ ] **Step 4: 加 handler 与路由**

In `internal/api/read_handlers.go`, replace `handleListTranscripts` with:

```go
// handleListTranscripts 分页列出当前用户可见的 transcripts。
// query: repo（repo id，可选）、folder（cwd，可选；空值 = 未归类）、mine（1 = 只列本人）、
// cursor（keyset 游标）、limit（1..100，默认 20）。
func (s *Server) handleListTranscripts(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	var repoID *string
	if repo := q.Get("repo"); repo != "" {
		repoID = &repo
	}
	var folder *string
	if q.Has("folder") {
		v := q.Get("folder")
		folder = &v
	}
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, 400, "bad_request")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	rows, err := s.DB.ListVisibleTranscripts(user.ID, repoID, folder, q.Get("mine") == "1", q.Get("cursor"), limit)
	if errors.Is(err, db.ErrBadCursor) {
		writeErr(w, 400, "bad_request")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	next := ""
	if len(rows) == limit {
		next = db.TranscriptCursor(&rows[len(rows)-1])
	}
	writeJSON(w, 200, map[string]any{"transcripts": rows, "nextCursor": next})
}

// handleListFolders 列出当前用户可见会话的工作目录分组（会话页左侧项目栏）。
// 按最后活动倒序；NULL/'' cwd 合并为未归类（key 为空串）。
func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := s.DB.ListVisibleFolders(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"folders": folders})
}
```

In `internal/api/server.go`, replace the two transcript routes with:

```go
			prot.Get("/transcripts", s.handleListTranscripts)
			prot.Get("/transcripts/folders", s.handleListFolders)
			prot.Get("/transcripts/{id}", s.handleGetTranscript)
```

- [ ] **Step 5: 跑测试确认通过**

Run:

```bash
go test ./internal/api/ -run 'TestListFolders|TestListTranscriptsFolder' -count=1
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/db/queries.go internal/api/read_handlers.go internal/api/server.go internal/api/folders_test.go
git commit -m "feat(api): 会话按工作目录的 folders 接口与列表过滤"
```

---

### Task 3: 统计接口 folder 过滤

**Files:**
- Modify: `internal/api/stats_handlers.go:83-115`
- Create: `internal/api/stats_folder_test.go`

- [ ] **Step 1: 写失败测试**

Create `internal/api/stats_folder_test.go`:

```go
package api

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"lumen/internal/db"
)

// mustSeedStatsTranscriptInFolder 插入带 cwd / model / tokens 的完整 transcript 行，
// 统计聚合的 folder 过滤测试用。
func mustSeedStatsTranscriptInFolder(
	t *testing.T, s *Server, userID string, cwd *string, tokens int64, ageDays int,
) string {
	t.Helper()
	id := db.NewID()
	createdAt := time.Now().Add(-time.Duration(ageDays) * 24 * time.Hour).UnixMilli()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, model, cwd, total_tokens, cost_usd, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, userID, "tid-"+id, "claude-code", "sha256-"+id, "gpt-5", cwd,
		tokens, 0.1, createdAt, createdAt); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStatsOverviewFolderFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &a, 1000, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &a, 200, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &b, 500, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, nil, 300, 1)
	tok := loginAs(t, ts, admin)

	cases := []struct {
		name       string
		path       string
		wantSess   int64
		wantTokens int64
	}{
		{"all", "/api/stats/overview?days=30", 4, 2000},
		{"folder A", "/api/stats/overview?days=30&folder=" + url.QueryEscape(a), 2, 1200},
		{"folder B", "/api/stats/overview?days=30&folder=" + url.QueryEscape(b), 1, 500},
		{"uncategorized", "/api/stats/overview?days=30&folder=", 1, 300},
	}
	for _, c := range cases {
		code, body := authedGet(t, ts, tok, c.path)
		if code != 200 {
			t.Fatalf("%s: status=%d body=%s", c.name, code, body)
		}
		var ov statsDecodeOverview
		if err := json.Unmarshal([]byte(body), &ov); err != nil {
			t.Fatalf("%s: bad json: %v\n%s", c.name, err, body)
		}
		if ov.Mine.Sessions != c.wantSess || ov.Mine.TotalTokens != c.wantTokens {
			t.Errorf("%s: mine = %+v, want sessions=%d tokens=%d", c.name, ov.Mine, c.wantSess, c.wantTokens)
		}
		if ov.Team == nil || ov.Team.Sessions != c.wantSess || ov.Team.TotalTokens != c.wantTokens {
			t.Errorf("%s: team = %+v, want sessions=%d tokens=%d", c.name, ov.Team, c.wantSess, c.wantTokens)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run:

```bash
go test ./internal/api/ -run 'TestStatsOverviewFolderFilter' -count=1
```

Expected: FAIL。`folder A` 仍返回全部 4 条 / 2000 tokens。

- [ ] **Step 3: 实现统计 folder 过滤**

Replace `handleStatsOverview` in `internal/api/stats_handlers.go`:

```go
// handleStatsOverview GET /api/stats/overview?days=N（1..365，缺省 7）。
// 窗口 = created_at > now-days*24h（毫秒）。folder 参数可选：存在但为空 = 未归类
// （cwd IS NULL OR cwd=''），非空 = cwd 精确匹配；mine 与 team 两条聚合都生效。
func (s *Server) handleStatsOverview(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	q := r.URL.Query()
	days := 7
	if v := q.Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return
		}
		days = n
	}
	windowStart := time.Now().UnixMilli() - int64(days)*24*3600*1000
	cond := `t.created_at > ? AND ` + db.TranscriptCanSeeSQL
	args := append([]any{windowStart}, db.CanSeeArgs(user.ID)...)
	if q.Has("folder") {
		if folder := q.Get("folder"); folder == "" {
			cond += ` AND (t.cwd IS NULL OR t.cwd = '')`
		} else {
			cond += ` AND t.cwd = ?`
			args = append(args, folder)
		}
	}

	mine, err := s.statsMineOverview(cond, args)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	out := statsOverview{Mine: *mine}
	if user.Role == "admin" {
		team, err := s.statsTeamOverview(cond, args)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		out.Team = team
	}
	writeJSON(w, 200, out)
}
```

- [ ] **Step 4: 跑测试确认通过**

Run:

```bash
go test ./internal/api/ -run 'TestStatsOverviewFolderFilter' -count=1
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/api/stats_handlers.go internal/api/stats_folder_test.go
git commit -m "feat(stats): 统计接口支持按工作目录过滤"
```

---

### Task 4: 前端类型 + folder 纯函数 + bun 单测

**Files:**
- Modify: `web/src/types.ts`（在 `RepoRow` 后加 `FolderGroup`）
- Create: `web/src/lib/folder.ts`
- Create: `web/test/folder.test.ts`

- [ ] **Step 1: 写失败测试**

Create `web/test/folder.test.ts`:

```ts
import { expect, test } from "bun:test";
import { folderName, folderParent } from "../src/lib/folder";

test("folderName / folderParent：目录名、父目录、未归类、ZCode workspace", () => {
  const cases = [
    ["", "未归类", ""],
    ["~", "主目录", ""],
    ["~\\", "主目录", ""],
    ["~\\IdeaProjects\\AI-Chat", "AI-Chat", "~\\IdeaProjects"],
    ["C:\\kunkun\\cad", "cad", "C:\\kunkun"],
    ["C:\\", "C:", ""],
    ["/", "/", ""],
    ["/home/user/proj", "proj", "/home/user"],
    [
      "~\\.zcode\\workspace\\9d6fcd6f-3e7a-47ed-bb24-6099548d35c3",
      "工作区 9d6fcd6f",
      "~\\.zcode\\workspace",
    ],
  ] as const;

  for (const [path, name, parent] of cases) {
    expect(folderName(path)).toBe(name);
    expect(folderParent(path)).toBe(parent);
  }
});
```

- [ ] **Step 2: 跑测试确认失败**

Run:

```bash
cd web && bun test test
```

Expected: FAIL，错误含 `Cannot find module '../src/lib/folder'`。

- [ ] **Step 3: 加类型与纯函数**

Add to `web/src/types.ts` after `RepoRow`:

```ts
// GET /api/transcripts/folders → handleListFolders（db.FolderGroup）
export interface FolderGroup {
  key: string;
  path: string;
  sessions: number;
  tokens: number;
  lastActivity: number;
}
```

Create `web/src/lib/folder.ts`:

```ts
// 工作目录（cwd）的显示名与父目录。服务端只返回 cwd 原值；侧栏、移动端下拉、
// 列表行与搜索都走这两个纯函数，规则见 spec §4.2。

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function normalize(p: string): string {
  return p.replace(/\\/g, "/").replace(/\/+$/, "");
}

/** 文件夹显示名：basename；~ → 主目录；空 → 未归类；ZCode workspace UUID → 工作区 + 短 id。 */
export function folderName(p: string): string {
  if (!p) return "未归类";
  const norm = normalize(p);
  if (norm === "~") return "主目录";
  if (norm === "") return p.startsWith("/") ? "/" : "未归类";
  const base = norm.slice(norm.lastIndexOf("/") + 1);
  if (UUID_RE.test(base) && norm.includes("/.zcode/workspace/")) {
    return `工作区 ${base.slice(0, 8)}`;
  }
  return base || norm;
}

/** 父目录（保留原始分隔符风格）；没有父目录（~、盘符根、空）返回空串。 */
export function folderParent(p: string): string {
  if (!p) return "";
  const norm = normalize(p);
  if (norm === "~" || norm === "") return "";
  const idx = norm.lastIndexOf("/");
  if (idx < 0) return "";
  const parent = norm.slice(0, idx);
  return p.includes("\\") ? parent.replace(/\//g, "\\") : parent;
}
```

- [ ] **Step 4: 跑测试确认通过**

Run:

```bash
cd web && bun test test
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add web/src/types.ts web/src/lib/folder.ts web/test/folder.test.ts
git commit -m "feat(web): 工作目录显示名与父目录纯函数"
```

---

### Task 5: FolderSidebar 组件

**Files:**
- Create: `web/src/components/FolderSidebar.tsx`

- [ ] **Step 1: 创建组件**

Create `web/src/components/FolderSidebar.tsx`:

```tsx
// 会话页左侧项目文件夹栏：按 cwd 分组的导航。只负责展示与选择，数据由 List 页传入。
// 名称/父目录用 lib/folder 的纯函数派生；完整路径、会话数、最后活动、tokens 放 title。

import type { FolderGroup } from "../types";
import { folderName, folderParent } from "../lib/folder";
import { formatRelativeTime, formatTokens } from "../lib/format";

const itemCls = (active: boolean) =>
  `w-full rounded-md px-2 py-1.5 text-left transition-colors ${
    active
      ? "bg-zinc-100 text-zinc-900"
      : "text-zinc-300 hover:bg-zinc-800/60 hover:text-zinc-100"
  }`;

export default function FolderSidebar({
  folders,
  total,
  active,
  loading,
  error,
  onSelect,
  onRetry,
}: {
  folders: FolderGroup[];
  total: number;
  active: string | null; // null = 全部会话；"" = 未归类
  loading: boolean;
  error: boolean;
  onSelect: (key: string | null) => void;
  onRetry: () => void;
}) {
  return (
    <aside className="hidden w-60 shrink-0 lg:block">
      <div className="sticky top-4 max-h-[calc(100vh-2rem)] overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-900/30 p-2">
        <div className="mb-1 flex items-center justify-between px-2 py-1">
          <span className="text-[10px] uppercase tracking-wider text-zinc-500">项目文件夹</span>
          <span className="text-[10px] text-zinc-600">{folders.length}</span>
        </div>

        <button
          type="button"
          onClick={() => onSelect(null)}
          className={itemCls(active === null)}
          title="全部会话"
        >
          <span className="flex items-center justify-between gap-2">
            <span className="truncate text-xs">全部会话</span>
            <span className="shrink-0 text-[10px] text-zinc-500">{total}</span>
          </span>
        </button>

        <div className="my-1 border-t border-zinc-800" />

        {loading && (
          <>
            {[0, 1, 2].map((i) => (
              <div key={i} className="mx-2 my-1.5 h-8 animate-pulse rounded bg-zinc-800/50" />
            ))}
          </>
        )}

        {error && (
          <div className="px-2 py-2 text-xs text-zinc-500">
            <p>项目加载失败</p>
            <button type="button" onClick={onRetry} className="mt-1 text-sky-400 hover:underline">
              重试
            </button>
          </div>
        )}

        {!loading && !error && folders.length === 0 && (
          <p className="px-2 py-2 text-xs text-zinc-600">还没有会话</p>
        )}

        {!error && (
          <div className="space-y-0.5">
            {folders.map((f) => {
              const name = folderName(f.path);
              const parent = folderParent(f.path);
              return (
                <button
                  key={f.key || "__uncategorized__"}
                  type="button"
                  onClick={() => onSelect(f.key)}
                  className={itemCls(active === f.key)}
                  title={`${f.path || "未归类"}\n${f.sessions} 会话 · ${formatRelativeTime(f.lastActivity)}\n${formatTokens(f.tokens)} tok`}
                >
                  <span className="flex items-center justify-between gap-2">
                    <span className="truncate text-xs">{name}</span>
                    <span className="shrink-0 text-[10px] text-zinc-500">{f.sessions}</span>
                  </span>
                  {parent && (
                    <span className="block truncate text-[10px] text-zinc-600">{parent}</span>
                  )}
                </button>
              );
            })}
          </div>
        )}
      </div>
    </aside>
  );
}
```

- [ ] **Step 2: 构建确认类型通过**

Run:

```bash
cd web && bun run build
```

Expected: `tsc --noEmit` 与 `vite build` 都通过。

- [ ] **Step 3: 提交**

```bash
git add web/src/components/FolderSidebar.tsx
git commit -m "feat(web): 会话页左侧项目文件夹栏组件"
```

---

### Task 6: 接线 List 页与统计卡片

**Files:**
- Modify: `web/src/components/StatsCards.tsx`
- Modify: `web/src/pages/List.tsx`

- [ ] **Step 1: StatsCards 接收 folder**

In `web/src/components/StatsCards.tsx`, replace the component signature and query:

```tsx
export default function StatsCards({ folder }: { folder: string | null }) {
  const [days, setDays] = useState<7 | 30>(7);
  const [view, setView] = useState<ViewKind>("mine");

  const q = useQuery({
    queryKey: ["/api/stats/overview", days, folder],
    queryFn: () => {
      const qs = new URLSearchParams({ days: String(days) });
      if (folder !== null) qs.set("folder", folder);
      return api<StatsOverview>(`/api/stats/overview?${qs.toString()}`);
    },
  });
```

- [ ] **Step 2: 重写 List 页**

Replace `web/src/pages/List.tsx` with:

```tsx
// 会话列表：左侧项目文件夹栏（按 cwd 归类）+ 仓库次级筛选 + 防抖搜索 + 无限滚动。
// folder 选择存 URL（?folder=<cwd>），统计卡片跟随；名称/父目录由 lib/folder 派生。

import { useEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "../api";
import type { FolderGroup, RepoRow, TranscriptRow } from "../types";
import { formatCost, formatRelativeTime, formatTokens } from "../lib/format";
import { folderName } from "../lib/folder";
import StatsCards from "../components/StatsCards";
import TopNav from "../components/TopNav";
import FolderSidebar from "../components/FolderSidebar";

const PAGE_SIZE = 20;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string; // 空串 = 没有下一页（read_handlers.go）
}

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

export default function List() {
  const [searchParams, setSearchParams] = useSearchParams();
  const folder = searchParams.has("folder") ? (searchParams.get("folder") ?? "") : null;
  const [repo, setRepo] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");

  function selectFolder(key: string | null) {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (key === null) next.delete("folder");
        else next.set("folder", key);
        return next;
      },
      { replace: false },
    );
  }

  // 搜索 300ms 防抖
  useEffect(() => {
    const t = setTimeout(() => setSearch(searchInput.trim().toLowerCase()), 300);
    return () => clearTimeout(t);
  }, [searchInput]);

  const foldersQ = useQuery({
    queryKey: ["folders"],
    queryFn: () => api<{ folders: FolderGroup[] }>("/api/transcripts/folders"),
  });
  const folders = useMemo(() => foldersQ.data?.folders ?? [], [foldersQ.data]);
  const totalSessions = useMemo(
    () => folders.reduce((n, f) => n + f.sessions, 0),
    [folders],
  );
  const folderNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of folders) map.set(f.key, folderName(f.path));
    return map;
  }, [folders]);
  const folderKey = folder ?? "";
  const activeFolder = folder === null ? null : folders.find((f) => f.key === folderKey);
  const folderMissing = folder !== null && !folders.some((f) => f.key === folderKey);

  const rq = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<{ repos: RepoRow[] }>("/api/repos"),
  });

  const tq = useInfiniteQuery({
    queryKey: ["transcripts", folder, repo],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE) });
      if (folder !== null) qs.set("folder", folder);
      if (repo) qs.set("repo", repo);
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`);
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
  });

  // repoId → repo 名（列表行里只有 repoId）
  const repoNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of rq.data?.repos ?? []) map.set(r.id, r.repo);
    return map;
  }, [rq.data]);

  const all = useMemo(
    () => (tq.data ? tq.data.pages.flatMap((p) => p.transcripts) : []),
    [tq.data],
  );

  const filtered = useMemo(() => {
    if (!search) return all;
    return all.filter((t) => {
      const cwd = t.cwd ?? "";
      const name = folderNames.get(cwd) ?? folderName(cwd);
      return (
        (t.model ?? "").toLowerCase().includes(search) ||
        t.username.toLowerCase().includes(search) ||
        name.toLowerCase().includes(search) ||
        cwd.toLowerCase().includes(search)
      );
    });
  }, [all, search, folderNames]);

  // 无限滚动哨兵
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = sentinelRef.current;
    if (!el) return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries[0].isIntersecting && tq.hasNextPage && !tq.isFetchingNextPage) {
          tq.fetchNextPage();
        }
      },
      { rootMargin: "400px" },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [tq.hasNextPage, tq.isFetchingNextPage, tq.fetchNextPage]);

  const initialLoading = tq.isLoading;
  const loadError = tq.error;
  const repoFiltered = repo !== "";
  const searchFiltered = search !== "";

  let emptyTitle = "没有匹配的会话";
  if (repoFiltered || searchFiltered) {
    emptyTitle = "当前筛选下没有会话";
  } else if (folder !== null) {
    emptyTitle = "这个文件夹还没有会话";
  } else if (all.length === 0) {
    emptyTitle = "还没有任何会话";
  }

  return (
    <div className="mx-auto max-w-7xl px-4 py-6">
      <TopNav>
        <select
          value={folder === null ? "__all__" : folder}
          onChange={(e) => selectFolder(e.target.value === "__all__" ? null : e.target.value)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500 lg:hidden"
        >
          <option value="__all__">全部会话</option>
          {folders.map((f) => (
            <option key={f.key || "__uncategorized__"} value={f.key}>
              {folderName(f.path)}
            </option>
          ))}
          {folderMissing && (
            <option value={folderKey}>{folderName(folderKey)}</option>
          )}
        </select>
        <input
          type="search"
          placeholder="搜索模型 / 用户 / 目录…"
          value={searchInput}
          onChange={(e) => setSearchInput(e.target.value)}
          className="w-48 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm outline-none focus:border-zinc-500"
        />
        <select
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500"
        >
          <option value="">全部仓库</option>
          {(rq.data?.repos ?? []).map((r) => (
            <option key={r.id} value={r.id}>
              {r.repo}
            </option>
          ))}
        </select>
      </TopNav>

      <div className="lg:grid lg:grid-cols-[240px_minmax(0,1fr)] lg:gap-6">
        <FolderSidebar
          folders={folders}
          total={totalSessions}
          active={folder}
          loading={foldersQ.isLoading}
          error={foldersQ.isError}
          onSelect={selectFolder}
          onRetry={() => void foldersQ.refetch()}
        />

        <main className="min-w-0">
          {/* 统计卡片区（跟随选中文件夹；个人/团队 + 7/30 天窗口 + daily 柱状图） */}
          <StatsCards folder={folder} />

          {folder !== null && (
            <div className="mb-3 flex flex-wrap items-baseline gap-2">
              <h2 className="truncate text-sm font-semibold text-zinc-100">
                {folderName(folder)}
              </h2>
              <span
                className="truncate font-mono text-[11px] text-zinc-500"
                title={folder || "未归类"}
              >
                {folder || "未归类"}
              </span>
              {activeFolder && (
                <span className="shrink-0 text-xs text-zinc-500">
                  {activeFolder.sessions} 会话
                </span>
              )}
              <button
                type="button"
                onClick={() => selectFolder(null)}
                className="shrink-0 text-xs text-sky-400 hover:underline"
              >
                全部会话
              </button>
            </div>
          )}

          {initialLoading && <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>}
          {!initialLoading && loadError && (
            <p className="py-16 text-center text-sm text-red-400">
              加载失败：{loadError instanceof Error ? loadError.message : "未知错误"}
            </p>
          )}
          {!initialLoading && !loadError && filtered.length === 0 && (
            <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
              <p className="text-sm text-zinc-400">{emptyTitle}</p>
              {repoFiltered || searchFiltered ? (
                <div className="mt-2 flex justify-center gap-3">
                  {repoFiltered && (
                    <button
                      type="button"
                      onClick={() => setRepo("")}
                      className="text-xs text-sky-400 hover:underline"
                    >
                      清除仓库筛选
                    </button>
                  )}
                  {searchFiltered && (
                    <button
                      type="button"
                      onClick={() => {
                        setSearchInput("");
                        setSearch("");
                      }}
                      className="text-xs text-sky-400 hover:underline"
                    >
                      清除搜索
                    </button>
                  )}
                </div>
              ) : folder === null && all.length === 0 ? (
                <p className="mt-1 text-xs text-zinc-600">
                  在仓库里安装 lumen CLI 后，agent 会话会自动出现在这里
                </p>
              ) : null}
            </div>
          )}

          <div className="space-y-2">
            {filtered.map((t) => (
              <Link
                key={t.id}
                to={`/t/${t.id}`}
                className="block rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 transition-colors hover:border-zinc-600"
              >
                <div className="flex items-center justify-between gap-3">
                  <div className="flex min-w-0 items-center gap-2">
                    <SourceBadge source={t.source} />
                    <span className="truncate text-sm text-zinc-200">
                      {t.model ?? "未知模型"}
                    </span>
                  </div>
                  <span className="shrink-0 text-xs text-zinc-500">
                    {formatRelativeTime(t.createdAt)}
                  </span>
                </div>
                <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-zinc-500">
                  {folder === null && (
                    <span className="truncate" title={t.cwd ?? "未归类"}>
                      📁 {folderNames.get(t.cwd ?? "") ?? folderName(t.cwd ?? "")}
                    </span>
                  )}
                  {t.repoId && <span className="truncate">{repoNames.get(t.repoId) ?? t.repoId}</span>}
                  <span>{t.messageCount} 条消息</span>
                  <span>
                    <span className="text-emerald-400">+{t.linesAdded}</span>{" "}
                    <span className="text-red-400">−{t.linesRemoved}</span>
                  </span>
                  <span>
                    {formatTokens(t.totalTokens)} tok · {formatCost(t.costUsd)}
                  </span>
                  <span className="ml-auto">@{t.username}</span>
                </div>
              </Link>
            ))}
          </div>

          {/* 无限滚动哨兵 */}
          <div ref={sentinelRef} className="h-4" />
          {tq.isFetchingNextPage && (
            <p className="py-4 text-center text-xs text-zinc-600">加载更多…</p>
          )}
          {!tq.hasNextPage && all.length > 0 && (
            <p className="py-6 text-center text-xs text-zinc-700">到底了</p>
          )}
        </main>
      </div>
    </div>
  );
}
```

- [ ] **Step 3: 构建**

Run:

```bash
cd web && bun run build
```

Expected: `tsc --noEmit` 与 `vite build` 通过。

- [ ] **Step 4: 前端测试**

Run:

```bash
cd web && bun run test
```

Expected: PASS，含 `folder.test.ts`。

- [ ] **Step 5: 提交**

```bash
git add web/src/components/StatsCards.tsx web/src/pages/List.tsx
git commit -m "feat(web): 会话页左侧项目文件夹栏与统计跟随"
```

---

### Task 7: 文档 + 全量验证

**Files:**
- Modify: `USAGE.md:112-125`

- [ ] **Step 1: 更新使用指南**

Replace §4.3 的前两段与列表/筛选说明：

```markdown
### 4.3 会话：仪表盘、列表与详情

登录后第一眼是**会话仪表盘**：个人维度的会话数 / Tokens / 费用 / Top 模型四张卡 + 每日 tokens 柱图（近 7 天 / 30 天切换）+ 按项目文件夹归类的会话列表。左侧栏按工作目录（`cwd`）列出项目文件夹，点选后右侧列表与统计卡片跟随；「全部会话」回到全局时间线。admin 另有「团队」tab 看全队汇总。

![会话仪表盘与列表（桌面客户端）](docs/images/usage-gui-sessions.png)

- **列表行**：来源徽标（codex / claude-code / ZCode / hook-工具名）、模型、目录名（全部视图显示）、仓库与分支、消息数与工具调用数、增删行数、tokens 与费用、时间、@上传者。
- **筛选**：左侧项目文件夹栏（窄屏变成顶栏下拉）+ 搜索框（模型 / 用户 / 目录）+ 仓库下拉（次级筛选，可与文件夹叠加）；个人 / 团队切换只对 admin 有意义（成员只有个人维度）。
- 选中文件夹会写进地址栏 `?folder=<cwd>`，刷新 / 分享 / 前进后退都保持；空 cwd 的会话归到「未归类」。
```

- [ ] **Step 2: 重拍截图**

用桌面客户端打开会话页，确认左侧能看到「项目文件夹」栏，截图覆盖 `docs/images/usage-gui-sessions.png`。

- [ ] **Step 3: Go 全量测试**

Run:

```bash
go test ./... -count=1
```

Expected: 全部 PASS。

- [ ] **Step 4: vet + build**

Run:

```bash
go vet ./... && go build ./...
```

Expected: 无输出，退出码 0。

- [ ] **Step 5: 前端全量验证**

Run:

```bash
cd web && bun run build && bun run test
```

Expected: 构建与测试都 PASS。

- [ ] **Step 6: 手工验收**

逐项确认：

- 左栏显示 31 个文件夹，计数之和 = 全部可见会话数；「全部会话」置顶。
- 点 `AI-Chat`：列表 78 条、统计卡片跟随、URL 为 `?folder=~%5CIdeaProjects%5CAI-Chat`。
- 刷新页面仍停在 `AI-Chat`；浏览器后退回到上一个选择。
- 「全部会话」恢复全局列表与全局统计。
- 仓库下拉与文件夹叠加生效；无结果时出现「清除仓库筛选」。
- 空 cwd 的会话出现在「未归类」，`?folder=` 可筛选。
- 窄屏（<1024px）左栏隐藏，TopNav 出现项目下拉。
- 亮/暗主题下选中态、边框、文字对比度正常。
- 文件夹接口失败时主列表仍可用，左栏可重试。

- [ ] **Step 7: 提交**

```bash
git add USAGE.md docs/images/usage-gui-sessions.png
git commit -m "docs(usage): 会话页按项目文件夹归类"
```

---

## 自检记录

- **Spec coverage**：D1→Task 1；D2→Task 4；D3/D6/D7→Task 6；D4→Task 3+6；D5→Task 6；D8→Task 1；D9→Task 5+6；D10→Task 4；§5.1→Task 2；§5.2→Task 2；§5.3→Task 3；§5.4→Task 1；§6.2→Task 5；§6.3–6.5→Task 6；§7→Task 2/3/5/6 的错误分支与 ACL 测试；§8→Task 1–4、6；§9→Task 顺序；§10→Task 7 Step 6。
- **Placeholder scan**：无 TBD/TODO/「稍后实现」；每个代码步骤都有完整代码或精确替换片段。
- **Type consistency**：`FolderGroup{Key,Path,Sessions,Tokens,LastActivity}` 与前端 `FolderGroup{key,path,sessions,tokens,lastActivity}` 一致；`ListVisibleTranscripts(userID, repoID, folder, mine, cursor, limit)` 与 handler 调用一致；`folderName`/`folderParent` 在 Task 4 定义、Task 5/6 使用；`StatsCards({ folder })` 与 List 调用一致。
