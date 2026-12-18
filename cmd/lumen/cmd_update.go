package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"lumen/internal/client"
	"lumen/internal/update"
	"lumen/internal/version"
	"lumen/internal/watcher"
)

// 包级可测试钩子：生产环境指向真实实现，单元测试可替换。
var (
	updateLatestFn         = update.Latest
	updateStageFn          = update.StageBinary
	updateInstallFn        = update.InstallBinaryAside
	currentVersionFn       = func() string { return version.Version }
	updateExecutableFn     = update.Executable
	updateWatcherRunningFn = watcherRunning
	updateStopWatcherFn    = func() error { return watcher.Stop(20 * time.Second) }
	updateStartWatcherFn   = startWatcherWithExe
)

func startWatcherWithExe(exe string) error {
	cmd := exec.Command(exe, "watch", "--quiet", "--detach-child")
	cmd.SysProcAttr = detachSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

type updateFlags struct {
	checkOnly bool
	mirror    string
	mirrorSet bool
	proxy     string
	proxySet  bool
}

// cmdUpdate 实现 `lumen update` 及子命令：
//
//	lumen update [check] [--mirror <prefix|off>] [--proxy <url|direct|off>]
//	lumen update auto [on|off] [download|notify] [30m|1h|6h|24h]
//	lumen update mirror [<prefix>|off]
//	lumen update proxy [<url>|direct|off]
func cmdUpdate(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "auto":
			return cmdUpdateAuto(args[1:])
		case "mirror":
			return cmdUpdateMirror(args[1:])
		case "proxy":
			return cmdUpdateProxy(args[1:])
		}
	}

	flags, err := parseUpdateFlags(args)
	if err != nil {
		return err
	}
	return runUpdate(flags)
}

func parseUpdateFlags(args []string) (updateFlags, error) {
	var f updateFlags
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "check":
			f.checkOnly = true
		case arg == "--mirror":
			if i+1 >= len(args) {
				return f, errors.New("--mirror 缺少镜像前缀参数（示例：--mirror https://ghfast.top/ 或 --mirror off）")
			}
			i++
			val, err := validateMirrorFlag(args[i])
			if err != nil {
				return f, err
			}
			f.mirror = val
			f.mirrorSet = true
		case strings.HasPrefix(arg, "--mirror="):
			val, err := validateMirrorFlag(strings.TrimPrefix(arg, "--mirror="))
			if err != nil {
				return f, err
			}
			f.mirror = val
			f.mirrorSet = true
		case arg == "--proxy":
			if i+1 >= len(args) {
				return f, errors.New("--proxy 缺少代理地址参数（示例：--proxy http://127.0.0.1:7890、direct 或 off）")
			}
			i++
			val, err := validateProxyFlag(args[i])
			if err != nil {
				return f, err
			}
			f.proxy = val
			f.proxySet = true
		case strings.HasPrefix(arg, "--proxy="):
			val, err := validateProxyFlag(strings.TrimPrefix(arg, "--proxy="))
			if err != nil {
				return f, err
			}
			f.proxy = val
			f.proxySet = true
		case strings.HasPrefix(arg, "-"):
			return f, fmt.Errorf("未知选项 %q（支持 --mirror <前缀|off>、--proxy <地址|direct|off>）", arg)
		default:
			return f, fmt.Errorf("未知参数 %q（用法：lumen update [check|auto|mirror|proxy]）", arg)
		}
	}
	return f, nil
}

func validateMirrorFlag(raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", errors.New("--mirror 参数不能为空（示例：https://ghfast.top/ 或 off）")
	}
	if strings.EqualFold(val, "off") || strings.EqualFold(val, "none") {
		return "off", nil
	}
	if err := update.CheckMirror(val); err != nil {
		return "", fmt.Errorf("镜像前缀无效（应为 http(s):// 地址，例如 https://ghfast.top/）：%q", update.RedactProxy(val))
	}
	return val, nil
}

func validateProxyFlag(raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", errors.New("--proxy 参数不能为空（示例：http://127.0.0.1:7890、direct 或 off）")
	}
	if strings.EqualFold(val, "off") || strings.EqualFold(val, "none") {
		return "off", nil
	}
	if strings.EqualFold(val, "direct") {
		return "direct", nil
	}
	if err := update.CheckProxy(val); err != nil {
		return "", err
	}
	return val, nil
}

func runUpdate(flags updateFlags) error {
	settings, err := client.LoadSettings()
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}

	baseCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 代理优先取 CLI flag：--proxy off 表示不覆盖、按环境变量；--proxy direct 表示强制直连。
	if flags.proxySet {
		if flags.proxy != "off" {
			baseCtx = update.WithProxy(baseCtx, flags.proxy)
		}
	} else if p := settings.UpdateProxy(); p != "" {
		baseCtx = update.WithProxy(baseCtx, p)
	}

	// 镜像优先取 CLI flag：--mirror off 表示绕过 settings.json 中的镜像配置。
	if flags.mirrorSet {
		baseCtx = update.WithMirror(baseCtx, flags.mirror)
	} else if m := settings.UpdateMirror(); m != "" {
		baseCtx = update.WithMirror(baseCtx, m)
	}

	checkCtx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	rel, err := updateLatestFn(checkCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("检查更新失败：%w", err)
	}
	if rel == nil {
		return errors.New("未获取到有效的发布版本信息")
	}

	cur := currentVersionFn()
	latestVer := update.NormalizeVersion(rel.Version)
	if !update.Released(cur) {
		fmt.Printf("当前为源码构建（%s）；最新发布版本为 v%s\n", cur, latestVer)
		if rel.URL != "" {
			fmt.Printf("发布页：%s\n", rel.URL)
		}
		if flags.checkOnly {
			return nil
		}
		return errors.New("当前为源码/开发构建，已拒绝自动覆盖；请从发布页下载正式版本")
	}

	if !update.Newer(rel.Version, cur) {
		fmt.Printf("当前已是最新版本（v%s）。\n", update.NormalizeVersion(cur))
		return nil
	}

	if flags.checkOnly {
		fmt.Printf("发现新版本：v%s（当前 v%s）\n", latestVer, update.NormalizeVersion(cur))
		if rel.URL != "" {
			fmt.Printf("发布页：%s\n", rel.URL)
		}
		return nil
	}

	exe, err := updateExecutableFn()
	if err != nil {
		return fmt.Errorf("无法定位当前可执行文件：%w", err)
	}
	dir := filepath.Dir(exe)
	if !update.Writable(dir) {
		return fmt.Errorf("目录 %s 无写入权限，无法就地更新（请手工下载新版本覆盖）", dir)
	}

	tty := isTTY(os.Stdout)
	var (
		progMu        sync.Mutex
		hadInline     bool
		lastLineWidth int
		lastPrint     time.Time
		lastStep      string
		rateMarks     []downloadRateMark
	)
	finishInline := func() {
		if hadInline {
			fmt.Println()
			hadInline = false
			lastLineWidth = 0
		}
	}

	if !tty {
		fmt.Printf("正在下载 v%s…\n", latestVer)
	}

	dlCtx := update.WithProgress(baseCtx, func(done, total int64) {
		if !tty {
			return
		}
		progMu.Lock()
		defer progMu.Unlock()
		now := time.Now()
		rateMarks = recordDownloadRate(rateMarks, done, now)
		if total > 0 && done < total && now.Sub(lastPrint) < 100*time.Millisecond {
			return
		}
		if total <= 0 && now.Sub(lastPrint) < 100*time.Millisecond {
			return
		}
		lastPrint = now
		speed := calcDownloadSpeed(rateMarks, done, now)
		line := formatProgressLine(latestVer, done, total, speed)
		w := termDisplayWidth(line)
		pad := ""
		if w < lastLineWidth {
			pad = strings.Repeat(" ", lastLineWidth-w)
		}
		fmt.Printf("\r%s%s", line, pad)
		lastLineWidth = w
		hadInline = true
	})
	dlCtx = update.WithStep(dlCtx, func(step string) {
		progMu.Lock()
		defer progMu.Unlock()
		if step == lastStep {
			return
		}
		lastStep = step
		var msg string
		switch step {
		case update.StepRetry:
			rateMarks = nil
			msg = "下载中断，正在重试…"
		case update.StepVerify:
			msg = "正在校验 SHA-256…"
		case update.StepUnpack:
			msg = "正在解包新版本…"
		default:
			return
		}
		finishInline()
		fmt.Println(msg)
	})

	staged, err := updateStageFn(dlCtx, rel)
	progMu.Lock()
	finishInline()
	progMu.Unlock()
	if err != nil {
		return err
	}

	if _, err := updateInstallFn(staged, exe); err != nil {
		return err
	}
	fmt.Printf("已更新到 v%s：%s\n", latestVer, exe)

	if updateWatcherRunningFn() {
		fmt.Println("检测到后台采集（watcher）正在运行，正在重启以切换到新版本…")
		if err := updateStopWatcherFn(); err != nil {
			fmt.Fprintf(os.Stderr, "lumen: 停止旧版 watcher 失败：%v（新版程序已替换完成，请手动重启 watcher）\n", err)
		} else if err := updateStartWatcherFn(exe); err != nil {
			fmt.Fprintf(os.Stderr, "lumen: 拉起新版 watcher 失败：%v（新版程序已替换完成，请运行 lumen watch 启动）\n", err)
		} else {
			fmt.Println("后台采集（watcher）已切换到新版本。")
		}
	}

	switch runtime.GOOS {
	case "windows":
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			installed := filepath.Join(localAppData, "Programs", "lumen", "lumen.exe")
			if _, err := os.Stat(installed); err == nil && !samePath(exe, installed) {
				fmt.Printf("提示：检测到另一份安装副本 %s，如需同步更新请运行该路径的 lumen update 或重新执行 lumen install。\n", installed)
			}
		}
	case "darwin":
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			installed := filepath.Join(home, "Applications", "Lumen.app", "Contents", "MacOS", "lumen")
			if _, err := os.Stat(installed); err == nil && !samePath(exe, installed) {
				fmt.Printf("提示：检测到另一份安装副本 %s，如需同步更新请运行该路径的 lumen update 或重新执行 lumen install。\n", installed)
			}
		}
	}

	fmt.Println("如已打开 lumen 桌面端，请重启桌面端以生效。")
	return nil
}

func cmdUpdateAuto(args []string) error {
	settings, err := client.LoadSettings()
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}
	if len(args) == 0 {
		printAutoUpdateSettings(settings)
		return nil
	}

	var (
		autoCheck    *bool
		autoDownload *bool
		everyMinutes int
	)
	for _, raw := range args {
		tok := strings.ToLower(strings.TrimSpace(raw))
		switch tok {
		case "on":
			v := true
			autoCheck = &v
		case "off":
			v := false
			autoCheck = &v
		case "download":
			v := true
			autoDownload = &v
		case "notify":
			v := false
			autoDownload = &v
		case "30m":
			everyMinutes = 30
		case "1h":
			everyMinutes = 60
		case "6h":
			everyMinutes = 360
		case "24h":
			everyMinutes = 1440
		default:
			return fmt.Errorf("无效的自动更新参数 %q（支持 on|off、download|notify、30m|1h|6h|24h）", raw)
		}
	}

	if settings.Update == nil {
		settings.Update = &client.UpdateSettings{}
	}
	if autoCheck != nil {
		settings.Update.AutoCheck = autoCheck
	}
	if autoDownload != nil {
		settings.Update.AutoDownload = autoDownload
	}
	if everyMinutes > 0 {
		settings.Update.EveryMinutes = everyMinutes
	}
	if err := settings.Save(); err != nil {
		return fmt.Errorf("保存配置失败：%w", err)
	}
	printAutoUpdateSettings(settings)
	return nil
}

func printAutoUpdateSettings(s *client.Settings) {
	checkState := "开"
	if !s.UpdateAutoCheck() {
		checkState = "关"
	}
	mode := "download（自动下载）"
	if !s.UpdateAutoDownload() {
		mode = "notify（仅提醒）"
	}
	fmt.Printf("自动更新：%s | 模式：%s | 周期：%s\n", checkState, mode, formatUpdateEvery(s.UpdateEveryMinutes()))
}

func formatUpdateEvery(minutes int) string {
	switch minutes {
	case 30:
		return "30m"
	case 60:
		return "1h"
	case 360:
		return "6h"
	case 1440:
		return "24h"
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

func cmdUpdateMirror(args []string) error {
	if len(args) > 1 {
		return errors.New("用法：lumen update mirror [<前缀>|off]")
	}
	settings, err := client.LoadSettings()
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}
	if len(args) == 0 {
		if m := settings.UpdateMirror(); m != "" {
			fmt.Printf("当前更新镜像：%s\n", update.RedactProxy(m))
		} else {
			fmt.Println("当前更新镜像：未配置（直连）")
		}
		return nil
	}

	val := strings.TrimSpace(args[0])
	if strings.EqualFold(val, "off") || strings.EqualFold(val, "none") {
		if settings.Update != nil {
			settings.Update.Mirror = ""
		}
		if err := settings.Save(); err != nil {
			return fmt.Errorf("保存配置失败：%w", err)
		}
		fmt.Println("已清除更新镜像（恢复直连）。")
		return nil
	}

	if err := update.CheckMirrorURL(val); err != nil {
		return fmt.Errorf("镜像前缀必须是完整的 https:// 地址（例如 https://ghfast.top/），收到 %q", update.RedactProxy(val))
	}
	if settings.Update == nil {
		settings.Update = &client.UpdateSettings{}
	}
	settings.Update.Mirror = val
	if err := settings.Save(); err != nil {
		return fmt.Errorf("保存配置失败：%w", err)
	}
	fmt.Printf("已设置更新镜像：%s\n", update.RedactProxy(val))
	return nil
}

func cmdUpdateProxy(args []string) error {
	if len(args) > 1 {
		return errors.New("用法：lumen update proxy [<地址>|direct|off]")
	}
	settings, err := client.LoadSettings()
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}
	if len(args) == 0 {
		p := settings.UpdateProxy()
		switch p {
		case "":
			fmt.Println("当前更新代理：未配置（跟随系统/环境变量）")
		case "direct":
			fmt.Println("当前更新代理：direct（强制直连）")
		default:
			fmt.Printf("当前更新代理：%s\n", update.RedactProxy(p))
		}
		return nil
	}

	val := strings.TrimSpace(args[0])
	if strings.EqualFold(val, "off") || strings.EqualFold(val, "none") {
		if settings.Update != nil {
			settings.Update.Proxy = ""
		}
		if err := settings.Save(); err != nil {
			return fmt.Errorf("保存配置失败：%w", err)
		}
		fmt.Println("已清除更新代理（恢复跟随环境变量）。")
		return nil
	}

	if strings.EqualFold(val, "direct") {
		val = "direct"
	} else if err := update.CheckProxy(val); err != nil {
		return err
	}
	if settings.Update == nil {
		settings.Update = &client.UpdateSettings{}
	}
	settings.Update.Proxy = val
	if err := settings.Save(); err != nil {
		return fmt.Errorf("保存配置失败：%w", err)
	}
	if val == "direct" {
		fmt.Println("已设置更新代理：direct（强制直连）")
	} else {
		fmt.Printf("已设置更新代理：%s\n", update.RedactProxy(val))
	}
	return nil
}

// termDisplayWidth 估算终端列宽（ASCII 占 1 列，非 ASCII 占 2 列），用于 TTY 单行覆盖补空格防残影。
func termDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		if r < 128 {
			w++
		} else {
			w += 2
		}
	}
	return w
}

const cliRateWindow = 4 * time.Second

type downloadRateMark struct {
	at   time.Time
	done int64
}

func recordDownloadRate(marks []downloadRateMark, done int64, now time.Time) []downloadRateMark {
	if n := len(marks); n > 0 && done < marks[n-1].done {
		marks = nil
	}
	if n := len(marks); n > 0 && now.Sub(marks[n-1].at) < 200*time.Millisecond {
		return marks
	}
	i := 0
	for i+1 < len(marks) && now.Sub(marks[i+1].at) >= cliRateWindow {
		i++
	}
	if i > 0 {
		marks = append([]downloadRateMark(nil), marks[i:]...)
	}
	return append(marks, downloadRateMark{at: now, done: done})
}

func calcDownloadSpeed(marks []downloadRateMark, done int64, now time.Time) int64 {
	for _, m := range marks {
		d := now.Sub(m.at)
		if d <= cliRateWindow+time.Second {
			if d < 200*time.Millisecond || done <= m.done {
				return 0
			}
			return int64(float64(done-m.done) / d.Seconds())
		}
	}
	return 0
}

func formatDownloadSpeed(bps int64) string {
	const (
		kb = 1024
		mb = 1024 * 1024
	)
	switch {
	case bps >= mb:
		return fmt.Sprintf("%.1f MB/s", float64(bps)/float64(mb))
	case bps >= kb:
		return fmt.Sprintf("%.1f KB/s", float64(bps)/float64(kb))
	default:
		return fmt.Sprintf("%d B/s", bps)
	}
}

func formatProgressLine(ver string, done, total, speed int64) string {
	doneMB := float64(done) / (1024 * 1024)
	var line string
	if total > 0 {
		pct := float64(done) * 100 / float64(total)
		if pct > 100 {
			pct = 100
		}
		totalMB := float64(total) / (1024 * 1024)
		line = fmt.Sprintf("正在下载 v%s：%.1f%%（%.2f / %.2f MB）", ver, pct, doneMB, totalMB)
	} else {
		line = fmt.Sprintf("正在下载 v%s：%.2f MB", ver, doneMB)
	}
	if speed > 0 {
		line += " " + formatDownloadSpeed(speed)
	}
	return line
}
