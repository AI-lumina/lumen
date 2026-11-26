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
func writeLegacyDB(t *testing.T) string {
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
