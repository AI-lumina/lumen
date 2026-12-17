package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	blockedFileName   = "update-blocked.json"
	dismissedFileName = "update-dismissed.json"
	DismissWindow     = 24 * time.Hour
)

// BlockedError 表示新版本在当前机器上无法启动（如 Smart App Control 拦截或启动超时）。
type BlockedError struct {
	Err    error
	Policy bool
}

func (e *BlockedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Policy {
		if e.Err == nil {
			return "Windows 阻止了新版本启动：可能受到 Smart App Control 或应用控制策略拦截，请前往 GitHub 发布页手工下载运行"
		}
		return "Windows 阻止了新版本启动（" + e.Err.Error() + "）：可能受到 Smart App Control 或应用控制策略拦截，请前往 GitHub 发布页手工下载运行"
	}
	if e.Err == nil {
		return "新版本无法启动（已自动回滚旧版本）"
	}
	return "新版本无法启动（已自动回滚旧版本）：" + e.Err.Error()
}

func (e *BlockedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Blocked 是落盘在 stateDir/update-blocked.json 的拦截记录。
type Blocked struct {
	Version string    `json:"version"`
	Error   string    `json:"error"`
	Policy  bool      `json:"policy,omitempty"`
	At      time.Time `json:"at"`
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	var renameErr error
	for attempt := range 5 {
		if renameErr = os.Rename(tmp, path); renameErr == nil {
			return nil
		}
		if attempt < 4 {
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
	}
	_ = os.Remove(tmp)
	return renameErr
}

// NoteBlocked 记录某版本在本机无法启动，自动检查将不再重复下载该版本。
func NoteBlocked(stateDir, ver string, err error) Blocked {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	b := Blocked{Version: NormalizeVersion(ver), Error: errMsg, At: time.Now()}
	var be *BlockedError
	if errors.As(err, &be) && be != nil {
		if be.Err != nil {
			b.Error = be.Err.Error()
		}
		b.Policy = be.Policy
	}
	if stateDir != "" {
		_ = writeJSONAtomic(filepath.Join(stateDir, blockedFileName), b)
	}
	return b
}

// ReadBlocked 读取拦阻记录；若当前运行版本已追上或超过它，则自动删除并返回 nil。
func ReadBlocked(stateDir, current string) *Blocked {
	if stateDir == "" {
		return nil
	}
	p := filepath.Join(stateDir, blockedFileName)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var b Blocked
	if json.Unmarshal(data, &b) != nil || parseSemver(b.Version) == nil {
		_ = os.Remove(p)
		return nil
	}
	if parseSemver(current) == nil {
		return nil
	}
	if !Newer(b.Version, current) {
		_ = os.Remove(p)
		return nil
	}
	return &b
}

// ClearBlocked 清除拦阻记录。
func ClearBlocked(stateDir string) {
	if stateDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(stateDir, blockedFileName))
}

type dismissedRecord struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

// NoteDismissed 记录用户暂忽略某版本的顶栏胶囊提示。
func NoteDismissed(stateDir, ver string, now time.Time) error {
	if stateDir == "" {
		return nil
	}
	return writeJSONAtomic(filepath.Join(stateDir, dismissedFileName), dismissedRecord{
		Version: NormalizeVersion(ver),
		At:      now,
	})
}

// IsDismissed 报告 ver 的顶栏胶囊在 now 时刻是否仍处于 24h 静默期内。
func IsDismissed(stateDir, ver string, now time.Time) bool {
	wantVer := NormalizeVersion(ver)
	if stateDir == "" || wantVer == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(stateDir, dismissedFileName))
	if err != nil {
		return false
	}
	var rec dismissedRecord
	if json.Unmarshal(data, &rec) != nil {
		return false
	}
	recVer := NormalizeVersion(rec.Version)
	if recVer == "" || wantVer != recVer {
		return false
	}
	d := now.Sub(rec.At)
	return !rec.At.IsZero() && d >= 0 && d < DismissWindow
}
