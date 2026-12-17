//go:build wails

package main

// 桌面窗口构建（-tags wails）：lumen ui 开一个真正的桌面窗口 + 系统托盘，里面
// 就是完整的 lumen 界面（登录与登录后的全部业务）。参考实现是 magpie
//（github.com/yetone/magpie，同版本 Wails v3 已在真实产品验证）：不用 Wails 的
// binding 生成器，界面与 Go 之间只隔着一层 HTTP。
//
// 注意：wails 的 import 只在本文件（tag 门内），依赖变动后要
// `GOFLAGS=-tags=wails go mod tidy`——裸 tidy 会把它从 go.mod 摘掉。
//
// 与浏览器形态是同一条路：窗口导航到本机界面服务的入口 URL（回环 + 随机主机名
// + 一次性令牌换 Cookie，见 internal/uiconsole 的安全模型）。早先窗口模式把
// Handler 直接挂进 Wails 的资产管线（不经 TCP），换成完整的 Web 应用后不再这么
// 做：下载、流式响应、Range 请求在 WebView2 的自定义协议上各有各的边界，而代理
// 让本机端点变得敏感，令牌校验也省不得——两种形态共用一份代码、一套测试。
//
// 窗口语义：点击关闭按钮 = 隐藏主窗口到系统托盘（不退出 ui 进程，本机界面服务
// 保持运行）；点击托盘图标或右键菜单「打开主窗口」恢复显示；右键菜单「退出」或
// Ctrl+C 真正退出 ui 进程，本机界面服务随之关停、端口释放；watcher 是另一个进程，
// 不受影响。

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"lumen/internal/uiconsole"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed lumen-tray.png
var uiTrayIcon []byte

// debugBrowserArgs 是给自动化 / 排障用的调试口：LUMEN_UI_DEBUG_PORT=<端口> 时让
// WebView2 在回环上开 Chromium 的远程调试口，scripts/ui-window-e2e.ts 靠它驱动
// 真实窗口里的界面。只认这一个环境变量、只生成这一个浏览器参数（不放开任意
// 参数）；Wails 的纯 Go 加载器会把 WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS 清空，
// 那条路走不通。开着它等于把界面交给本机上能连到该端口的进程，生产不设。
func debugBrowserArgs() []string {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("LUMEN_UI_DEBUG_PORT")))
	if err != nil || n < 1 || n > 65535 {
		return nil
	}
	return []string{fmt.Sprintf("--remote-debugging-port=%d", n)}
}

// runNoArgs 是无参数（双击 exe）时的入口：直接开桌面壳——登录与登录后的全部
// 业务都在窗口里，不需要终端，也不再走终端里的设备码引导。Windows 上由资源
// 管理器双击启动时自动转成分离启动：本进程立刻退出，随之新出来的控制台窗口
// 关掉，只剩桌面窗口与托盘。
func runNoArgs(hostFlag string) error {
	if hostFlag != "" {
		_ = os.Setenv(uiDefaultHostEnv, hostFlag) // 分离启动的子进程经环境继承
	}
	if launchedByDoubleClick() {
		return cmdUi([]string{"--detach"})
	}
	return cmdUi(nil)
}

// presentUI 按构建标签二选一的呈现口（wails 版）。browser=true 时绕过窗口，
// 走与默认构建完全相同的浏览器模式。
func presentUI(ctx context.Context, opts uiconsole.Opts, browser, _ bool) error {
	if browser {
		return runBrowserConsole(ctx, opts)
	}

	// 用显式生命周期状态机协调 ui 服务回调、Ctrl+C 信号与 Wails 事件循环：
	// - started=false 时（app.Run 尚未进入事件循环）收到退出/托盘更新请求只记 pending，
	//   待 ApplicationStarted 后统一兑现，防止在主循环就绪前调 app.Quit 或操作托盘；
	// - stopped=true 时一切后续回调直接空操作；
	// - quitOnce 确保 app.Quit 最多调用一次，避免退出瞬间重复调用或阻塞。
	var (
		uiMu        sync.Mutex
		started     bool
		stopped     bool
		quitPending bool
		pendingTip  string
		quitFn      func()
		trayRef     *application.SystemTray
		quitting    atomic.Bool
		quitOnce    sync.Once
	)
	requestQuit := func() {
		uiMu.Lock()
		if stopped {
			uiMu.Unlock()
			return
		}
		if !started {
			quitPending = true
			uiMu.Unlock()
			return
		}
		fn := quitFn
		uiMu.Unlock()
		if fn != nil {
			fn()
		}
	}
	if opts.QuitForUpdate == nil {
		opts.QuitForUpdate = requestQuit
	}
	if opts.OnUpdateReady == nil {
		opts.OnUpdateReady = func(ver string) {
			tip := "lumen（新版本已就绪）"
			if v := strings.TrimPrefix(strings.TrimSpace(ver), "v"); v != "" {
				tip = fmt.Sprintf("lumen（新版本 v%s 已就绪）", v)
			}
			uiMu.Lock()
			if stopped {
				uiMu.Unlock()
				return
			}
			if !started {
				pendingTip = tip
				uiMu.Unlock()
				return
			}
			t := trayRef
			uiMu.Unlock()
			if t == nil {
				return
			}
			application.InvokeAsync(func() {
				if !quitting.Load() {
					t.SetTooltip(tip)
				}
			})
		}
	}

	// 先把本机界面服务拉起来：窗口的初始地址就是它的入口 URL（带一次性令牌）。
	// 桌面窗口模式下 OnReady 用不上（没有浏览器要开）。
	opts.OnReady = nil
	uiCtx, cancel := context.WithCancel(context.Background())
	ui := uiconsole.New(opts)
	url, err := ui.Start(uiCtx)
	if err != nil {
		cancel()
		return err
	}

	// WebView2 的用户数据目录显式设到 %LOCALAPPDATA%\lumen\webview2（Wails 的
	// 缺省是 %APPDATA%\<二进制名>，目录名带 .exe 不好看；magpie 同样显式自设）。
	app := application.New(application.Options{
		Name:        "lumen",
		Description: "lumen",
		Icon:        uiTrayIcon,
		Windows: application.WindowsOptions{
			WebviewUserDataPath:   filepath.Join(os.Getenv("LOCALAPPDATA"), "lumen", "webview2"),
			AdditionalBrowserArgs: debugBrowserArgs(),
		},
	})

	// 主窗口：默认就是可见的，app.Run 起来即出现；无 X/Y 时 InitialPosition 零值
	// 就是 WindowCentered（居中）。
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "main",
		Title:  "lumen",
		Width:  1240,
		Height: 820,
		URL:    url,
	})
	// 点击关闭按钮时隐藏到系统托盘，不退出进程；仅托盘「退出」、更新重启或 Ctrl+C 才真正退出。
	quit := func() {
		quitOnce.Do(func() {
			quitting.Store(true)
			app.Quit()
		})
	}
	uiMu.Lock()
	quitFn = quit
	uiMu.Unlock()
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		e.Cancel()
		win.Hide()
	})

	// Show/Focus 属窗口方法；照 magpie 的做法包 InvokeSync（已在主线程时立即
	// 执行），托盘回调与菜单回调都从主线程来，这里包一层不花什么。
	showMain := func() {
		application.InvokeSync(func() {
			win.Show()
			if win.IsMinimised() {
				win.UnMinimise()
			}
			win.Focus()
		})
	}

	menu := app.NewMenu()
	menu.Add("打开主窗口").OnClick(func(*application.Context) { showMain() })
	menu.Add("退出").OnClick(func(*application.Context) { requestQuit() })

	tray := app.SystemTray.New()
	tray.SetIcon(uiTrayIcon)
	tray.SetTooltip("lumen")
	tray.SetMenu(menu)
	tray.OnClick(func() { showMain() })
	uiMu.Lock()
	trayRef = tray
	uiMu.Unlock()

	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		uiMu.Lock()
		if stopped {
			uiMu.Unlock()
			return
		}
		if quitPending {
			started = true
			fn := quitFn
			uiMu.Unlock()
			if fn != nil {
				fn()
			}
			return
		}
		started = true
		tip := pendingTip
		pendingTip = ""
		t := trayRef
		uiMu.Unlock()
		if tip != "" && t != nil {
			application.InvokeAsync(func() {
				if !quitting.Load() {
					t.SetTooltip(tip)
				}
			})
		}
	})

	// 终端里跑时 Ctrl+C 也要能退出窗口进程；随函数退出关闭 appDone，避免协程泄漏。
	appDone := make(chan struct{})
	defer close(appDone)
	go func() {
		select {
		case <-ctx.Done():
			requestQuit()
		case <-appDone:
			return
		}
	}()

	// 若进入 app.Run 前已收到退出请求（如启动瞬间 Ctrl+C 或触发重启），直接清理退出。
	uiMu.Lock()
	skipRun := quitPending
	if skipRun {
		stopped = true
		trayRef = nil
	}
	uiMu.Unlock()
	if skipRun {
		cancel()
		<-ui.Done()
		ui.InstallUpdateOnQuit()
		return nil
	}

	err = app.Run()
	// 窗口关了：标记停止并停掉本机界面服务、等端口释放，再顺手替换已就绪的新版本。
	uiMu.Lock()
	stopped = true
	trayRef = nil
	uiMu.Unlock()
	cancel()
	<-ui.Done()
	ui.InstallUpdateOnQuit()
	return err
}
