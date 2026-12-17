//go:build windows

package update

import (
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	errSharingViolation = syscall.Errno(32)
	errLockViolation    = syscall.Errno(33)
	errDisabledByPolicy = syscall.Errno(1260)
)

// hidePath 给文件附加隐藏属性，避免临时/旧版本文件在程序目录中干扰用户。
func hidePath(p string) {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return
	}
	_ = windows.SetFileAttributes(ptr, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
}

// heldOpen 报告 err 是否表示文件正被其他进程（如杀软或运行中程序）占用。
func heldOpen(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation)
}

// policyRefused 报告 err 是否表示 Windows 策略或 Smart App Control / WDAC 拒绝启动。
func policyRefused(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errDisabledByPolicy) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == errDisabledByPolicy || (errno >= 4550 && errno < 4600)
	}
	return false
}

// trialStart 以挂起且无窗口的方式试启动目标可执行文件，验证系统策略放行后立即终止回收。
func trialStart(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	cmd := exec.Command(abs)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if killErr := cmd.Process.Kill(); killErr != nil {
		_ = cmd.Process.Release()
		return killErr
	}
	_ = cmd.Wait()
	return nil
}

// detachCmd 让子进程脱离当前控制台与进程组，保证父进程退出后新进程继续运行。
func detachCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags &^= windows.CREATE_NO_WINDOW
	cmd.SysProcAttr.CreationFlags |= windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP
}
