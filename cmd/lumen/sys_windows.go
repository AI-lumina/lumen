//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// detachCreationFlags：DETACHED_PROCESS（无控制台）+ CREATE_NEW_PROCESS_GROUP。
// Go 的 syscall 包未定义这两个常量，按 winbase.h 数值补齐。
const detachCreationFlags = 0x00000008 | 0x00000200

// hideWindow 隐藏子进程控制台窗口（后台拉起 watcher / 打开浏览器时防闪烁）。
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// detachSysProcAttr 分离启动子进程：无控制台、独立进程组（GUI 后台化用）。
// 不与 HideWindow 叠加——DETACHED_PROCESS 本身就没有控制台。
func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachCreationFlags}
}
