// Package zcode 从 ZCode 的本地会话库（~/.zcode/cli/db/db.sqlite）发现会话并
// 转换为 UnifiedTranscript。库以只读方式打开——lumen 绝不写 ZCode 的数据。
// 设计文档：docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md
package zcode

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// ErrSchema 表示库结构不符合预期（通常是 ZCode 升级后表或列缺失）。
// Missing 按字典序列出缺失的列（"<表>.<列>"）与表（"table <名>"）。
type ErrSchema struct{ Missing []string }

func (e *ErrSchema) Error() string {
	return "zcode: unsupported schema, missing " + strings.Join(e.Missing, ", ")
}

// DBPath 返回 ZCode 根目录对应的会话库路径。
func DBPath(zcodeRoot string) string {
	return filepath.Join(zcodeRoot, "cli", "db", "db.sqlite")
}

// dsnFor 构造只读 DSN。路径逐段做 URL 转义以容忍空格、中文、# 等字符；
// mode=ro 让 SQLite 拒绝一切写入，query_only(1) 是第二道闸。
func dsnFor(dbPath string) string {
	vol := filepath.VolumeName(dbPath)
	parts := strings.Split(filepath.ToSlash(dbPath[len(vol):]), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "file:" + vol + strings.Join(parts, "/") + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
}

// openRO 只读打开库并验证可连。单连接：每次操作自成一个快照，也避免
// 在 ZCode 的 WAL 上多开读标记。
func openRO(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsnFor(dbPath))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", dbPath, err)
	}
	return db, nil
}

// openChecked 打开库并做结构自检。库文件不存在时返回 (nil, nil, nil)——
// 调用方据此把 zcode 来源视为空（同 codex/claude 目录缺失的语义）。
func openChecked(dbPath string) (*sql.DB, *schema, error) {
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	db, err := openRO(dbPath)
	if err != nil {
		return nil, nil, err
	}
	sch, err := loadSchema(db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return db, sch, nil
}

// schema 是结构自检的结果。必需列缺失即不可用；可选列的存在性决定 SQL 写法。
type schema struct {
	hasDirectory    bool // session.directory
	hasTaskType     bool // session.task_type
	hasTimeDeleted  bool // session.time_deleted
	hasMsgSequence  bool // message.sequence
	hasPartSequence bool // part.sequence
}

// requiredColumns 列出三张表里本包依赖的列；表本身不存在时记作 "table <名>"。
var requiredColumns = map[string][]string{
	"session": {"id", "time_updated", "time_created"},
	"message": {"id", "session_id", "time_created", "data"},
	"part":    {"message_id", "session_id", "time_created", "data"},
}

// optionalColumns 是可选列：缺失时降级而不是报错（见 discover / convert 里的分支）。
var optionalColumns = []struct {
	table, column string
	set           func(s *schema)
}{
	{"session", "directory", func(s *schema) { s.hasDirectory = true }},
	{"session", "task_type", func(s *schema) { s.hasTaskType = true }},
	{"session", "time_deleted", func(s *schema) { s.hasTimeDeleted = true }},
	{"message", "sequence", func(s *schema) { s.hasMsgSequence = true }},
	{"part", "sequence", func(s *schema) { s.hasPartSequence = true }},
}

// loadSchema 读取三张表的列集合，校验必需项并记录可选列。
func loadSchema(db *sql.DB) (*schema, error) {
	cols := make(map[string]map[string]bool, len(requiredColumns))
	for table := range requiredColumns {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for rows.Next() {
			var cid, notNull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				return nil, err
			}
			set[strings.ToLower(name)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		cols[table] = set
	}

	var missing []string
	for table, want := range requiredColumns {
		if len(cols[table]) == 0 {
			missing = append(missing, "table "+table)
			continue
		}
		for _, c := range want {
			if !cols[table][c] {
				missing = append(missing, table+"."+c)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, &ErrSchema{Missing: missing}
	}

	sch := &schema{}
	for _, oc := range optionalColumns {
		if cols[oc.table][oc.column] {
			oc.set(sch)
		}
	}
	return sch, nil
}
