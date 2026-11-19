//go:build !windows

package main

import "os/exec"

// hideWindow 非 Windows 平台无需处理（无控制台窗口问题）。
func hideWindow(cmd *exec.Cmd) {}
