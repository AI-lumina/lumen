package watcher

import (
	"context"
	"testing"
	"time"
)

// 分享循环只在注入了、且不是 --once 的时候启动。
func TestStartShareLoop(t *testing.T) {
	started := make(chan struct{}, 1)
	loop := func(context.Context) { started <- struct{}{} }

	startShareLoop(context.Background(), Config{})
	startShareLoop(context.Background(), Config{Once: true, ShareLoop: loop})
	select {
	case <-started:
		t.Fatal("没注入或 --once 时不该启动")
	case <-time.After(200 * time.Millisecond):
	}

	startShareLoop(context.Background(), Config{ShareLoop: loop})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("没有启动分享循环")
	}
}

// 分享循环与采集的共存冒烟：分享循环启动与否、出了什么事，采集这一轮的失败数
// 都不受影响（设计文档 §7.1、§12「采集隔离」）。边界：这里注入的是空函数，只验
// 共存与文档化，不验深层隔离——结构上两个循环互不引用（分享循环不调用 runPass、
// 不碰采集的进程内状态），靠依赖方向（watcher 不认识 library，ShareLoop 是函数
// 字段）在编译期保证，测试钉不住那层。
func TestShareLoopCoexistsWithCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startShareLoop(ctx, Config{ShareLoop: func(context.Context) {}}) // 起了一个立刻就结束的

	// 采集这一轮：三个来源都指向空目录，没有文件可处理，也不会发网络请求。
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

// 分享循环里 panic 不能带走整个 watcher 进程（采集这个主功能跟着陪葬），而
// library 对「任何失败只写日志不冒泡」的承诺对 panic 不成立，所以
// startShareLoop 的 goroutine 要包一层 recover。没有它，本测试进程会在 panic
// 处直接崩掉（spec 2026-11-27-lumen-share-design.md §15.1 F8）。
func TestShareLoopPanicDoesNotKillWatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	startShareLoop(ctx, Config{ShareLoop: func(context.Context) {
		defer close(done) // defer 在 panic 展开时也会执行；recover 生效则进程存活
		panic("share loop boom")
	}})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("分享循环 goroutine 没有跑完")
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
