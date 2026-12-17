package uiconsole

// 桌面壳后台自更新状态机与 /api/update* 本机端点（设计
// docs/superpowers/specs/2026-12-17-lumen-self-update-design.md §5）。
//
// 所有 /api/update* 端点注册在 Console.local 中，位于 LoadAuth 之前分流，因此
// 未登录状态下同样可用；且仍受门卫（Host / Cookie·Token / Origin）保护。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
)

const (
	updateStateIdle        = "idle"
	updateStateChecking    = "checking"
	updateStateLatest      = "latest"
	updateStateFound       = "found"
	updateStateDownloading = "downloading"
	updateStateReady       = "ready"
	updateStateAvailable   = "available"
	updateStateBlocked     = "blocked"
	updateStateError       = "error"

	updateStuckSource      = "source"
	updateStuckNotWritable = "not-writable"

	updateRateWindow = 4 * time.Second
	updateRetryAfter = 30 * time.Minute
	updateCheckWait  = 30 * time.Second
)

var (
	updateBgInitialDelay = 5 * time.Second
	updateBgTickInterval = time.Minute
	updateQuitDelay      = 150 * time.Millisecond
)

// UpdateSettingsView 是 UpdateSnapshot.Settings 的 JSON 形态。
type UpdateSettingsView struct {
	AutoCheck    bool   `json:"autoCheck"`
	AutoDownload bool   `json:"autoDownload"`
	EveryMinutes int    `json:"everyMinutes"`
	Mirror       string `json:"mirror"`
	Proxy        string `json:"proxy"`
}

// UpdateSnapshot 是 GET /api/update（以及 check / settings 响应）的完整状态快照。
type UpdateSnapshot struct {
	State              string             `json:"state"`
	Current            string             `json:"current"`
	Commit             string             `json:"commit"`
	Latest             string             `json:"latest"`
	Notes              string             `json:"notes"`
	URL                string             `json:"url"`
	Size               int64              `json:"size"`
	Done               int64              `json:"done"`
	Total              int64              `json:"total"`
	Step               string             `json:"step"`
	Speed              int64              `json:"speed"`
	Stuck              string             `json:"stuck"`
	StuckDir           string             `json:"stuckDir"`
	Error              string             `json:"error"`
	Retry              bool               `json:"retry"`
	Network            bool               `json:"network"`
	Mirror             string             `json:"mirror"`
	Quiet              bool               `json:"quiet"`
	Restarting         bool               `json:"restarting"`
	ReplacedExternally bool               `json:"replacedExternally"`
	Blocked            *update.Blocked    `json:"blocked"`
	CheckedAt          int64              `json:"checkedAt"`
	Settings           UpdateSettingsView `json:"settings"`
}

type progMark struct {
	at   time.Time
	done int64
}

type shellUpdater struct {
	console *Console

	mu                 sync.Mutex
	state              string
	latest             *update.Release
	staged             string
	exe                string
	exeDir             string
	selfInfo           os.FileInfo
	dirStuck           string // 启动探测的目录可写性（"" | "not-writable"）
	stuck              string // 当前 available 原因（"" | "source" | "not-writable"）
	errMsg             string
	retry              bool
	network            bool
	mirror             string
	done               int64
	total              int64
	step               string
	rate               []progMark
	restarting         bool
	installing         bool
	replacedExternally bool
	installed          bool
	blocked            *update.Blocked
	checkedAt          time.Time
	lastFailedAt       time.Time
}

func newShellUpdater(c *Console) *shellUpdater {
	u := &shellUpdater{
		console: c,
		state:   updateStateIdle,
	}
	exe := strings.TrimSpace(c.opts.LumenPath)
	if exe == "" {
		if p, err := update.Executable(); err == nil {
			exe = p
		}
	}
	if exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		u.exe = exe
		u.exeDir = filepath.Dir(exe)
		u.selfInfo, _ = os.Stat(exe)
		if !update.Writable(u.exeDir) {
			u.dirStuck = updateStuckNotWritable
		}
	}
	u.blocked = update.ReadBlocked(c.opts.StateDir, c.opts.Version)
	return u
}

// start 启动后台定时检查协程（DisableAutoBg 为真时不启）。
func (u *shellUpdater) start(ctx context.Context) {
	if u.console.opts.DisableAutoBg {
		return
	}
	go func() {
		initTimer := time.NewTimer(updateBgInitialDelay)
		defer initTimer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
		}
		u.tick(ctx)

		ticker := time.NewTicker(updateBgTickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				u.tick(ctx)
			}
		}
	}()
}

// tick 每分钟评估一次外部替换探测、周期检查与自动下载/重试。
func (u *shellUpdater) tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	u.checkReplaced()

	settings := u.loadSettings()
	if !settings.UpdateAutoCheck() {
		return
	}

	now := u.console.opts.Now()
	u.mu.Lock()
	state := u.state
	checkedAt := u.checkedAt
	retry := u.retry
	lastFailedAt := u.lastFailedAt
	restarting := u.restarting
	installing := u.installing
	replaced := u.replacedExternally
	u.mu.Unlock()

	if restarting || installing || replaced || state == updateStateChecking || state == updateStateDownloading {
		return
	}

	every := time.Duration(settings.UpdateEveryMinutes()) * time.Minute
	dueByClock := checkedAt.IsZero() || now.Sub(checkedAt) >= every
	dueByAutoDownload := settings.UpdateAutoDownload() &&
		(state == updateStateFound ||
			(state == updateStateError && retry && !lastFailedAt.IsZero() && now.Sub(lastFailedAt) >= updateRetryAfter))

	if dueByClock || dueByAutoDownload {
		u.triggerCheck(ctx, false, false, true)
	}
}

func (u *shellUpdater) loadSettings() *client.Settings {
	if u.console.opts.LoadSettings == nil {
		return &client.Settings{}
	}
	s, err := u.console.opts.LoadSettings()
	if err != nil || s == nil {
		return &client.Settings{}
	}
	return s
}

func (u *shellUpdater) notifyReady(ver string) {
	if cb := u.console.opts.OnUpdateReady; cb != nil {
		go cb(ver)
	}
}

// lockedAbortCheck 报告异步检查/下载是否因外部替换、重启或安装中而应立即放弃回写。调用方须持有 u.mu。
func (u *shellUpdater) lockedAbortCheck() bool {
	return u.replacedExternally || u.restarting || u.installed || u.installing
}

// checkReplaced 探测磁盘 exe 是否被外部 CLI 替换；发现替换则转 ready 并置 replacedExternally=true。
func (u *shellUpdater) checkReplaced() bool {
	u.mu.Lock()
	if u.installed || u.restarting || u.installing {
		u.mu.Unlock()
		return false
	}
	if u.replacedExternally {
		u.state = updateStateReady
		u.mu.Unlock()
		return true
	}
	exe, selfInfo := u.exe, u.selfInfo
	u.mu.Unlock()

	if exe == "" || selfInfo == nil || !update.Replaced(exe, selfInfo) {
		return false
	}

	var shouldNotify bool
	var notifyVer string
	var replaced bool
	u.mu.Lock()
	if !u.installed && !u.restarting && !u.installing && !u.replacedExternally {
		wasReady := u.state == updateStateReady
		u.state = updateStateReady
		u.replacedExternally = true
		u.staged = ""
		u.errMsg = ""
		u.stuck = ""
		u.retry = false
		u.network = false
		u.mirror = ""
		if u.latest != nil {
			notifyVer = u.latest.Version
		}
		shouldNotify = !wasReady
	}
	replaced = u.replacedExternally
	u.mu.Unlock()

	if shouldNotify {
		u.notifyReady(notifyVer)
	}
	return replaced
}

// triggerCheck 发起一次异步检查（必要时接着下载）。若已在 checking/downloading/restarting/installing 或已外部替换则幂等忽略。
func (u *shellUpdater) triggerCheck(parentCtx context.Context, forceDownload, direct, byClock bool) bool {
	u.mu.Lock()
	if u.state == updateStateChecking || u.state == updateStateDownloading || u.restarting || u.installing || u.replacedExternally {
		u.mu.Unlock()
		return false
	}
	u.state = updateStateChecking
	u.errMsg = ""
	u.retry = false
	u.network = false
	u.mirror = ""
	u.step = ""
	u.rate = nil
	u.mu.Unlock()

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go u.runCheck(parentCtx, forceDownload, direct, byClock)
	return true
}

func (u *shellUpdater) runCheck(parentCtx context.Context, forceDownload, direct, byClock bool) {
	settings := u.loadSettings()

	reqCtx := parentCtx
	if proxy := settings.UpdateProxy(); proxy != "" {
		reqCtx = update.WithProxy(reqCtx, proxy)
	}
	if direct {
		reqCtx = update.WithMirror(reqCtx, "off")
	} else if mirror := settings.UpdateMirror(); mirror != "" {
		reqCtx = update.WithMirror(reqCtx, mirror)
	}

	latestCtx, cancel := context.WithTimeout(reqCtx, updateCheckWait)
	rel, err := u.console.opts.UpdateLatest(latestCtx)
	cancel()

	now := u.console.opts.Now()
	if err != nil || rel == nil {
		if err == nil {
			err = errors.New("未获取到有效的版本发布信息")
		}
		u.mu.Lock()
		if u.lockedAbortCheck() {
			u.mu.Unlock()
			return
		}
		u.checkedAt = now
		if u.staged != "" && u.latest != nil {
			// 已有已下载好的版本时不因单次查询失败丢失就绪状态
			u.state = updateStateReady
		} else {
			u.state = updateStateError
			u.errMsg = err.Error()
			u.retry = false
			u.network = update.Network(err)
			u.mirror = update.MirrorOf(err)
			u.lastFailedAt = now
		}
		u.mu.Unlock()
		return
	}

	// 检查阶段已完成，判断版本与本地条件
	cur := u.console.opts.Version
	u.mu.Lock()
	if u.lockedAbortCheck() {
		u.mu.Unlock()
		return
	}
	u.checkedAt = now
	if u.staged != "" && u.latest != nil && !update.Newer(rel.Version, u.latest.Version) {
		// 已暂存版本仍然是最新的，保留暂存并顺便刷新发布说明
		if strings.TrimSpace(u.latest.Notes) == "" && strings.TrimSpace(rel.Notes) != "" {
			cp := *u.latest
			cp.Notes = rel.Notes
			u.latest = &cp
		}
		u.state = updateStateReady
		u.mu.Unlock()
		return
	}
	u.latest = rel
	u.staged = ""
	u.done = 0
	u.total = 0
	u.stuck = ""
	u.blocked = nil

	if !update.Released(cur) {
		u.state = updateStateAvailable
		u.stuck = updateStuckSource
		u.mu.Unlock()
		return
	}
	if !update.Newer(rel.Version, cur) {
		u.state = updateStateLatest
		u.mu.Unlock()
		return
	}
	if u.dirStuck == updateStuckNotWritable {
		u.state = updateStateAvailable
		u.stuck = updateStuckNotWritable
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()

	// 若在检查期间磁盘 exe 已被外部 CLI 替换，直接切 ready，无需再下载
	if u.checkReplaced() {
		return
	}

	if byClock {
		if b := update.ReadBlocked(u.console.opts.StateDir, cur); b != nil &&
			update.NormalizeVersion(b.Version) == update.NormalizeVersion(rel.Version) {
			u.mu.Lock()
			if u.lockedAbortCheck() {
				u.mu.Unlock()
				return
			}
			u.state = updateStateBlocked
			u.blocked = b
			u.errMsg = b.Error
			u.mu.Unlock()
			return
		}
	}

	if !forceDownload && !settings.UpdateAutoDownload() {
		u.mu.Lock()
		if u.lockedAbortCheck() {
			u.mu.Unlock()
			return
		}
		u.state = updateStateFound
		u.mu.Unlock()
		return
	}

	// 进入下载阶段
	assetSize := releaseAssetSize(rel)
	u.mu.Lock()
	if u.lockedAbortCheck() {
		u.mu.Unlock()
		return
	}
	u.state = updateStateDownloading
	u.staged = ""
	u.done = 0
	u.total = assetSize
	u.step = update.StepDownload
	u.rate = nil
	u.mu.Unlock()

	dlCtx := update.WithProgress(reqCtx, func(done, total int64) {
		tNow := u.console.opts.Now()
		u.mu.Lock()
		if u.state == updateStateDownloading && !u.lockedAbortCheck() {
			u.done = done
			if total > 0 {
				u.total = total
			}
			u.rate = recordRate(u.rate, done, tNow)
		}
		u.mu.Unlock()
	})
	dlCtx = update.WithStep(dlCtx, func(step string) {
		u.mu.Lock()
		if u.state == updateStateDownloading && !u.lockedAbortCheck() {
			u.step = step
		}
		u.mu.Unlock()
	})

	staged, err := u.console.opts.UpdateStage(dlCtx, rel)
	if err != nil {
		if parentCtx.Err() != nil {
			u.mu.Lock()
			if !u.lockedAbortCheck() {
				u.state = updateStateIdle
			}
			u.mu.Unlock()
			return
		}
		log.Printf("lumen ui: 下载更新 %s 失败：%v", rel.Version, err)
		u.mu.Lock()
		if u.lockedAbortCheck() {
			u.mu.Unlock()
			return
		}
		u.state = updateStateError
		u.errMsg = err.Error()
		u.retry = true
		u.network = update.Network(err)
		u.mirror = update.MirrorOf(err)
		u.lastFailedAt = u.console.opts.Now()
		u.step = ""
		u.rate = nil
		u.mu.Unlock()
		return
	}

	if u.checkReplaced() {
		return
	}

	u.mu.Lock()
	if u.lockedAbortCheck() {
		u.mu.Unlock()
		return
	}
	u.state = updateStateReady
	u.staged = staged
	u.installed = false
	u.replacedExternally = false
	u.errMsg = ""
	u.retry = false
	u.network = false
	u.mirror = ""
	u.step = ""
	u.rate = nil
	if u.total > 0 && u.done < u.total {
		u.done = u.total
	}
	notifyVer := rel.Version
	u.mu.Unlock()

	u.notifyReady(notifyVer)
}

func (u *shellUpdater) snapshot() UpdateSnapshot {
	u.checkReplaced()

	settings := u.loadSettings()
	now := u.console.opts.Now()

	u.mu.Lock()
	snap := UpdateSnapshot{
		State:              u.state,
		Current:            u.console.opts.Version,
		Commit:             u.console.opts.Commit,
		Error:              u.errMsg,
		Retry:              u.retry,
		Network:            u.network,
		Mirror:             u.mirror,
		Restarting:         u.restarting,
		ReplacedExternally: u.replacedExternally,
		Settings: UpdateSettingsView{
			AutoCheck:    settings.UpdateAutoCheck(),
			AutoDownload: settings.UpdateAutoDownload(),
			EveryMinutes: settings.UpdateEveryMinutes(),
			Mirror:       settings.UpdateMirror(),
			Proxy:        settings.UpdateProxy(),
		},
	}
	if u.latest != nil {
		snap.Latest = u.latest.Version
		snap.Notes = u.latest.Notes
		snap.URL = u.latest.URL
		snap.Size = releaseAssetSize(u.latest)
	}
	if u.state == updateStateDownloading {
		snap.Done = u.done
		snap.Total = u.total
		snap.Step = u.step
		if u.step == update.StepDownload {
			snap.Speed = calcSpeed(u.rate, u.done, now)
		}
	} else if u.state == updateStateReady {
		snap.Done = u.done
		snap.Total = u.total
	}
	if u.state == updateStateAvailable {
		snap.Stuck = u.stuck
		if u.stuck == updateStuckNotWritable {
			snap.StuckDir = u.exeDir
		}
	}
	if u.blocked != nil {
		cp := *u.blocked
		snap.Blocked = &cp
	}
	if !u.checkedAt.IsZero() {
		snap.CheckedAt = u.checkedAt.UnixMilli()
	}
	u.mu.Unlock()

	if snap.Latest != "" {
		snap.Quiet = update.IsDismissed(u.console.opts.StateDir, snap.Latest, now)
	}
	return snap
}

func (u *shellUpdater) installOnQuit() {
	u.checkReplaced()

	u.mu.Lock()
	if u.state != updateStateReady || u.restarting || u.installing || u.installed || u.replacedExternally || u.staged == "" {
		u.mu.Unlock()
		return
	}
	staged := u.staged
	exe := u.exe
	ver := ""
	if u.latest != nil {
		ver = u.latest.Version
	}
	u.installing = true
	u.mu.Unlock()

	if _, err := u.console.opts.UpdateInstall(staged, exe); err != nil {
		log.Printf("lumen ui: 退出时顺手替换新版本失败：%v", err)
		var be *update.BlockedError
		if errors.As(err, &be) {
			b := update.NoteBlocked(u.console.opts.StateDir, ver, err)
			u.mu.Lock()
			u.state = updateStateBlocked
			u.blocked = &b
			u.staged = ""
			u.installed = false
			u.installing = false
			u.errMsg = err.Error()
			u.mu.Unlock()
			return
		}
		_, statErr := os.Stat(staged)
		u.mu.Lock()
		u.installing = false
		u.errMsg = err.Error()
		if statErr != nil {
			u.staged = ""
			u.state = updateStateError
			u.retry = true
			u.lastFailedAt = u.console.opts.Now()
		}
		u.mu.Unlock()
		return
	}

	u.mu.Lock()
	u.installed = true
	u.staged = ""
	u.installing = false
	u.mu.Unlock()
}

func releaseAssetSize(rel *update.Release) int64 {
	if rel == nil {
		return 0
	}
	if a, ok := rel.CurrentAsset(); ok {
		return a.Size
	}
	return 0
}

func recordRate(marks []progMark, done int64, now time.Time) []progMark {
	if n := len(marks); n > 0 && done < marks[n-1].done {
		marks = nil
	}
	if n := len(marks); n > 0 && now.Sub(marks[n-1].at) < 200*time.Millisecond {
		return marks
	}
	i := 0
	for i+1 < len(marks) && now.Sub(marks[i+1].at) >= updateRateWindow {
		i++
	}
	if i > 0 {
		marks = append([]progMark(nil), marks[i:]...)
	}
	return append(marks, progMark{at: now, done: done})
}

func calcSpeed(marks []progMark, done int64, now time.Time) int64 {
	for _, m := range marks {
		d := now.Sub(m.at)
		if d <= updateRateWindow+time.Second {
			if d < 200*time.Millisecond || done <= m.done {
				return 0
			}
			return int64(float64(done-m.done) / d.Seconds())
		}
	}
	return 0
}

// ─── /api/update* HTTP Handlers ──────────────────────────────────────────────

func (c *Console) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Download bool `json:"download"`
		Direct   bool `json:"direct"`
	}
	if r.Body != nil {
		data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "读取请求体失败")
			return
		}
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &req); err != nil {
				writeErr(w, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
	}
	bgCtx := c.bgCtx
	if bgCtx == nil {
		bgCtx = context.Background()
	}
	c.updater.checkReplaced()
	c.updater.triggerCheck(bgCtx, req.Download, req.Direct, false)
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateDismiss(w http.ResponseWriter, _ *http.Request) {
	c.updater.mu.Lock()
	ver := ""
	if c.updater.latest != nil {
		ver = c.updater.latest.Version
	}
	c.updater.mu.Unlock()

	if ver != "" {
		if err := update.NoteDismissed(c.opts.StateDir, ver, c.opts.Now()); err != nil {
			writeErrDetail(w, http.StatusInternalServerError, "dismiss_failed", "保存更新忽略记录失败："+err.Error())
			return
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (c *Console) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoCheck    *bool   `json:"autoCheck"`
		AutoDownload *bool   `json:"autoDownload"`
		EveryMinutes *int    `json:"everyMinutes"`
		Mirror       *string `json:"mirror"`
		Proxy        *string `json:"proxy"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if req.EveryMinutes != nil && !client.ValidUpdateEvery(*req.EveryMinutes) {
		writeErrDetail(w, http.StatusBadRequest, "bad_every_minutes", "检查周期只允许 30、60、360 或 1440 分钟")
		return
	}
	if req.Mirror != nil {
		m := strings.TrimSpace(*req.Mirror)
		if m != "" {
			if err := update.CheckMirrorURL(m); err != nil {
				writeErrDetail(w, http.StatusBadRequest, "bad_mirror", err.Error())
				return
			}
		}
	}
	if req.Proxy != nil {
		p := strings.TrimSpace(*req.Proxy)
		if p != "" {
			if err := update.CheckProxy(p); err != nil {
				writeErrDetail(w, http.StatusBadRequest, "bad_proxy", err.Error())
				return
			}
		}
	}

	settings, err := c.loadSettingsOr500(w)
	if err != nil {
		return
	}
	if settings.Update == nil {
		settings.Update = &client.UpdateSettings{}
	}
	if req.AutoCheck != nil {
		v := *req.AutoCheck
		settings.Update.AutoCheck = &v
	}
	if req.AutoDownload != nil {
		v := *req.AutoDownload
		settings.Update.AutoDownload = &v
	}
	if req.EveryMinutes != nil {
		settings.Update.EveryMinutes = *req.EveryMinutes
	}
	if req.Mirror != nil {
		settings.Update.Mirror = strings.TrimSpace(*req.Mirror)
	}
	if req.Proxy != nil {
		p := strings.TrimSpace(*req.Proxy)
		if strings.EqualFold(p, "direct") {
			p = "direct"
		}
		settings.Update.Proxy = p
	}
	if !c.saveSettings(w, settings) {
		return
	}
	writeJSON(w, c.updater.snapshot())
}

func (c *Console) handleUpdateRestart(w http.ResponseWriter, _ *http.Request) {
	u := c.updater
	u.checkReplaced()

	u.mu.Lock()
	if u.restarting || u.installing {
		u.mu.Unlock()
		writeErrDetail(w, http.StatusConflict, "restart_in_progress", "正在重启更新中，请稍候")
		return
	}
	if u.state != updateStateReady || (!u.replacedExternally && !u.installed && u.staged == "") {
		u.mu.Unlock()
		writeErrDetail(w, http.StatusConflict, "not_ready", "当前没有已就绪的新版本可供重启")
		return
	}
	u.restarting = true
	staged := u.staged
	exe := u.exe
	replaced := u.replacedExternally
	installed := u.installed
	ver := ""
	if u.latest != nil {
		ver = u.latest.Version
	}
	u.mu.Unlock()

	// 1. 记录并优雅停止运行中的后台采集（watcher）
	watcherWasRunning := c.watcherRunning()
	if watcherWasRunning {
		if c.opts.StopWatcher == nil {
			u.mu.Lock()
			u.restarting = false
			u.mu.Unlock()
			writeErrDetail(w, http.StatusInternalServerError, "stop_watcher_failed", "后台采集正在运行且缺少停止通道，无法执行更新重启")
			return
		}
		if err := c.opts.StopWatcher(); err != nil {
			u.mu.Lock()
			u.restarting = false
			u.errMsg = "停止后台采集失败：" + err.Error()
			u.mu.Unlock()
			writeErrDetail(w, http.StatusInternalServerError, "stop_watcher_failed", "停止后台采集失败："+err.Error())
			return
		}
	}

	restoreWatcher := func() {
		if watcherWasRunning && c.opts.StartWatcher != nil {
			if err := c.opts.StartWatcher(); err != nil {
				log.Printf("lumen ui: 更新失败后恢复后台采集失败：%v", err)
			}
		}
	}

	// 2. 若磁盘 exe 尚未被外部替换也尚未安装，执行换入
	var oldPath string
	if !replaced && !installed {
		var err error
		oldPath, err = c.opts.UpdateInstall(staged, exe)
		if err != nil {
			restoreWatcher()
			var be *update.BlockedError
			if errors.As(err, &be) {
				b := update.NoteBlocked(c.opts.StateDir, ver, err)
				u.mu.Lock()
				u.state = updateStateBlocked
				u.blocked = &b
				u.staged = ""
				u.errMsg = err.Error()
				u.restarting = false
				u.mu.Unlock()
				writeErrDetail(w, http.StatusInternalServerError, "update_blocked", err.Error())
				return
			}
			_, statErr := os.Stat(staged)
			u.mu.Lock()
			u.errMsg = err.Error()
			u.restarting = false
			if statErr != nil {
				u.staged = ""
				u.state = updateStateError
				u.retry = true
				u.lastFailedAt = c.opts.Now()
			}
			u.mu.Unlock()
			writeErrDetail(w, http.StatusInternalServerError, "update_install_failed", err.Error())
			return
		}
		u.mu.Lock()
		u.installed = true
		u.staged = ""
		u.mu.Unlock()
	}

	// 3. 拉起新进程（若传了 oldPath，内部负责等待报活并在失败时回滚旧 exe）
	if err := c.opts.UpdateRelaunch(exe, oldPath); err != nil {
		restoreWatcher()
		var be *update.BlockedError
		if errors.As(err, &be) {
			b := update.NoteBlocked(c.opts.StateDir, ver, err)
			u.mu.Lock()
			u.state = updateStateBlocked
			u.blocked = &b
			u.staged = ""
			u.installed = false
			u.errMsg = err.Error()
			u.restarting = false
			u.mu.Unlock()
			writeErrDetail(w, http.StatusInternalServerError, "update_blocked", err.Error())
			return
		}
		u.mu.Lock()
		u.errMsg = err.Error()
		u.restarting = false
		u.mu.Unlock()
		writeErrDetail(w, http.StatusInternalServerError, "update_relaunch_failed", err.Error())
		return
	}

	// 4. 全部成功：先回 200，再异步延迟退出当前壳
	writeJSON(w, map[string]bool{"ok": true})
	if quit := c.opts.QuitForUpdate; quit != nil {
		go func() {
			time.Sleep(updateQuitDelay)
			quit()
		}()
	}
}
