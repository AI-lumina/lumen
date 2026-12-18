//go:build !windows && !darwin

package main

import "errors"

func cmdInstall(_ []string) error {
	return errors.New("lumen install 当前支持 Windows（注册表 HKCU Run）与 macOS（LaunchAgent）")
}
