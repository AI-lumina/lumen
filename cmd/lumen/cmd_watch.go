package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/watcher"
)

// cmdWatch 实现 lumen watch：从本地登录态构建 Config 并进入 watcher 主循环。
func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	once := fs.Bool("once", false, "三轮快速扫描后退出（调试用）")
	backfill := fs.Bool("backfill", false, "全量回填（忽略每来源 200 个文件的截断）")
	interval := fs.Duration("interval", 10*time.Second, "轮询间隔")
	quiet := fs.Bool("quiet", false, "静默模式（仅输出错误，适合后台自启）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("watch 不接受位置参数")
	}

	host, token, err := client.LoadAuth()
	if err != nil {
		return errors.New("尚未登录，无法启动采集：请先运行 lumen login <服务器地址>（调试/CI 可改用 LUMEN_TOKEN 环境变量）")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}

	cfg := watcher.Config{
		ServerURL: host,
		Token:     token,
		CodexDir:  filepath.Join(home, ".codex"),
		ClaudeDir: filepath.Join(home, ".claude"),
		ZcodeDir:  filepath.Join(home, ".zcode"),
		Interval:  *interval,
		Once:      *once,
		Backfill:  *backfill,
		Quiet:     *quiet,
	}

	// 分享循环（skill / MCP 的清单上报、取指令与安装）跟着 watcher 一起跑；
	// 两家的目录与采集用的是同几个。安装记账在 state.db；打不开时安装停用
	// 但采集与清单不受影响（Ledger=nil，Tick 对 install/uninstall 记日志跳过）。
	agents := agentcfg.Config{ClaudeDir: cfg.ClaudeDir, CodexDir: cfg.CodexDir}
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	lib := library.Config{ServerURL: host, Token: token, Agents: agents, Quiet: *quiet}
	if stateDir, serr := watcher.StateDir(); serr == nil {
		lib.LibraryDir = filepath.Join(stateDir, "library")
		if ledger, lerr := library.OpenLedger(filepath.Join(stateDir, "state.db")); lerr == nil {
			lib.Ledger = ledger
		} else {
			fmt.Fprintf(os.Stderr, "lumen: 安装记账不可用（%v），分享安装停用\n", lerr)
		}
	}
	cfg.ShareLoop = func(ctx context.Context) { library.Run(ctx, lib) }

	// Ctrl-C / 终止信号 → 干净退出（释放单例锁与状态库）
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return watcher.Run(ctx, cfg)
}
