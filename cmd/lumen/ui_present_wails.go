//go:build wails

package main

// 桌面窗口构建（-tags wails）：lumen ui 开一个真正的桌面窗口 + 系统托盘。
// 参考实现是 magpie（github.com/yetone/magpie，同版本 Wails v3 已在真实产品
// 验证）：application.Options{Assets: {Handler: …}} 直接挂自有 net/http
// Handler，不用 Wails 的 binding 生成器——uiconsole.Handler() 就是那个 Handler。
//
// 注意：wails 的 import 只在本文件（tag 门内），依赖变动后要
// `GOFLAGS=-tags=wails go mod tidy`——裸 tidy 会把它从 go.mod 摘掉。
//
// 安全模型的变化：窗口模式的页面经 Wails 的 webview 内部管线送达（Wails 内部
// 走自定义协议/进程内管道，无 TCP 监听），窗口外的进程没有这条通道，所以
// AllowNoToken 跳过令牌校验（浏览器模式仍走 Run + 随机令牌，--browser 是这
// 条降级口）。
//
// 窗口语义：关闭窗口 = 退出 ui 进程（Wails Windows 默认 quit-on-last-window-
// closed，正是要的行为）；watcher 是另一个进程，不受影响。托盘：左键显示主
// 窗口，右键菜单（打开主窗口 / 退出）。

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"

	"lumen/internal/uiconsole"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed lumen-tray.png
var uiTrayIcon []byte

// presentUI 按构建标签二选一的呈现口（wails 版）。browser=true 时绕过窗口，
// 走与默认构建完全相同的浏览器模式。
func presentUI(ctx context.Context, opts uiconsole.Opts, browser, detachChild bool) error {
	if browser {
		return runBrowserConsole(ctx, opts)
	}

	// 窗口模式：不经 TCP，令牌校验整体跳过；OpenBrowser 钩子没有 URL 可开。
	opts.AllowNoToken = true
	opts.OpenBrowser = nil
	handler := uiconsole.New(opts).Handler()

	// WebView2 的用户数据目录显式设到 %LOCALAPPDATA%\lumen\webview2（Wails 的
	// 缺省是 %APPDATA%\<二进制名>，目录名带 .exe 不好看；magpie 同样显式自设）。
	app := application.New(application.Options{
		Name:        "lumen",
		Description: "lumen 本机控制台",
		Icon:        uiTrayIcon,
		Assets:      application.AssetOptions{Handler: handler},
		Windows: application.WindowsOptions{
			WebviewUserDataPath: filepath.Join(os.Getenv("LOCALAPPDATA"), "lumen", "webview2"),
		},
	})

	// 主窗口：默认就是可见的，app.Run 起来即出现；无 URL 选项 = 加载资产根
	// 路径 "/"（beta.24 源码：options.URL == "" 时置 "/"），即 uiconsole 的
	// 控制台页面；无 X/Y 时 InitialPosition 零值就是 WindowCentered（居中）。
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "main",
		Title:  "lumen 控制台",
		Width:  1000,
		Height: 720,
	})
	// Show/Focus 属窗口方法；照 magpie 的做法包 InvokeSync（已在主线程时立即
	// 执行），托盘回调与菜单回调都从主线程来，这里包一层不花什么。
	showMain := func() { application.InvokeSync(func() { win.Show(); win.Focus() }) }

	menu := app.NewMenu()
	menu.Add("打开主窗口").OnClick(func(*application.Context) { showMain() })
	menu.Add("退出").OnClick(func(*application.Context) { app.Quit() })

	tray := app.SystemTray.New()
	tray.SetIcon(uiTrayIcon)
	tray.SetTooltip("lumen 控制台")
	tray.SetMenu(menu)
	tray.OnClick(func() { showMain() })

	// 终端里跑时 Ctrl+C 也要能退出窗口进程（app.Quit 从别的 goroutine 调用
	// 是 magpie 验证过的用法）。
	go func() {
		<-ctx.Done()
		app.Quit()
	}()

	return app.Run()
}
