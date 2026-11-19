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
