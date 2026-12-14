package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"lumen/internal/client"
)

// cmdLogin 实现 lumen login [host]：设备码流程 → 浏览器授权 → token 入 keyring。
// host 缺省用可编辑的 defaults.json（设备配置目录 / 安装目录旁的默认服务器），
// 显式给出则覆盖。
func cmdLogin(args []string) error {
	if len(args) > 1 {
		return errors.New("用法：lumen login [服务器地址]（缺省用 defaults.json 里的默认服务器；如 lumen login http://127.0.0.1:3000）")
	}
	host := defaultHost()
	if len(args) == 1 {
		host = args[0]
	} else if host == "" {
		return errors.New("未配置默认服务器：请运行 lumen login <服务器地址>")
	}
	return runLoginFlow(host, bufio.NewReader(os.Stdin))
}

// runLoginFlow 完整设备码登录（guided setup 与 login 子命令共用）：
// 申请设备码 → 打开浏览器 → 5s 轮询（slow_down 退避）→ SaveToken + SaveServerConfig。
func runLoginFlow(host string, _ *bufio.Reader) error {
	ctx := context.Background()

	dc, err := client.DeviceCode(ctx, host)
	if err != nil {
		return fmt.Errorf("连接服务器失败（%s）：%v", host, err)
	}

	url := verificationURL(host, dc.VerificationURI)
	fmt.Printf("\n  在浏览器打开：%s\n  输入授权码：%s\n\n", url, dc.UserCode)
	openBrowser(url)

	interval := time.Duration(dc.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(10 * time.Minute)

	fmt.Print("等待浏览器授权")
	for {
		token, err := client.DevicePoll(ctx, host, dc.DeviceCode)
		switch {
		case err == nil:
			if err := client.SaveToken(host, token); err != nil {
				return fmt.Errorf("保存 token 失败：%v", err)
			}
			fmt.Printf("\n\n登录成功：%s\n下一步：运行 lumen install 启动后台采集\n", host)
			return nil
		case errors.Is(err, client.ErrDenied):
			return errors.New("授权被拒绝；如需重试请重新运行 lumen login")
		case errors.Is(err, client.ErrExpired):
			return errors.New("授权码已过期；请重新运行 lumen login")
		case errors.Is(err, client.ErrPending):
			if errors.Is(err, client.ErrSlowDown) {
				interval *= 2 // 服务器要求放慢轮询
				if interval > 30*time.Second {
					interval = 30 * time.Second
				}
			}
			fmt.Print(".")
			if time.Now().After(deadline) {
				return errors.New("等待授权超时（10 分钟）")
			}
			time.Sleep(interval)
		default:
			return fmt.Errorf("轮询授权状态失败：%v", err)
		}
	}
}

// verificationURL 把服务端返回的 verification_uri（可能是相对路径）拼成完整 URL。
func verificationURL(host, uri string) string {
	if uri == "" {
		uri = "/device"
	}
	if strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
		return uri
	}
	return strings.TrimRight(host, "/") + "/" + strings.TrimLeft(uri, "/")
}

// openBrowser 尽力打开系统浏览器；失败只提示，不中断登录流程。
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		fmt.Println("（无法自动打开浏览器，请手动访问上面的链接）")
	}
}
