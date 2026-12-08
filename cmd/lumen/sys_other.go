//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow 非 Windows 平台没有控制台窗口概念。
func hideWindow(cmd *exec.Cmd) {}

// detachSysProcAttr 脱离会话（父进程退出后子进程继续跑）。
func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// launchedByDoubleClick 非 Windows 平台没有「双击新建控制台」这回事。
func launchedByDoubleClick() bool { return false }
