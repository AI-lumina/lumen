//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"lumen/internal/watcher"
)

// cmdInstall 实现 macOS 下的 lumen install（全程免 sudo，全部幂等）：
//  1. .app 落位到 ~/Applications/Lumen.app（已在 ~/Applications 或 /Applications 则跳过）并建 ~/.local/bin/lumen 软链；
//     裸二进制则复制到 ~/.local/bin/lumen
//  2. 写入用户级 LaunchAgent（~/Library/LaunchAgents/com.lumen.watcher.plist）
//  3. 通过 launchctl bootout + bootstrap 注册开机自启（RunAtLoad=true, KeepAlive=false）
func cmdInstall(_ []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil && resolved != "" {
		self = resolved
	}
	if self, err = filepath.Abs(self); err != nil {
		return err
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("无法定位家目录：%w", err)
	}
	plan := planDarwinInstall(self, home)

	// 1) 落位稳定路径
	if plan.IsBundle {
		if plan.NeedCopyBundle {
			if err := copyDirAtomic(plan.SourceBundle, plan.TargetBundle); err != nil {
				return fmt.Errorf("安装 %s 到 %s 失败：%w", plan.SourceBundle, plan.TargetBundle, err)
			}
			// 尽力移除从浏览器下载可能附带的 Gatekeeper 隔离属性，失败不阻断。
			_ = exec.Command("xattr", "-dr", "com.apple.quarantine", plan.TargetBundle).Run()
			fmt.Println("已安装应用到：", plan.TargetBundle)
		} else {
			fmt.Println("应用已位于稳定路径：", plan.TargetBundle, "（跳过复制）")
		}
		if err := ensureCLISymlink(plan.TargetBin, plan.CLISymlink); err != nil {
			fmt.Fprintf(os.Stderr, "提示：创建 CLI 软链 %s 失败（%v），可继续直接使用 %s\n", plan.CLISymlink, err, plan.TargetBin)
		} else {
			fmt.Printf("已创建 CLI 软链：%s -> %s\n", plan.CLISymlink, plan.TargetBin)
			if !pathContainsDir(os.Getenv("PATH"), filepath.Dir(plan.CLISymlink)) {
				fmt.Printf("提示：当前 PATH 未包含 %s，可将其加入 ~/.zshrc：\n  export PATH=\"$HOME/.local/bin:$PATH\"\n", filepath.Dir(plan.CLISymlink))
			}
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(plan.TargetBin), 0o755); err != nil {
			return err
		}
		if samePath(self, plan.TargetBin) {
			fmt.Println("已位于稳定路径：", plan.TargetBin, "（跳过复制）")
		} else {
			if err := copyFile(self, plan.TargetBin); err != nil {
				return fmt.Errorf("复制到 %s 失败：%w", plan.TargetBin, err)
			}
			_ = os.Chmod(plan.TargetBin, 0o755)
			fmt.Println("已安装到：", plan.TargetBin)
		}
	}

	// 跟随复制 defaults.json 到设备配置目录（仅在目标不存在时写入，不覆盖手工配置）。
	if cfgDir, cerr := os.UserConfigDir(); cerr == nil && cfgDir != "" {
		dstDefaults := filepath.Join(cfgDir, "lumen", "defaults.json")
		if _, statErr := os.Stat(dstDefaults); os.IsNotExist(statErr) {
			if src := findInstallDefaultsSource(self, plan); src != "" {
				if data, rerr := os.ReadFile(src); rerr == nil {
					if os.MkdirAll(filepath.Dir(dstDefaults), 0o755) == nil &&
						os.WriteFile(dstDefaults, data, 0o644) == nil {
						fmt.Println("已安装默认配置：", dstDefaults)
					}
				}
			}
		}
	}

	// 同步刷新已装 lumen MCP 的客户端命令路径指向稳定路径。
	if refreshed, failed := refreshInstalledMCPPaths(plan.TargetBin); len(refreshed) > 0 || len(failed) > 0 {
		if len(refreshed) > 0 {
			fmt.Printf("已将 %s 的 lumen MCP 路径更新为稳定路径：%s\n", strings.Join(refreshed, "、"), plan.TargetBin)
		}
		if len(failed) > 0 {
			fmt.Fprintf(os.Stderr, "提示：以下客户端的 lumen MCP 路径未能自动更新（可手动重跑 lumen mcp install）：%s\n", strings.Join(failed, "；"))
		}
	}

	// 2) 写 LaunchAgent plist
	stateDir, err := watcher.StateDir()
	if err != nil {
		return fmt.Errorf("无法定位状态目录：%w", err)
	}
	logsDir := filepath.Join(stateDir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return fmt.Errorf("创建日志目录失败：%w", err)
	}
	logPath := filepath.Join(logsDir, "watcher-launchd.log")

	agentsDir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		return fmt.Errorf("创建 LaunchAgents 目录失败：%w", err)
	}
	plistPath := filepath.Join(agentsDir, launchAgentLabel+".plist")
	plistData, err := renderLaunchAgentPlist(launchAgentLabel, plan.TargetBin, logPath)
	if err != nil {
		return fmt.Errorf("生成 LaunchAgent 配置失败：%w", err)
	}
	if err := os.WriteFile(plistPath, plistData, 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败：%w", plistPath, err)
	}
	fmt.Println("已写入开机自启配置：", plistPath)

	// 3) 注册到 launchd（bootout 旧项后 bootstrap 新项，确保幂等）
	wasRunning := watcherRunning()
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_ = exec.Command("launchctl", "bootout", domain+"/"+launchAgentLabel).Run()
	if out, err := exec.Command("launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil {
		return fmt.Errorf("加载 LaunchAgent 失败：%v\n%s", err, strings.TrimSpace(string(out)))
	}
	if wasRunning {
		fmt.Println("watcher 已在运行（开机自启配置已更新）")
	} else {
		fmt.Println("已通过 LaunchAgent 注册开机自启并在后台拉起 watcher")
	}

	fmt.Println("\n完成。lumen status 查看状态。")
	return nil
}

func ensureCLISymlink(targetBin, linkPath string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	if cur, err := os.Readlink(linkPath); err == nil && cur == targetBin {
		return nil
	}
	if _, err := os.Lstat(linkPath); err == nil {
		if err := os.Remove(linkPath); err != nil {
			return err
		}
	}
	return os.Symlink(targetBin, linkPath)
}

func pathContainsDir(pathEnv, dir string) bool {
	want := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(pathEnv) {
		if entry != "" && filepath.Clean(entry) == want {
			return true
		}
	}
	return false
}
