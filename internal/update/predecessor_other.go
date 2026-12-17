//go:build !windows

package update

import (
	"errors"
	"syscall"
	"time"
)

func awaitGone(pid int) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
