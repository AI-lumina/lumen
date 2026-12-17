//go:build !windows

package update

import (
	"os/exec"
	"syscall"
)

func hidePath(string) {}

func heldOpen(error) bool { return false }

func policyRefused(error) bool { return false }

func trialStart(string) error { return nil }

func detachCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}
