//go:build !windows

package agentcfg

import "os"

func dirLink(target, link string) error { return os.Symlink(target, link) }

func isDirLink(mode os.FileMode) bool { return mode&os.ModeSymlink != 0 }
