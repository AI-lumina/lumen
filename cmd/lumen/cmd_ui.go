// cmdUi 实现 `lumen ui`：完整的 lumen 客户端——登录与登录后的全部业务都在壳里
// 完成，不走服务器网页（设计
// docs/superpowers/specs/2026-12-05-lumen-desktop-shell-design.md）。
//
//	lumen ui [--addr 127.0.0.1:0] [--no-open] [--browser]
//
// 壳 = 本机界面服务（internal/uiconsole：同一份 React 界面 + 设备侧端点 + 到服务器
// 的代理）+ 一个呈现它的窗口。两种形态由构建标签决定（presentUI 按标签二选一）：
//
//   - 默认构建：浏览器模式——本机界面服务（回环 + 随机令牌）就绪后，打印入口 URL
//     并自动打开（Edge/Chrome --app 独立窗口，否则系统默认浏览器），Ctrl+C 退出；
//   - -tags wails：桌面窗口 + 系统托盘——同一个本机界面服务，Wails 窗口直接导航
//     到入口 URL；点击关闭按钮隐藏到系统托盘，从托盘菜单「退出」或 Ctrl+C 退出本进程
//     （watcher 不受影响）；--browser 回到浏览器模式（调试与降级口）。
//
// LUMEN_UI_ADDR / LUMEN_UI_NO_OPEN 环境变量是同一件事的覆盖口（冒烟与测试用）。
// 壳不新增写入口：hook 动作 = hookcap.Install/Remove、sync 动作 =
// client.Settings + reconcile.Reconciler、登录 / 注销 = client 的同一组函数——
// 与 CLI 完全同一实现链。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/pull"
	"lumen/internal/uiconsole"
	"lumen/internal/update"
	"lumen/internal/version"
	"lumen/internal/watcher"
)

// uiDefaultHostEnv 是登录页「服务器地址」预填值的覆盖口：无参数入口带了 `--host`
// （lumen.exe --host <服务器>）时写进环境，分离启动的子进程经环境继承（它是新
// 进程，进程内变量带不过去）。快捷方式可以借此统一指定团队服务器，免得成员手填。
const uiDefaultHostEnv = "LUMEN_UI_DEFAULT_HOST"

func cmdUi(args []string) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	defaultAddr := envDefault("LUMEN_UI_ADDR", "127.0.0.1:0")
	addr := fs.String("addr", defaultAddr, "监听地址（只允许回环地址；浏览器模式）")
	noOpen := fs.Bool("no-open", os.Getenv("LUMEN_UI_NO_OPEN") != "", "不自动打开浏览器（URL 仍打印；浏览器模式）")
	browser := fs.Bool("browser", false, "强制浏览器模式（-tags wails 构建里绕过桌面窗口）")
	detach := fs.Bool("detach", false, "后台分离启动：派生独立子进程后本终端立即释放（wails 构建默认建议）")
	detachChild := fs.Bool("detach-child", false, "内部标志：--detach 派生的子进程")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("ui 不接受位置参数")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return errors.New("无法定位状态目录：" + err.Error())
	}
	// watcher 平时会建好状态目录；单独跑（全新机器先敲 lumen ui）也要能开。
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return errors.New("建状态目录失败：" + err.Error())
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("取 lumen 可执行文件路径失败：%w（hooks 安装需要稳定路径）", err)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return err
	}
	var agents agentcfg.Config
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	// 会话同步到本地：与 `lumen pull` 同一条实现链。
	pullDeps := pull.DefaultDeps(agents, stateDir, home, os.Getenv)

	// 记账打不开 → 对账置灰，状态与 hooks 仍可用（与 watch 的 ShareLoop 同一口径）。
	ledger, ledgerErr := library.OpenLedger(filepath.Join(stateDir, "state.db"))
	if ledgerErr != nil {
		fmt.Fprintf(os.Stderr, "lumen: 安装记账不可用（%v），对账功能置灰\n", ledgerErr)
	} else {
		defer ledger.Close()
	}

	relaunchArgs := buildUIRelaunchArgs(*browser, *noOpen, *addr, defaultAddr)
	opts := uiconsole.Opts{
		Addr:         *addr,
		UserHome:     home,
		LookupEnv:    os.Getenv,
		StateDir:     stateDir,
		LumenPath:    exe,
		Agents:       agents,
		Ledger:       ledger,
		LoadSettings: client.LoadSettings,
		SaveSettings: func(s *client.Settings) error { return s.Save() },
		LoadAuth:     client.LoadAuth,
		Me:           client.Me,
		PullPreview:  pullDeps.Preview,
		PullCodex:    pullDeps.Codex,
		Version:      version.Version,
		Commit:       version.Commit,
		UpdateRelaunch: func(exePath, old string) error {
			return update.RelaunchBinary(exePath, old, relaunchArgs)
		},
		// 壳内登录 / 注销：与 `lumen login` / `lumen logout` 同一组函数。
		DefaultHost: func() string {
			if v := strings.TrimSpace(os.Getenv(uiDefaultHostEnv)); v != "" {
				return v
			}
			return client.DefaultServerURL()
		},
		Login:           client.PasswordLogin,
		SaveAuth:        client.SaveToken,
		Logout:          client.Logout,
		ClearAuth:       client.ClearAuth,
		ClearLocalState: watcher.ClearLocalState,
		// 切换不同服务器时先停旧 watcher，再拉起指向新服务器的 watcher；同服登录/退出不重启。
		StopWatcher: func() error { return watcher.Stop(20 * time.Second) },
		// 壳内配置服务器或登录成功后确保后台采集运行（已有实例时 ensureWatcher 自动跳过）。
		StartWatcher: func() error {
			_, err := ensureWatcher()
			return err
		},
		// 设备优先采集（设计 2026-12-17 §4.3）：未登录即以持久设备身份采集与浏览本机数据。
		ResolveHost:    client.ResolveTargetHost,
		LoadDeviceAuth: client.LoadDeviceAuth,
		EnsureEnrolled: func(ctx context.Context, host string) (string, string, error) {
			catalogEnabled := true
			if settings, serr := client.LoadSettings(); serr == nil {
				catalogEnabled = settings.CatalogEnabled()
			}
			deviceInfo := client.DefaultDeviceInfo(agents.Detected(), catalogEnabled)
			return client.EnsureDeviceEnrolled(ctx, host, deviceInfo)
		},
		BindDevice:     client.DeviceBind,
		UnbindDevice:   client.DeviceUnbind,
		ClearUserToken: client.ClearUserToken,
		SaveServerHost: func(h string) error {
			return client.SaveServerConfig(client.ServerConfig{Host: h})
		},
		OnReady: func(url string) {
			fmt.Printf("lumen：%s（Ctrl+C 退出）\n", url)
			if !*noOpen {
				openBrowserConsole(url)
			}
		},
	}

	// 后台分离启动：派生独立子进程（无控制台）后本进程立即退出。桌面窗口构建的
	// 子进程直接开窗口 + 托盘；默认构建的子进程照样开浏览器。子进程的参数按解析后
	// 的值重新拼（不能照搬 os.Args：无参数入口进来时命令行里根本没有 ui 子命令）。
	if *detach && !*detachChild && !*browser {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		childArgs := []string{"ui", "--detach-child"}
		if *addr != defaultAddr {
			childArgs = append(childArgs, "--addr", *addr)
		}
		if *noOpen {
			childArgs = append(childArgs, "--no-open")
		}
		child := exec.Command(exe, childArgs...)
		child.SysProcAttr = detachSysProcAttr()
		if err := child.Start(); err != nil {
			return fmt.Errorf("后台启动失败：%v（改用 lumen ui --browser 前台运行）", err)
		}
		fmt.Println("lumen 已在后台启动。")
		return nil
	}

	// 分离子进程没有控制台：代理失败、登录后拉起采集失败这些日志接到文件上，
	// 否则全是不可见的 stderr（与 watch 的分离子进程同一处理）。
	if *detachChild {
		if f := redirectLogToStateDir(stateDir, "ui.log"); f != nil {
			defer f.Close()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 打开客户端即确保后台采集在跑（已配置目标服务器即可按持久设备身份自动采集；
	// 尚未配置服务器地址时暂不拉起，等在界面配置服务器或登录后再拉起）。
	if _, err := ensureWatcher(); err != nil {
		fmt.Fprintln(os.Stderr, "lumen:", err)
	}
	return presentUI(ctx, opts, *browser, *detachChild)
}

// buildUIRelaunchArgs 构造更新重启时拉起新版客户端的命令行参数，保留当前启动形态与非默认标志。
func buildUIRelaunchArgs(browser, noOpen bool, addr, defaultAddr string) []string {
	var args []string
	if browser {
		args = []string{"ui", "--browser"}
	} else {
		args = []string{"ui", "--detach-child"}
	}
	if addr != "" && addr != defaultAddr {
		args = append(args, "--addr", addr)
	}
	if noOpen {
		args = append(args, "--no-open")
	}
	return args
}

// runBrowserConsole 是浏览器模式的共同路径（默认构建的唯一形态、wails 构建
// 的 --browser 降级口）：回环 + 随机令牌 + OnReady 钩子，阻塞到 ctx 取消
// （Ctrl+C）或更新重启请求取消；正常退出时顺手安装已就绪的新版本。
func runBrowserConsole(ctx context.Context, opts uiconsole.Opts) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if opts.QuitForUpdate == nil {
		opts.QuitForUpdate = cancelRun
	}
	ui := uiconsole.New(opts)
	if _, err := ui.Start(runCtx); err != nil {
		return err
	}
	err := <-ui.Done()
	cancelRun()
	if err == nil || errors.Is(err, context.Canceled) {
		ui.InstallUpdateOnQuit()
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func envDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// openBrowserConsole 尽力把控制台开成**独立应用窗口**：优先用本机的
// Edge/Chrome `--app` 模式（无地址栏、无标签栏、独立任务栏图标，观感接近
// 原生窗口）；都没有再退回系统默认浏览器。失败静默——URL 已经打印在控制台。
// LUMEN_UI_BROWSER 可显式指定浏览器路径（--app 模式）或 "default"（强制默认浏览器）。
func openBrowserConsole(url string) {
	if openAppWindow(url) {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	hideWindow(cmd)
	_ = cmd.Start()
}

// appBrowserCandidates 返回 --app 模式的浏览器候选路径（按优先级）：
// LUMEN_UI_BROWSER 显式指定 → 常见安装位置的 Edge/Chrome/Brave。全空 = 没有候选。
func appBrowserCandidates() []string {
	home, _ := os.UserHomeDir()
	return appBrowserCandidatesFor(runtime.GOOS, home, os.Getenv)
}

func appBrowserCandidatesFor(goos, home string, getenv func(string) string) []string {
	if p := strings.TrimSpace(getenv("LUMEN_UI_BROWSER")); p != "" {
		if strings.EqualFold(p, "default") {
			return nil
		}
		return []string{p}
	}

	var locations []string
	switch goos {
	case "windows":
		for _, pair := range [][2]string{
			{getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`},
			{getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`},
			{getenv("LOCALAPPDATA"), `Google\Chrome\Application\chrome.exe`},
			{getenv("ProgramFiles"), `Google\Chrome\Application\chrome.exe`},
			{getenv("ProgramFiles(x86)"), `Google\Chrome\Application\chrome.exe`},
		} {
			if strings.TrimSpace(pair[0]) == "" {
				continue
			}
			locations = append(locations, filepath.Join(pair[0], pair[1]))
		}
	case "darwin":
		roots := []string{"/Applications"}
		if strings.TrimSpace(home) != "" {
			roots = append(roots, filepath.Join(home, "Applications"))
		}
		apps := [][2]string{
			{"Google Chrome.app", "Google Chrome"},
			{"Microsoft Edge.app", "Microsoft Edge"},
			{"Brave Browser.app", "Brave Browser"},
		}
		for _, root := range roots {
			for _, app := range apps {
				locations = append(locations, filepath.Join(root, app[0], "Contents", "MacOS", app[1]))
			}
		}
	}
	return locations
}

// openAppWindow 用 Edge/Chrome 的 --app 模式把控制台开成独立窗口（无地址栏、
// 独立任务栏图标）。成功返回 true。启动失败（路径不存在/进程秒退）不计——
// 还有默认浏览器兜底。
func openAppWindow(url string) bool {
	for _, browser := range appBrowserCandidates() {
		if _, err := os.Stat(browser); err != nil {
			continue
		}
		cmd := exec.Command(browser, "--app="+url)
		hideWindow(cmd)
		if err := cmd.Start(); err == nil {
			// 不 Wait：应用窗口的生命周期交给浏览器进程管理，控制台退出不影响它。
			go func() { _ = cmd.Wait() }()
			return true
		}
	}
	return false
}
