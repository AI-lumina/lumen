package auth

import (
	"testing"
	"time"

	"lumen/internal/db"
)

func TestDeviceFlowAuthorize(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	dk, err := IssueDeviceCode(d, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(dk.UserCode) != 8 {
		t.Fatalf("user code len %d", len(dk.UserCode))
	}
	// 未批准时轮询 → pending
	if _, err := PollDeviceToken(d, dk.DeviceCode); err != ErrDevicePending {
		t.Fatalf("want pending, got %v", err)
	}
	// 用户批准后轮询 → 拿到 session token
	if err := ApproveDeviceCode(d, u.ID, dk.UserCode); err != nil {
		t.Fatal(err)
	}
	token, err := PollDeviceToken(d, dk.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSession(d, token); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceFlowExpiry(t *testing.T) {
	d := newDB(t)
	dk, _ := IssueDeviceCode(d, -time.Minute)
	if err := ApproveDeviceCode(d, "anyone", dk.UserCode); err == nil {
		t.Fatal("expected expired error")
	}
}

// DenyDeviceCode 必须传播底层 Exec 错误（曾吞错恒返 nil，DB 故障时调用方误以为 deny 成功）。
func TestDenyDeviceCodePropagatesExecError(t *testing.T) {
	d := newDB(t)
	dk, err := IssueDeviceCode(d, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// 关闭连接池后任何 Exec 都报 ErrConnDone —— 制造底层故障最直接的方式
	d.Close()
	if err := DenyDeviceCode(d, dk.UserCode); err == nil {
		t.Fatal("DenyDeviceCode swallowed Exec error, want propagated error")
	}
}
