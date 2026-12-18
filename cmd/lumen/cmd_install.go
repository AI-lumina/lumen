package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const runKeyPath = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
const runValueName = "LumenWatcher"

// cmdInstall 实现 lumen install（Windows 自举三步，全部幂等）：
// 1) 自复制到 %LOCALAPPDATA%\Programs\lumen\lumen.exe（Run 键需要稳定路径）
// 2) reg add HKCU Run 键："<path>" watch --quiet
// 3) 未运行时 detached 拉起一次
func cmdInstall(_ []string) error {
	if runtime.GOOS != "windows" {
		return errors.New("lumen install 仅支持 Windows（自启动依赖注册表 HKCU Run 键）")
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.Abs(self); err != nil {
		return err
	}

	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return errors.New("未找到 %LOCALAPPDATA% 环境变量")
	}
	targetDir := filepath.Join(localAppData, "Programs", "lumen")
	target := filepath.Join(targetDir, "lumen.exe")

	// 1) 自复制（已在目标位置则跳过）
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	// 包里的 defaults.json（默认服务器地址）跟着安装：只在目标还没有时拷贝，
	// 设备上改过的配置不会被升级覆盖。
	if src := filepath.Join(filepath.Dir(self), "defaults.json"); src != filepath.Join(targetDir, "defaults.json") {
		if data, err := os.ReadFile(src); err == nil {
			dst := filepath.Join(targetDir, "defaults.json")
			if _, err := os.Stat(dst); os.IsNotExist(err) {
				if err := os.WriteFile(dst, data, 0o644); err == nil {
					fmt.Println("已安装默认配置：", dst)
				}
			}
		}
	}
	if samePath(self, target) {
		fmt.Println("已位于稳定路径：", target, "（跳过复制）")
	} else {
		if err := copyFile(self, target); err != nil {
			return fmt.Errorf("复制到 %s 失败：%v（若 lumen.exe 正在运行，先执行 taskkill /IM lumen.exe /F 再 install）", target, err)
		}
		fmt.Println("已安装到：", target)
	}

	// 同步刷新已装 lumen MCP 的客户端命令路径指向稳定路径，避免原下载包删除后路径失效。
	if refreshed, failed := refreshInstalledMCPPaths(target); len(refreshed) > 0 || len(failed) > 0 {
		if len(refreshed) > 0 {
			fmt.Printf("已将 %s 的 lumen MCP 路径更新为稳定路径：%s\n", strings.Join(refreshed, "、"), target)
		}
		if len(failed) > 0 {
			fmt.Fprintf(os.Stderr, "提示：以下客户端的 lumen MCP 路径未能自动更新（可手动重跑 lumen mcp install）：%s\n", strings.Join(failed, "；"))
		}
	}

	// 2) HKCU Run 自启动（/f 幂等覆盖）
	runData := fmt.Sprintf(`"%s" watch --quiet --detach`, target) // --detach：登录拉起不弹控制台窗口
	if out, err := exec.Command("reg", "add", runKeyPath, "/v", runValueName,
		"/t", "REG_SZ", "/d", runData, "/f").CombinedOutput(); err != nil {
		return fmt.Errorf("注册开机自启失败：%v\n%s", err, strings.TrimSpace(string(out)))
	}
	fmt.Printf("已注册开机自启：%s\\%s = %s\n", runKeyPath, runValueName, runData)

	// 3) 立即拉起（已在运行则跳过——单例锁保证不重复）
	if watcherRunning() {
		fmt.Println("watcher 已在运行（跳过启动）")
	} else {
		cmd := exec.Command(target, "watch", "--quiet")
		hideWindow(cmd)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("启动 watcher 失败：%v", err)
		}
		// 子进程错误监听：异常退出时留痕（父进程随后退出也不影响子进程运行）
		go func() {
			if err := cmd.Wait(); err != nil {
				fmt.Fprintln(os.Stderr, "lumen watcher 进程退出：", err)
			}
		}()
		fmt.Println("watcher 已在后台启动（watch --quiet）")
	}

	fmt.Println("\n完成。lumen status 查看状态。")
	return nil
}

// samePath 判断两个路径是否指向同一文件（Windows 大小写不敏感）。
func samePath(a, b string) bool {
	if aa, err := filepath.EvalSymlinks(a); err == nil {
		a = aa
	}
	if bb, err := filepath.EvalSymlinks(b); err == nil {
		b = bb
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// copyFile 经临时文件复制（失败不破坏目标），Rename 覆盖旧版本。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}

	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
