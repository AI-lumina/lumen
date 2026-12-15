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
	"lumen/internal/share"
	"lumen/internal/version"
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
// 申请设备码 → 打开浏览器 → 5s 轮询（slow_down 退避）→ SaveToken + SaveServerConfig
// → 同名同平台旧设备的接管提示。
func runLoginFlow(host string, in *bufio.Reader) error {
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
			fmt.Printf("\n\n登录成功：%s\n", host)
			offerDeviceTakeover(host, token, in)
			fmt.Println("下一步：运行 lumen install 启动后台采集")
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

// offerDeviceTakeover 登录成功后探测同名同平台的旧设备登记（同一台机器反复
// 重登会在设备列表里留下一串旧 token 的孤儿登记），问一句是否接管：接管把旧
// 登记并进本次登录（服务端保留登记时间与网页侧设置），设备列表不再多一台重复
// 的。不接管也没关系，多余的可以在网页「设备」页删除。
// 探测或接管失败一律不挡登录：旧服务端没有这两个接口，静默跳过；非交互 stdin
// 不问（脚本重登不该卡在等输入）。
func offerDeviceTakeover(host, token string, in *bufio.Reader) {
	if !isTTY(os.Stdin) {
		return
	}
	name := localHostname()
	old, err := client.SimilarDevice(context.Background(), host, token, name, runtime.GOOS)
	if err != nil || old == nil {
		return
	}
	fmt.Printf("\n发现同名同平台的旧设备登记：%s（%s）\n  上次在线 %s，登记于 %s\n接管它并沿用其登记历史吗？[Y/n] ",
		old.Name, old.Platform, relTime(old.LastSeenAt), relTime(old.CreatedAt))
	line, err := in.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		fmt.Println("\n  读不到输入，跳过接管；旧登记可在网页「设备」页删除。")
		return
	}
	switch strings.TrimSpace(strings.ToLower(line)) {
	case "", "y", "yes":
	default:
		fmt.Println("  保留旧登记；重复设备可在网页「设备」页删除。")
		return
	}
	info := share.DeviceInfo{Name: name, Platform: runtime.GOOS, Version: version.Version}
	if _, err := client.TakeoverDevice(context.Background(), host, token, old.ID, info); err != nil {
		fmt.Printf("  接管失败（%v）；旧登记可在网页「设备」页手动删除。\n", err)
		return
	}
	fmt.Println("  已接管旧设备，本次登录沿用其登记历史。")
}

// localHostname 与分享循环登记用的名字一致（internal/library 的 hostname）。
func localHostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// relTime 把毫秒时间戳翻成「N 天前 / N 小时前 / N 分钟前 / 刚刚」，接管提示用。
func relTime(ms int64) string {
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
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
