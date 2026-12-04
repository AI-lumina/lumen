// cmdUi 实现 `lumen ui`：本机图形控制台（设计
// docs/superpowers/specs/2026-12-04-lumen-ui-console-design.md）。
//
//	lumen ui [--addr 127.0.0.1:0] [--no-open]
//
// 起一个只绑回环的本地 HTTP 控制台（随机空闲端口），打印并自动打开带令牌的
// URL，Ctrl+C 退出。LUMEN_UI_ADDR / LUMEN_UI_NO_OPEN 环境变量是同一件事的
// 覆盖口（冒烟与测试用）。它不新增写入口：hook 动作 = hookcap.Install/Remove、
// sync 动作 = client.Settings + reconcile.Reconciler——与 CLI 完全同一实现链。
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

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/uiconsole"
	"lumen/internal/watcher"
)

func cmdUi(args []string) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	addr := fs.String("addr", envDefault("LUMEN_UI_ADDR", "127.0.0.1:0"), "监听地址（只允许回环地址）")
	noOpen := fs.Bool("no-open", os.Getenv("LUMEN_UI_NO_OPEN") != "", "不自动打开浏览器（URL 仍打印）")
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

	// 记账打不开 → 对账置灰，状态与 hooks 仍可用（与 watch 的 ShareLoop 同一口径）。
	ledger, ledgerErr := library.OpenLedger(filepath.Join(stateDir, "state.db"))
	if ledgerErr != nil {
		fmt.Fprintf(os.Stderr, "lumen: 安装记账不可用（%v），对账功能置灰\n", ledgerErr)
	} else {
		defer ledger.Close()
	}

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
		OpenBrowser: func(url string) {
			fmt.Printf("lumen 控制台：%s（Ctrl+C 退出）\n", url)
			if !*noOpen {
				openBrowserConsole(url)
			}
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_, err = uiconsole.New(opts).Run(ctx)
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

// openBrowserConsole 尽力打开系统浏览器；失败静默——URL 已经打印在控制台。
// Windows 走 rundll32 的 FileProtocolHandler（不经 cmd 解释 URL）。
func openBrowserConsole(url string) {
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
