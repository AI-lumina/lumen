package auth

import "testing"

func TestHashVerifyRoundtrip(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if VerifyPassword(h, "correct horse") != true {
		t.Fatal("expected match")
	}
	if VerifyPassword(h, "wrong") != false {
		t.Fatal("expected mismatch")
	}
}
