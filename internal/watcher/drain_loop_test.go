package watcher

import (
	"context"
	"testing"
	"time"
)

// drain 循环在注入了就启动——与 ShareLoop 不同，--once 也启动：drain 首轮立即
// 执行，--once 的几秒窗口就是冒烟脚本（hook-capture 设计 §12）驱动全流程的方式。
func TestStartDrainLoop(t *testing.T) {
	started := make(chan struct{}, 1)
	loop := func(context.Context) { started <- struct{}{} }

	startDrainLoop(context.Background(), Config{})
	startDrainLoop(context.Background(), Config{Once: true})
	select {
	case <-started:
		t.Fatal("没注入时不该启动")
	case <-time.After(200 * time.Millisecond):
	}

	startDrainLoop(context.Background(), Config{Once: true, DrainLoop: loop})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("--once 也要启动 drain（冒烟脚本依赖它）")
	}

	startDrainLoop(context.Background(), Config{DrainLoop: loop})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("没有启动 drain 循环")
	}
}

// drain 循环 panic 不能带走 watcher 进程（采集这个主功能跟着陪葬）——纪律照抄
// startShareLoop（hook-capture 设计 §9：「失败只记日志不拖累采集」）。
func TestDrainLoopPanicDoesNotKillWatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	startDrainLoop(ctx, Config{DrainLoop: func(context.Context) {
		defer close(done) // defer 在 panic 展开时也会执行；recover 生效则进程存活
		panic("hook drain boom")
	}})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drain 循环 goroutine 没有跑完")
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
