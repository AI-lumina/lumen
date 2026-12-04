package watcher

import (
	"context"
	"testing"
	"time"
)

// 对账循环只在注入了、且不是 --once 的时候启动（与 ShareLoop 同款纪律）。
func TestStartReconcileLoop(t *testing.T) {
	started := make(chan struct{}, 1)
	loop := func(context.Context) { started <- struct{}{} }

	startReconcileLoop(context.Background(), Config{})
	startReconcileLoop(context.Background(), Config{Once: true, ReconcileLoop: loop})
	select {
	case <-started:
		t.Fatal("没注入或 --once 时不该启动")
	case <-time.After(200 * time.Millisecond):
	}

	startReconcileLoop(context.Background(), Config{ReconcileLoop: loop})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("没有启动对账循环")
	}
}

// 对账循环里 panic 不能带走整个 watcher 进程（采集这个主功能陪葬就完了），
// startReconcileLoop 的 goroutine 要包 recover——没有它本测试进程直接崩。
func TestReconcileLoopPanicDoesNotKillWatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	startReconcileLoop(ctx, Config{ReconcileLoop: func(context.Context) {
		defer close(done) // defer 在 panic 展开时也会执行；recover 生效则进程存活
		panic("reconcile loop boom")
	}})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("对账循环 goroutine 没有跑完")
	}

	// 进程还活着：采集这一轮照常跑完，失败数为 0。
	cfg := Config{
		ServerURL: "http://127.0.0.1:1", Token: "tok", Quiet: true,
		CodexDir: t.TempDir(), ClaudeDir: t.TempDir(), ZcodeDir: t.TempDir(),
	}
	store := openTestStore(t)
	states := make(map[string]FileState)
	denied := make(map[string]bool)
	srcErr := ""
	if n := runPass(ctx, cfg, store, states, denied, &srcErr); n != 0 {
		t.Errorf("采集这一轮的失败数 = %d, want 0", n)
	}
}
