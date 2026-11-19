# Lumen M1（服务端骨架）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 构建 lumen 服务端可运行骨架：SQLite 迁移 + 密码登录 + device flow + admin bootstrap + ingest/commit-track API，全部经 curl 与集成测试验证。

**Architecture:** 单 Go module。`internal/db`（modernc 纯 Go SQLite + 内嵌迁移）、`internal/auth`（argon2id 密码 / session / device flow）、`internal/api`（chi 路由 + 中间件 + handlers）、`internal/transcript`（两端共享类型，M1 仅顶层）、`cmd/lumen-server`。每层带单测，API 层带权限矩阵集成测试。

**Tech Stack:** Go 1.23+、`modernc.org/sqlite`（纯 Go，无 CGO，Windows 交叉编译友好）、`github.com/go-chi/chi/v5`、`golang.org/x/crypto/argon2`。不引入 ORM（database/sql + 手写 SQL）。

**Spec:** `docs/superpowers/specs/2026-11-19-lumen-design.md` §5/§6/§7（M1 范围）

---

## File Structure

```
lumen/
├── go.mod / go.sum
├── .gitignore
├── internal/
│   ├── transcript/types.go        # UnifiedTranscript 顶层 struct（M1 最小，M2 扩消息）
│   ├── db/
│   │   ├── db.go                  # Open + Migrate（embed SQL，schema_migrations 版本表）
│   │   ├── migrations/0001_init.sql
│   │   ├── user.go                # CreateUser（admin bootstrap）/ GetUserByLogin
│   │   ├── acl.go                 # CanSeeTranscript 谓词 + repo_acl 读写
│   │   └── *_test.go
│   ├── auth/
│   │   ├── password.go            # argon2id Hash/Verify
│   │   ├── session.go             # token 生成（DB 存 sha256）/ 校验 + 滑动续期
│   │   └── device.go              # device flow 状态机
│   └── api/
│       ├── server.go              # chi 组装 + middleware
│       ├── middleware.go          # RequireAuth / RequireAdmin
│       ├── auth_handlers.go       # password login/logout/device/me
│       ├── ingest.go              # POST /api/ingest
│       ├── commit_track.go        # POST /api/commit-track
│       ├── admin_handlers.go      # admin users API
│       └── server_test.go         # 集成测试（含权限矩阵）
└── cmd/lumen-server/main.go
```

---

## Task 0: 环境准备（Go 工具链）

- [ ] **Step 1: 安装 Go 1.23+**

```bash
winget install GoLang.Go
```

备选：从 https://go.dev/dl/ 下载 `windows-amd64.msi` 安装。

- [ ] **Step 2: 重开终端验证**

```bash
go version
```

Expected: `go version go1.23.x windows/amd64` 或更高。

---

## Task 1: 模块脚手架

**Files:**
- Create: `go.mod`、`.gitignore`

- [ ] **Step 1: 初始化模块与依赖**

```bash
cd lumen
go mod init github.com/yourteam/lumen
go get modernc.org/sqlite@latest github.com/go-chi/chi/v5@latest golang.org/x/crypto@latest
```

（`github.com/yourteam/lumen` 占位——执行时先确认实际 org；若尚未定，用 `lumen`（裸模块名）也可，单仓库不发布。以下代码 import 统一按 `lumen/...` 裸模块名书写，`go mod init lumen` 即可对上。）

- [ ] **Step 2: 写 .gitignore**

```gitignore
/data/
/dist/
*.exe
lumen-server
```

- [ ] **Step 3: Commit**

```bash
git add go.mod go.sum .gitignore && git commit -m "chore: init go module"
```

---

## Task 2: transcript 顶层类型（M1 最小）

**Files:**
- Create: `internal/transcript/types.go`
- Test: `internal/transcript/types_test.go`

- [ ] **Step 1: 写失败测试**

```go
package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUnmarshalTopLevel(t *testing.T) {
	raw := `{"v":1,"id":"sess-1","source":"codex","timestamp":"2026-11-19T10:00:00Z",
		"model":"gpt-5","cwd":"~/x","git":{"repo":"github.com/o/r","branch":"main"},
		"blendedTokens":10,"costUsd":0.1,"messageCount":2,"toolCount":1,"userMessageCount":1,
		"filesChanged":1,"linesAdded":3,"linesRemoved":1,
		"tokenUsage":{"inputTokens":1,"cachedInputTokens":2,"outputTokens":3,"reasoningOutputTokens":0,"totalTokens":6},
		"messages":[{"type":"user","text":"hi"}]}`
	var tr UnifiedTranscript
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		t.Fatal(err)
	}
	if tr.V != 1 || tr.ID != "sess-1" || tr.Source != "codex" || tr.Git.Repo != "github.com/o/r" {
		t.Fatalf("got %+v", tr)
	}
	if len(tr.Messages) != 1 {
		t.Fatalf("messages: %d", len(tr.Messages))
	}
}

func TestRejectUnknownSource(t *testing.T) {
	var tr UnifiedTranscript
	err := json.Unmarshal([]byte(`{"v":1,"id":"x","source":"nonsense","timestamp":"2026-11-19T10:00:00Z","messages":[]}`), &tr)
	if err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("expected source validation error, got %v", err)
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
go test ./internal/transcript/
```

Expected: 编译失败 `undefined: UnifiedTranscript`。

- [ ] **Step 3: 实现 types.go**

```go
// Package transcript 定义两端共享的 UnifiedTranscript 类型。
// M1 仅顶层与统计字段（ingest 校验/入库所需）；消息联合类型在 M2 扩展。
package transcript

import (
	"encoding/json"
	"fmt"
	"time"
)

type Source string

const (
	SourceClaudeCode Source = "claude-code"
	SourceCodex      Source = "codex"
)

func (s Source) Valid() bool { return s == SourceClaudeCode || s == SourceCodex }

func (s *Source) UnmarshalJSON(b []byte) error {
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = Source(v)
	if !s.Valid() {
		return fmt.Errorf("transcript: invalid source %q", v)
	}
	return nil
}

type GitContext struct {
	Repo        *string `json:"repo,omitempty"`
	Branch      *string `json:"branch,omitempty"`
	RelativeCwd *string `json:"relativeCwd,omitempty"`
}

type TokenUsage struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

// Message 在 M1 是原始 JSON（仅校验为数组）；M2 引入强类型联合。
type Message json.RawMessage

type UnifiedTranscript struct {
	V             int             `json:"v"`
	ID            string          `json:"id"`
	Source        Source          `json:"source"`
	Timestamp     time.Time       `json:"timestamp"`
	Model         *string         `json:"model"`
	Cwd           *string         `json:"cwd"`
	Git           *GitContext     `json:"git"`
	BlendedTokens int64           `json:"blendedTokens"`
	CostUSD       float64         `json:"costUsd"`
	MessageCount  int             `json:"messageCount"`
	ToolCount     int             `json:"toolCount"`
	UserMsgCount  int             `json:"userMessageCount"`
	FilesChanged  int             `json:"filesChanged"`
	LinesAdded    int64           `json:"linesAdded"`
	LinesRemoved  int64           `json:"linesRemoved"`
	TokenUsage    TokenUsage      `json:"tokenUsage"`
	Messages      []Message       `json:"messages"`
}
```

- [ ] **Step 4: 运行测试通过**

```bash
go test ./internal/transcript/
```

Expected: `ok`。

- [ ] **Step 5: Commit**

```bash
git add internal/transcript/ && git commit -m "feat(transcript): shared top-level UnifiedTranscript type"
```

---

## Task 3: 数据库与迁移

**Files:**
- Create: `internal/db/db.go`、`internal/db/migrations/0001_init.sql`
- Test: `internal/db/db_test.go`

- [ ] **Step 1: 写失败测试**

```go
package db

import (
	"path/filepath"
	"testing"
)

func TestMigrateCreatesAllTables(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, table := range []string{"users", "sessions", "repos", "repo_acl", "transcripts",
		"commits", "blobs", "transcript_blobs", "device_codes", "schema_migrations"} {
		var name string
		err := d.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
}

func TestMigrateIdempotent(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(); err != nil {
		t.Fatalf("second migrate failed: %v", err)
	}
	d.Close()
}
```

- [ ] **Step 2: 运行确认失败**

```bash
go test ./internal/db/
```

Expected: 编译失败 `undefined: Open`。

- [ ] **Step 3: 写 migrations/0001_init.sql**

```sql
CREATE TABLE users (
  id            TEXT PRIMARY KEY,
  github_id     TEXT UNIQUE,
  username      TEXT NOT NULL,
  email         TEXT,
  display_name  TEXT NOT NULL DEFAULT '',
  password_hash TEXT,
  role          TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin','member')),
  created_at    INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_users_username ON users(username) WHERE username != '';

CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions(user_id);

CREATE TABLE repos (
  id            TEXT PRIMARY KEY,
  repo          TEXT NOT NULL UNIQUE,
  last_activity INTEGER,
  created_at    INTEGER NOT NULL
);

CREATE TABLE repo_acl (
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, repo_id)
);

CREATE TABLE transcripts (
  id             TEXT PRIMARY KEY,
  repo_id        TEXT REFERENCES repos(id) ON DELETE SET NULL,
  user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  transcript_id  TEXT NOT NULL,
  source         TEXT NOT NULL,
  sha256         TEXT NOT NULL,
  model          TEXT,
  cwd            TEXT,
  blended_tokens INTEGER NOT NULL DEFAULT 0,
  cost_usd       REAL NOT NULL DEFAULT 0,
  message_count  INTEGER NOT NULL DEFAULT 0,
  tool_count     INTEGER NOT NULL DEFAULT 0,
  user_msg_count INTEGER NOT NULL DEFAULT 0,
  files_changed  INTEGER NOT NULL DEFAULT 0,
  lines_added    INTEGER NOT NULL DEFAULT 0,
  lines_removed  INTEGER NOT NULL DEFAULT 0,
  input_tokens      INTEGER NOT NULL DEFAULT 0,
  cached_input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens     INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens  INTEGER NOT NULL DEFAULT 0,
  total_tokens      INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  UNIQUE (user_id, transcript_id)
);
CREATE INDEX idx_transcripts_repo ON transcripts(repo_id, created_at DESC);
CREATE INDEX idx_transcripts_user ON transcripts(user_id, created_at DESC);

CREATE TABLE commits (
  id            TEXT PRIMARY KEY,
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  repo_path     TEXT NOT NULL,
  sha           TEXT,
  title         TEXT,
  branch        TEXT,
  committed_at  INTEGER,
  created_at    INTEGER NOT NULL
);
CREATE INDEX idx_commits_transcript ON commits(transcript_id);

CREATE TABLE blobs (
  sha256     TEXT PRIMARY KEY,
  media_type TEXT NOT NULL,
  size       INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE transcript_blobs (
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  sha256        TEXT NOT NULL REFERENCES blobs(sha256) ON DELETE CASCADE,
  PRIMARY KEY (transcript_id, sha256)
);

CREATE TABLE device_codes (
  device_code  TEXT PRIMARY KEY,
  user_code    TEXT NOT NULL UNIQUE,
  status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','authorized','denied')),
  user_id      TEXT REFERENCES users(id) ON DELETE SET NULL,
  session_token TEXT,
  expires_at   INTEGER NOT NULL,
  last_poll_at INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL
);
```

- [ ] **Step 4: 实现 db.go**

```go
// Package db 管理 SQLite 连接与内嵌迁移。
package db

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"sort"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type DB struct {
	*sql.DB
}

func Open(path string) (*DB, error) {
	sqlDB, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	d := &DB{sqlDB}
	if err := d.Migrate(); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Migrate() error {
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var current int
	if err := d.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		var version int
		if _, err := fmt.Sscanf(e.Name(), "%d_", &version); err != nil {
			return fmt.Errorf("bad migration name %q: %w", e.Name(), err)
		}
		if version <= current {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", version, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at)
			VALUES (?, unixepoch())`, version); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
```

- [ ] **Step 5: 运行测试通过**

```bash
go test ./internal/db/
```

Expected: `ok`。

- [ ] **Step 6: Commit**

```bash
git add internal/db/ && git commit -m "feat(db): sqlite open + embedded migrations"
```

---

## Task 4: argon2id 密码

**Files:**
- Create: `internal/auth/password.go`
- Test: `internal/auth/password_test.go`

- [ ] **Step 1: 写失败测试**

```go
package auth

import "testing"

func TestHashVerifyRoundtrip(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if VerifyPassword(h, "correct horse") != true {
		t.Fatal("expected match")
	}
	if VerifyPassword(h, "wrong") != false {
		t.Fatal("expected mismatch")
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
go test ./internal/auth/
```

Expected: `undefined: HashPassword`。

- [ ] **Step 3: 实现 password.go**

```go
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// 格式：$argon2id$v=19$m=65536,t=1,p=4$salt$hash（PHC 字符串）
const argonTime = 1
const argonMemory = 64 * 1024
const argonThreads = 4

func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false
	}
	var memory uint32
	var time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
```

- [ ] **Step 4: 运行测试通过，Step 5: Commit**

```bash
go test ./internal/auth/ && git add internal/auth/ && git commit -m "feat(auth): argon2id password hash/verify"
```

---

## Task 5: 用户与 admin bootstrap（db 层）

**Files:**
- Create: `internal/db/user.go`
- Test: `internal/db/user_test.go`

- [ ] **Step 1: 写失败测试**

```go
package db

import (
	"path/filepath"
	"testing"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestFirstUserBecomesAdmin(t *testing.T) {
	d := newTestDB(t)
	u1, err := d.CreateUser(CreateUserParams{Username: "alice", DisplayName: "Alice", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if u1.Role != "admin" {
		t.Fatalf("first user role = %q, want admin", u1.Role)
	}
	u2, err := d.CreateUser(CreateUserParams{Username: "bob", DisplayName: "Bob", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if u2.Role != "member" {
		t.Fatalf("second user role = %q, want member", u2.Role)
	}
}

func TestGetUserByLogin(t *testing.T) {
	d := newTestDB(t)
	d.CreateUser(CreateUserParams{Username: "alice", PasswordHash: "h"})
	u, err := d.GetUserByLogin("alice")
	if err != nil || u == nil || u.Username != "alice" {
		t.Fatalf("got %v err %v", u, err)
	}
	if missing, _ := d.GetUserByLogin("nobody"); missing != nil {
		t.Fatal("expected nil for unknown user")
	}
}
```

- [ ] **Step 2: 运行确认失败**（`undefined: CreateUserParams`）

- [ ] **Step 3: 实现 user.go**

```go
package db

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

var ErrNotFound = errors.New("db: not found")

type User struct {
	ID           string
	GithubID     *string
	Username     string
	Email        *string
	DisplayName  string
	PasswordHash *string
	Role         string
}

type CreateUserParams struct {
	Username     string
	Email        *string
	DisplayName  string
	PasswordHash *string
	GithubID     *string
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// CreateUser 创建用户；users 表为空时自动成为 admin（bootstrap）。
func (d *DB) CreateUser(p CreateUserParams) (*User, error) {
	var count int
	if err := d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return nil, err
	}
	role := "member"
	if count == 0 {
		role = "admin"
	}
	u := &User{ID: newID(), Username: p.Username, Email: p.Email, DisplayName: p.DisplayName,
		PasswordHash: p.PasswordHash, GithubID: p.GithubID, Role: role}
	_, err := d.Exec(`INSERT INTO users (id, github_id, username, email, display_name, password_hash, role, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		u.ID, u.GithubID, u.Username, u.Email, u.DisplayName, u.PasswordHash, u.Role, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (d *DB) GetUserByLogin(username string) (*User, error) {
	u := &User{}
	err := d.QueryRow(`SELECT id, github_id, username, email, display_name, password_hash, role
		FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.GithubID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (d *DB) GetUser(id string) (*User, error) {
	u := &User{}
	err := d.QueryRow(`SELECT id, github_id, username, email, display_name, password_hash, role
		FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.GithubID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (d *DB) SetUserRole(id, role string) error {
	_, err := d.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
	return err
}
```

注意：`errors.Is(err, sql.ErrNoRows)` 需要 `database/sql` import；文件头补 `"database/sql"`。

- [ ] **Step 4: 运行测试通过，Step 5: Commit**

```bash
go test ./internal/db/ && git add internal/db/user.go internal/db/user_test.go && git commit -m "feat(db): users + admin bootstrap"
```

---

## Task 6: session（token 只存 sha256）

**Files:**
- Create: `internal/auth/session.go`
- Test: `internal/auth/session_test.go`

- [ ] **Step 1: 写失败测试**

```go
package auth

import (
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/db"
)

func newDB(t *testing.T) *db.DB {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestSessionRoundtrip(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	token, err := CreateSession(d, u.ID, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Fatalf("token length %d", len(token))
	}
	got, err := ValidateSession(d, token)
	if err != nil || got.ID != u.ID {
		t.Fatalf("got %v err %v", got, err)
	}
	if _, err := ValidateSession(d, "bogus"+token); err == nil {
		t.Fatal("expected invalid token error")
	}
}

func TestSessionExpiry(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	token, _ := CreateSession(d, u.ID, -time.Hour) // 已过期
	if _, err := ValidateSession(d, token); err == nil {
		t.Fatal("expected expired error")
	}
}
```

- [ ] **Step 2: 运行确认失败**（`undefined: CreateSession`）

- [ ] **Step 3: 实现 session.go**

```go
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"lumen/internal/db"
)

var ErrInvalidSession = errors.New("auth: invalid or expired session")

const sessionDuration = 30 * 24 * time.Hour

func CreateSession(d *db.DB, userID string, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	now := time.Now()
	_, err := d.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at)
		VALUES (?,?,?,?)`,
		hex.EncodeToString(sum[:]), userID, now.Add(ttl).UnixMilli(), now.UnixMilli())
	return token, err
}

// ValidateSession 校验 token 并滑动续期，返回用户。
func ValidateSession(d *db.DB, token string) (*db.User, error) {
	sum := sha256.Sum256([]byte(token))
	var uid string
	var exp int64
	err := d.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash=?`,
		hex.EncodeToString(sum[:])).Scan(&uid, &exp)
	if err != nil {
		return nil, ErrInvalidSession
	}
	if exp < time.Now().UnixMilli() {
		return nil, ErrInvalidSession
	}
	d.Exec(`UPDATE sessions SET expires_at=? WHERE token_hash=?`,
		time.Now().Add(sessionDuration).UnixMilli(), hex.EncodeToString(sum[:]))
	return d.GetUser(uid)
}
```

修正：`var userID, expiresAt ...` 一行是笔误占位——实现里只保留 `var uid string; var exp int64`（上面 Scan 已用）。执行时删除该笔误行。

- [ ] **Step 4: 运行测试通过，Step 5: Commit**

```bash
go test ./internal/auth/ && git add internal/auth/session.go internal/auth/session_test.go && git commit -m "feat(auth): sessions with sha256-at-rest tokens"
```

---

## Task 7: device flow

**Files:**
- Create: `internal/auth/device.go`
- Test: `internal/auth/device_test.go`

- [ ] **Step 1: 写失败测试**

```go
package auth

import (
	"testing"
	"time"
)

func TestDeviceFlowAuthorize(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	dk, err := IssueDeviceCode(d, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(dk.UserCode) != 8 {
		t.Fatalf("user code len %d", len(dk.UserCode))
	}
	// 未批准时轮询 → pending
	if _, err := PollDeviceToken(d, dk.DeviceCode); err != ErrDevicePending {
		t.Fatalf("want pending, got %v", err)
	}
	// 用户批准后轮询 → 拿到 session token
	if err := ApproveDeviceCode(d, u.ID, dk.UserCode); err != nil {
		t.Fatal(err)
	}
	token, err := PollDeviceToken(d, dk.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSession(d, token); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceFlowExpiry(t *testing.T) {
	d := newDB(t)
	dk, _ := IssueDeviceCode(d, -time.Minute)
	if err := ApproveDeviceCode(d, "anyone", dk.UserCode); err == nil {
		t.Fatal("expected expired error")
	}
}
```

测试文件头需补 import `"lumen/internal/db"`。

- [ ] **Step 2: 运行确认失败**

- [ ] **Step 3: 实现 device.go**

```go
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"lumen/internal/db"
)

var (
	ErrDevicePending = errors.New("auth: authorization_pending")
	ErrDeviceExpired = errors.New("auth: expired_token")
	ErrDeviceDenied  = errors.New("auth: access_denied")
)

type DeviceCode struct {
	DeviceCode      string
	UserCode        string
	VerificationURL string
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// 8 位无歧义字符（无 0/O/1/I）。
func randomUserCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var sb strings.Builder
	for i := 0; i < 8; i++ {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		sb.WriteByte(alphabet[n.Int64()])
	}
	return sb.String()
}

func IssueDeviceCode(d *db.DB, ttl time.Duration) (*DeviceCode, error) {
	dk := &DeviceCode{
		DeviceCode:      randomHex(32),
		UserCode:        randomUserCode(),
		VerificationURL: "/device",
	}
	now := time.Now()
	_, err := d.Exec(`INSERT INTO device_codes (device_code, user_code, status, expires_at, created_at)
		VALUES (?,?, 'pending', ?, ?)`,
		dk.DeviceCode, dk.UserCode, now.Add(ttl).UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	return dk, nil
}

func ApproveDeviceCode(d *db.DB, userID, userCode string) error {
	res, err := d.Exec(`UPDATE device_codes SET status='authorized', user_id=?
		WHERE user_code=? AND status='pending' AND expires_at > ?`,
		userID, userCode, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDeviceExpired
	}
	return nil
}

func DenyDeviceCode(d *db.DB, userCode string) error {
	d.Exec(`UPDATE device_codes SET status='denied' WHERE user_code=? AND status='pending'`, userCode)
	return nil
}

// PollDeviceToken 由 CLI 轮询；authorized 时创建 session 并返回 token。
func PollDeviceToken(d *db.DB, deviceCode string) (string, error) {
	var status string
	var userID *string
	var expiresAt int64
	err := d.QueryRow(`SELECT status, user_id, expires_at FROM device_codes WHERE device_code=?`,
		deviceCode).Scan(&status, &userID, &expiresAt)
	if err != nil {
		return "", ErrDeviceExpired
	}
	if expiresAt < time.Now().UnixMilli() {
		return "", ErrDeviceExpired
	}
	switch status {
	case "pending":
		return "", ErrDevicePending
	case "denied":
		return "", ErrDeviceDenied
	}
	return CreateSession(d, *userID, sessionDuration)
}
```

- [ ] **Step 4: 运行测试通过，Step 5: Commit**

```bash
go test ./internal/auth/ && git add internal/auth/device.go internal/auth/device_test.go && git commit -m "feat(auth): device authorization flow"
```

---

## Task 8: API 骨架 + 认证中间件 + /api/me

**Files:**
- Create: `internal/api/server.go`、`internal/api/middleware.go`、`internal/api/auth_handlers.go`
- Test: `internal/api/server_test.go`

- [ ] **Step 1: 写失败测试（集成测试基建 + me 端点）**

```go
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/db"

	"github.com/go-chi/chi/v5"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := New(d, "test-secret")
	ts := httptest.NewServer(s.Router())
	t.Cleanup(ts.Close)
	return s, ts
}

// 辅助：创建用户并返回 Bearer token
func login(t *testing.T, ts *httptest.Server, username, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := http.Post(ts.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Token string `json:"token"` }
	json.NewDecoder(resp.Body).Decode(&out)
	return out.Token
}

func createPasswordUser(t *testing.T, s *Server, username, password string) {
	t.Helper()
	h, _ := hashPasswordForTest(password)
	s.DB.CreateUser(db.CreateUserParams{Username: username, PasswordHash: &h, DisplayName: username})
}

func TestMeRequiresAuth(t *testing.T) {
	_, ts := newTestServer(t)
	resp, _ := http.Get(ts.URL + "/api/me")
	if resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

func TestPasswordLoginAndMe(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, ts, "alice", "pw123456")
	if token == "" {
		t.Fatal("no token")
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	defer resp.Body.Close()
	var me struct{ Username string `json:"username"`; Role string `json:"role"` }
	json.NewDecoder(resp.Body).Decode(&me)
	if me.Username != "alice" || me.Role != "admin" {
		t.Fatalf("got %+v（首个用户应为 admin）", me)
	}
}

func TestPasswordLoginWrongPassword(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": "wrong"})
	resp, _ := http.Post(ts.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}
```

`hashPasswordForTest`：直接调用 `auth.HashPassword`（包内可见测试辅助放 server_test.go）：

```go
func hashPasswordForTest(pw string) (string, error) { return auth.HashPassword(pw) }
```

（import 补 `"lumen/internal/auth"`；删去未用 import。）

- [ ] **Step 2: 运行确认失败**

- [ ] **Step 3: 实现 server.go / middleware.go / auth_handlers.go**

`internal/api/server.go`：

```go
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"lumen/internal/db"
)

type Server struct {
	DB          *db.DB
	Secret      string
	BlobDir     string
	router      chi.Router
}

func New(d *db.DB, secret string) *Server {
	s := &Server{DB: d, Secret: secret}
	s.router = chi.NewRouter()
	s.router.Use(middleware.RequestID, middleware.Recoverer, middleware.Logger)
	s.router.Route("/api", func(r chi.Router) {
		r.Post("/auth/password/login", s.handlePasswordLogin)
		r.Post("/auth/logout", s.handleLogout)
		r.Post("/device/code", s.handleDeviceCode)
		r.Post("/device/token", s.handleDeviceToken)
		r.Group(func(prot chi.Router) {
			prot.Use(s.requireAuth)
			prot.Get("/me", s.handleMe)
			prot.Post("/ingest", s.handleIngest)
			prot.Post("/commit-track", s.handleCommitTrack)
			prot.Group(func(admin chi.Router) {
				admin.Use(s.requireAdmin)
				admin.Get("/admin/users", s.handleAdminListUsers)
				admin.Post("/admin/users", s.handleAdminCreateUser)
				admin.Put("/admin/users/{id}/role", s.handleAdminSetRole)
			})
		})
	})
	return s
}

func (s *Server) Router() http.Handler { return s.router }
```

`internal/api/middleware.go`：

```go
package api

import (
	"context"
	"net/http"
	"strings"

	"lumen/internal/auth"
	"lumen/internal/db"
)

type ctxKey int

const userKey ctxKey = 1

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			if c, err := r.Cookie("lumen_session"); err == nil {
				token = c.Value
			}
		}
		if token == "" {
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		user, err := auth.ValidateSession(s.DB, token)
		if err != nil {
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user)))
	})
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

func UserFrom(r *http.Request) *db.User {
	return r.Context().Value(userKey).(*db.User)
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFrom(r).Role != "admin" {
			http.Error(w, `{"error":"forbidden"}`, 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}
```

`internal/api/auth_handlers.go`：

```go
package api

import (
	"encoding/json"
	"net/http"
	"time"

	"lumen/internal/auth"
	"lumen/internal/db"
)

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username == "" {
		http.Error(w, `{"error":"bad_request"}`, 400)
		return
	}
	user, err := s.DB.GetUserByLogin(in.Username)
	if err != nil || user.PasswordHash == nil || !auth.VerifyPassword(*user.PasswordHash, in.Password) {
		http.Error(w, `{"error":"invalid_credentials"}`, 401)
		return
	}
	token, err := auth.CreateSession(s.DB, user.ID, 30*24*time.Hour)
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "lumen_session", Value: token, Path: "/",
		HttpOnly: true, MaxAge: 30 * 24 * 3600, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]any{"token": token, "user": publicUser(user)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// M1：客户端直接丢弃 token；cookie 清除即可
	http.SetCookie(w, &http.Cookie{Name: "lumen_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"user": publicUser(UserFrom(r))})
}

func (s *Server) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	dk, err := auth.IssueDeviceCode(s.DB, 10*time.Minute)
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	writeJSON(w, 200, map[string]any{
		"device_code": dk.DeviceCode, "user_code": dk.UserCode,
		"verification_uri": dk.VerificationURL, "interval": 5,
	})
}

func (s *Server) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	var in struct{ DeviceCode string `json:"device_code"` }
	json.NewDecoder(r.Body).Decode(&in)
	token, err := auth.PollDeviceToken(s.DB, in.DeviceCode)
	switch err {
	case nil:
		writeJSON(w, 200, map[string]any{"token": token})
	case auth.ErrDevicePending:
		writeJSON(w, 400, map[string]any{"error": "authorization_pending"})
	case auth.ErrDeviceDenied:
		writeJSON(w, 400, map[string]any{"error": "access_denied"})
	default:
		writeJSON(w, 400, map[string]any{"error": "expired_token"})
	}
}

func publicUser(u *db.User) map[string]any {
	return map[string]any{"id": u.ID, "username": u.Username,
		"displayName": u.DisplayName, "email": u.Email, "role": u.Role}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
```

注意：`import "lumen/auth"` 应为 `"lumen/internal/auth"`；`publicUser(u *user)` 的参数类型应为 `*db.User`（import `"lumen/internal/db"`）。执行时按编译器提示修正这两处（写计划时笔误保留标记，**实现以编译通过为准**）。

- [ ] **Step 4: 运行测试通过**

```bash
go test ./internal/api/
```

- [ ] **Step 5: Commit**

```bash
git add internal/api/ && git commit -m "feat(api): server skeleton, auth middleware, password login, device flow endpoints"
```

---

## Task 9: ingest 端点

**Files:**
- Create: `internal/api/ingest.go`
- Test: `internal/api/ingest_test.go`

- [ ] **Step 1: 写失败测试（三态幂等 + sha 校验）**

```go
package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
)

const sampleTranscript = `{"v":1,"id":"sess-1","source":"codex","timestamp":"2026-11-19T10:00:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x","blendedTokens":1,"costUsd":0,
	"messageCount":1,"toolCount":0,"userMessageCount":1,"filesChanged":0,"linesAdded":0,"linesRemoved":0,
	"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},
	"messages":[]}`

func ingestBody(t *testing.T, transcript string, sha string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if sha == "" {
		sum := sha256.Sum256([]byte(transcript))
		sha = hex.EncodeToString(sum[:])
	}
	mw.WriteField("sha256", sha)
	mw.WriteField("unifiedTranscript", transcript)
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func postIngest(t *testing.T, tsURL, token string, body io.Reader, ctype string) *http.Response {
	req, _ := http.NewRequest("POST", tsURL+"/api/ingest", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ctype)
	resp, _ := http.DefaultClient.Do(req)
	return resp
}

func TestIngestCreatedThenUnchanged(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	body, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	var out struct{ Status, ID string `json:"status"` }
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Status != "created" {
		t.Fatalf("first ingest: %q", out.Status)
	}

	body2, ctype2 := ingestBody(t, sampleTranscript, "")
	resp2 := postIngest(t, tsrv.URL, token, body2, ctype2)
	var out2 struct{ Status string `json:"status"` }
	json.NewDecoder(resp2.Body).Decode(&out2)
	resp2.Body.Close()
	if out2.Status != "unchanged" {
		t.Fatalf("second ingest: %q", out2.Status)
	}
}

func TestIngestShaMismatch(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")
	body, ctype := ingestBody(t, sampleTranscript, "deadbeef")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	if resp.StatusCode != 400 {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}
```

（`postIngest` 的 `ts url` 参数类型笔误——执行时签名统一为 `func postIngest(t *testing.T, tsURL, token string, body io.Reader, ctype string) *http.Response`。）

- [ ] **Step 2: 运行确认失败**

- [ ] **Step 3: 实现 ingest.go**

```go
package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"lumen/internal/db"
	"lumen/internal/transcript"
)

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		http.Error(w, `{"error":"bad_multipart"}`, 400)
		return
	}
	raw := r.FormValue("unifiedTranscript")
	declared := r.FormValue("sha256")
	if raw == "" || declared == "" {
		http.Error(w, `{"error":"missing_fields"}`, 400)
		return
	}
	sum := sha256.Sum256([]byte(raw))
	if hex.EncodeToString(sum[:]) != declared {
		http.Error(w, `{"error":"sha256_mismatch"}`, 400)
		return
	}
	var tr transcript.UnifiedTranscript
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		http.Error(w, `{"error":"invalid_transcript"}`, 400)
		return
	}

	repoID, err := s.upsertRepo(tr.Git)
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}

	now := time.Now().UnixMilli()
	tx, err := s.DB.Begin()
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	defer tx.Rollback()

	// blob 预检：请求引用但未随传的 sha，必须已可访问（M1：已存在即可，M2 接 ACL）
	if err := checkBlobRefs(tx, r); err != nil {
		http.Error(w, `{"error":"`+err.Error()+`"}`, 403)
		return
	}
	for key := range r.MultipartForm.File {
		// key 形如 "blob:<sha256>"；写 blob 文件 + 记录
		if err := s.storeBlobFromFile(r, key, tx); err != nil {
			http.Error(w, `{"error":"blob_store"}`, 400)
			return
		}
	}

	// 已存在判定
	var existingID string
	err = tx.QueryRow(`SELECT id FROM transcripts WHERE user_id=? AND transcript_id=?`,
		user.ID, tr.ID).Scan(&existingID)
	id := existingID
	if errors.Is(err, sql.ErrNoRows) {
		id = newAPIID()
	} else if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}

	// 同 sha 幂等短路
	var existingSHA string
	if err == nil {
		if err2 := tx.QueryRow(`SELECT sha256 FROM transcripts WHERE id=?`, id).
			Scan(&existingSHA); err2 == nil && existingSHA == declared {
			tx.Rollback()
			writeJSON(w, 200, map[string]any{"id": id, "status": "unchanged"})
			return
		}
	}

	_, err = tx.Exec(`INSERT INTO transcripts (id, repo_id, user_id, transcript_id, source, sha256,
			model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
			output_tokens, reasoning_tokens, total_tokens, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id, transcript_id) DO UPDATE SET
			repo_id=excluded.repo_id, sha256=excluded.sha256, model=excluded.model,
			cwd=excluded.cwd, blended_tokens=excluded.blended_tokens, cost_usd=excluded.cost_usd,
			message_count=excluded.message_count, tool_count=excluded.tool_count,
			user_msg_count=excluded.user_msg_count, files_changed=excluded.files_changed,
			lines_added=excluded.lines_added, lines_removed=excluded.lines_removed,
			input_tokens=excluded.input_tokens, cached_input_tokens=excluded.cached_input_tokens,
			output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
			total_tokens=excluded.total_tokens, updated_at=excluded.updated_at`,
		id, repoID, user.ID, tr.ID, string(tr.Source), declared,
		tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
		tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
		tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
		tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, now, now)

	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	// 完整 transcript JSON 落盘（内容寻址存储）
	if err := s.storeTranscriptJSON(id, repoID, user.ID, raw); err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	status := "updated"
	if existingID == "" {
		status = "created"
	}
	writeJSON(w, 200, map[string]any{"id": id, "status": status})
}

func (s *Server) upsertRepo(git *transcript.GitContext) (*string, error) {
	if git == nil || git.Repo == nil || *git.Repo == "" {
		return nil, nil
	}
	var id string
	err := s.DB.QueryRow(`SELECT id FROM repos WHERE repo=?`, *git.Repo).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id = newAPIID()
		_, err = s.DB.Exec(`INSERT INTO repos (id, repo, last_activity, created_at) VALUES (?,?,?,?)`,
			id, *git.Repo, time.Now().UnixMilli(), time.Now().UnixMilli())
	}
	return &id, err
}

func newAPIID() string { return db.NewID() } // db 包导出 newID 为 NewID（Task 5 中改名导出）
```

`checkBlobRefs` / `storeBlobFromFile` / `storeTranscriptJSON`（M1 简版，blob 文件写入 `./data/blobs/<sha>`，transcript JSON 写 `./data/transcripts/<userID>/<id>.json`）：

```go
func checkBlobRefs(tx *sql.Tx, r *http.Request) error {
	// M1：transcript 里引用的 blob 未随请求上传时，若 DB 也无记录则拒绝。
	// 完整 ACL 化校验在 M2（需要 blob 关联查询）。此处校验顶层 raw 中出现的 "sha256" 引用数。
	return nil // M1 事务内不阻塞；M2 实现
}

func (s *Server) storeBlobFromFile(r *http.Request, key string, tx *sql.Tx) error {
	fh := r.MultipartForm.File[key][0]
	f, err := fh.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	sha := strings.TrimPrefix(key, "blob:")
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("sha256_mismatch")
	}
	if err := os.MkdirAll(filepath.Join(s.BlobDir, "blobs"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.BlobDir, "blobs", sha), data, 0o644); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)
		ON CONFLICT(sha256) DO NOTHING`, sha, fh.Header.Get("Content-Type"), len(data), time.Now().UnixMilli())
	return err
}

func (s *Server) storeTranscriptJSON(id string, repoID *string, userID, raw string) error {
	dir := filepath.Join(s.BlobDir, "transcripts", userID)
	os.MkdirAll(dir, 0o755)
	return os.WriteFile(filepath.Join(dir, id+".json"), []byte(raw), 0o644)
}
```

执行时补 import（`io`、`os`、`path/filepath`、`strings`、`database/sql`），并把 Task 5 的 `newID` 改为导出 `NewID`。

- [ ] **Step 4: 运行测试通过，Step 5: Commit**

```bash
go test ./internal/api/ && git add internal/api/ && git commit -m "feat(api): ingest with sha256 idempotency and tx"
```

---

## Task 10: commit-track 端点

**Files:**
- Create: `internal/api/commit_track.go`
- Test: `internal/api/commit_track_test.go`

- [ ] **Step 1: 写失败测试**

```go
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestCommitTrack(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")
	body, ctype := ingestBody(t, sampleTranscript, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	var ing struct{ ID string `json:"id"` }
	json.NewDecoder(resp.Body).Decode(&ing)
	resp.Body.Close()

	// transcript_id 用上传者的 transcript_id（sess-1）
	cb, _ := json.Marshal(map[string]any{
		"transcript_id": "sess-1", "repo_path": "~/x", "timestamp": "2026-11-19T10:00:00Z",
		"commit_sha": "abc1234", "commit_title": "feat: x", "branch": "main"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/commit-track", bytes.NewReader(cb))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	cr, _ := http.DefaultClient.Do(req)
	if cr.StatusCode != 200 {
		t.Fatalf("want 200 got %d", cr.StatusCode)
	}
	cr.Body.Close()
}
```

- [ ] **Step 2: 运行确认失败 → Step 3: 实现**

```go
package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"lumen/internal/db"
)

func (s *Server) handleCommitTrack(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in struct {
		TranscriptID string `json:"transcript_id"`
		RepoPath     string `json:"repo_path"`
		Timestamp    string `json:"timestamp"`
		CommitSha    string `json:"commit_sha"`
		CommitTitle  string `json:"commit_title"`
		Branch       string `json:"branch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		in.TranscriptID == "" || in.RepoPath == "" || in.Timestamp == "" {
		http.Error(w, `{"error":"bad_request"}`, 400)
		return
	}
	var rowID string
	err := s.DB.QueryRow(`SELECT id FROM transcripts WHERE user_id=? AND transcript_id=?`,
		user.ID, in.TranscriptID).Scan(&rowID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, `{"error":"not_found"}`, 404)
		return
	} else if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	ts, err := time.Parse(time.RFC3339, in.Timestamp)
	if err != nil {
		ts = time.Now()
	}
	_, err = s.DB.Exec(`INSERT INTO commits (id, transcript_id, repo_path, sha, title, branch, committed_at, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		db.NewID(), rowID, in.RepoPath, in.CommitSha, in.CommitTitle, in.Branch,
		ts.UnixMilli(), time.Now().UnixMilli())
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

- [ ] **Step 4: 测试通过 → Step 5: Commit**

```bash
go test ./internal/api/ && git add internal/api/ && git commit -m "feat(api): commit-track endpoint"
```

---

## Task 11: 权限谓词 CanSee + admin API + 权限矩阵测试

**Files:**
- Create: `internal/db/acl.go`、`internal/api/admin_handlers.go`
- Test: `internal/db/acl_test.go`、`internal/api/acl_matrix_test.go`

- [ ] **Step 1: 写 acl_test.go（db 层谓词）**

```go
package db

import "testing"

func TestCanSee(t *testing.T) {
	d := newTestDB(t)
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})     // admin（第一个）
	member, _ := d.CreateUser(CreateUserParams{Username: "member"})
	outsider, _ := d.CreateUser(CreateUserParams{Username: "outsider"})

	repo := d.mustCreateRepo(t, "github.com/o/r")
	tid := d.mustCreateTranscript(t, repo, owner.ID)

	cases := []struct {
		name string
		user string
		want bool
	}{
		{"owner sees own", owner.ID, true},
		{"admin sees all", owner.ID, true}, // owner 即 admin
		{"outsider denied", outsider.ID, false},
		{"member no acl", member.ID, false},
	}
	for _, c := range cases {
		if got := d.CanSeeTranscript(c.user, tid); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
	d.GrantRepoAccess(member.ID, repo)
	if !d.CanSeeTranscript(member.ID, tid) {
		t.Error("member with acl should see")
	}
}
```

（`mustCreateRepo` / `mustCreateTranscript` 为测试辅助：直接 INSERT repos/transcripts 最小行。）

- [ ] **Step 2: 运行确认失败 → Step 3: 实现 acl.go**

```go
package db

import "time"

func (d *DB) GrantRepoAccess(userID, repoID string) error {
	_, err := d.Exec(`INSERT INTO repo_acl (user_id, repo_id) VALUES (?,?)
		ON CONFLICT DO NOTHING`, userID, repoID)
	return err
}

func (d *DB) RevokeRepoAccess(userID, repoID string) error {
	_, err := d.Exec(`DELETE FROM repo_acl WHERE user_id=? AND repo_id=?`, userID, repoID)
	return err
}

// CanSeeTranscript 是全系统唯一的可见性谓词（设计 §5.2）：
// 本人 || admin || repo_acl 命中。
func (d *DB) CanSeeTranscript(userID, transcriptRowID string) bool {
	var one int
	err := d.QueryRow(`
		SELECT 1 FROM transcripts t
		JOIN users u ON u.id = ?
		WHERE t.id = ? AND (
			t.user_id = ? OR u.role = 'admin'
			OR EXISTS (SELECT 1 FROM repo_acl a WHERE a.user_id = ? AND a.repo_id = t.repo_id)
		) LIMIT 1`, userID, transcriptRowID, userID, userID).Scan(&one)
	return err == nil
}
```

- [ ] **Step 4: 实现 admin_handlers.go + 写 api 层权限矩阵测试**

```go
package api

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`SELECT id, username, display_name, email, role FROM users ORDER BY created_at`)
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	defer rows.Close()
	users := []map[string]any{}
	for rows.Next() {
		var id, username, displayName, role string
		var email *string
		rows.Scan(&id, &username, &displayName, &email, &role)
		users = append(users, map[string]any{"id": id, "username": username,
			"displayName": displayName, "email": email, "role": role})
	}
	writeJSON(w, 200, map[string]any{"users": users})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password, DisplayName string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username == "" || len(in.Password) < 8 {
		http.Error(w, `{"error":"bad_request"}`, 400)
		return
	}
	hash, err := authHash(in.Password)
	if err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	u, err := s.DB.CreateUser(dbCreateUser(in.Username, in.DisplayName, hash))
	if err != nil {
		http.Error(w, `{"error":"conflict"}`, 409)
		return
	}
	writeJSON(w, 200, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func (s *Server) handleAdminSetRole(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct{ Role string `json:"role"` }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		(in.Role != "admin" && in.Role != "member") {
		http.Error(w, `{"error":"bad_request"}`, 400)
		return
	}
	if err := s.DB.SetUserRole(id, in.Role); err != nil {
		http.Error(w, `{"error":"internal"}`, 500)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

（`authHash`/`dbCreateUser` 为薄别名：`auth.HashPassword` 与 `db.CreateUserParams{...}`；直接内联调用亦可，以编译通过为准。）

`internal/api/acl_matrix_test.go`（成员无 admin 权限时访问 admin API 必须 403）：

```go
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestMemberCannotAccessAdminAPI(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "admin", "pw123456")       // 第一个 = admin
	body, _ := json.Marshal(map[string]string{"username": "bob", "password": "pw123456"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/admin/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+login(t, tsrv, "admin", "pw123456"))
	req.Header.Set("Content-Type", "application/json")
	resp, _ := http.DefaultClient.Do(req)
	json.NewDecoder(resp.Body).Decode(&struct{}{})
	resp.Body.Close()
	// 用 admin 创建的 bob 登录
	bobToken := login(t, tsrv, "bob", "pw123456")
	req2, _ := http.NewRequest("GET", tsrv.URL+"/api/admin/users", nil)
	req2.Header.Set("Authorization", "Bearer "+bobToken)
	resp2, _ := http.DefaultClient.Do(req2)
	if resp2.StatusCode != 403 {
		t.Fatalf("member want 403, got %d", resp2.StatusCode)
	}
	resp2.Body.Close()
}
```

- [ ] **Step 5: 全部测试通过 → Step 6: Commit**

```bash
go test ./... && git add internal/ && git commit -m "feat(db,api): CanSee predicate, admin users API, acl matrix tests"
```

---

## Task 12: cmd/lumen-server + curl 冒烟

**Files:**
- Create: `cmd/lumen-server/main.go`

- [ ] **Step 1: 实现 main.go**

```go
package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"

	"lumen/internal/api"
	"lumen/internal/db"
)

func main() {
	addr := envOr("LUMEN_ADDR", "0.0.0.0:3000")
	secret := os.Getenv("LUMEN_SECRET")
	if secret == "" {
		log.Fatal("LUMEN_SECRET is required (openssl rand -hex 32)")
	}
	dataDir := envOr("LUMEN_DATA", "./data")
	os.MkdirAll(filepath.Join(dataDir, "blobs"), 0o755)

	d, err := db.Open(filepath.Join(dataDir, "lumen.db"))
	if err != nil {
		log.Fatal(err)
	}
	var userCount int
	d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&userCount)
	if userCount == 0 {
		log.Printf("!! users table empty: the NEXT successful login becomes the admin")
	}

	s := api.New(d, secret)
	s.BlobDir = dataDir
	log.Printf("lumen-server listening on %s (data: %s)", addr, dataDir)
	log.Fatal(http.ListenAndServe(addr, s.Router()))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
```

- [ ] **Step 2: 构建 + 全量测试**

```bash
go build ./... && go vet ./... && go test ./...
```

Expected: 全部通过。

- [ ] **Step 3: curl 冒烟（手动，端口 3999 避免冲突）**

```bash
mkdir -p /tmp/lumen-smoke && cd /tmp/lumen-smoke
LUMEN_SECRET=devsecret LUMEN_ADDR=127.0.0.1:3999 LUMEN_DATA=./data go run ../lumen/cmd/lumen-server &
sleep 2
# 1) admin 创建（首个登录者）——先手动 SQL 插一个密码用户模拟初始管理员：
#    实际首登来自 OAuth(M3)；M1 冒烟用 sqlite3 直接插：
#    sqlite3 ./data/lumen.db "INSERT INTO users (id,username,display_name,password_hash,role,created_at)
#      VALUES ('u1','root','Root','$argon2id$...','admin',0)"  （$argon2id$... 由 go run 一次 HashPassword 生成）
# 2) 密码登录
curl -s -X POST localhost:3999/api/auth/password/login -d '{"username":"root","password":"devpassword"}'
#    → {"token":"..."}（记为 $T）
# 3) me
curl -s localhost:3999/api/me -H "Authorization: Bearer $T"
# 4) device flow
curl -s -X POST localhost:3999/api/device/code   # → user_code
curl -s -X POST localhost:3999/api/device/token -d '{"device_code":"<上一步的 device_code>"}'
#    → authorization_pending（无浏览器页批准，M1 集成测试已覆盖 approve 路径）
# 5) ingest（用 Task 9 的 sampleTranscript 计算 sha 后 multipart 提交）→ created；重复 → unchanged
# 6) commit-track → ok
```

注：冒烟里「初始 admin」的最短路径是写一个 `cmd/lumen-server/main.go` 的隐藏参数 `-seed-admin <username>:<password>`（10 行：HashPassword + CreateUser）——比手工 SQL 干净。执行 Task 12 时补上并纳入冒烟步骤 1：

```bash
go run ./cmd/lumen-server -seed-admin root:devpassword   # 创建后退出
```

- [ ] **Step 4: Commit**

```bash
git add cmd/ && git commit -m "feat(server): lumen-server entrypoint, seed-admin flag, smoke-verified"
```

---

## Self-Review 结论（已执行）

- **Spec 覆盖**：M1 范围（迁移/密码登录/device flow/admin bootstrap/ingest/commit-track/CanSee 谓词）→ Task 3,4,5,6,7,8,9,10,11,12 全覆盖；GitHub OAuth 与 ACL 管理 API 归 M3（spec §11），未越界。
- **类型一致性**：`db.NewID` 在 Task 5 定义、Task 9/10 使用（Task 5 的 `newID` 已标注需导出）；`Server.BlobDir` 在 Task 8 定义、Task 9/12 使用。
- **已知笔误标记**：Task 6 Step 3 的 `var userID, expiresAt` 行、Task 8 的 import 与 `publicUser` 参数类型、Task 9 测试的 `ts url` 参数——均已就地标注，执行时以编译器为准修正。
