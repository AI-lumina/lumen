package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"lumen/internal/db"
)

var (
	ErrDevicePending = errors.New("auth: authorization_pending")
	ErrDeviceExpired = errors.New("auth: expired_token")
	ErrDeviceDenied  = errors.New("auth: access_denied")
)

type DeviceCode struct {
	DeviceCode      string
	UserCode        string
	VerificationURL string
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// randomUserCode 生成 8 位无歧义字符（无 0/O/1/I）。
func randomUserCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var sb strings.Builder
	for i := 0; i < 8; i++ {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		sb.WriteByte(alphabet[n.Int64()])
	}
	return sb.String()
}

func IssueDeviceCode(d *db.DB, ttl time.Duration) (*DeviceCode, error) {
	dk := &DeviceCode{
		DeviceCode:      randomHex(32),
		UserCode:        randomUserCode(),
		VerificationURL: "/device",
	}
	now := time.Now()
	_, err := d.Exec(`INSERT INTO device_codes (device_code, user_code, status, expires_at, created_at)
		VALUES (?,?, 'pending', ?, ?)`,
		dk.DeviceCode, dk.UserCode, now.Add(ttl).UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	return dk, nil
}

func ApproveDeviceCode(d *db.DB, userID, userCode string) error {
	res, err := d.Exec(`UPDATE device_codes SET status='authorized', user_id=?
		WHERE user_code=? AND status='pending' AND expires_at > ?`,
		userID, userCode, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDeviceExpired
	}
	return nil
}

func DenyDeviceCode(d *db.DB, userCode string) error {
	_, err := d.Exec(`UPDATE device_codes SET status='denied' WHERE user_code=? AND status='pending'`, userCode)
	return err
}

// PollDeviceToken 由 CLI 轮询；authorized 时创建 session 并返回 token。
func PollDeviceToken(d *db.DB, deviceCode string) (string, error) {
	var status string
	var userID *string
	var expiresAt int64
	err := d.QueryRow(`SELECT status, user_id, expires_at FROM device_codes WHERE device_code=?`,
		deviceCode).Scan(&status, &userID, &expiresAt)
	if err != nil {
		return "", ErrDeviceExpired
	}
	if expiresAt < time.Now().UnixMilli() {
		return "", ErrDeviceExpired
	}
	switch status {
	case "pending":
		return "", ErrDevicePending
	case "denied":
		return "", ErrDeviceDenied
	}
	return CreateSession(d, *userID, sessionDuration)
}
