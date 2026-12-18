// Command lumen 是 lumen 客户端 CLI：登录、状态、watcher、自启、手动上传与
// allow/deny 设置。stdlib flag + 手写子命令分发（不引 cobra）。
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
	"lumen/internal/version"
	"lumen/internal/watcher"
)

const defaultServerHost = "http://127.0.0.1:3000"

// defaultHost 返回双击引导 / 缺省登录用的服务器地址：读可编辑的 defaults.json
// （设备配置目录优先，其次可执行文件旁边；本地包带本机地址、服务器包带团队
// 地址），都没有才回退本机 3000。显式 `lumen login <host>` / --host 永远可覆盖。
func defaultHost() string {
	if u := client.DefaultServerURL(); u != "" {
		return u
	}
	return defaultServerHost
}

var commands = map[string]func([]string) error{
	"login":       cmdLogin,
	"status":      cmdStatus,
	"watch":       cmdWatch,
	"install":     cmdInstall,
	"upload":      cmdUpload,
	"pull":        cmdPull,
	"allow":       cmdAllow,
	"deny":        cmdDeny,
	"share":       cmdShare,
	"logout":      cmdLogout,
	"library":     cmdLibrary,
	"hook":        cmdHook,
	"hooks":       cmdHooks,
	"mcp":         cmdMcp,
	"expert":      cmdExpert,
	"sync":        cmdSync,
	"ui":          cmdUi,
	"update":      cmdUpdate,
	"prune-codex": cmdPruneCodex,
}

func cleanupUpdateArtifacts() {
	if exe, err := update.Executable(); err == nil {
		update.RemoveOld(exe)
		update.RemoveStaleStage(exe)
	}
}

// normalizeArgs 过滤 macOS LaunchServices / Finder 启动 .app 时注入的 -psn_* 参数，
// 避免双击启动进入无参数桌面壳前被误判为未知子命令。
func normalizeArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if strings.HasPrefix(a, "-psn_") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func main() {
	// 若由上一版本重启拉起，先报活并等待旧进程及其 WebView2 子进程彻底退出（无环境变量时零 I/O）。
	update.AwaitPredecessor()

	args := normalizeArgs(os.Args[1:])

	// 全局 --host：为无参数引导模式提供默认服务器地址
	guidedHost := ""
	for len(args) >= 2 && args[0] == "--host" {
		guidedHost = args[1]
		args = args[2:]
	}

	// --version：打印构建注入的版本后退出（放在子命令分发前）。
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-version") {
		fmt.Printf("lumen %s\n", version.String())
		return
	}

	if len(args) == 0 {
		cleanupUpdateArtifacts()
		// 无参数（双击 exe）的入口按构建标签二选一：桌面窗口构建直接开壳，
		// 浏览器构建走终端里的引导。
		if err := runNoArgs(guidedHost); err != nil {
			fmt.Fprintln(os.Stderr, "lumen:", err)
			os.Exit(1)
		}
		return
	}

	fn, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n用法：lumen <login|status|watch|install|upload|pull|allow|deny|share|library|hooks|sync|mcp|ui|update|prune-codex|logout>\n", args[0])
		fmt.Fprintln(os.Stderr, "  login <host>   设备码登录（浏览器授权）")
		fmt.Fprintln(os.Stderr, "  status         登录态 + watcher 运行状态")
		fmt.Fprintln(os.Stderr, "  watch          启动会话采集循环 [--once|--backfill|--interval 10s|--quiet]")
		fmt.Fprintln(os.Stderr, "  install        复制到稳定路径 + 注册开机自启 + 立即拉起")
		fmt.Fprintln(os.Stderr, "  upload <file>  手动上传单个会话文件")
		fmt.Fprintln(os.Stderr, "  pull <会话id>  把 Codex 会话同步到本机 Codex，接着聊 [--cwd <目录>]")
		fmt.Fprintln(os.Stderr, "  prune-codex    清理历史误采的 Codex subagent 会话（按当前登录用户）")
		fmt.Fprintln(os.Stderr, "  allow / deny   允许/禁止当前目录对应仓库上传")
		fmt.Fprintln(os.Stderr, "  share on|off   打开/关闭 skill 清单的上报")
		fmt.Fprintln(os.Stderr, "  hooks install|remove|status [--tool <id>]")
		fmt.Fprintln(os.Stderr, "                 安装/卸载/查看各 agent 工具的 hook 采集条目（显式写配置）")
		fmt.Fprintln(os.Stderr, "  mcp            运行 MCP server（由 agent 作为子进程启动）")
		fmt.Fprintln(os.Stderr, "  mcp install|uninstall|status [--print]")
		fmt.Fprintln(os.Stderr, "                 写入/移除/查看两家的 lumen MCP 条目；--print 只打印条目供手工粘贴")
		fmt.Fprintln(os.Stderr, "  expert list | import <file.tar.gz> [--publish] | install <slug> | uninstall <slug>")
		fmt.Fprintln(os.Stderr, "                 管理本机隔离专家包及其专属技能（不混入全局 skills 目录）")
		fmt.Fprintln(os.Stderr, "  library list | uninstall <name>")
		fmt.Fprintln(os.Stderr, "                 查看本机已装的分享 / 本地卸载")
		fmt.Fprintln(os.Stderr, "  sync <仓库地址> [--ref main] | off | status")
		fmt.Fprintln(os.Stderr, "                 团队仓库对账（skills/MCP 随仓库装/改/卸）：配置并立即拉一轮 / 关闭并卸载 / 查看状态")
		fmt.Fprintln(os.Stderr, "  ui             lumen 图形界面：登录与登录后的全部业务（默认构建=浏览器窗口；")
		fmt.Fprintln(os.Stderr, "                 -tags wails 构建=桌面窗口+托盘，双击 exe 直接进；已登录时自动拉起后台采集）")
		fmt.Fprintln(os.Stderr, "                 [--addr 127.0.0.1:0] [--no-open] [--browser] [--detach 后台分离启动]")
		fmt.Fprintln(os.Stderr, "  update [check] [--mirror <前缀|off>] [--proxy <地址|direct|off>]")
		fmt.Fprintln(os.Stderr, "                 检查或更新客户端；auto / mirror / proxy 管理自动更新与网络设置")
		fmt.Fprintln(os.Stderr, "  logout         退出登录（吊销服务端会话，清除本机凭据与采集指纹）")
		os.Exit(2)
	}
	switch args[0] {
	case "ui", "watch", "update":
		cleanupUpdateArtifacts()
	}
	if err := fn(args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lumen:", err)
		os.Exit(1)
	}
}

// guidedSetup 是无参数（如双击 exe）时的引导：已登录 → 后续步骤提示；
// 未登录 → 交互式 login 流程。TTY 下结束前等 Enter，避免窗口一闪而过。
func guidedSetup(hostFlag string) error {
	in := bufio.NewReader(os.Stdin)
	host, token, err := client.LoadAuth()
	loggedIn := err == nil
	if loggedIn {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		u, merr := client.Me(ctx, host, token)
		cancel()
		if merr != nil {
			loggedIn = false
			fmt.Printf("登录态无效（%s：%v），重新登录。\n", host, merr)
		} else {
			fmt.Printf("已登录：%s（%s）@ %s\n", displayUser(u), u.Role, host)
		}
	}

	if !loggedIn {
		if !isTTY(os.Stdin) {
			// 非交互环境不进入轮询引导，只给出下一步指令
			return errors.New("尚未登录：请运行 lumen login <服务器地址>（如 lumen login " + defaultHost() + "）")
		}
		if host == "" {
			host = hostFlag
		}
		if host == "" {
			host = defaultHost()
		}
		fmt.Println("欢迎使用 lumen —— AI 团队会话采集客户端")
		if host == "" {
			// 默认配置里没有地址（defaultServerHost 也拿不到）：交互式输入服务器地址
			fmt.Print("服务器地址：")
			line, _ := in.ReadString('\n')
			if host = strings.TrimSpace(line); host == "" {
				return errors.New("服务器地址不能为空；或改用 lumen login <服务器地址>")
			}
		} else {
			fmt.Printf("服务器：%s（如需其他服务器：lumen login <服务器地址>）\n", host)
		}
		if err := runLoginFlow(host, in); err != nil {
			return err
		}
	}

	fmt.Println("\n下一步：")
	fmt.Println("  lumen install    复制到稳定路径并注册开机自启，立即开始后台采集")
	fmt.Println("  lumen status     查看登录与 watcher 状态")
	fmt.Println("  lumen allow/deny 在仓库目录里控制该仓库是否上传")
	enterToClose()
	return nil
}

// requireAuth 读取登录态；未登录给可行动的错误提示。
func requireAuth() (host, token string, err error) {
	host, token, err = client.LoadAuth()
	if err != nil {
		return "", "", errors.New("尚未登录：请先运行 lumen login <服务器地址>")
	}
	return host, token, nil
}

// watcherRunning 用单例锁端口探测 watcher 是否在运行（地址经
// watcher.SingletonProbeAddr：与锁本身同一来源，认 LUMEN_SINGLETON_PORT 覆盖）。
func watcherRunning() bool {
	conn, err := net.DialTimeout("tcp", watcher.SingletonProbeAddr(), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func displayUser(u *client.UserInfo) string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// enterToClose 在 TTY 下等待 Enter（双击场景防止窗口立即关闭）。
func enterToClose() {
	if !isTTY(os.Stdin) {
		return
	}
	fmt.Print("\n按 Enter 关闭窗口…")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

// isTTY 判断文件是否为终端（字符设备）。
func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
