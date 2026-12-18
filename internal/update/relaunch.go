package update

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	replacesEnv = "LUMEN_REPLACES"
	startedEnv  = "LUMEN_STARTED"
)

var (
	canStart   = trialStart
	renameFile = os.Rename
	removeFile = os.Remove
	moveInFn   = moveIn
	asideWaits = []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1500 * time.Millisecond,
	}
	heldFor   = 30 * time.Second
	startWait = 20 * time.Second
)

var trialled trialNote

type trialNote struct {
	mu   sync.Mutex
	path string
	size int64
	mod  time.Time
}

func (n *trialNote) passed(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.path == path && n.size == fi.Size() && n.mod.Equal(fi.ModTime())
}

func (n *trialNote) note(path string) {
	fi, err := os.Stat(path)
	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil {
		n.path = ""
		return
	}
	n.path, n.size, n.mod = path, fi.Size(), fi.ModTime()
}

// InstallBinaryAside 将 staged 换入 exe，并在 Windows 上返回旧 exe 被移位到的路径（便于启动失败时回滚）。
func InstallBinaryAside(staged, exe string) (string, error) {
	if strings.TrimSpace(staged) == "" || strings.TrimSpace(exe) == "" {
		return "", errors.New("暂存文件或目标可执行文件路径不能为空")
	}
	fi, err := os.Stat(staged)
	if err != nil {
		return "", fmt.Errorf("待安装的新版本文件不可用：%w", err)
	}
	if fi.IsDir() {
		if bundleRoot, relExe, ok := AppBundleRoot(exe); ok {
			return installAppBundleAside(staged, bundleRoot, relExe)
		}
		return "", errors.New("待安装的新版本文件为空或无效，已取消替换")
	}
	if fi.Size() <= 0 {
		_ = os.Remove(staged)
		dropEmptyStage(staged)
		return "", errors.New("待安装的新版本文件为空或无效，已取消替换")
	}

	var old string
	if runtime.GOOS == "windows" {
		if !trialled.passed(staged) {
			if err := tryStart(staged); heldOpen(err) {
				return "", &saidError{
					said: "新版本正被其它程序占用（常见为杀毒软件扫描中），请稍后再点重启更新",
					err:  err,
				}
			} else if err != nil {
				_ = os.Remove(staged)
				dropEmptyStage(staged)
				return "", &BlockedError{Err: err, Policy: policyRefused(err)}
			}
			trialled.note(staged)
		}
		RemoveOld(exe)
		var err error
		if old, err = moveAside(exe); err != nil {
			return "", err
		}
	}
	if err := moveInFn(staged, exe); err != nil {
		if heldOpen(err) {
			err = &saidError{
				said: fmt.Sprintf("无法将新版本换入 %s：文件正被其它程序占用（常见为杀毒软件扫描中），请放行后重试", filepath.Base(exe)),
				err:  err,
			}
		}
		if old != "" {
			if restoreErr := moveInFn(old, exe); restoreErr != nil {
				return "", errors.Join(err, fmt.Errorf("还原旧版本失败：%w", restoreErr))
			}
		} else {
			_ = os.Remove(staged)
			dropEmptyStage(staged)
		}
		return "", err
	}
	dropEmptyStage(staged)
	return old, nil
}

func waitHeld(i int, err error, start time.Time, retry bool) bool {
	if !retry {
		return false
	}
	if i < len(asideWaits) {
		time.Sleep(asideWaits[i])
		return true
	}
	if !heldOpen(err) || len(asideWaits) == 0 {
		return false
	}
	pause := asideWaits[len(asideWaits)-1]
	if time.Since(start)+pause > heldFor {
		return false
	}
	time.Sleep(pause)
	return true
}

func tryStart(staged string) error {
	start := time.Now()
	for i := 0; ; i++ {
		err := canStart(staged)
		if err == nil || !waitHeld(i, err, start, heldOpen(err)) {
			return err
		}
	}
}

func moveIn(from, to string) error {
	start := time.Now()
	for i := 0; ; i++ {
		err := renameFile(from, to)
		if err == nil || !waitHeld(i, err, start, heldOpen(err)) {
			return err
		}
	}
}

func moveAside(exe string) (string, error) {
	var err error
	start := time.Now()
	for i := 0; ; i++ {
		old := nextOldName(exe)
		if err = renameFile(exe, old); err == nil {
			return old, nil
		}
		if i == 0 {
			_ = os.Chmod(exe, 0o755)
		}
		if !waitHeld(i, err, start, !errors.Is(err, fs.ErrNotExist)) {
			break
		}
	}
	switch {
	case heldOpen(err):
		return "", fmt.Errorf("无法移走当前 %s：正被其它程序（如杀毒软件或同步盘）占用，请稍后重试", filepath.Base(exe))
	case isPermissionErr(err):
		return "", fmt.Errorf("无权修改目录 %s 中的文件，请手工下载新版本覆盖", filepath.Dir(exe))
	default:
		return "", fmt.Errorf("无法移走当前 %s：%w", filepath.Base(exe), err)
	}
}

const maxSuffixAttempts = 1000

func nextSuffixedName(exe, suffix string) string {
	name := exe + suffix
	for n := 2; n <= maxSuffixAttempts; n++ {
		if _, err := os.Lstat(name); err != nil {
			return name
		}
		name = fmt.Sprintf("%s%s-%d", exe, suffix, n)
	}
	return fmt.Sprintf("%s%s-%d", exe, suffix, time.Now().UnixNano())
}

func nextOldName(exe string) string {
	return nextSuffixedName(exe, ".old")
}

func nextBlockedName(exe string) string {
	return nextSuffixedName(exe, ".blocked")
}

var launchFn = func(exe string, args, env []string) (<-chan struct{}, func(), error) {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return exited, func() { _ = cmd.Process.Kill() }, nil
}

func filterUpdateEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (strings.EqualFold(k, replacesEnv) || strings.EqualFold(k, startedEnv)) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// RelaunchBinary 分离启动新版 exe；若传入了 old 路径（Windows 移位替换后），则等待新进程报活，
// 启动失败或超时自动把 old 还原回 exe 并返回 *BlockedError。
func RelaunchBinary(exe, old string, args []string) error {
	env := append(filterUpdateEnv(os.Environ()), replacesEnv+"="+strconv.Itoa(os.Getpid()))
	if old != "" {
		return startChecked(exe, old, args, env)
	}
	_, _, err := launchFn(exe, args, env)
	return err
}

func startChecked(exe, old string, args, env []string) error {
	marker := makeMarkerPath(exe)
	defer os.Remove(marker)

	childEnv := append(append([]string(nil), env...), startedEnv+"="+marker)
	exited, kill, err := launchFn(exe, args, childEnv)
	if err == nil {
		err = awaitStarted(marker, exited, kill)
	}
	if err == nil {
		return nil
	}
	blocked := &BlockedError{Err: err, Policy: policyRefused(err)}
	if rerr := putBack(exe, old); rerr != nil {
		return errors.Join(blocked, rerr)
	}
	return blocked
}

func makeMarkerPath(exe string) string {
	for _, dir := range []string{os.TempDir(), filepath.Dir(exe)} {
		if f, err := os.CreateTemp(dir, fmt.Sprintf("lumen-started-%d-*", os.Getpid())); err == nil {
			name := f.Name()
			_ = f.Close()
			return name
		}
	}
	return filepath.Join(filepath.Dir(exe), fmt.Sprintf(".lumen-started-%d", os.Getpid()))
}

func awaitStarted(marker string, exited <-chan struct{}, kill func()) error {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(startWait)
	for {
		if markerWritten(marker) {
			return nil
		}
		select {
		case <-exited:
			if markerWritten(marker) {
				return nil
			}
			return errors.New("新版本启动后立即退出")
		case <-deadline:
			if markerWritten(marker) {
				return nil
			}
			if kill != nil {
				kill()
			}
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
			}
			return fmt.Errorf("新版本在 %s 内未能启动", startWait)
		case <-tick.C:
		}
	}
}

func markerWritten(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Size() > 0
}

func putBack(exe, old string) error {
	if fi, err := os.Stat(old); err == nil && fi.IsDir() {
		if bundleRoot, _, ok := AppBundleRoot(exe); ok {
			return putBackAppBundle(bundleRoot, old)
		}
	}
	var err error
	for i := 0; ; i++ {
		if err = removeFile(exe); err == nil || os.IsNotExist(err) {
			break
		}
		if err = renameFile(exe, nextBlockedName(exe)); err == nil {
			break
		}
		if i >= len(asideWaits) {
			return fmt.Errorf("无法移出无法启动的新版本 %s：%w", filepath.Base(exe), err)
		}
		time.Sleep(asideWaits[i])
	}
	if err := moveInFn(old, exe); err != nil {
		return fmt.Errorf("无法还原旧版本 %s：%w", filepath.Base(exe), err)
	}
	return nil
}

// AwaitPredecessor 在新进程 main() 最开头调用：先报活，再等待旧进程及 WebView2 子进程彻底退出。
func AwaitPredecessor() {
	reportStarted()
	pidStr := strings.TrimSpace(os.Getenv(replacesEnv))
	_ = os.Unsetenv(replacesEnv)
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return
	}
	awaitGone(pid)
}

func reportStarted() {
	p := strings.TrimSpace(os.Getenv(startedEnv))
	_ = os.Unsetenv(startedEnv)
	if p == "" {
		return
	}
	if err := os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		log.Printf("lumen update: 写启动报活文件失败：%v", err)
	}
}
