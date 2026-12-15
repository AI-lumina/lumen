package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"lumen/internal/db"
)

var ErrInvalidSession = errors.New("auth: invalid or expired session")

const (
	sessionDuration         = 30 * 24 * time.Hour
	sessionRefreshThreshold = sessionDuration - 24*time.Hour
)

// TokenHash 是 token 在 sessions 表里的形态：sha256 的十六进制。设备的
// session_hash 也用它，所以算法只在这里有一份。
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func CreateSession(d *db.DB, userID string, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	now := time.Now()
	_, err := d.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at)
		VALUES (?,?,?,?)`,
		TokenHash(token), userID, now.Add(ttl).UnixMilli(), now.UnixMilli())
	return token, err
}

// ValidateSession 校验 token 并按阈值滑动续期，返回用户。
// 合并 sessions JOIN users 为单条读查询，且仅在剩余有效期不足 29 天（距上次续期超过 24 小时）
// 时才写盘续期，消除 99.9%+ 只读请求的 SQLite 写锁竞争。
func ValidateSession(d *db.DB, token string) (*db.User, error) {
	hash := TokenHash(token)
	var exp int64
	u := &db.User{}
	err := d.QueryRow(`SELECT s.expires_at, u.id, u.github_id, u.username, u.email, u.display_name, u.password_hash, u.role
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?`, hash).
		Scan(&exp, &u.ID, &u.GithubID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.Role)
	if err != nil {
		return nil, ErrInvalidSession
	}
	now := time.Now()
	if exp < now.UnixMilli() {
		return nil, ErrInvalidSession
	}
	if exp < now.Add(sessionRefreshThreshold).UnixMilli() {
		d.Exec(`UPDATE sessions SET expires_at=? WHERE token_hash=?`,
			now.Add(sessionDuration).UnixMilli(), hash)
	}
	return u, nil
}
