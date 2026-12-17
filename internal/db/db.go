// Package db 管理 SQLite 连接与内嵌迁移。
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"runtime"
	"sort"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type DB struct {
	*sql.DB
	jobMu      sync.Mutex
	jobWaiters map[string]chan struct{}
}

// DeviceJobCh 返回一个在 deviceID 有新待执行指令时会被关闭的广播通道。
// 调用方在查询 HasPendingJob 之前先获取通道，可避免「检查后、等待前」的竞态丢失通知。
func (d *DB) DeviceJobCh(deviceID string) <-chan struct{} {
	d.jobMu.Lock()
	defer d.jobMu.Unlock()
	if d.jobWaiters == nil {
		d.jobWaiters = make(map[string]chan struct{})
	}
	ch, ok := d.jobWaiters[deviceID]
	if !ok {
		ch = make(chan struct{})
		d.jobWaiters[deviceID] = ch
	}
	return ch
}

// NotifyDeviceJob 唤醒所有正在长轮询等待 deviceID 指令的协程。
func (d *DB) NotifyDeviceJob(deviceID string) {
	if deviceID == "" {
		return
	}
	d.jobMu.Lock()
	ch, ok := d.jobWaiters[deviceID]
	if ok {
		delete(d.jobWaiters, deviceID)
	}
	d.jobMu.Unlock()
	if ok {
		close(ch)
	}
}

func Open(path string) (*DB, error) {
	// _txlock=immediate：写事务在 BEGIN 时就拿写锁。缺省的 deferred 事务是「先读
	// 后升级」，升级撞上别人的写会立即回 SQLITE_BUSY（BUSY_SNAPSHOT 不走
	// busy_timeout）——协作写接口在网页与采集并发时会偶发 500 internal（2026-12-06
	// 桌面 GUI 冒烟撞到一次，靠 collab 500 日志定位）。immediate 让 busy_timeout
	// 正常生效，写锁在 BEGIN 排队。
	//
	// 性能 PRAGMA：
	// - synchronous(NORMAL)：WAL 模式下具备崩溃安全且免去每次 commit 的磁盘 fsync（写吞吐 5x-15x）。
	// - cache_size(-65536)：64MB 内存页缓存，替代默认的 ~2MB。
	// - temp_store(MEMORY)：GROUP BY / ORDER BY / CTE 临时 B-tree 全部走内存。
	// - wal_autocheckpoint(1000)：平稳控制 WAL 体积。
	isMemory := path == ":memory:" || strings.Contains(path, "mode=memory")
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-65536)&_pragma=temp_store(MEMORY)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if isMemory {
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	} else {
		n := runtime.NumCPU()
		if n < 4 {
			n = 4
		}
		if n > 16 {
			n = 16
		}
		sqlDB.SetMaxOpenConns(n)
		sqlDB.SetMaxIdleConns(n)
	}
	d := &DB{DB: sqlDB}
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

// applyMigration 在单条物理连接上执行单个迁移：
// 事务外关闭外键约束以支持父表重建而不触发 ON DELETE CASCADE 清空子表，
// 事务提交前执行 PRAGMA foreign_key_check 校验外键完整性，最后恢复外键约束。
func (d *DB) applyMigration(ctx context.Context, version int, body string) error {
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("migration %d disable foreign_keys: %w", version, err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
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
		return fmt.Errorf("migration %d foreign_key_check: %w", version, err)
	}
	if rows.Next() {
		var tbl, parent string
		var rowid, fkid sql.NullInt64
		_ = rows.Scan(&tbl, &rowid, &parent, &fkid)
		_ = rows.Close()
		_ = tx.Rollback()
		return fmt.Errorf("migration %d foreign key violation: table=%s rowid=%v parent=%s fkid=%v",
			version, tbl, rowid.Int64, parent, fkid.Int64)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return fmt.Errorf("migration %d foreign_key_check: %w", version, err)
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migration %d foreign_key_check close: %w", version, err)
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at)
		VALUES (?, unixepoch())`, version); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
