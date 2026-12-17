package update

import (
	"errors"
	"os"
	"path/filepath"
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

	// typed nil 与 Err == nil 防御及文案检查
	var nilBlocked *BlockedError
	if nilBlocked.Error() != "" || nilBlocked.Unwrap() != nil {
		t.Fatalf("nil BlockedError should be safe: err=%q unwrap=%v", nilBlocked.Error(), nilBlocked.Unwrap())
	}
	emptyPolicy := &BlockedError{Policy: true}
	if strings.Contains(emptyPolicy.Error(), "（）") || !strings.Contains(emptyPolicy.Error(), "Smart App Control") {
		t.Fatalf("Policy BlockedError with nil Err = %q", emptyPolicy.Error())
	}
	emptyPlain := &BlockedError{Policy: false}
	if strings.HasSuffix(emptyPlain.Error(), "：") || emptyPlain.Error() == "" {
		t.Fatalf("Plain BlockedError with nil Err = %q", emptyPlain.Error())
	}
}

func TestBlockedStateLifecycle(t *testing.T) {
	dir := t.TempDir()
	rec := NoteBlocked(dir, "v0.3.0", &BlockedError{Err: errors.New("policy blocked"), Policy: true})
	if rec.Version != "0.3.0" || !rec.Policy || rec.Error != "policy blocked" {
		t.Fatalf("NoteBlocked returned %+v", rec)
	}

	// current 为非 semver（如 "dev"）时返回 nil 且不误删文件
	if got := ReadBlocked(dir, "dev"); got != nil {
		t.Fatalf("ReadBlocked(dev) = %+v, want nil", got)
	}
	if _, err := os.Stat(filepath.Join(dir, blockedFileName)); err != nil {
		t.Fatalf("ReadBlocked(dev) should not remove blocked file: %v", err)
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

	// 损坏文件自动清除
	p := filepath.Join(dir, blockedFileName)
	if err := os.WriteFile(p, []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadBlocked(dir, "dev"); got != nil {
		t.Fatalf("corrupted ReadBlocked = %+v, want nil", got)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("corrupted blocked file should be removed, stat err = %v", err)
	}

	// typed nil error 不 panic
	var nilBlocked *BlockedError
	gotNil := NoteBlocked("", "0.4.0", nilBlocked)
	if gotNil.Version != "0.4.0" || gotNil.Error != "" || gotNil.Policy {
		t.Fatalf("NoteBlocked(typed nil) = %+v", gotNil)
	}

	// 连续覆盖写 + ClearBlocked
	NoteBlocked(dir, "0.4.0", errors.New("crash on start"))
	NoteBlocked(dir, "0.5.0", &BlockedError{Err: errors.New("second block"), Policy: true})
	if got := ReadBlocked(dir, "0.3.0"); got == nil || !got.Policy || got.Version != "0.5.0" || got.Error != "second block" {
		t.Fatalf("ReadBlocked after overwrite = %+v", got)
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
	// 防时钟回拨：now 早于记录时间应返回 false
	if IsDismissed(dir, "0.3.0", now.Add(-1*time.Minute)) {
		t.Fatal("should not be dismissed when clock moves backwards")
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
	// 连续覆盖写更新版本与时间
	later := now.Add(2 * time.Hour)
	if err := NoteDismissed(dir, "0.3.1", later); err != nil {
		t.Fatalf("NoteDismissed overwrite: %v", err)
	}
	if !IsDismissed(dir, "v0.3.1", later.Add(1*time.Hour)) {
		t.Fatal("overwritten dismiss record should match new version")
	}
	if IsDismissed(dir, "0.3.0", later.Add(1*time.Hour)) {
		t.Fatal("old version should no longer be dismissed after overwrite")
	}
	// 裸 "v" 与空白版本不应被视为已静默
	if err := NoteDismissed(dir, "v", now); err != nil {
		t.Fatalf("NoteDismissed bare v: %v", err)
	}
	for _, blank := range []string{"v", "  ", " v "} {
		if IsDismissed(dir, blank, now.Add(time.Minute)) {
			t.Fatalf("IsDismissed(%q) should be false", blank)
		}
	}
}
