package watcher

import (
	"database/sql"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	fingerprintKeyPrefix = "watch.fp."
	commitKeyPrefix      = "watch.commit."
)

// LocalStore 是 watcher 的本地状态库（SQLite kv 表）：
// 文件指纹跨重启跳过已上传且未变化的文件；commit sha 去重避免重复上报。
//
// 两类键在 Open 时一次性预热进内存，之后读全走内存（采集每 10 秒一轮，每个
// 文件每轮都要查一次指纹——原先每轮就是几百次 SQL），写则写穿。这样缓存不会
// 与库分叉：kv 表在 watcher 运行期间只有它自己写（注销清状态会先停掉 watcher）。
type LocalStore struct {
	db      *sql.DB
	commits map[string]bool   // 已上报 sha
	fps     map[string]string // 文件指纹（去掉了前缀的键 → 指纹）
}

// Open 打开（或创建）本地状态库并确保 kv 表存在。
func Open(path string) (*LocalStore, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// 单连接足够（调用方是串行的），也不留一池空闲连接占着文件句柄。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v TEXT)`); err != nil {
		db.Close()
		return nil, err
	}
	s := &LocalStore{db: db, commits: make(map[string]bool), fps: make(map[string]string)}
	if err := s.preload(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// preload 把 kv 表里的 commit sha 与文件指纹一次性载入内存缓存。
func (s *LocalStore) preload() error {
	rows, err := s.db.Query(`SELECT k, v FROM kv`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		switch {
		case strings.HasPrefix(k, commitKeyPrefix):
			s.commits[strings.TrimPrefix(k, commitKeyPrefix)] = true
		case strings.HasPrefix(k, fingerprintKeyPrefix):
			s.fps[strings.TrimPrefix(k, fingerprintKeyPrefix)] = v
		}
	}
	return rows.Err()
}

// Close 关闭底层连接。
func (s *LocalStore) Close() error { return s.db.Close() }

// Clear 清空采集状态（kv 表的全部行：文件指纹与 commit 去重）。同一个库里的其它
// 表（安装账本）不动。
func (s *LocalStore) Clear() error {
	// 进程内的缓存也要跟着清，否则同一个 LocalStore 还会把旧 sha 当成已上报、
	// 把旧指纹当成「已上传」。
	s.commits = make(map[string]bool)
	s.fps = make(map[string]string)
	_, err := s.db.Exec(`DELETE FROM kv`)
	return err
}

// SetFingerprint 记录文件最近一次成功上传的指纹（upsert，写穿缓存）。
func (s *LocalStore) SetFingerprint(path, fp string) error {
	if _, err := s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?)
		ON CONFLICT(k) DO UPDATE SET v=excluded.v`, fingerprintKeyPrefix+path, fp); err != nil {
		return err
	}
	s.fps[path] = fp
	return nil
}

// GetFingerprint 读取文件上次上传的指纹；从未上传返回空串。
func (s *LocalStore) GetFingerprint(path string) (string, error) {
	return s.fps[path], nil
}

// KnownCommit 报告该 sha 是否已成功上报（内存缓存，O(1)）。
func (s *LocalStore) KnownCommit(sha string) bool { return s.commits[sha] }

// AddCommit 把 sha 标记为已上报：kv upsert（幂等）+ 缓存更新。
func (s *LocalStore) AddCommit(sha string) error {
	if _, err := s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?)
		ON CONFLICT(k) DO NOTHING`, commitKeyPrefix+sha, "1"); err != nil {
		return err
	}
	s.commits[sha] = true
	return nil
}
