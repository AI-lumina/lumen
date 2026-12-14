package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// sessionVisibilityKey 是管理员设置的「查看时间下限」在 app_meta 里的键（unix 毫秒
// 十进制字符串）。设置后普通用户只能看到 updated_at >= 该值的会话（acl.go 谓词），
// admin 分支不受影响；未设置（无行）= 全部可见。
const sessionVisibilityKey = "session_visibility_since_ms"

// GetSessionVisibilitySince 读查看时间下限；未设置返回 (0, false, nil)。
func (d *DB) GetSessionVisibilitySince() (int64, bool, error) {
	var v string
	err := d.QueryRow(`SELECT value FROM app_meta WHERE key = ?`, sessionVisibilityKey).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("visibility window: bad value %q: %w", v, err)
	}
	return ms, true, nil
}

// SetSessionVisibilitySince 设置查看时间下限（unix 毫秒）；ms <= 0 清除（全部可见）。
func (d *DB) SetSessionVisibilitySince(ms int64) error {
	if ms <= 0 {
		_, err := d.Exec(`DELETE FROM app_meta WHERE key = ?`, sessionVisibilityKey)
		return err
	}
	_, err := d.Exec(`INSERT INTO app_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		sessionVisibilityKey, strconv.FormatInt(ms, 10))
	return err
}

// CountTranscriptsForWindow 返回会话总数与「最后活动 >= sinceMs」的条数，
// 给管理页展示设置的影响面。sinceMs 为 0（未设置）时 visible == total。
func (d *DB) CountTranscriptsForWindow(sinceMs int64) (total, visible int64, err error) {
	err = d.QueryRow(`SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN updated_at >= ? THEN 1 ELSE 0 END), 0)
		FROM transcripts`, sinceMs).Scan(&total, &visible)
	return total, visible, err
}
