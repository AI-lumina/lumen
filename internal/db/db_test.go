package db

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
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
	for _, dropped := range []string{"project_todos", "project_todo_assignees"} {
		var name string
		err := d.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, dropped).Scan(&name)
		if err == nil {
			t.Fatalf("table %s should be dropped by migration 0016", dropped)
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

// 写事务并发不能立即回 SQLITE_BUSY：deferred 事务「先读后升级」在别人已提交写入
// 时会立即 BUSY（BUSY_SNAPSHOT 绕过 busy_timeout），协作写接口因此偶发 500（2026-12-06
// 桌面 GUI 冒烟抓到）。Open 用 _txlock=immediate：写锁在 BEGIN 排队，busy_timeout 生效，
// 后到的事务等前者提交后照常完成。
func TestWriteTransactionsWaitInsteadOfBusy(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}

	// 连接 A：拿写锁、写一行、 deliberately 拖住不提交。
	hold, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hold.Exec(`INSERT INTO t (v) VALUES ('first')`); err != nil {
		t.Fatal(err)
	}
	committed := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		committed <- hold.Commit()
	}()

	// 主连接：同样的「事务里先读后写」形态——immediate 下应等 A 提交后成功，
	// 而不是立即回 database is locked。
	done := make(chan error, 1)
	go func() {
		tx, err := d.Begin()
		if err != nil {
			done <- err
			return
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
			tx.Rollback()
			done <- err
			return
		}
		if _, err := tx.Exec(`INSERT INTO t (v) VALUES (?)`, fmt.Sprintf("second-%d", n)); err != nil {
			tx.Rollback()
			done <- err
			return
		}
		done <- tx.Commit()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("并发写事务应等锁而不是立即失败：%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("并发写事务 10 秒没等到锁")
	}
	if err := <-committed; err != nil {
		t.Fatalf("持有方提交失败：%v", err)
	}
}
