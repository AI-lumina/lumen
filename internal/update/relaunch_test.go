package update

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartCheckedSuccessAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	old := filepath.Join(dir, "lumen.exe.old")
	if err := os.WriteFile(exe, []byte("new-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old-bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldLaunch := launchFn
	oldWait := startWait
	oldWaits := asideWaits
	startWait = 120 * time.Millisecond
	asideWaits = []time.Duration{time.Millisecond}
	t.Cleanup(func() {
		launchFn = oldLaunch
		startWait = oldWait
		asideWaits = oldWaits
	})

	// 1) 新进程写入 marker → 报活成功，不回滚
	launchFn = func(_ string, _ []string, env []string) (<-chan struct{}, func(), error) {
		for _, kv := range env {
			if p, ok := strings.CutPrefix(kv, startedEnv+"="); ok {
				_ = os.WriteFile(p, []byte("12345"), 0o644)
			}
		}
		ch := make(chan struct{})
		return ch, func() {}, nil
	}
	if err := startChecked(exe, old, nil, nil); err != nil {
		t.Fatalf("startChecked success case failed: %v", err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "new-bin" {
		t.Fatalf("expected exe to remain new-bin, got %q", got)
	}

	// 2) 新进程未报活且秒退 → 返回 *BlockedError 并自动把 old 还原回 exe
	launchFn = func(_ string, _ []string, _ []string) (<-chan struct{}, func(), error) {
		ch := make(chan struct{})
		close(ch)
		return ch, func() {}, nil
	}
	err := startChecked(exe, old, nil, nil)
	var be *BlockedError
	if !errors.As(err, &be) || be == nil {
		t.Fatalf("expected *BlockedError when child exits before reporting started, got %T: %v", err, err)
	}
	got, _ = os.ReadFile(exe)
	if string(got) != "old-bin" {
		t.Fatalf("expected rollback to old-bin after early exit, got %q", got)
	}

	// 3) 新进程超时未报活 → 触发 kill() 并自动把 old 还原回 exe
	if err := os.WriteFile(exe, []byte("hung-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old-bin-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	var killed atomic.Bool
	launchFn = func(_ string, _ []string, _ []string) (<-chan struct{}, func(), error) {
		ch := make(chan struct{})
		kill := func() {
			if killed.CompareAndSwap(false, true) {
				close(ch)
			}
		}
		return ch, kill, nil
	}
	err = startChecked(exe, old, nil, nil)
	be = nil
	if !errors.As(err, &be) || be == nil {
		t.Fatalf("expected *BlockedError on timeout, got %T: %v", err, err)
	}
	if !killed.Load() {
		t.Fatal("expected kill() called on startChecked timeout")
	}
	got, _ = os.ReadFile(exe)
	if string(got) != "old-bin-2" {
		t.Fatalf("expected rollback to old-bin-2 after timeout, got %q", got)
	}
}

func TestReportStartedWritesPID(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started-marker")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(startedEnv, marker)
	reportStarted()

	if got := os.Getenv(startedEnv); got != "" {
		t.Fatalf("expected %s unset after reportStarted, got %q", startedEnv, got)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	want := strconv.Itoa(os.Getpid())
	if string(data) != want {
		t.Fatalf("marker content = %q, want %q", string(data), want)
	}

	// 验证 RelaunchBinary 过滤旧的 LUMEN_REPLACES / LUMEN_STARTED 并追加新的 LUMEN_REPLACES
	t.Setenv(replacesEnv, "999999")
	t.Setenv(startedEnv, "/stale/marker")
	oldLaunch := launchFn
	t.Cleanup(func() { launchFn = oldLaunch })

	var capturedEnv []string
	launchFn = func(_ string, _ []string, env []string) (<-chan struct{}, func(), error) {
		capturedEnv = append([]string(nil), env...)
		ch := make(chan struct{})
		return ch, func() {}, nil
	}
	if err := RelaunchBinary(filepath.Join(dir, "lumen.exe"), "", []string{"ui"}); err != nil {
		t.Fatalf("RelaunchBinary: %v", err)
	}
	replacesCount := 0
	for _, kv := range capturedEnv {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, startedEnv) {
			t.Fatalf("unexpected stale %s in env: %s", startedEnv, kv)
		}
		if strings.EqualFold(k, replacesEnv) {
			replacesCount++
			if v != want {
				t.Fatalf("expected %s=%s, got %s", replacesEnv, want, v)
			}
		}
	}
	if replacesCount != 1 {
		t.Fatalf("expected exactly one %s entry, got %d", replacesEnv, replacesCount)
	}
}

func TestPutBackAvoidsExistingBlocked(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	old := filepath.Join(dir, "lumen.exe.old")
	existingBlocked := exe + ".blocked"
	if err := os.WriteFile(exe, []byte("bad-new-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("good-old-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingBlocked, []byte("previous-blocked"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldRemove := removeFile
	oldMoveIn := moveInFn
	oldWaits := asideWaits
	asideWaits = []time.Duration{time.Millisecond}
	moveInCalled := false
	moveInFn = func(from, to string) error {
		moveInCalled = true
		return os.Rename(from, to)
	}
	removeFile = func(path string) error {
		if path == exe {
			return errors.New("simulated locked exe cannot remove")
		}
		return os.Remove(path)
	}
	t.Cleanup(func() {
		removeFile = oldRemove
		moveInFn = oldMoveIn
		asideWaits = oldWaits
	})

	if err := putBack(exe, old); err != nil {
		t.Fatalf("putBack: %v", err)
	}
	if !moveInCalled {
		t.Fatal("expected putBack to restore old via moveInFn")
	}
	gotExe, err := os.ReadFile(exe)
	if err != nil || string(gotExe) != "good-old-bin" {
		t.Fatalf("exe after putBack = %q (err=%v), want good-old-bin", gotExe, err)
	}
	gotPrevBlocked, err := os.ReadFile(existingBlocked)
	if err != nil || string(gotPrevBlocked) != "previous-blocked" {
		t.Fatalf("existing .blocked should not be overwritten, got %q (err=%v)", gotPrevBlocked, err)
	}
	blocked2 := exe + ".blocked-2"
	gotBlocked2, err := os.ReadFile(blocked2)
	if err != nil || string(gotBlocked2) != "bad-new-bin" {
		t.Fatalf("expected bad exe moved to %s, got %q (err=%v)", blocked2, gotBlocked2, err)
	}

	RemoveOld(exe)
	for _, p := range []string{existingBlocked, blocked2} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed by RemoveOld", p)
		}
	}
}

func TestAwaitPredecessorIgnoresSelfPID(t *testing.T) {
	t.Setenv(replacesEnv, strconv.Itoa(os.Getpid()))
	t.Setenv(startedEnv, "")

	start := time.Now()
	AwaitPredecessor()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("AwaitPredecessor should immediately ignore self PID, took %s", elapsed)
	}
	if got := os.Getenv(replacesEnv); got != "" {
		t.Fatalf("expected %s unset after AwaitPredecessor, got %q", replacesEnv, got)
	}
}
