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
// 是浏览器）。
func presentUI(ctx context.Context, opts uiconsole.Opts, _, _ bool) error {
	return runBrowserConsole(ctx, opts)
}
