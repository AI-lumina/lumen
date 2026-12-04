// lumen sync：团队仓库对账（stage-2 设计 §3）的配置面。
//
//	lumen sync <仓库地址> [--ref main]   写入 settings 并立即对账一轮
//	lumen sync off                       卸载全部 git/ 条目并清配置
//	lumen sync status                    配置 + 最近一轮对账结果 + 本机 git 来源安装
//
// 对账本身纯本地 + 系统 git（凭据由 git 自己管），不需要登录态；装 MCP 遇到
// 密钥槽时经 keyring / 环境变量 LUMEN_SECRET_<槽名> 取值。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/reconcile"
	"lumen/internal/watcher"
)

func cmdSync(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：lumen sync <仓库地址> [--ref main] | off | status")
	}
	switch args[0] {
	case "off":
		return syncOff()
	case "status":
		return syncStatus()
	default:
		return syncOn(args)
	}
}

// openInstallState 打开本地安装面（agent 目录 + 安装记账），sync 各子命令共用。
func openInstallState() (agentcfg.Config, *library.Ledger, string, error) {
	var agents agentcfg.Config
	if err := agents.Fill(); err != nil {
		return agents, nil, "", err
	}
	dir, err := watcher.StateDir()
	if err != nil {
		return agents, nil, "", err
	}
	// watcher 平时会建好状态目录；CLI 单独跑（如全新机器先敲 sync status）也要能开。
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return agents, nil, "", err
	}
	ledger, err := library.OpenLedger(filepath.Join(dir, "state.db"))
	if err != nil {
		return agents, nil, "", err
	}
	return agents, ledger, dir, nil
}

// newReconciler 从状态目录构造对账引擎（cmd watch 的循环注入与 sync 单轮共用）。
func newReconciler(repo, ref string, agents agentcfg.Config, ledger *library.Ledger, quiet bool) (*reconcile.Reconciler, error) {
	dir, err := watcher.StateDir()
	if err != nil {
		return nil, err
	}
	return &reconcile.Reconciler{
		Repo:       repo,
		Ref:        ref,
		LibraryDir: filepath.Join(dir, "library"),
		SyncDir:    filepath.Join(dir, "sync"),
		Ledger:     ledger,
		Agents:     agents,
		Quiet:      quiet,
	}, nil
}

func syncOn(args []string) error {
	parse := func(as []string) (string, []string, error) {
		fs := flag.NewFlagSet("sync", flag.ContinueOnError)
		ref := fs.String("ref", "main", "团队仓库分支")
		if err := fs.Parse(as); err != nil {
			return "", nil, err
		}
		return *ref, fs.Args(), nil
	}
	// flag 包遇到第一个位置参数就停，而文档形态是 `lumen sync <url> --ref main`：
	// 先吃掉 flags，剩下的位置参数里可能还混着 flags，再解析一遍。
	ref := "main"
	rest := args
	for i := 0; i < 2; i++ {
		var err error
		if ref, rest, err = parse(rest); err != nil {
			return err
		}
	}
	repo := ""
	if len(rest) > 0 {
		repo = strings.TrimSpace(rest[0])
	}
	if repo == "" {
		return errors.New("用法：lumen sync <仓库地址> [--ref main]")
	}
	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	settings.Sync = &client.SyncSettings{Repo: repo, Ref: ref}
	if err := settings.Save(); err != nil {
		return err
	}
	fmt.Printf("已写入配置：仓库 %s（分支 %s）\n", repo, ref)
	fmt.Println("watcher 运行时每 60 秒自动对账。现在先拉一轮：")
	return runReconcileOnce(repo, ref, false)
}

// runReconcileOnce 立即对账一轮并打印结果（lumen sync <url> 用）。
func runReconcileOnce(repo, ref string, quiet bool) error {
	agents, ledger, _, err := openInstallState()
	if err != nil {
		return err
	}
	defer ledger.Close()
	r, err := newReconciler(repo, ref, agents, ledger, quiet)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := r.Reconcile(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "本轮没有跑起来：%v\n", err)
	}
	printResult(res)
	return nil
}

func printResult(res reconcile.Result) {
	if res.Skipped != "" {
		fmt.Println("本轮跳过：" + res.Skipped)
	}
	list := func(label string, names []string) {
		if len(names) > 0 {
			fmt.Printf("  %s：%s\n", label, strings.Join(names, ", "))
		}
	}
	list("新增", res.Installed)
	list("更新", res.Updated)
	list("卸载", res.Removed)
	list("阻断", res.Blocked)
	list("失败", res.Failed)
	if res.Skipped == "" && len(res.Installed)+len(res.Updated)+len(res.Removed)+len(res.Blocked)+len(res.Failed) == 0 {
		fmt.Println("  已是最新。")
	}
}

func syncOff() error {
	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	// 先清配置（幂等）：就算卸载半路失败，下次 watch 也不会再对账。
	settings.Sync = nil
	if err := settings.Save(); err != nil {
		return err
	}
	agents, ledger, dir, err := openInstallState()
	if err != nil {
		return err
	}
	defer ledger.Close()
	recs, err := ledger.List()
	if err != nil {
		return err
	}
	u := library.NewLocalUninstaller(library.Config{
		Agents:     agents,
		LibraryDir: filepath.Join(dir, "library"),
		Ledger:     ledger,
	})
	removed := 0
	for _, rec := range recs {
		if !strings.HasPrefix(rec.ShareID, "git/") {
			continue
		}
		detail, err := u.UninstallLocal(rec)
		if err != nil {
			// 记账保留：用户可修（关掉占着配置的 agent）后 `lumen sync off` 重来。
			fmt.Fprintf(os.Stderr, "卸载 %s 失败：%v\n", rec.ShareID, err)
			continue
		}
		removed++
		fmt.Printf("已卸载 %s：%s\n", rec.Name, detail)
	}
	// 检出目录一并清掉（配置已关，留着只是占磁盘）。
	os.RemoveAll(filepath.Join(dir, "sync", "checkout"))
	if removed == 0 {
		fmt.Println("没有 git 来源的安装。")
	}
	fmt.Println("sync 已关闭。")
	return nil
}

func syncStatus() error {
	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if !settings.SyncEnabled() {
		fmt.Println("sync 未配置（lumen sync <仓库地址> 开启）。")
	} else {
		ref := settings.Sync.Ref
		if ref == "" {
			ref = "main"
		}
		fmt.Printf("仓库：%s（分支 %s）\n", settings.Sync.Repo, ref)
	}
	dir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	res, err := reconcile.LoadLastResult(filepath.Join(dir, "sync"))
	if err != nil {
		return err
	}
	if res == nil {
		fmt.Println("最近一轮：还没有对账记录。")
	} else {
		fmt.Printf("最近一轮（%s）：\n", time.UnixMilli(res.At).Format("2006-01-02 15:04:05"))
		printResult(*res)
	}
	_, ledger, _, err := openInstallState()
	if err != nil {
		return err
	}
	defer ledger.Close()
	recs, err := ledger.List()
	if err != nil {
		return err
	}
	n := 0
	for _, rec := range recs {
		if !strings.HasPrefix(rec.ShareID, "git/") {
			continue
		}
		n++
		line := fmt.Sprintf("  %-8s %-30s v%-3d %s", rec.Kind, rec.Name, rec.Version, rec.State)
		if rec.State == "needs_secret" && rec.Detail != "" {
			line += "（缺: " + rec.Detail + "）"
		}
		fmt.Println(line)
	}
	if n == 0 {
		fmt.Println("本机没有 git 来源的安装。")
	}
	return nil
}
