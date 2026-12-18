//go:build wails && windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func applyPlatformAppOptions(opts *application.Options) {
	// WebView2 的用户数据目录显式设到 %LOCALAPPDATA%\lumen\webview2（Wails 的
	// 缺省是 %APPDATA%\<二进制名>，目录名带 .exe 不好看；magpie 同样显式自设）。
	winOpts := application.WindowsOptions{
		AdditionalBrowserArgs: debugBrowserArgs(),
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		winOpts.WebviewUserDataPath = filepath.Join(localAppData, "lumen", "webview2")
	}
	opts.Windows = winOpts
}

func configurePlatformApp(_ *application.App, _, _ func()) {}

func bindPlatformTrayClick(tray *application.SystemTray, showMain func()) {
	tray.OnClick(func() { showMain() })
}
