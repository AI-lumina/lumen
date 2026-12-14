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

var procGetConsoleProcessList = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleProcessList")

// launchedByDoubleClick 报告本进程的控制台是不是资源管理器双击时新建的：那种
// 控制台里只有本进程一个；从终端里启动时，控制台里至少还有那个 shell。没有
// 控制台（已被分离启动）也算「是」。桌面壳的无参数入口据此决定要不要转成分离
// 启动，免得窗口旁边一直挂着一个空终端。
//
// GetConsoleProcessList(NULL, 0) 返回挂在当前控制台上的进程数。
func launchedByDoubleClick() bool {
	n, _, _ := procGetConsoleProcessList.Call(0, 0)
	return n <= 1
}
