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
	"lumen/internal/version"
	"lumen/internal/watcher"
)

const defaultServerHost = "http://127.0.0.1:3000"

// defaultHost 返回双击引导 / 缺省登录用的服务器地址：内嵌配置（defaults.json，
// 随发行包打包）优先，回退本机 3000。显式 `lumen login <host>` / --host 永远可覆盖。
func defaultHost() string {
	if u := client.DefaultServerURL(); u != "" {
		return u
	}
	return defaultServerHost
}

var commands = map[string]func([]string) error{
	"login":   cmdLogin,
	"status":  cmdStatus,
	"watch":   cmdWatch,
	"install": cmdInstall,
	"upload":  cmdUpload,
	"allow":   cmdAllow,
	"deny":    cmdDeny,
	"share":   cmdShare,
	"logout":  cmdLogout,
	"secret":  cmdSecret,
	"library": cmdLibrary,
	"hook":    cmdHook,
	"hooks":   cmdHooks,
	"mcp":     cmdMcp,
	"sync":    cmdSync,
	"ui":      cmdUi,
}

func main() {
	args := os.Args[1:]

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
		if err := guidedSetup(guidedHost); err != nil {
			fmt.Fprintln(os.Stderr, "lumen:", err)
			os.Exit(1)
		}
		return
	}

	fn, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n用法：lumen <login|status|watch|install|upload|allow|deny|share|secret|library|hooks|sync|mcp|ui|logout>\n", args[0])
		fmt.Fprintln(os.Stderr, "  login <host>   设备码登录（浏览器授权）")
		fmt.Fprintln(os.Stderr, "  status         登录态 + watcher 运行状态")
		fmt.Fprintln(os.Stderr, "  watch          启动会话采集循环 [--once|--backfill|--interval 10s|--quiet]")
		fmt.Fprintln(os.Stderr, "  install        复制到稳定路径 + 注册开机自启 + 立即拉起")
		fmt.Fprintln(os.Stderr, "  upload <file>  手动上传单个会话文件")
		fmt.Fprintln(os.Stderr, "  allow / deny   允许/禁止当前目录对应仓库上传")
		fmt.Fprintln(os.Stderr, "  share on|off   打开/关闭 skill 与 MCP 清单的上报")
		fmt.Fprintln(os.Stderr, "  hooks install|remove|status [--tool <id>]")
		fmt.Fprintln(os.Stderr, "                 安装/卸载/查看各 agent 工具的 hook 采集条目（显式写配置）")
		fmt.Fprintln(os.Stderr, "  mcp            运行 MCP server（由 agent 作为子进程启动）")
		fmt.Fprintln(os.Stderr, "  mcp install|uninstall|status [--print]")
		fmt.Fprintln(os.Stderr, "                 写入/移除/查看两家的 lumen MCP 条目；--print 只打印条目供手工粘贴")
		fmt.Fprintln(os.Stderr, "  secret set|rm <MCP名> <槽名>")
		fmt.Fprintln(os.Stderr, "                 录入/删除共享 MCP 的密钥（隐藏输入，存 OS keyring）")
		fmt.Fprintln(os.Stderr, "  library list | uninstall <name>")
		fmt.Fprintln(os.Stderr, "                 查看本机已装的分享 / 本地卸载")
		fmt.Fprintln(os.Stderr, "  sync <仓库地址> [--ref main] | off | status")
		fmt.Fprintln(os.Stderr, "                 团队仓库对账（skills/MCP 随仓库装/改/卸）：配置并立即拉一轮 / 关闭并卸载 / 查看状态")
		fmt.Fprintln(os.Stderr, "  ui             本机图形控制台（默认构建=浏览器打开；-tags wails 构建=桌面窗口+托盘）")
		fmt.Fprintln(os.Stderr, "                 [--addr 127.0.0.1:0] [--no-open] [--browser 强制浏览器模式]")
		fmt.Fprintln(os.Stderr, "  logout         退出登录（吊销服务端会话，清除本机凭据与采集指纹）")
		os.Exit(2)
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
			// 无内嵌默认（自定义构建清空了 defaults.json）：交互式输入服务器地址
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

// watcherRunning 用单例锁端口探测 watcher 是否在运行。
func watcherRunning() bool {
	conn, err := net.DialTimeout("tcp", watcher.SingletonAddr, 500*time.Millisecond)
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
