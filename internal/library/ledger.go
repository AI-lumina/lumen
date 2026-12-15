package library

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"lumen/internal/share"
)

// 本地安装记账（主设计 §7.9）：state.db 新增 installed 表。lumen 打开自己的
// SQLite 句柄（与 watcher 的 LocalStore 同文件不同连接，WAL+busy_timeout 并发
// 安全），表结构独立 CREATE IF NOT EXISTS——互不侵入对方的迁移。
//
// 计划裁决（不存明文，§7.8 优先于 §7.6 的"记写入条目"原文）：MCP 记账不存
// lumen 写进去的明文条目，存 EntrySHA（写入条目经 MCPSpec.Canonical() 的
// sha256，"条目还是不是 lumen 写的那份"用它比对）与 EntrySlots（槽引用版条目
// JSON，值都是 {{lumen-secret:...}}，供展示与 S4 合并基准）。Skill 不填这两列。

// InstallRecord 是一条本机安装记账（installed 表的一行）。
type InstallRecord struct {
	Kind       string // skill | mcp
	ShareID    string
	Name       string
	Version    int
	ContentSHA string // 版本的 content_sha
	Agents     []string
	LinkPaths  []string // skill：各 agent skills 目录里的链接路径
	EntityDir  string   // skill：实体目录
	EntrySHA   string   // mcp：写入条目的 canonical sha（全部 agent 相同）
	EntrySlots string   // mcp：槽引用版条目 JSON
	// AgentEntries 是 mcp 的逐 agent 记账：agent → 安装时读回定义的 canonical
	// sha。部分成功时每个成功 agent 各记一份；升级/卸载用它判断「还是 lumen
	// 写的那份」，不再用单一 EntrySHA 覆盖全部。
	AgentEntries map[string]string
	State        string // share.InstallStates 之一
	Detail       string // needs_secret：缺的槽名；conflict：冲突路径
	UpdatedAt    int64
}

// Ledger 是安装记账的持久层。
type Ledger struct {
	db *sql.DB
}

// OpenLedger 打开（或创建）state.db 的记账面。
func OpenLedger(stateDBPath string) (*Ledger, error) {
	db, err := sql.Open("sqlite", stateDBPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS installed (
		kind        TEXT NOT NULL,
		share_id    TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		version     INTEGER NOT NULL,
		content_sha TEXT NOT NULL,
		agents      TEXT NOT NULL,
		link_paths  TEXT NOT NULL DEFAULT '[]',
		entity_dir  TEXT NOT NULL DEFAULT '',
		entry_sha   TEXT NOT NULL DEFAULT '',
		entry_slots TEXT NOT NULL DEFAULT '',
		agent_entries TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL,
		detail      TEXT NOT NULL DEFAULT '',
		updated_at  INTEGER NOT NULL
	)`); err != nil {
		db.Close()
		return nil, err
	}
	// 0002 时代建的库没有 agent_entries：补列（SQLite 的 ADD COLUMN 幂等性靠
	// 忽略 duplicate column 错误）。
	if _, err := db.Exec(`ALTER TABLE installed ADD COLUMN agent_entries TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, err
	}
	return &Ledger{db: db}, nil
}

// Close 关闭底层连接。
func (l *Ledger) Close() error { return l.db.Close() }

// List 返回全部记账，按 share_id 排序。
func (l *Ledger) List() ([]InstallRecord, error) {
	rows, err := l.db.Query(`SELECT kind, share_id, name, version, content_sha, agents,
		link_paths, entity_dir, entry_sha, entry_slots, agent_entries, state, detail, updated_at
		FROM installed ORDER BY share_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstallRecord{}
	for rows.Next() {
		var r InstallRecord
		var agents, links, entries string
		if err := rows.Scan(&r.Kind, &r.ShareID, &r.Name, &r.Version, &r.ContentSHA,
			&agents, &links, &r.EntityDir, &r.EntrySHA, &r.EntrySlots, &entries, &r.State, &r.Detail, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if r.Agents, err = decodeJSONStrings(agents); err != nil {
			return nil, err
		}
		if r.LinkPaths, err = decodeJSONStrings(links); err != nil {
			return nil, err
		}
		if r.AgentEntries, err = decodeStringMap(entries); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Upsert 写或更新一条记账。
func (l *Ledger) Upsert(r InstallRecord) error {
	if !share.ValidInstallState(r.State) {
		return fmt.Errorf("ledger: 坏状态 %q", r.State)
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = time.Now().UnixMilli()
	}
	agents, err := encodeJSONStrings(r.Agents)
	if err != nil {
		return err
	}
	links, err := encodeJSONStrings(r.LinkPaths)
	if err != nil {
		return err
	}
	entries, err := encodeStringMap(r.AgentEntries)
	if err != nil {
		return err
	}
	_, err = l.db.Exec(`INSERT INTO installed
		(kind, share_id, name, version, content_sha, agents, link_paths, entity_dir,
		 entry_sha, entry_slots, agent_entries, state, detail, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(share_id) DO UPDATE SET
		  kind=excluded.kind, name=excluded.name, version=excluded.version,
		  content_sha=excluded.content_sha, agents=excluded.agents,
		  link_paths=excluded.link_paths, entity_dir=excluded.entity_dir,
		  entry_sha=excluded.entry_sha, entry_slots=excluded.entry_slots,
		  agent_entries=excluded.agent_entries,
		  state=excluded.state, detail=excluded.detail, updated_at=excluded.updated_at`,
		r.Kind, r.ShareID, r.Name, r.Version, r.ContentSHA, agents, links, r.EntityDir,
		r.EntrySHA, r.EntrySlots, entries, r.State, r.Detail, r.UpdatedAt)
	return err
}

// Delete 清除一条记账（卸载完成）。
func (l *Ledger) Delete(shareID string) error {
	_, err := l.db.Exec(`DELETE FROM installed WHERE share_id = ?`, shareID)
	return err
}

// Get 读一条（主键点查）；没有返回 (nil, nil)。
func (l *Ledger) Get(shareID string) (*InstallRecord, error) {
	var r InstallRecord
	var agents, links, entries string
	err := l.db.QueryRow(`SELECT kind, share_id, name, version, content_sha, agents,
		link_paths, entity_dir, entry_sha, entry_slots, agent_entries, state, detail, updated_at
		FROM installed WHERE share_id = ?`, shareID).Scan(
		&r.Kind, &r.ShareID, &r.Name, &r.Version, &r.ContentSHA,
		&agents, &links, &r.EntityDir, &r.EntrySHA, &r.EntrySlots, &entries, &r.State, &r.Detail, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.Agents, err = decodeJSONStrings(agents); err != nil {
		return nil, err
	}
	if r.LinkPaths, err = decodeJSONStrings(links); err != nil {
		return nil, err
	}
	if r.AgentEntries, err = decodeStringMap(entries); err != nil {
		return nil, err
	}
	return &r, nil
}

func encodeJSONStrings(v []string) (string, error) {
	if v == nil {
		v = []string{}
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func decodeJSONStrings(raw string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func encodeStringMap(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "", nil
	}
	b, err := json.Marshal(m)
	return string(b), err
}

func decodeStringMap(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}
