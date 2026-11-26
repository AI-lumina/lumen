// Package zcodetest 为测试构造与 ZCode 真实结构一致的合成会话库。
// 只应被测试导入：生产代码不依赖它。
package zcodetest

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// schema 是真实库三张表的子集：表名、列名、索引、触发器与
// ~/.zcode/cli/db/db.sqlite 一致（触发器照搬原定义，sequence 自动编号）。
var schema = []string{
	`CREATE TABLE session (
		id text primary key,
		parent_id text,
		directory text not null,
		title text not null default '',
		time_created integer not null,
		time_updated integer not null,
		time_archived integer,
		task_type text not null default 'interactive',
		time_deleted integer
	)`,
	`CREATE INDEX session_task_type_idx ON session(task_type)`,
	`CREATE TABLE message (
		id text primary key,
		session_id text not null references session(id) on delete cascade,
		time_created integer not null,
		time_updated integer not null,
		data text not null,
		sequence integer
	)`,
	`CREATE INDEX message_session_sequence_idx ON message(session_id, sequence, time_created, id)`,
	`CREATE TABLE part (
		id text primary key,
		message_id text not null references message(id) on delete cascade,
		session_id text not null,
		time_created integer not null,
		time_updated integer not null,
		data text not null,
		sequence integer
	)`,
	`CREATE INDEX part_session_idx ON part(session_id)`,
	`CREATE INDEX part_session_message_sequence_idx ON part(session_id, message_id, sequence)`,
	`CREATE TRIGGER message_sequence_autofill
	      after insert on message
	      when new.sequence is null
	      begin
	        update message
	        set sequence = (
	          select coalesce(max(sequence), -1) + 1
	          from message
	          where session_id = new.session_id
	        )
	        where id = new.id;
	      end`,
	`CREATE TRIGGER part_sequence_autofill
	      after insert on part
	      when new.sequence is null
	      begin
	        update part
	        set sequence = (
	          select coalesce(max(sequence), -1) + 1
	          from part
	          where message_id = new.message_id
	        )
	        where id = new.id;
	      end`,
}

// NewDBAt 在 base 下建出 ZCode 的目录骨架并返回 (zcodeRoot, dbPath)：
//
//	base/cli/db/db.sqlite     会话库（WAL 模式）
//	base/cli/artifacts/       图片 artifact
//
// WAL 设置持久化在 SQLite 文件头，之后 Exec、消费方的普通打开无需再带
// pragma 即继承 WAL。
//
// base 不存在会被创建。
func NewDBAt(t testing.TB, base string) (string, string) {
	t.Helper()
	dbDir := filepath.Join(base, "cli", "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "cli", "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "db.sqlite")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("create schema: %v\n%s", err, stmt)
		}
	}
	return base, dbPath
}

// NewDB 等价于 NewDBAt(t, t.TempDir())。
func NewDB(t testing.TB) (string, string) { return NewDBAt(t, t.TempDir()) }

// Exec 在库上执行一条写语句（独立开关一个连接），供造数与破坏结构用。
func Exec(t testing.TB, dbPath, stmt string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt, args...); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

// InsertSession 插入一个会话行。deleted 为 true 时把 time_deleted 置为 updated。
func InsertSession(t testing.TB, dbPath, id, taskType, dir string, created, updated int64, deleted bool) {
	t.Helper()
	var deletedAt any
	if deleted {
		deletedAt = updated
	}
	Exec(t, dbPath, `INSERT INTO session (id, directory, time_created, time_updated, task_type, time_deleted)
		VALUES (?,?,?,?,?,?)`, id, dir, created, updated, taskType, deletedAt)
}

// InsertMessage 插入一条消息行（sequence 由触发器自动编号）。data 是 message.data 的 JSON 原文。
func InsertMessage(t testing.TB, dbPath, id, sessionID string, created int64, data string) {
	t.Helper()
	Exec(t, dbPath, `INSERT INTO message (id, session_id, time_created, time_updated, data)
		VALUES (?,?,?,?,?)`, id, sessionID, created, created, data)
}

// InsertPart 插入一个 part 行（sequence 由触发器在消息内自动编号）。
func InsertPart(t testing.TB, dbPath, id, messageID, sessionID string, created int64, data string) {
	t.Helper()
	Exec(t, dbPath, `INSERT INTO part (id, message_id, session_id, time_created, time_updated, data)
		VALUES (?,?,?,?,?,?)`, id, messageID, sessionID, created, created, data)
}

// WriteArtifact 写一个图片 artifact 文件：content 为文件内容，落盘名
// <prefix>-<name>.txt，位于 artifacts/<sess>/（ZCode 的真实命名形态）。
func WriteArtifact(t testing.TB, zcodeRoot, sess, prefix, name, content string) string {
	t.Helper()
	dir := filepath.Join(zcodeRoot, "cli", "artifacts", sess)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, prefix+"-"+name+".txt")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// DataURL 生成 base64 data URL（ZCode 把图片存成这种文本）。
func DataURL(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// PNG 返回一段带合法 PNG 文件头的字节。
func PNG() []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x42}, 64)...)
}
