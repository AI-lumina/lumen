package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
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

	host := client.ResolveTargetHost()
	if host == "" {
		if h, _, err := client.LoadAuth(); err == nil {
			host = h
		}
	}
	if host == "" {
		return errors.New("尚未配置服务器地址，无法启动采集：请配置 defaults.json 或在客户端内设置/登录服务器")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}

	codexDir := filepath.Join(home, ".codex")
	claudeDir := filepath.Join(home, ".claude")
	zcodeDir := filepath.Join(home, ".zcode")
	antigravityDir := filepath.Join(home, ".gemini", "antigravity")

	// 分享循环（skill 的清单上报、取指令与安装）与设备注册共用同一组 agent 目录。
	agents := agentcfg.Config{ClaudeDir: claudeDir, CodexDir: codexDir}
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	catalogEnabled := true
	if settings, serr := client.LoadSettings(); serr == nil {
		catalogEnabled = settings.CatalogEnabled()
	}
	deviceInfo := client.DefaultDeviceInfo(agents.Detected(), catalogEnabled)

	// 并发安全共享当前采集令牌：优先使用本机持久 device_token；CI/调试场景兼容 LUMEN_TOKEN；
	// 均缺失时留空，由 watcher 主循环按 serverGate 退避调用 EnsureToken 完成自动 enroll。
	var tokenMu sync.RWMutex
	var activeToken string
	getToken := func() string {
		tokenMu.RLock()
		defer tokenMu.RUnlock()
		return activeToken
	}
	setToken := func(tok string) {
		tokenMu.Lock()
		activeToken = tok
		tokenMu.Unlock()
	}

	if _, devTok, err := client.LoadDeviceAuth(host); err == nil && strings.TrimSpace(devTok) != "" {
		setToken(devTok)
	} else if envTok := strings.TrimSpace(os.Getenv("LUMEN_TOKEN")); envTok != "" {
		setToken(envTok)
	}

	ensureToken := func(ctx context.Context) (string, error) {
		if tok := getToken(); tok != "" {
			return tok, nil
		}
		_, tok, err := client.EnsureDeviceEnrolled(ctx, host, deviceInfo)
		if err == nil && strings.TrimSpace(tok) != "" {
			setToken(tok)
			return tok, nil
		}
		// 兼容旧版服务端尚无 /api/device/enroll（404）：若本地存在老用户令牌则平滑回退。
		if status, _, ok := client.APIErrorStatus(err); ok && status == http.StatusNotFound {
			if _, userTok, uerr := client.LoadAuth(); uerr == nil && strings.TrimSpace(userTok) != "" {
				setToken(userTok)
				return userTok, nil
			}
		}
		if err == nil {
			err = errors.New("device enroll returned empty token")
		}
		return "", err
	}

	cfg := watcher.Config{
		ServerURL:      host,
		Token:          getToken(),
		EnsureToken:    ensureToken,
		CodexDir:       codexDir,
		ClaudeDir:      claudeDir,
		ZcodeDir:       zcodeDir,
		AntigravityDir: antigravityDir,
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
	lib := library.Config{
		ServerURL: host,
		Token:     getToken(),
		TokenFunc: getToken,
		Agents:    agents,
		Quiet:     *quiet,
		PollWait:  library.DefaultPollWait,
	}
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
	// 既有上传管线。优先使用当前设备令牌（未登录也能上传），为空时回退 LoadAuth；
	// 上传复用 watcher.Upload（hook 合成稿没有图片，blob 恒 nil；repo 归属由 Upload
	// 内的 fillGitRepo 按会话 cwd 补齐）。spool 落点与 lumen hook 接收器同一个目录。
	drain := &hookcap.Drainer{
		Spool: hookcap.Spool{Dir: hookSpoolDir()},
		Auth: func() (string, string, bool) {
			if t := getToken(); t != "" {
				return host, t, true
			}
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
