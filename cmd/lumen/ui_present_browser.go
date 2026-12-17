//go:build !wails

package main

// 默认构建（无 tag）：lumen ui 走浏览器模式——回环 HTTP 控制台（随机令牌）+
// Edge/Chrome --app 独立窗口（openBrowserConsole），否则系统默认浏览器。
// 桌面窗口 + 托盘形态见 ui_present_wails.go（-tags wails 构建）。

import (
	"context"

	"lumen/internal/uiconsole"
)

// presentUI 按构建标签二选一的呈现口；浏览器构建忽略 browser flag（本来就
// 是浏览器），退出顺手更新与更新重启退出均在 runBrowserConsole 中统一接入。
func presentUI(ctx context.Context, opts uiconsole.Opts, _, _ bool) error {
	return runBrowserConsole(ctx, opts)
}

// runNoArgs 是无参数（双击 exe）时的入口。这个构建没有桌面窗口，保留终端里的
// 引导（设备码登录 + 下一步提示）；完整的图形界面要显式敲 `lumen ui`（浏览器）。
func runNoArgs(hostFlag string) error {
	return guidedSetup(hostFlag)
}
