//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow 隐藏子进程控制台窗口（后台拉起 watcher / 打开浏览器时防闪烁）。
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
