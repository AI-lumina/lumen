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
	// 第二个会话用于交叉验证触发器的编号作用域：按会话/消息各自编号，
	// 而不是全局递增。
	InsertSession(t, dbPath, "s2", "interactive", `C:\other`, 3, 4, false)
	InsertMessage(t, dbPath, "m3", "s2", 3, `{"role":"user"}`)
	InsertPart(t, dbPath, "p3", "m3", "s2", 3, `{"type":"text","text":"other"}`)
	// deleted=true 的会话保留在表里，靠回读 time_deleted 验证 InsertSession 的分支。
	InsertSession(t, dbPath, "s-gone", "interactive", `C:\work`, 5, 6, true)

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM session`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("sessions = %d, %v; want 3", n, err)
	}
	// time_deleted：s-gone 应有值（deleted=true 分支真的写了列），其余应为 NULL。
	for _, c := range []struct {
		id         string
		wantDelete bool
	}{{"s-gone", true}, {"s1", false}, {"s2", false}} {
		var deletedAt sql.NullInt64
		if err := db.QueryRow(`SELECT time_deleted FROM session WHERE id = ?`, c.id).Scan(&deletedAt); err != nil {
			t.Fatalf("read time_deleted of %s: %v", c.id, err)
		}
		if deletedAt.Valid != c.wantDelete {
			t.Fatalf("time_deleted of %s valid = %v; want %v", c.id, deletedAt.Valid, c.wantDelete)
		}
	}
	// sequence 由触发器按插入顺序自动编号：消息在会话内、part 在消息内。
	// 交叉断言：s2 的消息从 0 起（不是接 s1 编到 2），m3 的 part 从 0 起
	// （不是接 m1 编到 2）。
	checks := []struct {
		table, id string
		want      int
	}{
		{"message", "m1", 0},
		{"message", "m2", 1},
		{"message", "m3", 0},
		{"part", "p1", 0},
		{"part", "p2", 1},
		{"part", "p3", 0},
	}
	for _, c := range checks {
		if got := scanSeq(t, db, c.table, c.id); got != c.want {
			t.Fatalf("sequence of %s %s = %d; want %d", c.table, c.id, got, c.want)
		}
	}
}

// scanSeq 读取一行 sequence，任何异常都直接 Fatal：行不存在、Scan 出错、
// 触发器失效导致 sequence 留 NULL——不允许退化成零值恰好凑过断言。
func scanSeq(t testing.TB, db *sql.DB, table, id string) int {
	t.Helper()
	var seq sql.NullInt64
	if err := db.QueryRow(`SELECT sequence FROM `+table+` WHERE id = ?`, id).Scan(&seq); err != nil {
		t.Fatalf("scan sequence of %s %s: %v", table, id, err)
	}
	if !seq.Valid {
		t.Fatalf("sequence of %s %s is NULL; trigger autofill broken", table, id)
	}
	return int(seq.Int64)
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
