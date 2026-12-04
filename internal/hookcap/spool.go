package hookcap

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Spool 是 hook 事件的本地暂存（设计 §4）：<dir>/events.jsonl 追加写，
// 锁忙时退化为 events.pending-*.jsonl 侧文件（整行一份），读侧合并去重。
// drain 消费成功后 Consume 重写主文件——spool 是队列，不是档案，不设压缩。
type Spool struct {
	Dir string
}

const (
	spoolFile     = "events.jsonl"
	lockFile      = "events.jsonl.lock"
	lockAttempts  = 10
	lockWait      = 25 * time.Millisecond
	staleLockAge  = 2 * time.Second // 锁文件比这还老 = 持有者已死，接管
	pendingPrefix = "events.pending-"
)

// ErrSpoolBusy：Consume 拿不到锁。drain 下一轮再来，事件不丢。
var ErrSpoolBusy = errors.New("hookcap: spool busy")

func (s Spool) mainPath() string { return filepath.Join(s.Dir, spoolFile) }
func (s Spool) lockPath() string { return filepath.Join(s.Dir, lockFile) }

// Append 追加一条事件。锁忙时整行写进独立的 pending 侧文件（O_EXCL 文件名含
// pid+纳秒，并发写者各得一份）；目录不存在时创建。任何失败都返回错误——调用方
// （lumen hook）吞掉它保证 exit 0。
func (s Spool) Append(ev Event) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	release, busy, err := s.acquire()
	if err != nil {
		return err
	}
	if !busy {
		defer release()
		f, err := os.OpenFile(s.mainPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.Write(line)
		return err
	}
	// 锁忙：退化为侧文件。同进程写者 pid 相同、Windows 时间戳精度粗，
	// 文件名必须带序号并用 O_EXCL 落盘，碰撞重试——否则并发下会互相覆盖丢事件。
	for attempt := 0; ; attempt++ {
		pending := filepath.Join(s.Dir, fmt.Sprintf("%s%d-%d-%d.jsonl", pendingPrefix, os.Getpid(), time.Now().UnixNano(), attempt))
		f, err := os.OpenFile(pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, werr := f.Write(line)
			cerr := f.Close()
			if werr != nil {
				return werr
			}
			return cerr
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if attempt > 100 {
			return fmt.Errorf("spool: cannot create a unique pending file in %s", s.Dir)
		}
	}
}

// acquire 拿排他锁（O_EXCL 建锁文件）。busy=true 表示等待后仍拿不到且锁不像死锁，
// 调用方走侧文件路径（release 为 nil）。
func (s Spool) acquire() (release func(), busy bool, err error) {
	for i := 0; i < lockAttempts; i++ {
		f, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			return func() { os.Remove(s.lockPath()) }, false, nil
		}
		// Windows：os.Remove 后紧接的同名 O_EXCL create 会拿到 ERROR_ACCESS_DENIED
		// （映射为 ErrPermission 而非 ErrExist）——锁竞争的常态，按「有人持有」重试。
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) {
			return nil, false, err
		}
		time.Sleep(lockWait)
	}
	// 重试耗尽：锁文件比 staleLockAge 还老 = 持有者已死（进程被杀不会清锁），接管一次。
	if info, statErr := os.Stat(s.lockPath()); statErr == nil && time.Since(info.ModTime()) > staleLockAge {
		os.Remove(s.lockPath())
		f, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			return func() { os.Remove(s.lockPath()) }, false, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, false, err
		}
	}
	return nil, true, nil
}

// ReadAll 读全部事件（主文件 + 侧文件），按 At 稳定排序、按 (tool,sessionId,kind,at) 去重。
// 损坏行跳过（append 写中断的残行），不影响其余事件。
func (s Spool) ReadAll() ([]Event, error) {
	paths, err := s.allPaths()
	if err != nil {
		return nil, err
	}
	return parseEvents(paths)
}

// Consume 在锁内重写主文件、只保留 keep=true 的事件，并删除已折叠的侧文件。
// 拿不到锁返回 ErrSpoolBusy——drain 下一轮再来，事件不丢。
func (s Spool) Consume(keep func(Event) bool) error {
	release, busy, err := s.acquire()
	if err != nil {
		return err
	}
	if busy {
		return ErrSpoolBusy
	}
	defer release()
	events, err := s.ReadAll()
	if err != nil {
		return err
	}
	var buf []byte
	for _, ev := range events {
		if !keep(ev) {
			continue
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf = append(append(buf, b...), '\n')
	}
	tmp := s.mainPath() + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.mainPath()); err != nil {
		return err
	}
	paths, err := s.pendingPaths()
	if err != nil {
		return err
	}
	for _, p := range paths {
		os.Remove(p)
	}
	return nil
}

func (s Spool) allPaths() ([]string, error) {
	paths := []string{s.mainPath()}
	pending, err := s.pendingPaths()
	if err != nil {
		return nil, err
	}
	return append(paths, pending...), nil
}

func (s Spool) pendingPaths() ([]string, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), pendingPrefix) && strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, filepath.Join(s.Dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// parseEvents 是全部读路径共用的解析：坏行跳过，排序去重。
func parseEvents(paths []string) ([]Event, error) {
	seen := map[string]bool{}
	var out []Event
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var ev Event
			if json.Unmarshal([]byte(line), &ev) != nil || ev.Tool == "" || ev.Kind == "" {
				continue
			}
			k := ev.key()
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out, nil
}
