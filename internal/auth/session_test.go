package auth

import (
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/db"
)

func newDB(t *testing.T) *db.DB {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestSessionRoundtrip(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	token, err := CreateSession(d, u.ID, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Fatalf("token length %d", len(token))
	}
	got, err := ValidateSession(d, token)
	if err != nil || got.ID != u.ID {
		t.Fatalf("got %v err %v", got, err)
	}
	if _, err := ValidateSession(d, "bogus"+token); err == nil {
		t.Fatal("expected invalid token error")
	}
}

func TestSessionExpiry(t *testing.T) {
	d := newDB(t)
	u, _ := d.CreateUser(db.CreateUserParams{Username: "alice"})
	token, _ := CreateSession(d, u.ID, -time.Hour) // 已过期
	if _, err := ValidateSession(d, token); err == nil {
		t.Fatal("expected expired error")
	}
}
