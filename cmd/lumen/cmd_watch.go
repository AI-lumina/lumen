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
	"syscall"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/hookcap"
	"lumen/internal/library"
	"lumen/internal/reconcile"
	"lumen/internal/transcript"
	"lumen/internal/watcher"
)

// cmdWatch 实现 lumen watch：从本地登录态构建 Config 并进入 watcher 主循环。
func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	once := fs.Bool("once", false, "三轮快速扫描后退出（调试用）")
	backfill := fs.Bool("backfill", false, "全量回填（忽略每来源 200 个文件的截断）")
	interval := fs.Duration("interval", 10*time.Second, "轮询间隔")
	quiet := fs.Bool("quiet", false, "静默模式（仅输出错误，适合后台自启）")
	detach := fs.Bool("detach", false, "后台分离启动（无控制台；日志写 <状态目录>/logs/watch.log，父进程立即退出）")
	detachChild := fs.Bool("detach-child", false, "内部标志：--detach 派生的子进程")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("watch 不接受位置参数")
	}

	if *detach && !*detachChild {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		child := exec.Command(exe, append(os.Args[1:], "--detach-child")...)
		child.SysProcAttr = detachSysProcAttr()
		if err := child.Start(); err != nil {
			return fmt.Errorf("后台启动失败：%v", err)
		}
		fmt.Println("watcher 已在后台启动")
		return nil
	}

	// 分离子进程没有控制台：尽早把日志接到文件上，后面登录态之类的启动失败
	// 也才有迹可查。
	if *detachChild {
		if stateDir, err := watcher.StateDir(); err == nil {
			if f := redirectLogToStateDir(stateDir, "watch.log"); f != nil {
				defer f.Close()
			}
		}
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
		ServerURL:      host,
		Token:          token,
		CodexDir:       filepath.Join(home, ".codex"),
		ClaudeDir:      filepath.Join(home, ".claude"),
		ZcodeDir:       filepath.Join(home, ".zcode"),
		AntigravityDir: filepath.Join(home, ".gemini", "antigravity"),
		Interval:       *interval,
		Once:           *once,
		Backfill:       *backfill,
		Quiet:          *quiet,
	}

	// 分享循环（skill 的清单上报、取指令与安装）跟着 watcher 一起跑；
	// 两家的目录与采集用的是同几个。安装记账在 state.db；打不开时安装停用
	// 但采集与清单不受影响（Ledger=nil，Tick 对 install/uninstall 记日志跳过）。
	// 取指令开等待式：网页点了分享/导入/卸载之后几乎立刻执行，不用等下一轮
	// 60 秒；旧服务端不认等待式时自动退回每轮一次。
	agents := agentcfg.Config{ClaudeDir: cfg.ClaudeDir, CodexDir: cfg.CodexDir}
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	lib := library.Config{ServerURL: host, Token: token, Agents: agents, Quiet: *quiet,
		PollWait: library.DefaultPollWait}
	if stateDir, serr := watcher.StateDir(); serr == nil {
		lib.LibraryDir = filepath.Join(stateDir, "library")
		if ledger, lerr := library.OpenLedger(filepath.Join(stateDir, "state.db")); lerr == nil {
			lib.Ledger = ledger
		} else {
			fmt.Fprintf(os.Stderr, "lumen: 安装记账不可用（%v），分享安装停用\n", lerr)
		}
	}
	cfg.ShareLoop = func(ctx context.Context) { library.Run(ctx, lib) }

	// 团队仓库对账循环（stage-2 设计 §3/§4）：settings.sync 配置了仓库才注入，
	// 与 ShareLoop 共用同一套 agent 目录、library 目录与安装记账。没有配置或
	// 记账不可用时保持 nil（watcher 不启动 goroutine）。
	if lib.Ledger != nil {
		if settings, serr := client.LoadSettings(); serr == nil && settings.SyncEnabled() {
			rec, rerr := newReconciler(settings.Sync.Repo, settings.Sync.Ref, agents, lib.Ledger, *quiet)
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "lumen: 对账循环不可用（%v）\n", rerr)
			} else {
				cfg.ReconcileLoop = func(ctx context.Context) { reconcile.Run(ctx, rec) }
			}
		}
	}

	// hook 采集的 drain 循环（hook-capture 设计 §9）：把 spool 事件合成会话并走
	// 既有上传管线。登录态每轮经 LoadAuth 现取——未登录整轮静默跳过；上传复用
	// watcher.Upload（hook 合成稿没有图片，blob 恒 nil；repo 归属由 Upload 内的
	// fillGitRepo 按会话 cwd 补齐）。spool 落点与 lumen hook 接收器同一个目录。
	drain := &hookcap.Drainer{
		Spool: hookcap.Spool{Dir: hookSpoolDir()},
		Auth: func() (string, string, bool) {
			h, t, err := client.LoadAuth()
			if err != nil {
				return "", "", false
			}
			return h, t, true
		},
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			_, err := watcher.Upload(ctx, host, token, tr, nil)
			return err
		},
		Quiet: *quiet,
	}
	cfg.DrainLoop = func(ctx context.Context) { hookcap.DrainLoop(ctx, drain) }

	// Ctrl-C / 终止信号 → 干净退出（释放单例锁与状态库）
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return watcher.Run(ctx, cfg)
}
