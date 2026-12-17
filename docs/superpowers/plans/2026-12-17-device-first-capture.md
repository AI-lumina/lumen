# 客户端设备优先采集与右上角登录后绑定实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 将客户端启动流程改造为「免登录即按设备维度自动注册并开始采集、直接进入客户端主界面、右上角弹窗登录后原子绑定用户与设备、退出登录解绑但采集不中断」，同时让管理员在后台完整看到未绑定设备及其采集数据。

**Architecture:** 服务端通过 SQLite 外键安全迁移（`0019_device_first_capture.sql`）将 `devices.user_id` 与 `transcripts.user_id` 放宽为可空，引入 `device_key` / `device_token_hash` 与 `transcripts.device_id`，统一将新会话原文落盘至 `_by_id/<rowID>.json` 实现零搬迁绑定；服务端认证升级为 User / Device 双态 Principal；客户端（`internal/client` + `internal/watcher` + `internal/uiconsole`）分离持久设备令牌与用户会话令牌，使 watcher 永不中断且桌面壳支持双态代理；前端（`web/`）取消壳内 401 强跳 `/login`，右上角挂载全局 `LoginModal`，本设备页面直入可用，团队协作页展示轻量引导。

**Tech Stack:** Go 1.27、`modernc.org/sqlite`、`github.com/go-chi/chi/v5`、`github.com/zalando/go-keyring`、React 19 + TypeScript + TanStack Query + Tailwind v4、`bun test`、Vite。

**Spec:** `docs/superpowers/specs/2026-12-17-device-first-capture-design.md`

---

## 文件结构总览

| 路径 | 操作 | 职责 |
| --- | --- | --- |
| `internal/db/db.go` | 修改 | 迁移执行改用单连接关闭外键 + `PRAGMA foreign_key_check` + 恢复外键 |
| `internal/db/migrations/0019_device_first_capture.sql` | 新建 | 重建 `devices`/`transcripts` 放宽 `user_id`、新增设备字段与部分唯一索引、更新 `transcript_daily_activity` 触发器 |
| `internal/db/device_first_migration_test.go` | 新建 | 老库数据升级到 0019 的完整性与触发器测试 |
| `internal/db/shares.go` | 修改 | `Device.UserID` 兼容空值，`scanDevice` 处理 `sql.NullString` |
| `internal/db/device_lifecycle.go` | 新建 | `EnrollDevice`、`DeviceByTokenHash`、`BindDevice`、`UnbindDevice` |
| `internal/db/device_lifecycle_test.go` | 新建 | enroll/防劫持 409/bind 认领与冲突合并/unbind 单测 |
| `internal/db/queries.go` | 修改 | `TranscriptRow` 增加 `DeviceID`/`DeviceName`，`LEFT JOIN users/devices`，新增设备态查询 |
| `internal/db/folders.go` | 修改 | 新增 `ListDeviceFolders` |
| `internal/db/device_online.go` | 修改 | `ListAdminDevices` / `GetAdminDeviceOnline` 改为 `LEFT JOIN users`，支持未绑定设备 |
| `internal/db/usage_stats.go` / `usage_stats_lists.go` | 修改 | 支持 `scope=device` 与管理员包含未绑定会话 |
| `internal/db/device_queries_test.go` | 新建 | 设备态与管理员未绑定视角查询单测 |
| `internal/api/middleware.go` | 修改 | `DeviceFrom`、`requireAuth` 区分 `user_login_required`、`requireAuthOrDevice`、`requireBearer` |
| `internal/api/transcript_store.go` | 新建 | `_by_id/<rowID>.json` 读写/旧路径回退/原子替换/删除 |
| `internal/api/device_lifecycle_handlers.go` | 新建 | `POST /api/device/enroll`、`GET /api/device/ping`、`POST /api/device/bind`、`POST /api/device/unbind` |
| `internal/api/server.go` | 修改 | 注册新端点与 `requireAuthOrDevice` 路由组 |
| `internal/api/ingest.go` / `commit_track.go` / `blob_handlers.go` | 修改 | 采集、commit 追踪、blob 校验适配设备态与实时 `device.UserID` |
| `internal/api/share_handlers.go` / `share_install_handlers.go` | 修改 | 设备态 `register/catalog/jobs/installs` 适配未绑定设备 |
| `internal/api/read_handlers.go` / `stats_handlers.go` / `usage_stats_handlers.go` | 修改 | 只读接口适配设备态严格隔离（仅本设备未归属数据） |
| `internal/api/device_lifecycle_test.go` / `device_capture_test.go` | 新建 | 设备免登录全流程、绑定认领、解绑严格隔离 API 测试 |
| `internal/client/device_auth.go` | 新建 | `device.json`、`lumen-device` keyring、`ResolveTargetHost`、`ClearUserToken`、`EnsureDeviceEnrolled`、设备 API 客户端 |
| `internal/client/device_auth_test.go` | 新建 | 设备身份读写、409 自愈、ClearUserToken 保留 host/deviceToken 单测 |
| `internal/watcher/watch.go` / `upload.go` | 修改 | 支持 `EnsureToken` 后台退避 enroll、`probeServer` 改用 `/api/device/ping` |
| `internal/library/library.go` | 修改 | 支持动态凭据函数 `TokenFunc` |
| `cmd/lumen/watcher_boot.go` / `cmd_watch.go` | 修改 | 启动即按目标 host 拉起 watcher，统一走 `device_token` |
| `internal/watcher/device_boot_test.go` | 新建 | 断网启动延迟 enroll 后自动恢复采集单测 |
| `internal/uiconsole/console.go` / `proxy.go` / `shell.go` | 修改 | 双态代理、`POST /api/shell/server`、`GET /api/shell` 扩展、登录绑定不重启同服 watcher、退出解绑不停 watcher |
| `cmd/lumen/cmd_ui.go` | 修改 | 注入设备凭据与绑定/解绑依赖 |
| `internal/uiconsole/device_shell_test.go` | 新建 | 双态代理、登录绑定/切服重启、退出不中断采集单测 |
| `web/src/api.ts` / `shell.ts` / `types.ts` | 修改 | 壳内取消 401 跳 `/login`、`isLoginRequiredError`、补充类型 |
| `web/src/components/LoginModal.tsx` | 新建 | 全局登录弹窗 + `LoginModalProvider` + `useLoginModal` |
| `web/src/components/LoginPrompt.tsx` | 新建 | 需登录页面统一轻量引导卡片 |
| `web/src/components/TopNav.tsx` | 修改 | 右上角「登录」按钮 / 用户名 + 原地退出（不跳 `/login`） |
| `web/src/main.tsx` | 修改 | 根部包裹 `LoginModalProvider` |
| `web/src/pages/List.tsx` / `Detail.tsx` / `Stats.tsx` / `Local.tsx` / `Projects.tsx` / `Project.tsx` / `Task.tsx` / `Shares.tsx` / `Experts.tsx` / `Admin.tsx` | 修改 | 本设备页免登录可用、`/local` 设备与服务器地址配置、团队页 `LoginPrompt` 引导、未绑定作者显示设备名 |
| `web/src/lib/devices.ts` / `web/src/components/AdminDevicesTab.tsx` | 修改 | 管理员客户端页展示未绑定设备标签、汇总与筛选 |
| `web/test/device-auth.test.ts` / `web/test/devices.test.ts` | 新建/修改 | 前端认证工具与管理员未绑定设备单测 |

---

### Task 1: SQLite 外键安全迁移框架与 `0019_device_first_capture.sql`

**Files:**
- Modify: `internal/db/db.go:98-142`
- Create: `internal/db/migrations/0019_device_first_capture.sql`
- Test: `internal/db/device_first_migration_test.go`

- [ ] **Step 1: 编写失败迁移测试**

创建 `internal/db/device_first_migration_test.go`，验证新库与含子表数据的老库（`commits`、`transcript_blobs`、`device_online_sessions`、`transcript_daily_activity`）迁移到最新 schema 后外键完好、数据无级联丢失，且支持插入 `user_id = NULL` 的设备和会话并自动触发 `transcript_daily_activity` 同步：

```go
package db

import (
	"path/filepath"
	"testing"
)

func TestMigration0019DeviceFirstCapture(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	// 1. 插入未绑定用户的设备（user_id = NULL, session_hash = NULL）
	devID := NewID()
	if _, err := d.Exec(`INSERT INTO devices
		(id, user_id, session_hash, device_key, device_token_hash, name, platform, version, agents, last_seen_at, created_at)
		VALUES (?, NULL, NULL, 'dk-1', 'dth-1', 'WorkPC', 'windows/amd64', '1.0.0', '["codex"]', 1000, 1000)`, devID); err != nil {
		t.Fatalf("insert unbound device: %v", err)
	}

	// 2. 插入未归属用户的会话（user_id = NULL, device_id = devID），验证部分唯一索引与物化日表触发器
	trID := NewID()
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at, active_days, agent_time)
		VALUES (?, NULL, ?, 'ext-1', 'codex', 'sha1', 1000, 2000, '["2026-12-17"]', '{"2026-12-17":5000}')`, trID, devID); err != nil {
		t.Fatalf("insert unbound transcript: %v", err)
	}

	// 同设备同 transcript_id 未归属应命中部分唯一索引冲突
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES (?, NULL, ?, 'ext-1', 'codex', 'sha2', 1000, 2000)`, NewID(), devID); err == nil {
		t.Fatal("expected unique conflict on (device_id, transcript_id) WHERE user_id IS NULL")
	}

	// 验证 transcript_daily_activity 触发器写入了 user_id='' 与 device_id=devID
	var gotUser, gotDev string
	var gotActive, gotWork int64
	if err := d.QueryRow(`SELECT user_id, device_id, is_active, work_ms
		FROM transcript_daily_activity WHERE transcript_id=? AND day='2026-12-17'`, trID).
		Scan(&gotUser, &gotDev, &gotActive, &gotWork); err != nil {
		t.Fatalf("query transcript_daily_activity: %v", err)
	}
	if gotUser != "" || gotDev != devID || gotActive != 1 || gotWork != 5000 {
		t.Fatalf("unexpected daily activity: user=%q dev=%q active=%d work=%d", gotUser, gotDev, gotActive, gotWork)
	}

	// 3. 绑定用户后 UPDATE transcripts SET user_id=?，触发器应自动刷新 daily activity 的 user_id
	u, err := d.CreateUser(User{Username: "alice", Role: "member"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := d.Exec(`UPDATE transcripts SET user_id=? WHERE id=?`, u.ID, trID); err != nil {
		t.Fatalf("bind transcript: %v", err)
	}
	if err := d.QueryRow(`SELECT user_id FROM transcript_daily_activity WHERE transcript_id=? AND day='2026-12-17'`, trID).
		Scan(&gotUser); err != nil {
		t.Fatalf("re-query daily activity: %v", err)
	}
	if gotUser != u.ID {
		t.Fatalf("expected daily activity user_id=%q, got %q", u.ID, gotUser)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/db -run TestMigration0019DeviceFirstCapture -v`
Expected: FAIL（`devices` 无 `device_key` 列、`user_id` 不可为空）

- [ ] **Step 3: 加固 `internal/db/db.go` 的 `Migrate()` 外键安全执行**

修改 `internal/db/db.go`：导入 `"context"`，在 `Migrate()` 中对每条待执行迁移从连接池借出单条物理连接，在事务外关闭外键、跑事务、提交前执行 `PRAGMA foreign_key_check` 确认无外键违规，结束后恢复外键：

```go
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
	ctx := context.Background()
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
		if err := d.applyMigration(ctx, version, string(body)); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration 在单条物理连接上临时关闭外键约束以安全支持重建父表（如 devices/transcripts），
// 事务提交前运行 PRAGMA foreign_key_check 校验全库引用完整性，完成后恢复 foreign_keys=ON。
func (d *DB) applyMigration(ctx context.Context, version int, body string) error {
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("migration %d disable fk: %w", version, err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migration %d: %w", version, err)
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migration %d fk check: %w", version, err)
	}
	hasViolation := rows.Next()
	_ = rows.Close()
	if hasViolation {
		_ = tx.Rollback()
		return fmt.Errorf("migration %d: foreign key violation detected", version)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at)
		VALUES (?, unixepoch())`, version); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
```

- [ ] **Step 4: 编写 `internal/db/migrations/0019_device_first_capture.sql`**

```sql
-- 设备优先采集：物理设备与用户登录态解耦，支持免登录设备采集与登录后绑定。
-- 本迁移由 db.applyMigration 在单连接 PRAGMA foreign_keys = OFF + foreign_key_check 下执行。

-- 1. 重建 devices 表：user_id 可空（ON DELETE SET NULL），session_hash 可空，新增 device_key 与 device_token_hash。
CREATE TABLE devices_new (
  id                TEXT PRIMARY KEY,
  user_id           TEXT REFERENCES users(id) ON DELETE SET NULL,
  session_hash      TEXT UNIQUE,
  device_key        TEXT UNIQUE,
  device_token_hash TEXT UNIQUE,
  name              TEXT NOT NULL,
  platform          TEXT NOT NULL,
  version           TEXT NOT NULL DEFAULT '',
  agents            TEXT NOT NULL DEFAULT '[]',
  catalog_enabled   INTEGER NOT NULL DEFAULT 1,
  auto_sync_own     INTEGER NOT NULL DEFAULT 0,
  last_seen_at      INTEGER NOT NULL,
  created_at        INTEGER NOT NULL
);

INSERT INTO devices_new
  (id, user_id, session_hash, device_key, device_token_hash, name, platform, version,
   agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
SELECT id, user_id, session_hash, NULL, NULL, name, platform, version,
   agents, catalog_enabled, auto_sync_own, last_seen_at, created_at
FROM devices;

DROP TABLE devices;
ALTER TABLE devices_new RENAME TO devices;
CREATE INDEX idx_devices_user ON devices(user_id);

-- 2. 重建 transcripts 表：user_id 可空，新增 device_id，改用双部分唯一索引。
DROP TRIGGER IF EXISTS trg_transcripts_ai_daily;
DROP TRIGGER IF EXISTS trg_transcripts_au_daily;
DROP TRIGGER IF EXISTS trg_transcripts_ad_daily;

CREATE TABLE transcripts_new (
  id                    TEXT PRIMARY KEY,
  repo_id               TEXT REFERENCES repos(id) ON DELETE SET NULL,
  user_id               TEXT REFERENCES users(id) ON DELETE CASCADE,
  device_id             TEXT REFERENCES devices(id) ON DELETE SET NULL,
  transcript_id         TEXT NOT NULL,
  source                TEXT NOT NULL,
  sha256                TEXT NOT NULL,
  model                 TEXT,
  cwd                   TEXT,
  blended_tokens        INTEGER NOT NULL DEFAULT 0,
  cost_usd              REAL NOT NULL DEFAULT 0,
  message_count         INTEGER NOT NULL DEFAULT 0,
  tool_count            INTEGER NOT NULL DEFAULT 0,
  user_msg_count        INTEGER NOT NULL DEFAULT 0,
  files_changed         INTEGER NOT NULL DEFAULT 0,
  lines_added           INTEGER NOT NULL DEFAULT 0,
  lines_removed         INTEGER NOT NULL DEFAULT 0,
  input_tokens          INTEGER NOT NULL DEFAULT 0,
  cached_input_tokens   INTEGER NOT NULL DEFAULT 0,
  output_tokens         INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens      INTEGER NOT NULL DEFAULT 0,
  total_tokens          INTEGER NOT NULL DEFAULT 0,
  created_at            INTEGER NOT NULL,
  updated_at            INTEGER NOT NULL,
  compaction_count      INTEGER NOT NULL DEFAULT 0,
  active_days           TEXT NOT NULL DEFAULT '[]',
  agent_time            TEXT NOT NULL DEFAULT '{}'
);

INSERT INTO transcripts_new
  (id, repo_id, user_id, device_id, transcript_id, source, sha256, model, cwd,
   blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed,
   lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens,
   reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time)
SELECT id, repo_id, user_id, NULL, transcript_id, source, sha256, model, cwd,
   blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed,
   lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens,
   reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time
FROM transcripts;

DROP TABLE transcripts;
ALTER TABLE transcripts_new RENAME TO transcripts;

CREATE UNIQUE INDEX idx_transcripts_user_tid
  ON transcripts(user_id, transcript_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX idx_transcripts_device_tid
  ON transcripts(device_id, transcript_id) WHERE user_id IS NULL AND device_id IS NOT NULL;

CREATE INDEX idx_transcripts_repo ON transcripts(repo_id, created_at DESC);
CREATE INDEX idx_transcripts_user ON transcripts(user_id, created_at DESC);
CREATE INDEX idx_transcripts_device ON transcripts(device_id, created_at DESC) WHERE user_id IS NULL;
CREATE INDEX idx_transcripts_created ON transcripts(created_at DESC, id DESC);
CREATE INDEX idx_transcripts_cwd ON transcripts(cwd, updated_at DESC);
CREATE INDEX idx_transcripts_updated ON transcripts(updated_at DESC, id DESC);
CREATE INDEX idx_transcripts_user_cwd ON transcripts(user_id, COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX idx_transcripts_cwd_created ON transcripts(COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX idx_transcripts_user_created_id ON transcripts(user_id, created_at DESC, id DESC);

-- 3. 扩展 transcript_daily_activity 支持 device_id 与未归属会话（user_id=''）。
ALTER TABLE transcript_daily_activity ADD COLUMN device_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_tda_day_device ON transcript_daily_activity(day, device_id, is_active);

CREATE TRIGGER trg_transcripts_ai_daily
AFTER INSERT ON transcripts
WHEN NEW.active_days <> '[]' OR NEW.agent_time <> '{}'
BEGIN
    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.value, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET
        is_active = 1, user_id = excluded.user_id, device_id = excluded.device_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.key, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET
        work_ms = excluded.work_ms, user_id = excluded.user_id, device_id = excluded.device_id;
END;

CREATE TRIGGER trg_transcripts_au_daily
AFTER UPDATE OF active_days, agent_time, user_id, device_id ON transcripts
WHEN OLD.active_days IS NOT NEW.active_days
  OR OLD.agent_time IS NOT NEW.agent_time
  OR OLD.user_id IS NOT NEW.user_id
  OR OLD.device_id IS NOT NEW.device_id
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.value, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET
        is_active = 1, user_id = excluded.user_id, device_id = excluded.device_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.key, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET
        work_ms = excluded.work_ms, user_id = excluded.user_id, device_id = excluded.device_id;
END;

CREATE TRIGGER trg_transcripts_ad_daily
AFTER DELETE ON transcripts
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;
END;
```

- [ ] **Step 5: 补充老库（0001..0018 含子表数据）平滑迁移测试并跑全包测试**

在 `internal/db/device_first_migration_test.go` 中补 `TestMigration0019PreservesChildRows`：创建仅跑 0001..0018 的 SQLite 库，写入 `users`、`devices`、`device_online_sessions`、`transcripts`、`commits`、`blobs`、`transcript_blobs`，再 `Open` 触发 `0019`，断言所有子表行数保持 100% 完整。

Run: `go test ./internal/db -v`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/db/db.go internal/db/migrations/0019_device_first_capture.sql internal/db/device_first_migration_test.go
git commit -m "feat(db): 加固外键迁移机制并新增 0019 设备优先采集表结构"
```

---

### Task 2: 服务端 DB 层设备身份生命周期（`Enroll / Bind / Unbind`）

**Files:**
- Modify: `internal/db/shares.go:59-130`
- Create: `internal/db/device_lifecycle.go`
- Test: `internal/db/device_lifecycle_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `internal/db/device_lifecycle_test.go` 覆盖：
1. `EnrollDevice`：首次 `deviceKey` 签发新设备返回 `created=true`；再次同 `deviceKey` 带匹配 `existingTokenHash` 刷新元数据不换 token；同 `deviceKey` 不带或带错 token 返回 `ErrDeviceAlreadyEnrolled`；
2. `DeviceByTokenHash`：按 `device_token_hash` 查回设备（含未绑定 `UserID == ""` 和已绑定 `UserID == u.ID`）；
3. `BindDevice`：
   - 无冲突认领：把该设备所有 `user_id IS NULL` 的会话归属给目标用户；
   - 同 `transcript_id` 冲突合并：未归属行更新时返回 `BodyReplacements` 并更新目标行字段与合并 `commits`/`transcript_blobs`，未归属行较旧时仅合并 `commits`/`transcript_blobs` 并删冗余行；
   - 换绑：原绑用户 A 的设备绑定用户 B 时，仅改 `devices.user_id = B` 并认领未归属会话，用户 A 的历史会话不动；
   - 老 `session_hash` 平滑升级：若 `legacySessionHash != ""` 命中同用户的旧无 `device_key` 设备，将其 `device_online_sessions` / 自定义 `name` / `auto_sync_own` 合并进持久设备并清理旧冗余行；
4. `UnbindDevice`：将 `devices.user_id = NULL`，保留历史会话归属不变。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/db -run TestDeviceLifecycle -v`
Expected: FAIL（符号未定义）

- [ ] **Step 3: 适配 `internal/db/shares.go` 的 `scanDevice` 支持 `user_id` 为 `NULL`**

将 `scanDevice` 中的 `&d.UserID` 改为用 `var uid sql.NullString` 扫描，再赋值 `d.UserID = uid.String`；其余方法 `UpdateDevice` / `UpsertDeviceByID` 均安全兼容 `UserID == ""`。

- [ ] **Step 4: 实现 `internal/db/device_lifecycle.go`**

提供清晰、纯 DB 的接口：

```go
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrDeviceAlreadyEnrolled = errors.New("db: device already enrolled")

// TranscriptBodyReplace 描述 BindDevice 合并冲突会话时，api 层需用 FromID 的正文原子替换 ToID 的正文。
type TranscriptBodyReplace struct {
	FromID string
	ToID   string
}

type BindResult struct {
	Device             *Device
	ClaimedTranscripts int
	MergedTranscripts  int
	BodyReplacements   []TranscriptBodyReplace
	RemovedIDs         []string // 合并后已删除的冗余行 ID（api 层可清理对应 _by_id 文件）
}

// EnrollDevice 按 deviceKey 注册或刷新持久设备。
// - deviceKey 不存在：用 newTokenHash 写入新设备（user_id = NULL），记录心跳，返回 created=true；
// - deviceKey 已存在：existingTokenHash 必须匹配库中 device_token_hash，否则返回 ErrDeviceAlreadyEnrolled；
//   匹配时刷新 platform/version/agents/catalog_enabled/last_seen_at，返回 created=false。
func (d *DB) EnrollDevice(deviceKey, newTokenHash, existingTokenHash string, in DeviceUpsert) (dev *Device, created bool, err error)

// DeviceByTokenHash 按 device_token_hash 查持久设备；不存在返回 ErrNotFound。
func (d *DB) DeviceByTokenHash(tokenHash string) (*Device, error)

// UpdateDeviceMetadataByID 设备态心跳/元数据刷新（POST /api/device/register）：不覆盖 user_id 和自定义 name。
func (d *DB) UpdateDeviceMetadataByID(deviceID string, in DeviceUpsert) (*Device, error)

// BindDevice 将 deviceTokenHash 对应的设备绑定到 userID，并在同一事务中认领/合并该设备未归属会话。
// 若 legacySessionHash 非空且存在同用户的旧 session_hash 设备（device_key IS NULL），顺手合并在线记录与设置。
func (d *DB) BindDevice(userID, deviceTokenHash, legacySessionHash string) (*BindResult, error)

// UnbindDevice 将设备解绑为未绑定状态（devices.user_id = NULL）。
// 若 requireUserID 非空，则仅在设备当前绑定该用户时允许解绑，否则返回 ErrForbidden。
func (d *DB) UnbindDevice(deviceID, requireUserID string) error
```

在 `BindDevice` 合并冲突 `transcript` 时的精确 SQL 顺序：
1. 若 `unclaimed.updated_at > existing.updated_at`：将 `existing` 的 `repo_id, sha256, model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, total_tokens, created_at=MIN(...), updated_at, compaction_count, active_days, agent_time, device_id` 更新为 `unclaimed` 的值，记录 `BodyReplacements{FromID: unclaimed.id, ToID: existing.id}`；
2. 迁移关联表：`UPDATE commits SET transcript_id = existing.id WHERE transcript_id = unclaimed.id`；`INSERT OR IGNORE INTO transcript_blobs(transcript_id, sha256) SELECT existing.id, sha256 FROM transcript_blobs WHERE transcript_id = unclaimed.id`；
3. `DELETE FROM transcripts WHERE id = unclaimed.id`，记录 `RemovedIDs`。

- [ ] **Step 5: 运行测试确认通过**

Run: `go test ./internal/db -v`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/db/shares.go internal/db/device_lifecycle.go internal/db/device_lifecycle_test.go
git commit -m "feat(db): 实现持久设备 enroll/bind/unbind 生命周期与会话冲突合并"
```

---

### Task 3: 服务端 DB 层设备态查询与管理员未绑定视角聚合

**Files:**
- Modify: `internal/db/queries.go`
- Modify: `internal/db/folders.go`
- Modify: `internal/db/device_online.go`
- Modify: `internal/db/usage_stats.go`
- Modify: `internal/db/usage_stats_lists.go`
- Test: `internal/db/device_queries_test.go`
- Modify: `internal/db/device_online_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `internal/db/device_queries_test.go` 覆盖：
1. `ListDeviceTranscripts` / `GetTranscriptForDevice` / `ListDeviceFolders` / `ListDeviceRepos`：仅返回指定 `deviceID` 且 `user_id IS NULL` 的数据，绝不返回其他设备的或已归属给用户的会话；
2. 管理员调用 `ListVisibleTranscripts` / `GetTranscriptForUser`：能看到未绑定设备采集的会话，且 `Username == ""`、`DeviceName == "WorkPC"`；普通成员看不到任何未绑定会话；
3. `ListAdminDevices` / `GetAdminDeviceOnline`：包含未绑定设备（`User == nil`, `Bound == false`），`Summary.UnboundDevices == 1`，计入 `TotalDevices` / `OnlineDevices` / `TotalOnlineMs`，不计入 `Members`；
4. `UsageOverview` / `UsageSessions`：
   - 设备态（`UsageScope{Kind: "device", DeviceID: devID}`）聚合该设备未归属会话与 `transcript_daily_activity`；
   - 管理员 `scope=team` 包含未绑定会话，`UsageSession` 带 `DeviceName`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/db -run "TestDeviceQueries|TestAdminDeviceOnlineUnbound" -v`
Expected: FAIL

- [ ] **Step 3: 改造 `internal/db/queries.go` 与 `internal/db/folders.go`**

1. `TranscriptRow` 增加 `DeviceID string` (`json:"-"`) 和 `DeviceName string` (`json:"deviceName,omitempty"`)；`transcriptCols` 加入 `t.device_id`。
2. `scanTranscriptRowWithUser` 兼容 `t.user_id`、`t.device_id`、`u.username`、`d.name` 为 `NULL`（统一用 `sql.NullString`）。
3. `ListVisibleTranscripts`、`GetTranscriptForUser` 改为：
   ```sql
   FROM transcripts t
   LEFT JOIN users u ON u.id = t.user_id
   LEFT JOIN devices d ON d.id = t.device_id
   ```
4. 新增严格限定 `t.device_id = ? AND t.user_id IS NULL` 的三个只读查询：
   - `ListDeviceTranscripts(deviceID string, repoID, folder *string, cursor string, limit int) ([]TranscriptRow, error)`
   - `GetTranscriptForDevice(deviceID, rowID string) (*TranscriptRow, error)`
   - `ListDeviceRepos(deviceID string) ([]RepoRow, error)`
   - `ListDeviceFolders(deviceID string) ([]FolderGroup, error)`（`Mine` 恒为 0，设备态无分享权限）

- [ ] **Step 4: 改造 `internal/db/device_online.go`**

1. `AdminDeviceSummary` 新增 `UnboundDevices int` (`json:"unboundDevices"`)；
2. `AdminDeviceRow` 中 `User` 改为 `*task.UserRef` (`json:"user"`)，新增 `Bound bool` (`json:"bound"`)；
3. `ListAdminDevices` 与 `GetAdminDeviceOnline` 查询改为 `FROM devices d LEFT JOIN users u ON u.id = d.user_id`；
4. `scanAdminDeviceRaw` 使用 `sql.NullString` 扫描 `u.id, u.username, u.display_name`；当 `u.id` 为空时 `raw.user = nil`，遍历汇总时 `summary.UnboundDevices++`，跳过 `memberMap` 累加，但将该设备的 `OnlineMs` 计入 `summary.TotalOnlineMs`（或由管理员总览统一统计）。
5. 同步更新现有 `internal/db/device_online_test.go` 中访问 `row.User` 改为指针判空访问。

- [ ] **Step 5: 改造 `internal/db/usage_stats.go` 与 `internal/db/usage_stats_lists.go`**

1. `UsageScope` 新增 `DeviceID string`；支持 `Kind == "device"`（`ResolveDeviceUsageScope(deviceID string)`）；
2. `UsageSession` 新增 `DeviceName string` (`json:"deviceName,omitempty"`)；
3. 在 `usage_stats.go` 与 `usage_stats_lists.go` 中：
   - `Kind == "device"` 过滤 `t.device_id = ? AND t.user_id IS NULL`，日活动过滤 `tda.device_id = ? AND tda.user_id = ''`，任务区块返回空统计；
   - `Kind == "team"` 的会话查询与列表改为 `LEFT JOIN users u ON u.id = t.user_id LEFT JOIN devices d ON d.id = t.device_id`，确保管理员能看到未绑定设备贡献的会话与趋势。

- [ ] **Step 6: 运行全部 `internal/db` 测试**

Run: `go test ./internal/db -v`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/db/queries.go internal/db/folders.go internal/db/device_online.go internal/db/usage_stats.go internal/db/usage_stats_lists.go internal/db/device_queries_test.go internal/db/device_online_test.go
git commit -m "feat(db): 支持设备态只读查询与管理员未绑定设备及统计聚合"
```

---

### Task 4: 服务端双态认证中间件、`_by_id` 零搬迁存储与设备生命周期 API

**Files:**
- Modify: `internal/api/middleware.go`
- Create: `internal/api/transcript_store.go`
- Create: `internal/api/device_lifecycle_handlers.go`
- Modify: `internal/api/server.go`
- Test: `internal/api/device_lifecycle_test.go`

- [ ] **Step 1: 编写失败 API 测试**

创建 `internal/api/device_lifecycle_test.go` 覆盖：
1. `POST /api/device/enroll`：免登录成功拿 `device` + `deviceToken`；同 `deviceKey` 带 `Authorization: Bearer <deviceToken>` 刷新成功；同 `deviceKey` 不带 token 返回 `409 device_already_enrolled`；
2. `GET /api/device/ping`：设备态返回 `{"ok":true,"mode":"device","bound":false}`；用户态返回 `{"ok":true,"mode":"user","bound":true}`；无凭据返回 `401 unauthorized`；
3. `POST /api/device/bind`：未登录返回 `401`；带设备态返回 `401 user_login_required`；带用户态 + `deviceToken` 成功绑定，再调 `ping` 变为 `bound: true`；
4. `POST /api/device/unbind`：用户态/设备态均可解绑，非所有者用户解绑他人设备返回 `403 forbidden`；
5. 设备态访问纯用户态接口（如 `GET /api/projects`、`GET /api/me`、`GET /api/admin/devices`）返回 `401 {"error":"user_login_required"}`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/api -run TestDeviceLifecycleAPI -v`
Expected: FAIL

- [ ] **Step 3: 升级 `internal/api/middleware.go`**

- 新增 `deviceKey ctxKey = 3` 与 `DeviceFrom(r *http.Request) *db.Device`（无则返回 `nil`），同时让 `UserFrom(r)` 在无用户时安全返回 `nil`（`u, _ := r.Context().Value(userKey).(*db.User); return u`）。
- 改造 `requireAuth`：先验用户会话；未命中时若 Bearer 命中 `DeviceByTokenHash`，返回 `401 {"error":"user_login_required"}`；否则返回 `401 {"error":"unauthorized"}`。
- 新增 `requireAuthOrDevice`：先验用户会话（Bearer 或 Cookie）；未命中再验 Bearer 设备令牌；命中任一放行，否则 `401 {"error":"unauthorized"}`。
- 改造 `requireBearer`：放在 `requireAuthOrDevice` 之后，只认 `Authorization: Bearer`；若为设备态直接放行（已注入 `device`），若为用户态继续注入 `sessionHashKey`。

- [ ] **Step 4: 创建 `internal/api/transcript_store.go`**

```go
package api

import (
	"errors"
	"os"
	"path/filepath"
)

func (s *Server) transcriptByIDPath(rowID string) string {
	return filepath.Join(s.BlobDir, "transcripts", "_by_id", rowID+".json")
}

func (s *Server) transcriptLegacyPath(userID, rowID string) string {
	return filepath.Join(s.BlobDir, "transcripts", userID, rowID+".json")
}

// storeTranscriptJSON 统一落盘到 BlobDir/transcripts/_by_id/<rowID>.json，彻底解耦用户归属变更。
func (s *Server) storeTranscriptJSON(rowID, raw string) error {
	dir := filepath.Join(s.BlobDir, "transcripts", "_by_id")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.transcriptByIDPath(rowID), []byte(raw), 0o644)
}

// openTranscriptJSON 优先打开 _by_id/<rowID>.json，不存在且有 userID 时回退历史路径。
func (s *Server) openTranscriptJSON(rowID, userID string) (*os.File, error) {
	f, err := os.Open(s.transcriptByIDPath(rowID))
	if err == nil || !errors.Is(err, os.ErrNotExist) || userID == "" {
		return f, err
	}
	return os.Open(s.transcriptLegacyPath(userID, rowID))
}

// replaceTranscriptJSON 将 fromID 的正文原子复制替换到 toID（用于 BindDevice 冲突合并）。
func (s *Server) replaceTranscriptJSON(fromID, toID string) error {
	data, err := os.ReadFile(s.transcriptByIDPath(fromID))
	if err != nil {
		return err
	}
	dir := filepath.Join(s.BlobDir, "transcripts", "_by_id")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, toID+".json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.transcriptByIDPath(toID))
}

func (s *Server) removeTranscriptJSON(rowID, userID string) {
	_ = os.Remove(s.transcriptByIDPath(rowID))
	if userID != "" {
		_ = os.Remove(s.transcriptLegacyPath(userID, rowID))
	}
}
```

- [ ] **Step 5: 实现 `internal/api/device_lifecycle_handlers.go` 并更新 `internal/api/server.go`**

- 实现 `handleDeviceEnroll`（生成 32 字节随机 hex `deviceToken`，`auth.TokenHash` 计算哈希，调 `s.DB.EnrollDevice`）、`handleDevicePing`、`handleDeviceBind`（调 `s.DB.BindDevice`，先完成 `replaceTranscriptJSON` 再清理 `RemovedIDs`）、`handleDeviceUnbind`。
- 在 `internal/api/server.go` 注册：
  - 免登录：`POST /api/device/enroll`
  - `requireAuth` 组内：`POST /api/device/bind`
  - 新增 `requireAuthOrDevice` 组：挂载 `GET /api/device/ping`、`POST /api/device/unbind`（并在 Task 5 把采集、设备端点、只读会话/统计接口移入此组）。

- [ ] **Step 6: 运行测试确认通过**

Run: `go test ./internal/api -run TestDeviceLifecycleAPI -v`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/api/middleware.go internal/api/transcript_store.go internal/api/device_lifecycle_handlers.go internal/api/server.go internal/api/device_lifecycle_test.go
git commit -m "feat(api): 实现双态认证、_by_id 存储与设备 enroll/ping/bind/unbind 接口"
```

---

### Task 5: 服务端采集、心跳与只读接口全面适配设备态

**Files:**
- Modify: `internal/api/server.go`
- Modify: `internal/api/ingest.go`
- Modify: `internal/api/commit_track.go`
- Modify: `internal/api/blob_handlers.go`
- Modify: `internal/api/share_handlers.go`
- Modify: `internal/api/share_install_handlers.go`
- Modify: `internal/api/read_handlers.go`
- Modify: `internal/api/stats_handlers.go`
- Modify: `internal/api/usage_stats_handlers.go`
- Modify: `internal/api/admin_handlers.go`（删除会话时改用 `removeTranscriptJSON`）
- Modify: `internal/api/prune_handlers.go` / `repair.go` / `usage_repair.go`（读取正文改用 `openTranscriptJSON`）
- Test: `internal/api/device_capture_test.go`

- [ ] **Step 1: 编写端到端设备采集与隔离失败测试**

创建 `internal/api/device_capture_test.go` 覆盖：
1. **免登录全链路**：设备 A `enroll` → `POST /api/ingest`（含图片 blob）→ `POST /api/commit-track` → `GET /api/transcripts`、`GET /api/transcripts/folders`、`GET /api/repos`、`GET /api/transcripts/{id}`、`GET /api/blobs/{sha}`、`GET /api/stats/overview`、`GET /api/stats/usage?scope=me`、`POST /api/device/register`、`GET /api/device/jobs` 全部 200 且数据一致；
2. **多设备严格隔离**：设备 B `enroll` 后看不到设备 A 的未归属会话与 blob；
3. **绑定 → 采集 → 解绑 → 换绑完整隔离闭环**：
   - 设备 A 未绑定上传 T1；
   - 用户 Alice 登录并 `bind` 设备 A → T1 归属 Alice，Alice 查 `/api/transcripts` 看到 T1；
   - 设备 A 在绑定态上传 T2（携带 `deviceToken`）→ T2 自动写入 `user_id = Alice.ID, device_id = A.ID`；
   - Alice `unbind` 设备 A → 设备 A 以 `deviceToken` 查 `/api/transcripts` 与 `/api/transcripts/{T1,T2}` **均为空/404**（绝不泄露 Alice 的会话）；
   - 设备 A 未绑定态上传 T3 → 仅看到 T3；
   - 用户 Bob 登录并 `bind` 设备 A → Bob 只认领 T3，看不到 T1/T2；Alice 仍完整拥有 T1/T2；
4. **管理员视角**：Admin 调 `GET /api/admin/devices`、`GET /api/transcripts`、`GET /api/stats/usage?scope=team` 可见未绑定设备及未绑定会话。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/api -run TestDeviceCapture -v`
Expected: FAIL

- [ ] **Step 3: 改造 `internal/api/ingest.go`、`commit_track.go`、`blob_handlers.go`**

1. 在 `handleIngest` 中解析写入归属：
   - 若 `dev := DeviceFrom(r); dev != nil`：
     - `deviceID = &dev.ID`
     - 若 `dev.UserID != ""` → `ownerUserID = &dev.UserID`；否则 `ownerUserID = nil`
   - 否则（用户态）：`u := UserFrom(r)`，`ownerUserID = &u.ID`
2. 查重与写入分两支：
   - `ownerUserID != nil`：查 `WHERE user_id=? AND transcript_id=?`，`ON CONFLICT(user_id, transcript_id) WHERE user_id IS NOT NULL DO UPDATE ... device_id = COALESCE(excluded.device_id, transcripts.device_id)`；
   - `ownerUserID == nil`：查 `WHERE device_id=? AND user_id IS NULL AND transcript_id=?`，`ON CONFLICT(device_id, transcript_id) WHERE user_id IS NULL AND device_id IS NOT NULL DO UPDATE ...`；
3. 正文存储统一调用 `s.storeTranscriptJSON(id, raw)`；
4. `checkBlobRefs`、`handleBlobExists`、`handleBlobServe`、`handleCommitTrack` 均支持设备态谓词 `t.device_id = ? AND t.user_id IS NULL`。

- [ ] **Step 4: 改造 `share_handlers.go` 与 `share_install_handlers.go` 设备端端点**

提取统一辅助方法 `s.resolveBearerDevice(r *http.Request) (*db.Device, error)`：
- 若 `dev := DeviceFrom(r); dev != nil` 直接返回 `dev`；
- 否则回退 `s.DB.DeviceBySession(SessionHashFrom(r))`。
- `handleDeviceRegister`：设备态调 `s.DB.UpdateDeviceMetadataByID(dev.ID, ...)`；用户态走旧 `UpsertDevice`。
- `handleDeviceJobs`：通过 `resolveBearerDevice` 拿 `dev`；`dev.UserID == ""`（未绑定）时刷新心跳后直接返回 `{"jobs":[]}`（或等待长轮询超时返回空，保持在线监控绿灯）；已绑定按既有逻辑取该设备待执行指令。
- `handleDeviceCatalog` / `handleDeviceInstalls`：通过 `resolveBearerDevice` 拿 `dev`；`handleDeviceInstalls` 在 `dev.UserID == ""` 时直接 `writeJSON(w, 200, map[string]any{"ok": true})` 静默放行不报错。

- [ ] **Step 5: 改造只读接口与 `server.go` 路由分组**

- 将 `GET /api/repos`、`GET /api/transcripts`、`GET /api/transcripts/folders`、`GET /api/transcripts/{id}`、`GET /api/stats/overview`、`GET /api/stats/usage*`、`GET/HEAD /api/blobs/{sha}`、`POST /api/blobs/exists`、`POST /api/ingest`、`POST /api/commit-track` 以及设备 Bearer 组（`/api/device/register`、`/api/device/jobs*`、`/api/device/catalog`、`/api/device/installs`、`/api/shares/drafts/{id}`、`/api/shares/{kind}/{id}/versions/{v}/archive`）移入 `requireAuthOrDevice` 路由组；
- `handleListRepos` / `handleListTranscripts` / `handleListFolders` / `handleGetTranscript` / `handleStatsOverview` / `usageParams`：当 `DeviceFrom(r) != nil` 时走 Task 3 新增的设备态方法，读正文统一使用 `s.openTranscriptJSON(row.ID, row.UserID)`；
- `prune_handlers.go`、`repair.go`、`usage_repair.go`、`admin_handlers.go` 中的直接 `filepath.Join(s.BlobDir, "transcripts", ...)` 全部收口到 `openTranscriptJSON` / `removeTranscriptJSON`。

- [ ] **Step 6: 运行全部 `internal/api` 测试**

Run: `go test ./internal/api -v`
Expected: PASS（含全部既有测试与新建 `device_capture_test.go`）

- [ ] **Step 7: Commit**

```bash
git add internal/api/
git commit -m "feat(api): 采集、心跳、blob与只读业务接口全面支持设备态并实现严格隔离"
```

---

### Task 6: 客户端持久设备身份凭据与设备 API 封装（`internal/client`）

**Files:**
- Create: `internal/client/device_auth.go`
- Test: `internal/client/device_auth_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `internal/client/device_auth_test.go` 覆盖：
1. `LoadOrCreateDeviceKey()`：首次生成 64 位 hex 并落盘 `<configDir>/device.json`，再次读取返回相同值；
2. `DeviceKeyringStore` / `MemoryStore` 独立读写 `device_token`；
3. `ClearUserTokenWith`：仅删除用户 token，保留 `server.json` 中的 `host` 与设备 token；
4. `ResolveTargetHost()`：按 `server.json` → `LUMEN_UI_DEFAULT_HOST` → `DefaultServerURL()` 顺序解析；
5. `EnsureDeviceEnrolledWith`（配合 `httptest.Server`）：
   - 首次调用发送 `POST /api/device/enroll` 并落盘 `deviceId` + `deviceToken`；
   - 二次调用直接命中本地缓存不发请求；
   - 本地 keyring 丢失导致服务端回 `409 device_already_enrolled` 时，自动重生成 `deviceKey` 并重试成功；
   - 若本地同时存在旧用户 `session_token`，自动顺手调 `POST /api/device/bind` 完成静默升级。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/client -run TestDeviceAuth -v`
Expected: FAIL

- [ ] **Step 3: 实现 `internal/client/device_auth.go`**

```go
package client

const deviceKeyringService = "lumen-device"

// DeviceKeyringStore 独立于用户 token 的 OS keyring 存储（service="lumen-device"）。
type DeviceKeyringStore struct{}

type DeviceState struct {
	DeviceKey string                        `json:"deviceKey"`
	Hosts     map[string]DeviceHostBinding  `json:"hosts,omitempty"`
}

type DeviceHostBinding struct {
	DeviceID string `json:"deviceId"`
}

// ResolveTargetHost 按优先级返回本机目标服务器地址：
// 1. server.json 中已保存的 Host；
// 2. LUMEN_UI_DEFAULT_HOST 环境变量；
// 3. DefaultServerURL()（LUMEN_DEFAULT_HOST / 配置目录 defaults.json / exe 同级 defaults.json）。
func ResolveTargetHost() string

// LoadOrCreateDeviceKey 读取或原子生成本机持久 32 字节 hex deviceKey（写入 <configDir>/device.json）。
func LoadOrCreateDeviceKey() (string, error)

// LoadDeviceAuthWith / LoadDeviceAuth 读取指定 host 的持久设备令牌与 deviceID；缺失返回 ErrNoToken。
func LoadDeviceAuthWith(store SecretStore, host string) (deviceID, token string, err error)
func LoadDeviceAuth(host string) (deviceID, token string, err error)

// SaveDeviceAuthWith / SaveDeviceAuth 持久化 deviceID（device.json）与 deviceToken（lumen-device keyring）。
func SaveDeviceAuthWith(store SecretStore, host, deviceID, token string) error
func SaveDeviceAuth(host, deviceID, token string) error

// ClearUserTokenWith / ClearUserToken 仅清除用户登录 token，保留 server.json.Host 与设备凭据。
func ClearUserTokenWith(store SecretStore, host string) error
func ClearUserToken(host string) error

// DeviceEnroll / DeviceBind / DeviceUnbind / DevicePing 对应服务端 4 个新端点。
func DeviceEnroll(ctx context.Context, host, deviceKey, existingToken string, info share.DeviceInfo) (deviceID, deviceToken string, err error)
func DeviceBind(ctx context.Context, host, userToken, deviceToken string) (claimed int, err error)
func DeviceUnbind(ctx context.Context, host, authToken, deviceToken string) error
func DevicePing(ctx context.Context, host, token string) (mode string, bound bool, err error)

// EnsureDeviceEnrolledWith 确保本机在 host 上已拿到有效 device_token；含 409 自愈与老用户静默绑定升级。
func EnsureDeviceEnrolledWith(ctx context.Context, userStore, devStore SecretStore, host string, info share.DeviceInfo) (deviceID, deviceToken string, err error)
func EnsureDeviceEnrolled(ctx context.Context, host string, info share.DeviceInfo) (deviceID, deviceToken string, err error)
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/client -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/client/device_auth.go internal/client/device_auth_test.go
git commit -m "feat(client): 新增持久设备身份、独立 keyring 存储与 enroll/bind/unbind 客户端"
```

---

### Task 7: 启动即采集与 `watcher` 零重启生命周期

**Files:**
- Modify: `internal/watcher/watch.go`
- Modify: `internal/watcher/upload.go`
- Modify: `internal/library/library.go`
- Modify: `cmd/lumen/watcher_boot.go`
- Modify: `cmd/lumen/cmd_watch.go`
- Test: `internal/watcher/device_boot_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `internal/watcher/device_boot_test.go`：
- 模拟 `watcher.Config{ServerURL: srv.URL, Token: "", EnsureToken: fn}`：
  1. 启动初期服务端返回 503（模拟断网/未就绪），watcher 不退出、进入 `serverGate` 退避；
  2. 服务端恢复正常后，`EnsureToken` 成功拿到 `device_token`，随后 `probeServer` 调 `/api/device/ping` 成功，立即完成本轮会话上传；
  3. 测试 `probeServer` 对旧服务端（`/api/device/ping` 返回 404）自动回退到 `/api/me`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/watcher -run TestWatcherEnsureTokenAndPing -v`
Expected: FAIL

- [ ] **Step 3: 改造 `internal/watcher/watch.go` 与 `internal/watcher/upload.go`**

1. `watcher.Config` 新增可选回调 `EnsureToken func(ctx context.Context) (string, error)`；
2. `Run` 放行 `cfg.Token == "" && cfg.EnsureToken != nil`：在启动探测与每轮 `captureTurn` 开头，若 `cfg.Token == ""` 则调用 `cfg.EnsureToken(ctx)`，失败走 `serverGate` 退避重试，成功后写入当前运行 token 并继续采集；
3. `probeServer(ctx, serverURL, token)` 优先 `GET /api/device/ping`，收到 404 时回退 `GET /api/me`（兼容旧服务端）。

- [ ] **Step 4: 改造 `internal/library/library.go`**

`library.Config` 新增可选 `TokenFunc func() string`（`Tick` 中每轮取 `s.activeToken()`，若为空则本轮静默跳过等 watcher 完成 enroll 后自动开始心跳与指令轮询）。

- [ ] **Step 5: 改造 `cmd/lumen/watcher_boot.go` 与 `cmd/lumen/cmd_watch.go`**

1. `ensureWatcher()`：
   - 若 `watcher.Running()` 返回 `false, nil`；
   - 不再强求 `client.LoadAuth()`，改为判断 `host := client.ResolveTargetHost()`（若为空再检查 `client.LoadAuth()`）；只要 `host != ""`，立即派生 `watch --quiet --detach-child`；
2. `cmdWatch`：
   - 解析 `host`：优先 `client.ResolveTargetHost()`（兜底 `client.LoadAuth()`）；若仍为空则返回友好提示；
   - 构建本机 `share.DeviceInfo`（复用现有主机名/平台/版本/检测到的 agents）；
   - 优先读取 `client.LoadDeviceAuth(host)` 拿 `deviceToken`；若暂未 enroll 且存在 `LUMEN_TOKEN` 用 `LUMEN_TOKEN`，否则注入 `cfg.EnsureToken` 在 watcher 内异步完成 `EnsureDeviceEnrolled` 并把最新 token 同步共享给 `library.Config.TokenFunc` 与 `hookcap.Drainer.Auth`（并发安全原子值/互斥锁）。

- [ ] **Step 6: 运行测试确认通过**

Run: `go test ./internal/watcher ./internal/library ./cmd/lumen -v`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/watcher/watch.go internal/watcher/upload.go internal/watcher/device_boot_test.go internal/library/library.go cmd/lumen/watcher_boot.go cmd/lumen/cmd_watch.go
git commit -m "feat(watcher,cli): 启动即按设备令牌采集并支持断网退避自动注册"
```

---

### Task 8: 桌面壳双态代理与登录绑定/退出解绑端点（`internal/uiconsole`、`cmd_ui.go`）

**Files:**
- Modify: `internal/uiconsole/console.go`
- Modify: `internal/uiconsole/proxy.go`
- Modify: `internal/uiconsole/shell.go`
- Modify: `cmd/lumen/cmd_ui.go`
- Test: `internal/uiconsole/device_shell_test.go`

- [ ] **Step 1: 编写失败测试**

创建 `internal/uiconsole/device_shell_test.go` 覆盖：
1. **未登录双态代理**：无用户凭据但有 `deviceToken` 时，访问 `GET /api/transcripts` 代理到服务端并带 `Authorization: Bearer <deviceToken>`；访问 `GET /api/projects` 透传服务端 `401 user_login_required`；无 `host` 时返回 `400 server_not_configured`；
2. **`POST /api/shell/login` 同服绑定不重启 watcher**：登录后依次调用 `Login` → `EnsureEnrolled` → `BindDevice` → `SaveAuth`，`StopWatcher` **不被调用**，`StartWatcher` 确保在跑，返回 `claimedTranscripts`；
3. **`POST /api/shell/login` 切换不同服务器地址**：触发 `StopWatcher` + `StartWatcher` 切到新服务器；
4. **`POST /api/shell/logout` 解绑不中断采集**：调用 `UnbindDevice` + `Logout` + `ClearUserToken`，**绝不调用 `StopWatcher` 和 `ClearLocalState`**，登出后立刻再调 `GET /api/transcripts` 自动无缝切回 `deviceToken` 代理；
5. **`POST /api/shell/server`**：保存服务器地址、尝试 enroll 并拉起 watcher；
6. **`GET /api/shell`**：正确返回 `deviceReady`、`deviceId`、`loggedIn`、`watchRunning`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/uiconsole -run TestDeviceShell -v`
Expected: FAIL

- [ ] **Step 3: 扩展 `uiconsole.Opts` 与双态代理（`console.go`、`proxy.go`）**

1. `Opts` 新增可选注入字段（兼容现有测试零值）：
   - `ResolveHost func() string`
   - `LoadDeviceAuth func(host string) (deviceID, deviceToken string, err error)`
   - `EnsureEnrolled func(ctx context.Context, host string) (deviceID, deviceToken string, err error)`
   - `BindDevice func(ctx context.Context, host, userToken, deviceToken string) (int, error)`
   - `UnbindDevice func(ctx context.Context, host, userToken, deviceToken string) error`
   - `ClearUserToken func(host string) error`
   - `SaveServerHost func(host string) error`
2. 新增内部统一取代理凭据函数 `c.resolveProxyAuth(ctx context.Context) (host, token string, mode string, errCode string)`：
   - 若 `LoadAuth()` 成功 → 返回 `(host, userToken, "user", "")`；
   - 否则取 `host := c.currentHost()`；若 `host == ""` → 返回 `server_not_configured`；
   - 尝试 `LoadDeviceAuth(host)`；若无且注入了 `EnsureEnrolled`，用 3s 超时尝试一次快速注册；
   - 若拿到 `deviceToken` → 返回 `(host, deviceToken, "device", "")`；
   - 否则返回 `server_unreachable`。
3. 在 `handleAPI` 中使用 `resolveProxyAuth`，通过请求 `context` 传给 `newServerProxy`（避免一次请求重复读取/重复 enroll）。
4. 新增 `shellServerPath = "/api/shell/server"` 并加入 `LocalAPIPaths()`。

- [ ] **Step 4: 改造 `internal/uiconsole/shell.go` 与 `cmd/lumen/cmd_ui.go`**

1. `handleShellInfo`：返回 `host`、`defaultHost`、`loggedIn`、`deviceReady`、`deviceId`、`watchRunning`。
2. `handleShellServer`：校验 `ValidateHost` → `SaveServerHost(host)` → 尝试快速 `EnsureEnrolled` → 若换服且 watcher 在跑则重启 watcher，否则 `StartWatcher()` → 返回 `{ok, host, deviceReady, deviceId}`。
3. `handleShellLogin`：密码登录 → `EnsureEnrolled` → `BindDevice`（404 降级兼容旧服务端）→ `SaveAuth` → 同服仅 `StartWatcher()`，切服才 `StopWatcher()` + `StartWatcher()` → 返回 `{ok, host, user, claimedTranscripts}`。
4. `handleShellLogout`：若注入了 `ClearUserToken`（新设备优先模式），则 **不调用 `StopWatcher`、不调用 `ClearLocalState`**，直接 `UnbindDevice`（尽力）→ `Logout`（尽力）→ `ClearUserToken(host)`；未注入时保留旧测试兼容分支。
5. `handleStatus`：新增返回 `device: { ready, id, bound, host }` 字段供 `/local` 页面展示。
6. `cmd/lumen/cmd_ui.go`：将上述 `client.*` 实现全部注入 `uiconsole.Opts`。

- [ ] **Step 5: 运行 `internal/uiconsole` 与路由守护测试**

Run: `go test ./internal/uiconsole ./internal/api -run "Test|TestShell" -v`
Expected: PASS（含 `shell_routes_test.go` 校验通过）

- [ ] **Step 6: Commit**

```bash
git add internal/uiconsole/console.go internal/uiconsole/proxy.go internal/uiconsole/shell.go internal/uiconsole/device_shell_test.go cmd/lumen/cmd_ui.go
git commit -m "feat(uiconsole,cli): 实现桌面壳双态代理、登录后绑定与退出不断采"
```

---

### Task 9: 前端直入客户端、右上角登录弹窗与未登录各页面体验（`web/src`）

**Files:**
- Modify: `web/src/api.ts`
- Modify: `web/src/shell.ts`
- Modify: `web/src/types.ts`
- Create: `web/src/components/LoginModal.tsx`
- Create: `web/src/components/LoginPrompt.tsx`
- Modify: `web/src/main.tsx`
- Modify: `web/src/components/TopNav.tsx`
- Modify: `web/src/pages/List.tsx`
- Modify: `web/src/pages/Detail.tsx`
- Modify: `web/src/pages/Stats.tsx`
- Modify: `web/src/pages/Local.tsx`
- Modify: `web/src/pages/Projects.tsx` / `Project.tsx` / `Task.tsx` / `Shares.tsx` / `Experts.tsx` / `Admin.tsx`
- Test: `web/test/device-auth.test.ts`

- [ ] **Step 1: 编写前端认证判定与辅助逻辑失败测试**

创建 `web/test/device-auth.test.ts` 测试：
- `isLoginRequiredError` 准确识别 `401 user_login_required / unauthorized / not_logged_in`，不误判 `404` / `500` / `403`；
- `isServerNotConfiguredError` 准确识别 `400 server_not_configured`；
- `transcriptAuthorLabel`：有 `username` 显示用户名；无 `username` 有 `deviceName` 显示 `未绑定 · <deviceName>`；都无显示 `未绑定设备`。

- [ ] **Step 2: 运行前端测试确认失败**

Run: `cd web; bun test test/device-auth.test.ts`
Expected: FAIL

- [ ] **Step 3: 改造 `web/src/api.ts`、`web/src/shell.ts` 与 `web/src/types.ts`**

1. `web/src/api.ts`：
   - 仅在 `!inShell && resp.status === 401 && !EXEMPT_401.test(window.location.pathname)` 时执行 `window.location.assign('/login?next=...')`；
   - 导出 `isLoginRequiredError(err: unknown): boolean` 与 `isServerNotConfiguredError(err: unknown): boolean`；
   - 导出 `fetchMeOptional(): Promise<MeResponse | null>`：调用 `/api/me`，在 `inShell` 下遇到 401 返回 `null`（避免 React Query 当作错误状态）；
   - `fetchMe()` 保留原签名，内部若在壳内仍按页面需要选用 `fetchMeOptional()`。
2. `web/src/shell.ts`：新增 `SHELL_SERVER_PATH = "/api/shell/server"` 与 `ShellInfo` 类型（`host, defaultHost, loggedIn, deviceReady, deviceId, watchRunning`）。
3. `web/src/types.ts`：`TranscriptRow` 增加 `deviceName?: string`；`UsageSession` 增加 `deviceName?: string`；导出 `transcriptAuthorLabel` 纯函数（放在 `web/src/lib/format.ts`）。

- [ ] **Step 4: 新建 `web/src/components/LoginModal.tsx` 与 `web/src/components/LoginPrompt.tsx`**

1. `LoginModal.tsx`：
   - 导出 `LoginModalProvider` 与 `useLoginModal()`（返回 `{ openLoginModal, toastMessage }`）；
   - 弹窗内包含：
     - 标题「登录 lumen」与说明「登录后将绑定当前设备并同步未绑定期间采集的会话」；
     - 用户名、密码输入；
     - 服务器地址栏（已有有效地址时默认折叠成小字 +「修改」切换按钮，地址为空时自动展开）；
     - 提交走 `POST /api/shell/login`，成功后 `rememberServer`、`queryClient.clear()`、若 `claimedTranscripts > 0` 展示 4 秒轻量 toast，关闭弹窗原地停留在当前页；
     - 支持 ESC 键和点击遮罩关闭。
2. `LoginPrompt.tsx`：
   - 统一的居中卡片组件，显示图标/标题/说明文字与「立即登录」主按钮（在壳内调 `openLoginModal()`，在网页版跳 `/login`）。

- [ ] **Step 5: 改造 `web/src/main.tsx` 与 `web/src/components/TopNav.tsx`**

1. `web/src/main.tsx`：在 `<BrowserRouter>` 内包裹 `<LoginModalProvider>`。
2. `web/src/components/TopNav.tsx`：
   - 使用 `fetchMeOptional`（壳内）或 `fetchMe`（网页）查询 `["me"]`；
   - **右上角已登录**：显示当前用户名（轻量灰底胶囊）+「退出」`ConfirmButton`（桌面壳内 confirm/title 文案说明「退出账号并解绑本机设备，后台采集继续按设备运行」）。退出成功后在壳内不再 `window.location.replace("/login")`，而是 `queryClient.clear()` 后 `void queryClient.invalidateQueries()` 原地切回本设备视图！
   - **右上角未登录（`inShell`）**：显示主样式「登录」按钮（`bg-zinc-100 text-zinc-900 font-medium`），点击调用 `openLoginModal()`；同时展示 `LoginModalProvider` 下发的轻量绑定成功 toast。

- [ ] **Step 6: 适配各业务页面免登录体验与引导**

- `List.tsx` & `Detail.tsx`：
  - 使用 `fetchMeOptional`（未登录时 `meName = ""`），自动隐藏需要登录的「分享」「关联任务」按钮；
  - 作者列使用 `transcriptAuthorLabel(row.username, row.deviceName)`，搜索同时匹配 `row.deviceName`；
  - 若查询返回 `isServerNotConfiguredError`，显示轻量提示卡片引导去「本机」或点「登录」配置服务器地址。
- `Stats.tsx`：
  - 未登录（`inShell && !me`）时默认并锁定 `scope="me"`，直接展示本设备统计图表与下钻列表；「全站」「项目」切换按钮置灰或点击弹登录引导。
- `Local.tsx`：
  - 状态总览卡片增加「设备身份与绑定」与「服务器地址」一行，允许未登录用户直接保存/修改服务器地址（`POST /api/shell/server`），保存后刷新状态立即开始采集；同时提供一个快捷「登录绑定账号」按钮直开 `LoginModal`。
- `Projects.tsx`、`Project.tsx`、`Task.tsx`、`Shares.tsx`、`Experts.tsx`、`Admin.tsx`：
  - 当核心查询报错 `isLoginRequiredError(err)` 时，直接渲染 `<TopNav />` + `<LoginPrompt ... />`，不显示杂乱报错。

- [ ] **Step 7: 运行前端测试与类型检查**

Run: `cd web; bun test test; npm run build`
Expected: 全部测试 PASS，TypeScript 编译与 Vite 打包零错误。

- [ ] **Step 8: Commit**

```bash
git add web/src/ web/test/device-auth.test.ts
git commit -m "feat(web): 支持免登录直入客户端、右上角登录弹窗绑定与未登录友好引导"
```

---

### Task 10: 管理员未绑定设备视图适配与全链路回归验收

**Files:**
- Modify: `web/src/types.ts`
- Modify: `web/src/lib/devices.ts`
- Modify: `web/src/components/AdminDevicesTab.tsx`
- Modify: `web/test/devices.test.ts`

- [ ] **Step 1: 编写/更新失败测试**

更新 `web/test/devices.test.ts`：
- 测试 `filterAdminDevices` 支持新筛选维 `bindFilter: "all" | "bound" | "unbound"`；
- 测试 `groupDevicesByMember` 在存在 `user === null` 的未绑定设备时不崩溃且正确归类或跳过；
- 测试 `memberDisplayName(null)` 安全返回 `"未绑定"`。

- [ ] **Step 2: 运行测试确认失败**

Run: `cd web; bun test test/devices.test.ts`
Expected: FAIL

- [ ] **Step 3: 适配 `web/src/types.ts`、`web/src/lib/devices.ts`、`web/src/components/AdminDevicesTab.tsx`**

1. `AdminDeviceRow.user` 改为 `UserRef | null`，新增 `bound: boolean`；`AdminDeviceSummary` 新增 `unboundDevices: number`。
2. `web/src/lib/devices.ts`：`filterAdminDevices` 增加可选 `bindFilter: DeviceBindFilter = "all"` 参数；`memberDisplayName` 接受 `UserRef | null` 返回 `"未绑定"`；`groupDevicesByMember` 安全处理 `user === null`。
3. `AdminDevicesTab.tsx`：
   - 顶部汇总卡片在总设备下方补充「未绑定 X 台」副文案；
   - 筛选栏新增绑定态分段按钮（「全部 / 已绑定 / 未绑定」）；
   - 设备列表成员列：当 `d.user == null` 时渲染灰色标签 `未绑定`。

- [ ] **Step 4: 重新构建前端嵌入式静态资源并跑全仓测试**

检查 `webdist` 是否通过构建脚本同步（如 `scripts/` 或 `internal/webdist`），按项目既有方式构建前端并执行完整验证：

Run:
1. `cd web; bun test test; npm run build`
2. `go test ./...`

Expected: 所有 Go 单元测试（`internal/db`、`internal/api`、`internal/client`、`internal/watcher`、`internal/library`、`internal/uiconsole`、`cmd/lumen`）与前端测试全部 PASS，无编译或类型警告。

- [ ] **Step 5: Commit**

```bash
git add web/src/types.ts web/src/lib/devices.ts web/src/components/AdminDevicesTab.tsx web/test/devices.test.ts
git commit -m "feat(web): 管理后台客户端监控支持未绑定设备展示与筛选"
```

---

## 规格覆盖自检

- **G1 启动即按设备维度采集**：Task 1（表结构）、Task 2（enroll）、Task 4（`/api/device/enroll` & `/api/device/ping`）、Task 5（设备态 ingest/心跳）、Task 6（client device_auth）、Task 7（watcher 零登录启动与断网退避 enroll）完整覆盖。
- **G2 直接进入客户端内部**：Task 8（uiconsole 双态代理）、Task 9（取消壳内 401 跳转 + `/` `/t/:id` `/stats` `/local` 直入可用 + 团队页 `LoginPrompt`）完整覆盖。
- **G3 右上角登录与绑定**：Task 2/4（`POST /api/device/bind` 原子认领与冲突合并）、Task 8（`POST /api/shell/login` 自动 enroll+bind）、Task 9（右上角按钮 + `LoginModal`）完整覆盖。
- **G4 退出与切号不中断采集且数据隔离**：Task 2/4/5（`unbind` + 设备态严格限制 `user_id IS NULL` 隔离）、Task 8（`POST /api/shell/logout` 不停 watcher + 保留 host/deviceToken）、Task 9（退出后原地留在客户端）完整覆盖。
- **G5 管理员完整监控**：Task 3/5（`LEFT JOIN users` 与未绑定聚合）、Task 10（`AdminDevicesTab` 与全局作者显示）完整覆盖。
- **G6 老库/老客户端平滑升级**：Task 1（外键安全迁移测试）、Task 2/6（老 `session_hash` 合并与老用户静默绑定）完整覆盖。
