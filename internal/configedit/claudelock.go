// Claude Code 写 ~/.claude.json 前会取自己的 mkdir 锁（对齐 2.1.316 的
// proper-lockfile）。lumen 写同一个文件必须取同一把锁：Claude Code 的保存
// 插在 lumen 的读和写之间会丢数据。锁实现移植自 magpie internal/claudelock。
package configedit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockWait 是取锁等待上限；Claude Code 自己约重试 5 次。var 供测试缩短等待。
var lockWait = 20 * time.Second

const (
	// lockPoll 是等待轮询间隔。
	lockPoll = 100 * time.Millisecond
	// lockTouch 是持有者声明活着的触摸周期。
	lockTouch = 2 * time.Second
	// configLockStale 是 ~/.claude.json 的锁视为死锁的时限（比 .oauth_refresh
	// 的 60s 短：它包住的写入只该花毫秒级）。
	configLockStale = 10 * time.Second
)

// ErrHeld 是等待超时锁还没拿到。
var ErrHeld = errors.New("Claude Code 正在保存自己的配置，稍后重试")

// ConfigLock 对 path（一般是 ~/.claude.json）取 Claude Code 的那把配置锁，
// 返回 release。目录不存在（Claude Code 从未在这台机器跑过）→ 不需要锁，
// 返回空 release。锁取在文件真实路径 + ".lock" 后缀。
func ConfigLock(path string) (func(), error) {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || !fi.IsDir() {
		return func() {}, nil
	}
	return takeLock(path+".lock", configLockStale)
}

// takeLock 创建锁目录，已被持有时轮询等待，超 stale 无人触摸的锁按持有者
// 已死抢占（与 Claude Code 自己的抢占方式一致）。
func takeLock(path string, stale time.Duration) (func(), error) {
	deadline := time.Now().Add(lockWait)
	for {
		err := os.Mkdir(path, 0o755)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("取锁 %s: %w", path, err)
		}
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > stale {
			// 持有者死了没放：Claude Code 也这样抢
			if os.Remove(path) == nil {
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, ErrHeld
		}
		time.Sleep(lockPoll)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(lockTouch)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				now := time.Now()
				os.Chtimes(path, now, now)
			}
		}
	}()
	release := func() {
		close(stop)
		<-done
		os.Remove(path)
	}
	return release, nil
}
