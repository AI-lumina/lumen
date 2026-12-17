//go:build windows

package update

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	predecessorMax    = 60 * time.Second
	predecessorWebMax = 30 * time.Second
	stuckExitFor      = time.Second
)

// awaitGone 等待旧 lumen 进程及其子进程树中所有 msedgewebview2.exe 退出，
// 防止新进程打开同一 WebView2 用户数据目录时卡死。
func awaitGone(pid int) {
	self, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		self, err = windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	}
	if err != nil {
		return
	}
	defer windows.CloseHandle(self)

	var webs []windows.Handle
	for _, p := range webViewProcs(uint32(pid)) {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, p); err == nil {
			webs = append(webs, h)
		}
	}
	defer func() {
		for _, h := range webs {
			_ = windows.CloseHandle(h)
		}
	}()

	if !awaitExit(self, uint32(pid), predecessorMax) {
		fmt.Fprintf(os.Stderr, "lumen update: 旧进程 (%d) 在 %s 后仍未退出，继续启动\n", pid, predecessorMax)
		return
	}
	deadline := time.Now().Add(predecessorWebMax)
	for _, h := range webs {
		_ = waitHandle(h, time.Until(deadline))
	}
}

func awaitExit(h windows.Handle, pid uint32, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	var oneSince time.Time
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return waitHandle(h, 0)
		}
		if waitHandle(h, min(left, 250*time.Millisecond)) {
			return true
		}
		if processThreads(pid) != 1 {
			oneSince = time.Time{}
			continue
		}
		if oneSince.IsZero() {
			oneSince = time.Now()
			continue
		}
		if time.Since(oneSince) < stuckExitFor {
			continue
		}
		if err := windows.TerminateProcess(h, 1); err != nil {
			oneSince = time.Time{}
			continue
		}
		return waitHandle(h, max(time.Until(deadline), 5*time.Second))
	}
}

func processThreads(pid uint32) uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return e.Threads
		}
	}
	return 0
}

func waitHandle(h windows.Handle, maxWait time.Duration) bool {
	ms := uint32(0)
	if maxWait > 0 {
		raw := maxWait / time.Millisecond
		switch {
		case raw <= 0:
			ms = 1
		case raw >= math.MaxUint32:
			ms = math.MaxUint32 - 1
		default:
			ms = uint32(raw)
		}
	}
	ev, err := windows.WaitForSingleObject(h, ms)
	return err == nil && ev == windows.WAIT_OBJECT_0
}

func webViewProcs(pid uint32) []uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	web := map[uint32]bool{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == e.ParentProcessID {
			continue
		}
		children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "msedgewebview2.exe") {
			web[e.ProcessID] = true
		}
	}
	var out []uint32
	seen := map[uint32]bool{pid: true}
	for queue := []uint32{pid}; len(queue) > 0; queue = queue[1:] {
		for _, c := range children[queue[0]] {
			if web[c] && !seen[c] {
				seen[c] = true
				out = append(out, c)
				queue = append(queue, c)
			}
		}
	}
	return out
}
