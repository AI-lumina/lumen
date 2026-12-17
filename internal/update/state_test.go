package update

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBlockedErrorFormatting(t *testing.T) {
	inner := errors.New("access denied")
	pe := &BlockedError{Err: inner, Policy: true}
	if !errors.Is(pe, inner) {
		t.Fatal("BlockedError should unwrap to inner error")
	}
	msg := pe.Error()
	if !strings.Contains(msg, "Smart App Control") || !strings.Contains(msg, "GitHub") {
		t.Fatalf("Policy BlockedError.Error() = %q", msg)
	}

	ne := &BlockedError{Err: inner, Policy: false}
	if strings.Contains(ne.Error(), "Smart App Control") {
		t.Fatalf("non-policy BlockedError should not mention Smart App Control: %q", ne.Error())
	}
}

func TestBlockedStateLifecycle(t *testing.T) {
	dir := t.TempDir()
	rec := NoteBlocked(dir, "v0.3.0", &BlockedError{Err: errors.New("policy blocked"), Policy: true})
	if rec.Version != "0.3.0" || !rec.Policy || rec.Error != "policy blocked" {
		t.Fatalf("NoteBlocked returned %+v", rec)
	}

	b := ReadBlocked(dir, "0.2.0")
	if b == nil || b.Version != "0.3.0" || !b.Policy || b.Error != "policy blocked" {
		t.Fatalf("ReadBlocked(0.2.0) = %+v, want 0.3.0 policy=true", b)
	}

	// 当运行版本赶上或超过 0.3.0，自动清除记录
	if got := ReadBlocked(dir, "0.3.0"); got != nil {
		t.Fatalf("ReadBlocked(0.3.0) should clear and return nil, got %+v", got)
	}
	if got := ReadBlocked(dir, "0.2.0"); got != nil {
		t.Fatalf("blocked file should have been removed, got %+v", got)
	}

	// 验证 ClearBlocked 与普通错误记录
	NoteBlocked(dir, "0.4.0", errors.New("crash on start"))
	if got := ReadBlocked(dir, "0.3.0"); got == nil || got.Policy || got.Version != "0.4.0" {
		t.Fatalf("ReadBlocked after plain error = %+v", got)
	}
	ClearBlocked(dir)
	if got := ReadBlocked(dir, "0.3.0"); got != nil {
		t.Fatalf("ReadBlocked after ClearBlocked = %+v, want nil", got)
	}
}

func TestDismissedStateWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)

	if err := NoteDismissed(dir, "v0.3.0", now); err != nil {
		t.Fatalf("NoteDismissed: %v", err)
	}
	if !IsDismissed(dir, "0.3.0", now.Add(23*time.Hour)) {
		t.Fatal("should still be dismissed within 24h for same version")
	}
	if IsDismissed(dir, "0.3.0", now.Add(24*time.Hour)) {
		t.Fatal("should expire at exact 24h boundary")
	}
	if IsDismissed(dir, "0.3.0", now.Add(25*time.Hour)) {
		t.Fatal("should expire after 24h")
	}
	if IsDismissed(dir, "0.3.1", now.Add(1*time.Hour)) {
		t.Fatal("newer version should not be dismissed by older dismiss record")
	}
}
