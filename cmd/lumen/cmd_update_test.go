package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lumen/internal/client"
	"lumen/internal/uiconsole"
	"lumen/internal/update"
)

func updateTestEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(dir, "cfg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "localappdata"))
	return dir
}

func saveUpdateHooks(t *testing.T) {
	t.Helper()
	origLatest := updateLatestFn
	origStage := updateStageFn
	origInstall := updateInstallFn
	origVersion := currentVersionFn
	origExe := updateExecutableFn
	origRunning := updateWatcherRunningFn
	origStop := updateStopWatcherFn
	origStart := updateStartWatcherFn
	t.Cleanup(func() {
		updateLatestFn = origLatest
		updateStageFn = origStage
		updateInstallFn = origInstall
		currentVersionFn = origVersion
		updateExecutableFn = origExe
		updateWatcherRunningFn = origRunning
		updateStopWatcherFn = origStop
		updateStartWatcherFn = origStart
	})
}

func TestCmdUpdateAutoMirrorProxySettings(t *testing.T) {
	updateTestEnv(t)

	// 默认查看不报错
	if err := cmdUpdate([]string{"auto"}); err != nil {
		t.Fatalf("update auto 默认查看失败：%v", err)
	}
	if err := cmdUpdate([]string{"mirror"}); err != nil {
		t.Fatalf("update mirror 默认查看失败：%v", err)
	}
	if err := cmdUpdate([]string{"proxy"}); err != nil {
		t.Fatalf("update proxy 默认查看失败：%v", err)
	}

	// 修改 auto：off / notify / 1h
	if err := cmdUpdate([]string{"auto", "off", "notify", "1h"}); err != nil {
		t.Fatalf("update auto 设置失败：%v", err)
	}
	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.UpdateAutoCheck() {
		t.Fatal("AutoCheck 应为 false")
	}
	if s.UpdateAutoDownload() {
		t.Fatal("AutoDownload 应为 false")
	}
	if got := s.UpdateEveryMinutes(); got != 60 {
		t.Fatalf("EveryMinutes = %d，期望 60", got)
	}

	// 再改回 on / download / 24h
	if err := cmdUpdate([]string{"auto", "on", "download", "24h"}); err != nil {
		t.Fatalf("update auto 改回失败：%v", err)
	}
	s, err = client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.UpdateAutoCheck() || !s.UpdateAutoDownload() || s.UpdateEveryMinutes() != 1440 {
		t.Fatalf("auto 改回后不符合预期：check=%v download=%v every=%d", s.UpdateAutoCheck(), s.UpdateAutoDownload(), s.UpdateEveryMinutes())
	}

	// auto 非法参数拒绝
	if err := cmdUpdate([]string{"auto", "15m"}); err == nil {
		t.Fatal("auto 非法周期 15m 应报错")
	}
	if err := cmdUpdate([]string{"auto", "bogus"}); err == nil {
		t.Fatal("auto 未知参数应报错")
	}

	// mirror 设置、非法拒绝（包括 http://，持久化要求 https://）、off 清理
	if err := cmdUpdate([]string{"mirror", "ftp://bad.example/"}); err == nil {
		t.Fatal("mirror 非法协议应报错")
	}
	if err := cmdUpdate([]string{"mirror", "http://mirror.example.com/"}); err == nil {
		t.Fatal("mirror 持久化应拒绝非 https:// 地址")
	}
	if err := cmdUpdate([]string{"mirror", "https://ghfast.top/"}); err != nil {
		t.Fatalf("mirror 设置失败：%v", err)
	}
	s, _ = client.LoadSettings()
	if got := s.UpdateMirror(); got != "https://ghfast.top/" {
		t.Fatalf("UpdateMirror = %q，期望 https://ghfast.top/", got)
	}
	if err := cmdUpdate([]string{"mirror", "off"}); err != nil {
		t.Fatalf("mirror off 失败：%v", err)
	}
	s, _ = client.LoadSettings()
	if got := s.UpdateMirror(); got != "" {
		t.Fatalf("mirror off 后应为空，实际 %q", got)
	}
	if err := cmdUpdate([]string{"mirror", "a", "b"}); err == nil {
		t.Fatal("mirror 多余参数应报错")
	}

	// proxy 设置、direct、非法拒绝（含凭据脱敏）、off 清理
	err = cmdUpdate([]string{"proxy", "ftp://alice:s3cr3t@127.0.0.1:7890"})
	if err == nil {
		t.Fatal("proxy 非法协议应报错")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "alice") {
		t.Fatalf("proxy 报错泄露了凭据：%v", err)
	}
	if err := cmdUpdate([]string{"proxy", "http://127.0.0.1:7890"}); err != nil {
		t.Fatalf("proxy 设置失败：%v", err)
	}
	s, _ = client.LoadSettings()
	if got := s.UpdateProxy(); got != "http://127.0.0.1:7890" {
		t.Fatalf("UpdateProxy = %q，期望 http://127.0.0.1:7890", got)
	}
	if err := cmdUpdate([]string{"proxy", "direct"}); err != nil {
		t.Fatalf("proxy direct 失败：%v", err)
	}
	s, _ = client.LoadSettings()
	if got := s.UpdateProxy(); got != "direct" {
		t.Fatalf("UpdateProxy = %q，期望 direct", got)
	}
	if err := cmdUpdate([]string{"proxy", "off"}); err != nil {
		t.Fatalf("proxy off 失败：%v", err)
	}
	s, _ = client.LoadSettings()
	if got := s.UpdateProxy(); got != "" {
		t.Fatalf("proxy off 后应为空，实际 %q", got)
	}
	if err := cmdUpdate([]string{"proxy", "a", "b"}); err == nil {
		t.Fatal("proxy 多余参数应报错")
	}
}

func TestCmdUpdateCheckAndRefuseDevBuild(t *testing.T) {
	updateTestEnv(t)
	saveUpdateHooks(t)

	currentVersionFn = func() string { return "dev" }
	updateLatestFn = func(context.Context) (*update.Release, error) {
		return &update.Release{Version: "0.3.0", URL: "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0"}, nil
	}
	stageCalled := false
	updateStageFn = func(context.Context, *update.Release) (string, error) {
		stageCalled = true
		return "", nil
	}

	// check 模式允许 dev 构建并返回 nil
	if err := cmdUpdate([]string{"check"}); err != nil {
		t.Fatalf("dev 构建 check 应成功：%v", err)
	}
	if stageCalled {
		t.Fatal("check 模式不应触发下载")
	}

	// 实际更新必须拒绝覆盖 dev 构建
	err := cmdUpdate(nil)
	if err == nil {
		t.Fatal("dev 构建执行实际更新应返回错误拒绝覆盖")
	}
	if stageCalled {
		t.Fatal("dev 构建拒绝覆盖时不应触发下载")
	}
}

func TestCmdUpdateUpToDate(t *testing.T) {
	updateTestEnv(t)
	saveUpdateHooks(t)

	currentVersionFn = func() string { return "0.3.0" }
	updateLatestFn = func(context.Context) (*update.Release, error) {
		return &update.Release{Version: "0.3.0", URL: "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0"}, nil
	}
	stageCalled := false
	installCalled := false
	updateStageFn = func(context.Context, *update.Release) (string, error) {
		stageCalled = true
		return "", nil
	}
	updateInstallFn = func(string, string) (string, error) {
		installCalled = true
		return "", nil
	}

	if err := cmdUpdate(nil); err != nil {
		t.Fatalf("已是最新时应返回 nil：%v", err)
	}
	if stageCalled || installCalled {
		t.Fatalf("已是最新时不应下载或替换：stage=%v install=%v", stageCalled, installCalled)
	}
}

func TestCmdUpdateSuccessRestartsWatcher(t *testing.T) {
	dir := updateTestEnv(t)
	saveUpdateHooks(t)

	exePath := filepath.Join(dir, "lumen.exe")
	if err := os.WriteFile(exePath, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(dir, "lumen.exe.new")

	// 在 settings.json 写一条镜像和代理，测试 --mirror off / --proxy off 能正确覆盖。
	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.Update = &client.UpdateSettings{
		Mirror: "https://ghfast.top/",
		Proxy:  "http://127.0.0.1:7890",
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	var order []string
	var startedExe string
	var gotMirrorOff bool
	var gotProxy string

	currentVersionFn = func() string { return "0.2.0" }
	updateExecutableFn = func() (string, error) { return exePath, nil }
	updateLatestFn = func(ctx context.Context) (*update.Release, error) {
		gotMirrorOff = update.MirrorExplicitOff(ctx)
		gotProxy = update.ProxyOfContext(ctx)
		return &update.Release{Version: "0.3.0", URL: "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0"}, nil
	}
	updateStageFn = func(ctx context.Context, rel *update.Release) (string, error) {
		order = append(order, "stage:"+rel.Version)
		return stagedPath, nil
	}
	updateInstallFn = func(staged, exe string) (string, error) {
		if staged != stagedPath || exe != exePath {
			t.Fatalf("install 参数不对：staged=%q exe=%q", staged, exe)
		}
		order = append(order, "install")
		return exe + ".old", nil
	}
	updateWatcherRunningFn = func() bool { return true }
	updateStopWatcherFn = func() error {
		order = append(order, "stop-watcher")
		return nil
	}
	updateStartWatcherFn = func(exe string) error {
		startedExe = exe
		order = append(order, "start-watcher")
		return nil
	}

	if err := cmdUpdate([]string{"--mirror", "off", "--proxy", "off"}); err != nil {
		t.Fatalf("update 执行失败：%v", err)
	}

	wantOrder := []string{"stage:0.3.0", "install", "stop-watcher", "start-watcher"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("执行顺序 = %v，期望 %v", order, wantOrder)
	}
	if startedExe != exePath {
		t.Fatalf("新拉起的 watcher exe = %q，期望 %q", startedExe, exePath)
	}
	if !gotMirrorOff {
		t.Fatal("--mirror off 应显式设置 MirrorExplicitOff")
	}
	if gotProxy != "" {
		t.Fatalf("--proxy off 应绕过 settings 中的代理，实际 ctx proxy=%q", gotProxy)
	}
}

func TestParseUpdateFlags(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCheck  bool
		wantMirror string
		wantMSet   bool
		wantProxy  string
		wantPSet   bool
		wantErr    bool
		noLeak     string
	}{
		{
			name: "无参数",
			args: nil,
		},
		{
			name:      "仅 check",
			args:      []string{"check"},
			wantCheck: true,
		},
		{
			name:       "空格写法",
			args:       []string{"check", "--mirror", "https://ghfast.top/", "--proxy", "http://127.0.0.1:7890"},
			wantCheck:  true,
			wantMirror: "https://ghfast.top/",
			wantMSet:   true,
			wantProxy:  "http://127.0.0.1:7890",
			wantPSet:   true,
		},
		{
			name:       "等号写法与 off/direct",
			args:       []string{"--mirror=off", "--proxy=direct", "check"},
			wantCheck:  true,
			wantMirror: "off",
			wantMSet:   true,
			wantProxy:  "direct",
			wantPSet:   true,
		},
		{
			name:      "proxy off",
			args:      []string{"--proxy=off"},
			wantProxy: "off",
			wantPSet:  true,
		},
		{
			name:    "mirror 缺失值",
			args:    []string{"--mirror"},
			wantErr: true,
		},
		{
			name:    "proxy 缺失值",
			args:    []string{"--proxy"},
			wantErr: true,
		},
		{
			name:    "mirror 等号空值",
			args:    []string{"--mirror="},
			wantErr: true,
		},
		{
			name:    "proxy 非法 URL 脱敏报错",
			args:    []string{"--proxy", "ftp://bob:topsecret@127.0.0.1:7890"},
			wantErr: true,
			noLeak:  "topsecret",
		},
		{
			name:    "mirror 非法 URL 脱敏报错",
			args:    []string{"--mirror=ftp://bob:mysecret@mirror.example/"},
			wantErr: true,
			noLeak:  "mysecret",
		},
		{
			name:    "未知 flag",
			args:    []string{"--unknown"},
			wantErr: true,
		},
		{
			name:    "未知位置参数",
			args:    []string{"foo"},
			wantErr: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseUpdateFlags(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseUpdateFlags(%v) 应报错", c.args)
				}
				if c.noLeak != "" && strings.Contains(err.Error(), c.noLeak) {
					t.Fatalf("错误信息泄露敏感字段 %q：%v", c.noLeak, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseUpdateFlags(%v) 意外报错：%v", c.args, err)
			}
			if got.checkOnly != c.wantCheck ||
				got.mirror != c.wantMirror || got.mirrorSet != c.wantMSet ||
				got.proxy != c.wantProxy || got.proxySet != c.wantPSet {
				t.Fatalf("parseUpdateFlags(%v) = %+v，期望 check=%v mirror=%q(%v) proxy=%q(%v)",
					c.args, got, c.wantCheck, c.wantMirror, c.wantMSet, c.wantProxy, c.wantPSet)
			}
		})
	}
}

func TestBuildUIRelaunchArgs(t *testing.T) {
	cases := []struct {
		name        string
		browser     bool
		noOpen      bool
		addr        string
		defaultAddr string
		want        []string
	}{
		{
			name:        "桌面形态默认参数",
			browser:     false,
			noOpen:      false,
			addr:        "127.0.0.1:0",
			defaultAddr: "127.0.0.1:0",
			want:        []string{"ui", "--detach-child"},
		},
		{
			name:        "桌面形态保留非默认 addr 与 no-open",
			browser:     false,
			noOpen:      true,
			addr:        "127.0.0.1:18888",
			defaultAddr: "127.0.0.1:0",
			want:        []string{"ui", "--detach-child", "--addr", "127.0.0.1:18888", "--no-open"},
		},
		{
			name:        "浏览器形态默认参数",
			browser:     true,
			noOpen:      false,
			addr:        "127.0.0.1:0",
			defaultAddr: "127.0.0.1:0",
			want:        []string{"ui", "--browser"},
		},
		{
			name:        "浏览器形态保留非默认 addr 与 no-open",
			browser:     true,
			noOpen:      true,
			addr:        "127.0.0.1:19999",
			defaultAddr: "127.0.0.1:0",
			want:        []string{"ui", "--browser", "--addr", "127.0.0.1:19999", "--no-open"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := buildUIRelaunchArgs(c.browser, c.noOpen, c.addr, c.defaultAddr)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("buildUIRelaunchArgs = %v，期望 %v", got, c.want)
			}
		})
	}
}

func TestRunBrowserConsoleShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	opts := uiconsole.Opts{
		Addr:          "127.0.0.1:0",
		StateDir:      t.TempDir(),
		DisableAutoBg: true,
		OnReady: func(string) {
			close(ready)
			cancel()
		},
	}
	if err := runBrowserConsole(ctx, opts); err != nil {
		t.Fatalf("runBrowserConsole 正常取消应返回 nil：%v", err)
	}
	<-ready
}

func TestCmdUpdateInheritsSettingsAndDirectProxy(t *testing.T) {
	updateTestEnv(t)
	saveUpdateHooks(t)

	s, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.Update = &client.UpdateSettings{
		Mirror: "https://ghfast.top/",
		Proxy:  "http://127.0.0.1:7890",
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	var gotMirror, gotProxy string
	currentVersionFn = func() string { return "0.2.0" }
	updateLatestFn = func(ctx context.Context) (*update.Release, error) {
		gotMirror = update.MirrorOfContext(ctx)
		gotProxy = update.ProxyOfContext(ctx)
		return &update.Release{Version: "0.3.0", URL: "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0"}, nil
	}

	// 未传 flag 时应继承 settings.json 的 mirror 与 proxy
	if err := cmdUpdate([]string{"check"}); err != nil {
		t.Fatalf("check 继承 settings 失败：%v", err)
	}
	if gotMirror != "https://ghfast.top/" || gotProxy != "http://127.0.0.1:7890" {
		t.Fatalf("继承结果不符：mirror=%q proxy=%q", gotMirror, gotProxy)
	}

	// --proxy direct 应覆盖 settings.json 中的代理，但保留 settings.json 的 mirror
	if err := cmdUpdate([]string{"check", "--proxy", "direct"}); err != nil {
		t.Fatalf("check --proxy direct 失败：%v", err)
	}
	if gotMirror != "https://ghfast.top/" || gotProxy != "direct" {
		t.Fatalf("--proxy direct 结果不符：mirror=%q proxy=%q", gotMirror, gotProxy)
	}
}

func TestCmdUpdateWatcherRestartFailureDoesNotRollback(t *testing.T) {
	cases := []struct {
		name     string
		stopErr  error
		startErr error
		wantSeq  []string
	}{
		{
			name:    "停旧 watcher 失败不回滚替换",
			stopErr: errors.New("stop timeout"),
			wantSeq: []string{"stage", "install", "stop"},
		},
		{
			name:     "拉起新 watcher 失败不回滚替换",
			startErr: errors.New("exec failed"),
			wantSeq:  []string{"stage", "install", "stop", "start"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := updateTestEnv(t)
			saveUpdateHooks(t)

			exePath := filepath.Join(dir, "lumen.exe")
			if err := os.WriteFile(exePath, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}

			var seq []string
			currentVersionFn = func() string { return "0.2.0" }
			updateExecutableFn = func() (string, error) { return exePath, nil }
			updateLatestFn = func(context.Context) (*update.Release, error) {
				return &update.Release{Version: "0.3.0"}, nil
			}
			updateStageFn = func(context.Context, *update.Release) (string, error) {
				seq = append(seq, "stage")
				return filepath.Join(dir, "lumen.exe.new"), nil
			}
			updateInstallFn = func(staged, exe string) (string, error) {
				seq = append(seq, "install")
				if err := os.WriteFile(exe, []byte("new-v0.3.0"), 0o755); err != nil {
					return "", err
				}
				return exe + ".old", nil
			}
			updateWatcherRunningFn = func() bool { return true }
			updateStopWatcherFn = func() error {
				seq = append(seq, "stop")
				return c.stopErr
			}
			updateStartWatcherFn = func(string) error {
				seq = append(seq, "start")
				return c.startErr
			}

			if err := cmdUpdate(nil); err != nil {
				t.Fatalf("watcher 重启失败不应让已完成的更新报错：%v", err)
			}
			if !reflect.DeepEqual(seq, c.wantSeq) {
				t.Fatalf("顺序 = %v，期望 %v", seq, c.wantSeq)
			}
			got, err := os.ReadFile(exePath)
			if err != nil || string(got) != "new-v0.3.0" {
				t.Fatalf("新版本不应被回滚：got=%q err=%v", got, err)
			}
		})
	}
}

func TestDownloadSpeedAndProgressLine(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var marks []downloadRateMark

	// 首次采样不足 200ms，不计算速率
	marks = recordDownloadRate(marks, 512*1024, t0)
	if got := calcDownloadSpeed(marks, 512*1024, t0.Add(100*time.Millisecond)); got != 0 {
		t.Fatalf("不足 200ms 时速率应为 0，得到 %d", got)
	}

	// 2 秒内增加 6.4 MiB -> 3.2 MiB/s
	const mb = int64(1024 * 1024)
	wantSpeed := mb * 32 / 10
	done2s := 512*1024 + wantSpeed*2
	marks = recordDownloadRate(marks, done2s, t0.Add(2*time.Second))
	speed := calcDownloadSpeed(marks, done2s, t0.Add(2*time.Second))
	if speed != wantSpeed {
		t.Fatalf("滑动窗口速率 = %d，期望 %d", speed, wantSpeed)
	}
	if got := formatDownloadSpeed(speed); got != "3.2 MB/s" {
		t.Fatalf("formatDownloadSpeed(%d) = %q，期望 3.2 MB/s", speed, got)
	}
	if got := formatDownloadSpeed(512 * 1024); got != "512.0 KB/s" {
		t.Fatalf("formatDownloadSpeed(512KiB) = %q，期望 512.0 KB/s", got)
	}
	if got := formatDownloadSpeed(500); got != "500 B/s" {
		t.Fatalf("formatDownloadSpeed(500) = %q，期望 500 B/s", got)
	}

	// 停滞超过窗口 + 1s 后速率归零
	if stalled := calcDownloadSpeed(marks, done2s, t0.Add(8*time.Second)); stalled != 0 {
		t.Fatalf("停滞后速率应归零，得到 %d", stalled)
	}

	// 重试导致 done 回退时清空旧样本
	marks = recordDownloadRate(marks, 100*1024, t0.Add(3*time.Second))
	if len(marks) != 1 {
		t.Fatalf("done 回退后应重置样本，len=%d", len(marks))
	}

	// 进度行：已知总大小 + 有效速率
	lineWithSpeed := formatProgressLine("0.3.0", 5*mb, 10*mb, wantSpeed)
	wantWithSpeed := "正在下载 v0.3.0：50.0%（5.00 / 10.00 MB） 3.2 MB/s"
	if lineWithSpeed != wantWithSpeed {
		t.Fatalf("formatProgressLine(with speed) = %q，期望 %q", lineWithSpeed, wantWithSpeed)
	}

	// 进度行：已知总大小 + 无有效速率
	lineNoSpeed := formatProgressLine("0.3.0", 5*mb, 10*mb, 0)
	wantNoSpeed := "正在下载 v0.3.0：50.0%（5.00 / 10.00 MB）"
	if lineNoSpeed != wantNoSpeed {
		t.Fatalf("formatProgressLine(no speed) = %q，期望 %q", lineNoSpeed, wantNoSpeed)
	}

	// 进度行：未知总大小 + 有效速率
	lineUnknownTotal := formatProgressLine("0.3.0", 5*mb, 0, wantSpeed)
	wantUnknownTotal := "正在下载 v0.3.0：5.00 MB 3.2 MB/s"
	if lineUnknownTotal != wantUnknownTotal {
		t.Fatalf("formatProgressLine(unknown total) = %q，期望 %q", lineUnknownTotal, wantUnknownTotal)
	}
}
