package uiconsole

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
)

func sampleRelease(ver string) *update.Release {
	return &update.Release{
		Version: ver,
		Tag:     "v" + ver,
		Notes:   "## 更新内容\n- 修复若干问题",
		URL:     "https://github.com/AI-lumina/lumen/releases/tag/v" + ver,
		Assets: map[string]update.Asset{
			"lumen-v" + ver + "-win64.zip": {
				Name:   "lumen-v" + ver + "-win64.zip",
				URL:    "https://github.com/AI-lumina/lumen/releases/download/v" + ver + "/lumen-v" + ver + "-win64.zip",
				Size:   1024 * 1024,
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			"lumen-v" + ver + "-linux-amd64.zip": {
				Name:   "lumen-v" + ver + "-linux-amd64.zip",
				URL:    "https://github.com/AI-lumina/lumen/releases/download/v" + ver + "/lumen-v" + ver + "-linux-amd64.zip",
				Size:   1024 * 1024,
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			"lumen-v" + ver + "-darwin-arm64.zip": {
				Name:   "lumen-v" + ver + "-darwin-arm64.zip",
				URL:    "https://github.com/AI-lumina/lumen/releases/download/v" + ver + "/lumen-v" + ver + "-darwin-arm64.zip",
				Size:   1024 * 1024,
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			"lumen-v" + ver + "-darwin-amd64.zip": {
				Name:   "lumen-v" + ver + "-darwin-amd64.zip",
				URL:    "https://github.com/AI-lumina/lumen/releases/download/v" + ver + "/lumen-v" + ver + "-darwin-amd64.zip",
				Size:   1024 * 1024,
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
	}
}

func makeFakeExe(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "lumen.exe")
	if err := os.WriteFile(p, []byte("fake-lumen-v0.2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return p
}

func getUpdateSnapshot(t *testing.T, f *fixture) UpdateSnapshot {
	t.Helper()
	code, data, _ := f.do(t, http.MethodGet, "/api/update", nil, true)
	if code != http.StatusOK {
		t.Fatalf("GET /api/update 期望 200，得到 %d：%s", code, data)
	}
	var snap UpdateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("解析 UpdateSnapshot 失败：%v（body=%s）", err, data)
	}
	return snap
}

func waitUpdateState(t *testing.T, f *fixture, want string) UpdateSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last UpdateSnapshot
	for {
		last = getUpdateSnapshot(t, f)
		if last.State == want {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待更新状态 %q 超时，最后快照：%+v", want, last)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestUpdateCheckDownloadReadyAndDismissUnauthenticated(t *testing.T) {
	f := newFixture(t)
	// 确保未登录（LoadAuth 返回 ErrNoToken）
	f.authErr = client.ErrNoToken

	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	if err := os.WriteFile(stagedFile, []byte("fake-lumen-v0.3.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	latestGate := make(chan struct{})
	stageGate := make(chan struct{})
	readyCh := make(chan string, 2)

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.Commit = "abc1234"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			<-latestGate
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			<-stageGate
			return stagedFile, nil
		}
		o.OnUpdateReady = func(ver string) {
			readyCh <- ver
		}
	})

	// 初始应为 idle
	initSnap := getUpdateSnapshot(t, f)
	if initSnap.State != "idle" || initSnap.Current != "v0.2.0" || initSnap.Commit != "abc1234" {
		t.Fatalf("初始快照异常：%+v", initSnap)
	}

	// 未登录状态下触发检查（允许空请求体）
	code, data, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/update/check 期望 200，得到 %d：%s", code, data)
	}
	var checkSnap UpdateSnapshot
	if err := json.Unmarshal(data, &checkSnap); err != nil {
		t.Fatal(err)
	}
	if checkSnap.State != "checking" {
		t.Fatalf("触发检查后应立即处于 checking，得到 %q", checkSnap.State)
	}

	// 放行 Latest，进入 downloading
	close(latestGate)
	dlSnap := waitUpdateState(t, f, "downloading")
	if dlSnap.Latest != "0.3.0" || dlSnap.URL == "" || dlSnap.Notes == "" {
		t.Fatalf("downloading 快照缺少发布元数据：%+v", dlSnap)
	}

	// 放行 Stage，进入 ready
	close(stageGate)
	readySnap := waitUpdateState(t, f, "ready")
	if readySnap.Quiet {
		t.Fatal("未 dismiss 前 quiet 应为 false")
	}
	if readySnap.CheckedAt == 0 {
		t.Fatal("checkedAt 应已记录")
	}

	select {
	case v := <-readyCh:
		if v != "0.3.0" {
			t.Fatalf("OnUpdateReady 期望 0.3.0，得到 %q", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 OnUpdateReady 回调超时")
	}

	// dismiss 置 quiet=true
	code, data, _ = f.do(t, http.MethodPost, "/api/update/dismiss", nil, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/update/dismiss 期望 200，得到 %d：%s", code, data)
	}
	afterDismiss := getUpdateSnapshot(t, f)
	if !afterDismiss.Quiet {
		t.Fatalf("dismiss 后 quiet 应为 true：%+v", afterDismiss)
	}
	if afterDismiss.Done <= 0 || afterDismiss.Total <= 0 {
		t.Fatalf("ready 态 done/total 应大于 0：%+v", afterDismiss)
	}

	// ready 态再次触发同版本检查：恢复 ready 且不丢失已下载的 done/total
	code, _, _ = f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("ready 态复检期望 200，得到 %d", code)
	}
	recheckSnap := waitUpdateState(t, f, "ready")
	if recheckSnap.Done != afterDismiss.Done || recheckSnap.Total != afterDismiss.Total {
		t.Fatalf("ready 态复检不应清零 done/total：before=(%d,%d) after=(%d,%d)",
			afterDismiss.Done, afterDismiss.Total, recheckSnap.Done, recheckSnap.Total)
	}
}

func TestUpdateManualDownloadWhenAutoDownloadOff(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	// 关闭自动下载
	autoDL := false
	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.Update = &client.UpdateSettings{AutoDownload: &autoDL}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	var stageCalls atomic.Int32
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			stageCalls.Add(1)
			return stagedFile, nil
		}
	})

	// 普通检查：停在 found，不触发下载
	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", map[string]any{}, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	found := waitUpdateState(t, f, "found")
	if found.Latest != "0.3.0" || found.Size <= 0 {
		t.Fatalf("found 状态缺少版本或大小：%+v", found)
	}
	if stageCalls.Load() != 0 {
		t.Fatalf("autoDownload=false 时不应自动下载，stageCalls=%d", stageCalls.Load())
	}

	// 显式传 download=true 完成下载
	code, _, _ = f.do(t, http.MethodPost, "/api/update/check", map[string]any{"download": true}, true)
	if code != http.StatusOK {
		t.Fatalf("download check 失败：%d", code)
	}
	ready := waitUpdateState(t, f, "ready")
	if ready.Latest != "0.3.0" || stageCalls.Load() != 1 {
		t.Fatalf("显式下载应到达 ready 且 stageCalls=1，得到 %+v calls=%d", ready, stageCalls.Load())
	}
}

func TestUpdateDevBuildReportsSourceStuck(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))

	var stageCalls atomic.Int32
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "dev"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			stageCalls.Add(1)
			return "", errors.New("不应下载")
		}
	})

	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	snap := waitUpdateState(t, f, "available")
	if snap.Stuck != "source" || snap.Latest != "0.3.0" {
		t.Fatalf("开发构建应得到 available + stuck=source，得到 %+v", snap)
	}
	if stageCalls.Load() != 0 {
		t.Fatalf("开发构建不应调用 UpdateStage，calls=%d", stageCalls.Load())
	}
}

func TestUpdateNotWritableDirReportsStuck(t *testing.T) {
	f := newFixture(t)
	// 指向不存在的目录：update.Writable 返回 false
	nonExistentExe := filepath.Join(t.TempDir(), "missing-dir", "lumen.exe")

	f.start(t, func(o *Opts) {
		o.LumenPath = nonExistentExe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
	})

	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	snap := waitUpdateState(t, f, "available")
	if snap.Stuck != "not-writable" || snap.StuckDir == "" {
		t.Fatalf("不可写目录应得到 available + stuck=not-writable + stuckDir，得到 %+v", snap)
	}
}

func TestUpdateMirrorErrorAndDirectRetry(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	// 配置镜像前缀
	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.Update = &client.UpdateSettings{Mirror: "https://mirror.example.com/"}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	var sawDirect atomic.Bool
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			if update.MirrorExplicitOff(ctx) {
				sawDirect.Store(true)
				return stagedFile, nil
			}
			m := update.MirrorOfContext(ctx)
			return "", &update.MirrorError{
				Mirror: m,
				Err:    &update.NetError{File: "lumen.zip", Err: errors.New("connection reset")},
			}
		}
	})

	// 首次经镜像失败
	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	errSnap := waitUpdateState(t, f, "error")
	if errSnap.Mirror != "https://mirror.example.com/" || !errSnap.Retry || !errSnap.Network || errSnap.Error == "" {
		t.Fatalf("镜像失败快照异常：%+v", errSnap)
	}

	// 带 direct=true 重试成功
	code, _, _ = f.do(t, http.MethodPost, "/api/update/check", map[string]any{"direct": true}, true)
	if code != http.StatusOK {
		t.Fatalf("direct retry 失败：%d", code)
	}
	readySnap := waitUpdateState(t, f, "ready")
	if !sawDirect.Load() || readySnap.Mirror != "" || readySnap.Error != "" {
		t.Fatalf("direct 重试应成功切 ready 且清空错误，sawDirect=%v snap=%+v", sawDirect.Load(), readySnap)
	}
}

func TestUpdateExternalReplaceDetected(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))

	readyCh := make(chan string, 2)
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.OnUpdateReady = func(ver string) {
			readyCh <- ver
		}
	})

	// 初始为 idle
	snap := getUpdateSnapshot(t, f)
	if snap.State != "idle" || snap.ReplacedExternally {
		t.Fatalf("初始快照异常：%+v", snap)
	}

	// 模拟外部 CLI 替换了磁盘上的 exe（改变大小与时间）
	if err := os.WriteFile(exe, []byte("externally-replaced-lumen-binary-v0.3.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	after := getUpdateSnapshot(t, f)
	if after.State != "ready" || !after.ReplacedExternally {
		t.Fatalf("外部替换后应自动切 ready + replacedExternally=true，得到 %+v", after)
	}

	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("外部替换探测未触发 OnUpdateReady 回调")
	}

	// 外部替换后再触发检查，不能被覆盖成 checking 卡死，必须保持 ready + replacedExternally=true
	code, data, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("外部替换后 POST /api/update/check 期望 200，得到 %d：%s", code, data)
	}
	var afterCheck UpdateSnapshot
	if err := json.Unmarshal(data, &afterCheck); err != nil {
		t.Fatal(err)
	}
	if afterCheck.State != "ready" || !afterCheck.ReplacedExternally {
		t.Fatalf("外部替换后再检查应保持 ready + replacedExternally=true，得到 %+v", afterCheck)
	}
	// 再次查询确认不会异步变成 checking 或其它状态
	time.Sleep(50 * time.Millisecond)
	finalSnap := getUpdateSnapshot(t, f)
	if finalSnap.State != "ready" || !finalSnap.ReplacedExternally {
		t.Fatalf("外部替换后最终快照应保持 ready + replacedExternally=true，得到 %+v", finalSnap)
	}
}

func TestUpdateSettingsValidationAndPersistence(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
	})

	// 1. 非法周期返回 400
	code, data, _ := f.do(t, http.MethodPost, "/api/update/settings", map[string]any{
		"everyMinutes": 45,
	}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("非法周期应返回 400，得到 %d：%s", code, data)
	}

	// 2. 非 https 镜像返回 400
	code, data, _ = f.do(t, http.MethodPost, "/api/update/settings", map[string]any{
		"mirror": "http://insecure.example.com/",
	}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("非 https 镜像应返回 400，得到 %d：%s", code, data)
	}

	// 3. 非法代理返回 400
	code, data, _ = f.do(t, http.MethodPost, "/api/update/settings", map[string]any{
		"proxy": "ftp://127.0.0.1:21",
	}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("非法代理应返回 400，得到 %d：%s", code, data)
	}

	// 4. 合法配置保存成功并返回最新快照
	code, data, _ = f.do(t, http.MethodPost, "/api/update/settings", map[string]any{
		"autoCheck":    false,
		"autoDownload": false,
		"everyMinutes": 60,
		"mirror":       "https://ghfast.top/",
		"proxy":        "http://127.0.0.1:7890",
	}, true)
	if code != http.StatusOK {
		t.Fatalf("合法配置应返回 200，得到 %d：%s", code, data)
	}
	var snap UpdateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Settings.AutoCheck || snap.Settings.AutoDownload ||
		snap.Settings.EveryMinutes != 60 ||
		snap.Settings.Mirror != "https://ghfast.top/" ||
		snap.Settings.Proxy != "http://127.0.0.1:7890" {
		t.Fatalf("返回快照中的设置未生效：%+v", snap.Settings)
	}

	// 确认已落盘到 settings.json
	loaded, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.UpdateAutoCheck() || loaded.UpdateAutoDownload() ||
		loaded.UpdateEveryMinutes() != 60 ||
		loaded.UpdateMirror() != "https://ghfast.top/" ||
		loaded.UpdateProxy() != "http://127.0.0.1:7890" {
		t.Fatalf("settings.json 持久化内容不符：%+v", loaded.Update)
	}

	// 5. proxy 为 "DIRECT"（大小写不敏感）时校验通过并归一为小写 "direct"
	code, data, _ = f.do(t, http.MethodPost, "/api/update/settings", map[string]any{
		"proxy": " DIRECT ",
	}, true)
	if code != http.StatusOK {
		t.Fatalf("proxy=DIRECT 应返回 200，得到 %d：%s", code, data)
	}
	var directSnap UpdateSnapshot
	if err := json.Unmarshal(data, &directSnap); err != nil {
		t.Fatal(err)
	}
	if directSnap.Settings.Proxy != "direct" {
		t.Fatalf("proxy=DIRECT 快照应归一为 direct，得到 %q", directSnap.Settings.Proxy)
	}
	loaded, err = client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.UpdateProxy() != "direct" {
		t.Fatalf("proxy=DIRECT 持久化应归一为 direct，得到 %q", loaded.UpdateProxy())
	}
}

func TestUpdateRestartSuccessOrder(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	var mu sync.Mutex
	var steps []string
	record := func(s string) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	}
	quitCh := make(chan struct{}, 1)

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			record("stop_watcher")
			return nil
		}
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			return stagedFile, nil
		}
		o.UpdateInstall = func(staged, target string) (string, error) {
			if staged != stagedFile || target != exe {
				t.Errorf("UpdateInstall 参数不符：staged=%q target=%q", staged, target)
			}
			record("install")
			return exe + ".old", nil
		}
		o.UpdateRelaunch = func(target, old string) error {
			if target != exe || old != exe+".old" {
				t.Errorf("UpdateRelaunch 参数不符：target=%q old=%q", target, old)
			}
			record("relaunch")
			return nil
		}
		o.QuitForUpdate = func() {
			record("quit")
			quitCh <- struct{}{}
		}
	})

	// 未就绪时 restart 返回 409
	code, _, _ := f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusConflict {
		t.Fatalf("idle 态 restart 应返回 409，得到 %d", code)
	}

	// 先下载就绪
	code, _, _ = f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")

	// 执行重启
	code, data, _ := f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/update/restart 期望 200，得到 %d：%s", code, data)
	}

	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 QuitForUpdate 调用超时")
	}

	mu.Lock()
	gotSteps := slices.Clone(steps)
	mu.Unlock()
	wantSteps := []string{"stop_watcher", "install", "relaunch", "quit"}
	if !slices.Equal(gotSteps, wantSteps) {
		t.Fatalf("重启步骤顺序不符：期望 %v，得到 %v", wantSteps, gotSteps)
	}
}

func TestUpdateRestartBlockedRollback(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	var stopCalls, startCalls, quitCalls atomic.Int32
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			return nil
		}
		o.StartWatcher = func() error {
			startCalls.Add(1)
			return nil
		}
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			return stagedFile, nil
		}
		o.UpdateInstall = func(staged, target string) (string, error) {
			return exe + ".old", nil
		}
		o.UpdateRelaunch = func(target, old string) error {
			return &update.BlockedError{Err: errors.New("smart app control"), Policy: true}
		}
		o.QuitForUpdate = func() {
			quitCalls.Add(1)
		}
	})

	// 下载就绪
	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")

	// 重启被策略拦阻
	code, data, _ := f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusInternalServerError {
		t.Fatalf("BlockedError 重启应返回 500，得到 %d：%s", code, data)
	}
	if stopCalls.Load() != 1 || startCalls.Load() != 1 || quitCalls.Load() != 0 {
		t.Fatalf("回滚调用计数不符：stop=%d start=%d quit=%d", stopCalls.Load(), startCalls.Load(), quitCalls.Load())
	}

	snap := getUpdateSnapshot(t, f)
	if snap.State != "blocked" || snap.Restarting || snap.Blocked == nil || snap.Blocked.Version != "0.3.0" || !snap.Blocked.Policy {
		t.Fatalf("拦阻后快照异常：%+v", snap)
	}

	// 验证落盘了 update-blocked.json
	if b := update.ReadBlocked(f.stateDir, "v0.2.0"); b == nil || b.Version != "0.3.0" {
		t.Fatalf("未落盘 update-blocked.json：%+v", b)
	}

	// 后台时钟检查命中拦阻记录时应留在 blocked
	f.console.updater.triggerCheck(context.Background(), false, false, true)
	waitUpdateState(t, f, "blocked")

	// 手动检查允许再试一次并重新进入 ready
	code, _, _ = f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("手动重试 check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")
}

func TestUpdateInstallOnQuitIdempotent(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	var installCalls atomic.Int32
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			return stagedFile, nil
		}
		o.UpdateInstall = func(staged, target string) (string, error) {
			installCalls.Add(1)
			return exe + ".old", nil
		}
	})

	// idle 态退出不执行替换
	f.console.InstallUpdateOnQuit()
	if installCalls.Load() != 0 {
		t.Fatalf("idle 态不应调用 UpdateInstall，calls=%d", installCalls.Load())
	}

	// 下载到 ready
	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")

	// 连续调用两次 InstallUpdateOnQuit，应只执行一次 UpdateInstall（幂等）
	f.console.InstallUpdateOnQuit()
	f.console.InstallUpdateOnQuit()
	if installCalls.Load() != 1 {
		t.Fatalf("InstallUpdateOnQuit 应幂等只调用一次 UpdateInstall，calls=%d", installCalls.Load())
	}
}

func TestUpdateProgressStepAndSpeed(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	var marks []progMark
	marks = recordRate(marks, 1024*1024, now)
	marks = recordRate(marks, 3*1024*1024, now.Add(2*time.Second))
	speed := calcSpeed(marks, 3*1024*1024, now.Add(2*time.Second))
	if speed != 1024*1024 {
		t.Fatalf("期望速率 1 MiB/s，得到 %d", speed)
	}
	// 停滞超过滑动窗口 + 1s 后速率应归零
	if stalled := calcSpeed(marks, 3*1024*1024, now.Add(8*time.Second)); stalled != 0 {
		t.Fatalf("停滞后速率应为 0，得到 %d", stalled)
	}
}

func TestUpdateRestartSkipsInstallWhenReplacedExternally(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))

	var installCalls, relaunchCalls atomic.Int32
	quitCh := make(chan struct{}, 1)

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateInstall = func(staged, target string) (string, error) {
			installCalls.Add(1)
			return "", nil
		}
		o.UpdateRelaunch = func(target, old string) error {
			if old != "" {
				t.Errorf("外部替换重启时 old 应为空，得到 %q", old)
			}
			relaunchCalls.Add(1)
			return nil
		}
		o.QuitForUpdate = func() {
			quitCh <- struct{}{}
		}
	})

	// 模拟外部 CLI 替换磁盘 exe
	if err := os.WriteFile(exe, []byte("externally-replaced-v0.3.0-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	snap := getUpdateSnapshot(t, f)
	if snap.State != "ready" || !snap.ReplacedExternally {
		t.Fatalf("外部替换状态异常：%+v", snap)
	}

	// 退出顺手替换也应跳过
	f.console.InstallUpdateOnQuit()
	if installCalls.Load() != 0 {
		t.Fatalf("外部替换态不应调用 UpdateInstall，calls=%d", installCalls.Load())
	}

	// 重启应直接拉起新进程而不调用 UpdateInstall
	code, data, _ := f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusOK {
		t.Fatalf("外部替换态 restart 期望 200，得到 %d：%s", code, data)
	}
	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 QuitForUpdate 超时")
	}
	if installCalls.Load() != 0 || relaunchCalls.Load() != 1 {
		t.Fatalf("外部替换重启调用计数不符：install=%d relaunch=%d", installCalls.Load(), relaunchCalls.Load())
	}
}

func TestUpdateBackgroundTickAutoDownloadAndRetry(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	var stageAttempts atomic.Int32
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.Now = nowFn
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			if stageAttempts.Add(1) == 1 {
				return "", &update.NetError{File: "lumen.zip", Err: errors.New("eof")}
			}
			return stagedFile, nil
		}
	})

	// 第 1 次 tick（首次未检）触发检查并下载失败进入 error + retry=true
	f.console.updater.tick(context.Background())
	errSnap := waitUpdateState(t, f, "error")
	if !errSnap.Retry {
		t.Fatalf("下载失败后 retry 应为 true：%+v", errSnap)
	}

	// 未满 30 分钟时 tick 不应重试
	advance(10 * time.Minute)
	f.console.updater.tick(context.Background())
	if stageAttempts.Load() != 1 {
		t.Fatalf("未满 30 分钟不应重试，stageAttempts=%d", stageAttempts.Load())
	}

	// 满 30 分钟后 tick 自动重试并成功到达 ready
	advance(21 * time.Minute)
	f.console.updater.tick(context.Background())
	waitUpdateState(t, f, "ready")
	if stageAttempts.Load() != 2 {
		t.Fatalf("满 30 分钟后应自动重试，stageAttempts=%d", stageAttempts.Load())
	}
}

func TestUpdateRestartConflictWhileInstallOnQuitRunning(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	installStarted := make(chan struct{})
	installRelease := make(chan struct{})
	var installCalls atomic.Int32

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			return stagedFile, nil
		}
		o.UpdateInstall = func(staged, target string) (string, error) {
			installCalls.Add(1)
			close(installStarted)
			<-installRelease
			return exe + ".old", nil
		}
		o.UpdateRelaunch = func(target, old string) error {
			t.Error("并发 restart 应被 409 拒绝，不应调用 UpdateRelaunch")
			return nil
		}
	})

	// 下载到 ready
	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")

	// 异步触发 InstallUpdateOnQuit 并阻塞在 UpdateInstall 内
	doneQuit := make(chan struct{})
	go func() {
		f.console.InstallUpdateOnQuit()
		close(doneQuit)
	}()
	select {
	case <-installStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 InstallUpdateOnQuit 进入 UpdateInstall 超时")
	}

	// 阻塞期间并发调用 POST /api/update/restart 必须返回 409
	code, data, _ := f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusConflict {
		t.Fatalf("InstallUpdateOnQuit 运行期间并发 restart 期望 409，得到 %d：%s", code, data)
	}

	// 放行 InstallUpdateOnQuit
	close(installRelease)
	select {
	case <-doneQuit:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 InstallUpdateOnQuit 完成超时")
	}
	if installCalls.Load() != 1 {
		t.Fatalf("UpdateInstall 应只调用一次，calls=%d", installCalls.Load())
	}
}

func TestUpdateStageFinishAfterExternalReplaceDoesNotOverwrite(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	stageStarted := make(chan struct{})
	stageRelease := make(chan struct{})

	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			close(stageStarted)
			<-stageRelease
			return stagedFile, nil
		}
	})

	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	select {
	case <-stageStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("等待进入 UpdateStage 超时")
	}

	// 下载阻塞期间，磁盘上的 exe 被外部 CLI 替换
	if err := os.WriteFile(exe, []byte("externally-replaced-during-stage-v0.3.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 探测一次确认进入外部替换态
	midSnap := getUpdateSnapshot(t, f)
	if midSnap.State != "ready" || !midSnap.ReplacedExternally {
		t.Fatalf("外部替换后应立即进入 ready + replacedExternally=true：%+v", midSnap)
	}

	// 放行旧的 UpdateStage，不得覆盖 replacedExternally 或写回 staged
	close(stageRelease)
	time.Sleep(60 * time.Millisecond)

	// 在调用 getUpdateSnapshot（会再次触发 checkReplaced）前直接校验内存态，确保 runCheck 守卫生效
	f.console.updater.mu.Lock()
	gotState := f.console.updater.state
	gotReplaced := f.console.updater.replacedExternally
	gotStaged := f.console.updater.staged
	f.console.updater.mu.Unlock()
	if gotState != "ready" || !gotReplaced || gotStaged != "" {
		t.Fatalf("UpdateStage 放行后内存态被覆盖：state=%q replaced=%v staged=%q", gotState, gotReplaced, gotStaged)
	}

	finalSnap := getUpdateSnapshot(t, f)
	if finalSnap.State != "ready" || !finalSnap.ReplacedExternally {
		t.Fatalf("UpdateStage 放行后应仍保持 ready + replacedExternally=true：%+v", finalSnap)
	}
}

func TestUpdateInstallFailureChecksMissingStagedFile(t *testing.T) {
	f := newFixture(t)
	exe := makeFakeExe(t, filepath.Join(f.home, "bin"))
	stagedFile := filepath.Join(t.TempDir(), "lumen.exe.new")
	_ = os.WriteFile(stagedFile, []byte("new-bin"), 0o755)

	var deleteStaged atomic.Bool
	f.start(t, func(o *Opts) {
		o.LumenPath = exe
		o.Version = "v0.2.0"
		o.DisableAutoBg = true
		o.UpdateLatest = func(ctx context.Context) (*update.Release, error) {
			return sampleRelease("0.3.0"), nil
		}
		o.UpdateStage = func(ctx context.Context, rel *update.Release) (string, error) {
			return stagedFile, nil
		}
		o.UpdateInstall = func(staged, target string) (string, error) {
			if deleteStaged.Load() {
				_ = os.Remove(staged)
			}
			return "", errors.New("sharing violation")
		}
	})

	code, _, _ := f.do(t, http.MethodPost, "/api/update/check", nil, true)
	if code != http.StatusOK {
		t.Fatalf("check 失败：%d", code)
	}
	waitUpdateState(t, f, "ready")

	// 1. 失败但 staged 仍在：保持 ready，允许稍后重试
	code, _, _ = f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusInternalServerError {
		t.Fatalf("install 失败应返回 500，得到 %d", code)
	}
	snap1 := getUpdateSnapshot(t, f)
	if snap1.State != "ready" || snap1.Restarting {
		t.Fatalf("staged 仍在时失败应保持 ready，得到 %+v", snap1)
	}

	// 2. 失败且 staged 已被移除：切到 error + retry=true 并清空 staged
	deleteStaged.Store(true)
	code, _, _ = f.do(t, http.MethodPost, "/api/update/restart", nil, true)
	if code != http.StatusInternalServerError {
		t.Fatalf("install 失败应返回 500，得到 %d", code)
	}
	snap2 := getUpdateSnapshot(t, f)
	if snap2.State != "error" || !snap2.Retry || snap2.Restarting {
		t.Fatalf("staged 已丢失时失败应转 error + retry=true，得到 %+v", snap2)
	}
}
