//go:build wails && !darwin && !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func applyPlatformAppOptions(_ *application.Options) {}

func configurePlatformApp(_ *application.App, _, _ func()) {}

func bindPlatformTrayClick(tray *application.SystemTray, showMain func()) {
	tray.OnClick(func() { showMain() })
}
