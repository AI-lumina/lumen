package configedit

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigLockNoDirIsNoop(t *testing.T) {
	release, err := ConfigLock(filepath.Join(t.TempDir(), "missing", "claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	release() // 不能 panic
}

func TestTakeLockExclusiveAndStale(t *testing.T) {
	saved := lockWait
	lockWait = 300 * time.Millisecond
	defer func() { lockWait = saved }()

	dir := t.TempDir()
	p := filepath.Join(dir, "f.lock")

	release, err := takeLock(p, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// 被持有且不 stale：拿不到
	if _, err := takeLock(p, time.Hour); err == nil {
		t.Fatal("second take should fail")
	}
	release()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("release should remove the lock dir")
	}
}

func TestTakeLockStealsStale(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.lock")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	release, err := takeLock(p, time.Second) // stale=1s，锁已是 1 分钟前 → 立即抢占
	if err != nil {
		t.Fatalf("stale lock should be stolen: %v", err)
	}
	release()
}
