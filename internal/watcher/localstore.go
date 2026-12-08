package watcher

import (
	"database/sql"
	"errors"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	fingerprintKeyPrefix = "watch.fp."
	commitKeyPrefix      = "watch.commit."
)

// LocalStore 是 watcher 的本地状态库（SQLite kv 表）：
// 文件指纹跨重启跳过已上传且未变化的文件；commit sha 去重避免重复上报。
type LocalStore struct {
	db *sql.DB
	// commits 是已上报 sha 的进程内缓存（Open 时从 kv 预热），避免每轮全表查询。
	commits map[string]bool
}

// Open 打开（或创建）本地状态库并确保 kv 表存在。
func Open(path string) (*LocalStore, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v TEXT)`); err != nil {
		db.Close()
		return nil, err
	}
	s := &LocalStore{db: db, commits: make(map[string]bool)}
	if err := s.preloadCommits(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// preloadCommits 把已上报的 commit sha 一次性载入内存缓存。
func (s *LocalStore) preloadCommits() error {
	rows, err := s.db.Query(`SELECT k FROM kv WHERE k LIKE ?`, commitKeyPrefix+"%")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return err
		}
		s.commits[strings.TrimPrefix(k, commitKeyPrefix)] = true
	}
	return rows.Err()
}

// Close 关闭底层连接。
func (s *LocalStore) Close() error { return s.db.Close() }

// Clear 清空采集状态（kv 表的全部行：文件指纹与 commit 去重）。同一个库里的其它
// 表（安装账本）不动。
func (s *LocalStore) Clear() error {
	_, err := s.db.Exec(`DELETE FROM kv`)
	// 进程内的 commit 缓存也要跟着清，否则同一个 LocalStore 还会把旧 sha 当成已上报。
	s.commits = make(map[string]bool)
	return err
}

// SetFingerprint 记录文件最近一次成功上传的指纹（upsert）。
func (s *LocalStore) SetFingerprint(path, fp string) error {
	_, err := s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?)
		ON CONFLICT(k) DO UPDATE SET v=excluded.v`, fingerprintKeyPrefix+path, fp)
	return err
}

// GetFingerprint 读取文件上次上传的指纹；从未上传返回空串。
func (s *LocalStore) GetFingerprint(path string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT v FROM kv WHERE k=?`, fingerprintKeyPrefix+path).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// KnownCommit 报告该 sha 是否已成功上报（内存缓存，O(1)）。
func (s *LocalStore) KnownCommit(sha string) bool { return s.commits[sha] }

// AddCommit 把 sha 标记为已上报：kv upsert（幂等）+ 缓存更新。
func (s *LocalStore) AddCommit(sha string) error {
	_, err := s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?)
		ON CONFLICT(k) DO NOTHING`, commitKeyPrefix+sha, "1")
	if err != nil {
		return err
	}
	s.commits[sha] = true
	return nil
}
