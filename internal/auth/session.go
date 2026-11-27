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

const sessionDuration = 30 * 24 * time.Hour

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

// ValidateSession 校验 token 并滑动续期，返回用户。
func ValidateSession(d *db.DB, token string) (*db.User, error) {
	hash := TokenHash(token)
	var uid string
	var exp int64
	err := d.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash=?`, hash).
		Scan(&uid, &exp)
	if err != nil {
		return nil, ErrInvalidSession
	}
	if exp < time.Now().UnixMilli() {
		return nil, ErrInvalidSession
	}
	d.Exec(`UPDATE sessions SET expires_at=? WHERE token_hash=?`,
		time.Now().Add(sessionDuration).UnixMilli(), hash)
	return d.GetUser(uid)
}
