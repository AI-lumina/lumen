package db

import (
	"path/filepath"
	"testing"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestFirstUserBecomesAdmin(t *testing.T) {
	d := newTestDB(t)
	u1, err := d.CreateUser(CreateUserParams{Username: "alice", DisplayName: "Alice", PasswordHash: ptr("x")})
	if err != nil {
		t.Fatal(err)
	}
	if u1.Role != "admin" {
		t.Fatalf("first user role = %q, want admin", u1.Role)
	}
	u2, err := d.CreateUser(CreateUserParams{Username: "bob", DisplayName: "Bob", PasswordHash: ptr("x")})
	if err != nil {
		t.Fatal(err)
	}
	if u2.Role != "member" {
		t.Fatalf("second user role = %q, want member", u2.Role)
	}
}

func TestGetUserByLogin(t *testing.T) {
	d := newTestDB(t)
	d.CreateUser(CreateUserParams{Username: "alice", PasswordHash: ptr("h")})
	u, err := d.GetUserByLogin("alice")
	if err != nil || u == nil || u.Username != "alice" {
		t.Fatalf("got %v err %v", u, err)
	}
	if missing, _ := d.GetUserByLogin("nobody"); missing != nil {
		t.Fatal("expected nil for unknown user")
	}
}

func ptr(s string) *string { return &s }
