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
