//go:build wails && darwin

package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func applyPlatformAppOptions(opts *application.Options) {
	opts.Mac = application.MacOptions{
		ActivationPolicy: application.ActivationPolicyRegular,
		// 关闭窗口仅隐藏到 Dock / 顶部状态栏，不退出界面进程。
		ApplicationShouldTerminateAfterLastWindowClosed: false,
	}
}

func configurePlatformApp(app *application.App, showMain, requestQuit func()) {
	// 挂载标准 macOS 应用菜单栏：
	// - EditMenu 保证 WKWebView 中 Cmd+C / Cmd+V / Cmd+X / Cmd+A / Cmd+Z 正常工作；
	// - Quit（Cmd+Q）显式走 requestQuit，确保经过优雅停服与退出时顺手更新。
	appMenu := app.Menu.New()
	lumenMenu := appMenu.AddSubmenu("lumen")
	lumenMenu.AddRole(application.About)
	lumenMenu.AddSeparator()
	lumenMenu.AddRole(application.Hide)
	lumenMenu.AddRole(application.HideOthers)
	lumenMenu.AddRole(application.UnHide)
	lumenMenu.AddSeparator()
	lumenMenu.Add("退出 lumen").SetAccelerator("CmdOrCtrl+q").OnClick(func(*application.Context) {
		requestQuit()
	})
	appMenu.AddRole(application.EditMenu)
	appMenu.AddRole(application.WindowMenu)
	app.Menu.SetApplicationMenu(appMenu)

	// 点击 Dock 图标时重新显示并聚焦主窗口。
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		showMain()
	})
}

func bindPlatformTrayClick(_ *application.SystemTray, _ func()) {
	// macOS 顶部状态栏图标点击默认弹出菜单（含「打开主窗口 / 退出」），不额外绑定左键回调避免冲突。
}
