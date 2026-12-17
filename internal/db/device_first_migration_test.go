package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestMigration0019DeviceFirstCapture(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// 1. 插入两台 user_id=NULL、session_hash=NULL 的未绑定设备，确认 NULL UNIQUE 互不冲突
	if _, err := d.Exec(`
		INSERT INTO devices (id, user_id, session_hash, device_key, device_token_hash, name, platform, version, agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
		VALUES ('dev-1', NULL, NULL, 'key-1', 'tokhash-1', 'Dev One', 'windows', '1.0.0', '["claude"]', 1, 0, 1000, 1000)
	`); err != nil {
		t.Fatalf("insert unbound device 1 failed: %v", err)
	}
	if _, err := d.Exec(`
		INSERT INTO devices (id, user_id, session_hash, device_key, device_token_hash, name, platform, version, agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
		VALUES ('dev-2', NULL, NULL, 'key-2', 'tokhash-2', 'Dev Two', 'darwin', '1.0.0', '[]', 1, 0, 1000, 1000)
	`); err != nil {
		t.Fatalf("insert unbound device 2 failed: %v", err)
	}

	// device_key / device_token_hash 唯一约束生效
	if _, err := d.Exec(`
		INSERT INTO devices (id, user_id, session_hash, device_key, device_token_hash, name, platform, last_seen_at, created_at)
		VALUES ('dev-dup-key', NULL, NULL, 'key-1', 'tokhash-3', 'Dup Key', 'linux', 1000, 1000)
	`); err == nil {
		t.Fatalf("expected unique constraint failure for duplicate device_key")
	}
	if _, err := d.Exec(`
		INSERT INTO devices (id, user_id, session_hash, device_key, device_token_hash, name, platform, last_seen_at, created_at)
		VALUES ('dev-dup-tok', NULL, NULL, 'key-3', 'tokhash-1', 'Dup Tok', 'linux', 1000, 1000)
	`); err == nil {
		t.Fatalf("expected unique constraint failure for duplicate device_token_hash")
	}

	// 2. 插入一条未归属会话（user_id=NULL, device_id='dev-1'）
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at, active_days, agent_time)
		VALUES ('tr-unbound-1', NULL, 'dev-1', 'tid-shared', 'claude', 'sha-1', 1000, 1000, '["2026-12-17"]', '{"2026-12-17":60000}')
	`); err != nil {
		t.Fatalf("insert unbound transcript failed: %v", err)
	}

	// 3. 验证部分唯一索引 idx_transcripts_device_tid：同 (device_id, transcript_id) 且 user_id IS NULL 冲突
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-unbound-dup', NULL, 'dev-1', 'tid-shared', 'claude', 'sha-dup', 1001, 1001)
	`); err == nil {
		t.Fatalf("expected partial unique index conflict on (device_id, transcript_id) when user_id IS NULL")
	}

	// 不同设备允许同 transcript_id
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-unbound-dev2', NULL, 'dev-2', 'tid-shared', 'claude', 'sha-2', 1001, 1001)
	`); err != nil {
		t.Fatalf("insert same transcript_id for different device failed: %v", err)
	}

	// 4. 验证部分唯一索引 idx_transcripts_user_tid：已归属会话按 (user_id, transcript_id) 唯一，且不与未归属冲突
	if _, err := d.Exec(`
		INSERT INTO users (id, username, created_at) VALUES ('u-1', 'alice', 1000), ('u-2', 'bob', 1000)
	`); err != nil {
		t.Fatalf("insert users failed: %v", err)
	}
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-u1-1', 'u-1', 'dev-1', 'tid-shared', 'claude', 'sha-u1', 1002, 1002)
	`); err != nil {
		t.Fatalf("insert user-owned transcript with same transcript_id failed: %v", err)
	}
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-u1-dup', 'u-1', 'dev-2', 'tid-shared', 'claude', 'sha-u1-dup', 1003, 1003)
	`); err == nil {
		t.Fatalf("expected partial unique index conflict on (user_id, transcript_id) when user_id IS NOT NULL")
	}

	// 5. 验证 transcript_daily_activity 插入触发器写入 user_id='' 与 device_id='dev-1'
	var day, uid, devID string
	var isActive, workMs int
	if err := d.QueryRow(`
		SELECT day, user_id, device_id, is_active, work_ms
		FROM transcript_daily_activity
		WHERE transcript_id = 'tr-unbound-1'
	`).Scan(&day, &uid, &devID, &isActive, &workMs); err != nil {
		t.Fatalf("query transcript_daily_activity after insert failed: %v", err)
	}
	if day != "2026-12-17" || uid != "" || devID != "dev-1" || isActive != 1 || workMs != 60000 {
		t.Fatalf("unexpected daily activity row after insert: day=%q uid=%q devID=%q isActive=%d workMs=%d",
			day, uid, devID, isActive, workMs)
	}

	// 6. 验证 UPDATE transcripts SET user_id=? 触发器自动同步 user_id
	if _, err := d.Exec(`UPDATE transcripts SET user_id = 'u-2' WHERE id = 'tr-unbound-1'`); err != nil {
		t.Fatalf("update transcript user_id failed: %v", err)
	}
	if err := d.QueryRow(`
		SELECT day, user_id, device_id, is_active, work_ms
		FROM transcript_daily_activity
		WHERE transcript_id = 'tr-unbound-1'
	`).Scan(&day, &uid, &devID, &isActive, &workMs); err != nil {
		t.Fatalf("query transcript_daily_activity after bind update failed: %v", err)
	}
	if day != "2026-12-17" || uid != "u-2" || devID != "dev-1" || isActive != 1 || workMs != 60000 {
		t.Fatalf("unexpected daily activity row after user_id update: day=%q uid=%q devID=%q isActive=%d workMs=%d",
			day, uid, devID, isActive, workMs)
	}

	// 7. 验证 DELETE transcripts 触发器同步清理 transcript_daily_activity
	if _, err := d.Exec(`DELETE FROM transcripts WHERE id = 'tr-unbound-1'`); err != nil {
		t.Fatalf("delete transcript failed: %v", err)
	}
	var cnt int
	if err := d.QueryRow(`SELECT COUNT(*) FROM transcript_daily_activity WHERE transcript_id = 'tr-unbound-1'`).Scan(&cnt); err != nil {
		t.Fatalf("count transcript_daily_activity after delete failed: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 daily activity rows after transcript delete, got %d", cnt)
	}

	// 8. 验证全部关键索引已存在
	expectedIndexes := []string{
		"idx_devices_user",
		"idx_transcripts_user_tid",
		"idx_transcripts_device_tid",
		"idx_transcripts_repo",
		"idx_transcripts_user",
		"idx_transcripts_device",
		"idx_transcripts_created",
		"idx_transcripts_cwd",
		"idx_transcripts_updated",
		"idx_transcripts_user_cwd",
		"idx_transcripts_cwd_created",
		"idx_transcripts_user_created_id",
		"idx_tda_day_device",
	}
	for _, idx := range expectedIndexes {
		var name string
		if err := d.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("expected index %s to exist: %v", idx, err)
		}
	}

	// 9. 验证 ON DELETE SET NULL 语义：删用户不删设备，删设备不删会话
	if _, err := d.Exec(`UPDATE devices SET user_id = 'u-2' WHERE id = 'dev-1'`); err != nil {
		t.Fatalf("bind dev-1 to u-2 failed: %v", err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id = 'u-2'`); err != nil {
		t.Fatalf("delete user u-2 failed: %v", err)
	}
	var afterUserDel sql.NullString
	if err := d.QueryRow(`SELECT user_id FROM devices WHERE id = 'dev-1'`).Scan(&afterUserDel); err != nil {
		t.Fatalf("device dev-1 should survive user delete: %v", err)
	}
	if afterUserDel.Valid {
		t.Fatalf("expected devices.user_id to become NULL on user delete, got %q", afterUserDel.String)
	}

	if _, err := d.Exec(`DELETE FROM devices WHERE id = 'dev-1'`); err != nil {
		t.Fatalf("delete device dev-1 failed: %v", err)
	}
	var afterDevDel sql.NullString
	if err := d.QueryRow(`SELECT device_id FROM transcripts WHERE id = 'tr-u1-1'`).Scan(&afterDevDel); err != nil {
		t.Fatalf("transcript tr-u1-1 should survive device delete: %v", err)
	}
	if afterDevDel.Valid {
		t.Fatalf("expected transcripts.device_id to become NULL on device delete, got %q", afterDevDel.String)
	}
}

func TestMigration0019PreservesChildRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy_0018.db")

	// 手工构建只执行到 0018 的旧库
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	rawDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		var version int
		if _, err := fmt.Sscanf(e.Name(), "%d_", &version); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if version > 18 {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		tx, err := rawDB.Begin()
		if err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatalf("apply legacy migration %d: %v", version, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (?, unixepoch())`, version); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
	}

	// 插入真实的父表与子表数据
	seedSQL := []string{
		`INSERT INTO users (id, username, display_name, role, created_at) VALUES ('u-legacy', 'legacy_user', 'Legacy', 'member', 1000)`,
		`INSERT INTO repos (id, repo, last_activity, created_at) VALUES ('repo-1', 'github.com/org/app', 1000, 1000)`,
		`INSERT INTO devices (id, user_id, session_hash, name, platform, version, agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
		 VALUES ('dev-legacy', 'u-legacy', 'sess-hash-1', 'Workstation', 'windows', '0.9.0', '["claude"]', 1, 1, 2000, 1000)`,
		`INSERT INTO device_online_sessions (device_id, started_at, last_seen_at) VALUES ('dev-legacy', 1000000, 1060000)`,
		`INSERT INTO device_online_sessions (device_id, started_at, last_seen_at) VALUES ('dev-legacy', 2000000, 2120000)`,
		`INSERT INTO device_catalog (device_id, kind, item_key, name, content_sha, meta, updated_at)
		 VALUES ('dev-legacy', 'skill', '/skills/demo', 'demo', 'sha-demo', '{}', 2000)`,
		`INSERT INTO transcripts (id, repo_id, user_id, transcript_id, source, sha256, model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time)
		 VALUES ('tr-legacy', 'repo-1', 'u-legacy', 'tid-legacy-1', 'claude', 'sha-tr-1', 'claude-opus', '/work/app', 100, 0.5, 10, 4, 5, 2, 20, 5, 60, 10, 40, 0, 100, 1500, 1600, 2, '["2026-12-15","2026-12-16"]', '{"2026-12-15":120000}')`,
		`INSERT INTO commits (id, transcript_id, repo_path, sha, title, branch, committed_at, created_at)
		 VALUES ('c-1', 'tr-legacy', '/work/app', 'abc111', 'feat: one', 'main', 1550, 1550)`,
		`INSERT INTO commits (id, transcript_id, repo_path, sha, title, branch, committed_at, created_at)
		 VALUES ('c-2', 'tr-legacy', '/work/app', 'abc222', 'feat: two', 'main', 1560, 1560)`,
		`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES ('blob-sha-1', 'image/png', 1024, 1500)`,
		`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES ('blob-sha-2', 'image/jpeg', 2048, 1501)`,
		`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES ('tr-legacy', 'blob-sha-1')`,
		`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES ('tr-legacy', 'blob-sha-2')`,
	}
	for _, stmt := range seedSQL {
		if _, err := rawDB.Exec(stmt); err != nil {
			rawDB.Close()
			t.Fatalf("seed legacy db failed (%s): %v", stmt, err)
		}
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 通过 Open() 触发 0019 迁移
	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() migrating from 0018 to 0019 failed: %v", err)
	}
	defer d.Close()

	// 1. 确认迁移版本已达到 19
	var maxVersion int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&maxVersion); err != nil {
		t.Fatal(err)
	}
	if maxVersion < 19 {
		t.Fatalf("expected schema_migrations >= 19, got %d", maxVersion)
	}

	// 2. 断言所有父表与子表行数 100% 保留
	expectedCounts := map[string]int{
		"users":                     1,
		"repos":                     1,
		"devices":                   1,
		"device_online_sessions":    2,
		"device_catalog":            1,
		"transcripts":               1,
		"commits":                   2,
		"blobs":                     2,
		"transcript_blobs":          2,
		"transcript_daily_activity": 2,
	}
	for table, want := range expectedCounts {
		var got int
		if err := d.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&got); err != nil {
			t.Fatalf("count %s failed: %v", table, err)
		}
		if got != want {
			t.Fatalf("table %s row count = %d, want %d", table, got, want)
		}
	}

	// 3. 校验迁移后保留字段值正确
	var devUserID, devSessionHash sql.NullString
	var devKey, devTokenHash sql.NullString
	var autoSyncOwn int
	if err := d.QueryRow(`SELECT user_id, session_hash, device_key, device_token_hash, auto_sync_own FROM devices WHERE id = 'dev-legacy'`).
		Scan(&devUserID, &devSessionHash, &devKey, &devTokenHash, &autoSyncOwn); err != nil {
		t.Fatalf("query migrated device failed: %v", err)
	}
	if !devUserID.Valid || devUserID.String != "u-legacy" || !devSessionHash.Valid || devSessionHash.String != "sess-hash-1" ||
		devKey.Valid || devTokenHash.Valid || autoSyncOwn != 1 {
		t.Fatalf("unexpected migrated device fields: user=%v sess=%v key=%v tok=%v autoSync=%d",
			devUserID, devSessionHash, devKey, devTokenHash, autoSyncOwn)
	}

	var trUserID, trDeviceID sql.NullString
	var compaction int
	var activeDays, agentTime string
	if err := d.QueryRow(`SELECT user_id, device_id, compaction_count, active_days, agent_time FROM transcripts WHERE id = 'tr-legacy'`).
		Scan(&trUserID, &trDeviceID, &compaction, &activeDays, &agentTime); err != nil {
		t.Fatalf("query migrated transcript failed: %v", err)
	}
	if !trUserID.Valid || trUserID.String != "u-legacy" || trDeviceID.Valid || compaction != 2 ||
		activeDays != `["2026-12-15","2026-12-16"]` || agentTime != `{"2026-12-15":120000}` {
		t.Fatalf("unexpected migrated transcript fields: user=%v dev=%v comp=%d days=%s time=%s",
			trUserID, trDeviceID, compaction, activeDays, agentTime)
	}

	// 4. 验证 PRAGMA foreign_key_check 无任何违例
	fkRows, err := d.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed: %v", err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid sql.NullInt64
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		t.Fatalf("foreign key violation found after migration: table=%s rowid=%v parent=%s fkid=%v", tbl, rowid, parent, fkid)
	}

	// 5. 验证迁移后连接池中 PRAGMA foreign_keys 仍为 1
	var fkEnabled int
	if err := d.QueryRow(`PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil {
		t.Fatalf("PRAGMA foreign_keys query failed: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("expected PRAGMA foreign_keys = 1 after migration, got %d", fkEnabled)
	}
}

func TestApplyMigrationRollsBackOnForeignKeyViolation(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "fk_check.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// 故意制造违反外键约束的迁移（在 PRAGMA foreign_keys = OFF 下插入孤儿子行）
	badSQL := `INSERT INTO device_online_sessions (device_id, started_at, last_seen_at) VALUES ('non-existent-device', 1, 2);`
	err = d.applyMigration(context.Background(), 999, badSQL)
	if err == nil || !strings.Contains(err.Error(), "foreign key violation") {
		t.Fatalf("expected foreign key violation error, got %v", err)
	}

	// 验证已回滚：schema_migrations 中没有 999，device_online_sessions 中没有脏数据
	var cnt int
	if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 999`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("expected failed migration not recorded in schema_migrations, got %d", cnt)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id = 'non-existent-device'`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("expected broken row rolled back, got %d", cnt)
	}

	// 验证失败路径返回后外键约束仍然开启
	var fkEnabled int
	if err := d.QueryRow(`PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil {
		t.Fatal(err)
	}
	if fkEnabled != 1 {
		t.Fatalf("expected PRAGMA foreign_keys = 1 after rolled back migration, got %d", fkEnabled)
	}
}
