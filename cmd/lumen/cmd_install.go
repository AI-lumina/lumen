package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const launchAgentLabel = "com.lumen.watcher"

// darwinInstallPlan 描述 macOS 下 lumen install 的落位方案（纯函数产出，便于跨平台单测）。
type darwinInstallPlan struct {
	IsBundle       bool   // 当前是否从 *.app/Contents/MacOS/<bin> 运行
	NeedCopyBundle bool   // 是否需要把 .app 整包复制到 TargetBundle
	SourceBundle   string // 源 .app 目录（IsBundle=true 时非空）
	TargetBundle   string // 稳定 .app 目录（IsBundle=true 时非空）
	TargetBin      string // 稳定可执行文件完整路径
	CLISymlink     string // ~/.local/bin/lumen 软链路径（仅 IsBundle=true 时创建）
}

// planDarwinInstall 根据当前可执行文件路径与用户家目录计算 macOS 稳定安装路径：
//   - 若已在 ~/Applications/Lumen.app 或 /Applications/Lumen.app 内，则原地认定为稳定路径；
//   - 若为其他位置的 .app（如 ~/Downloads/Lumen.app），则计划整包安装到 ~/Applications/Lumen.app；
//   - 若为裸二进制，则计划复制到 ~/.local/bin/lumen。
func planDarwinInstall(self, home string) darwinInstallPlan {
	cleaned := filepath.Clean(self)
	cliBin := filepath.Join(home, ".local", "bin", "lumen")
	userApp := filepath.Join(home, "Applications", "Lumen.app")
	systemApp := filepath.Clean("/Applications/Lumen.app")

	if bundleRoot, ok := appBundleRoot(cleaned); ok {
		binName := filepath.Base(cleaned)
		if samePath(bundleRoot, userApp) || samePath(bundleRoot, systemApp) {
			return darwinInstallPlan{
				IsBundle:       true,
				NeedCopyBundle: false,
				SourceBundle:   bundleRoot,
				TargetBundle:   bundleRoot,
				TargetBin:      filepath.Join(bundleRoot, "Contents", "MacOS", binName),
				CLISymlink:     cliBin,
			}
		}
		return darwinInstallPlan{
			IsBundle:       true,
			NeedCopyBundle: true,
			SourceBundle:   bundleRoot,
			TargetBundle:   userApp,
			TargetBin:      filepath.Join(userApp, "Contents", "MacOS", binName),
			CLISymlink:     cliBin,
		}
	}

	return darwinInstallPlan{
		IsBundle:       false,
		NeedCopyBundle: false,
		TargetBin:      cliBin,
	}
}

// appBundleRoot 判断 exePath 是否位于 <dir>/<Name>.app/Contents/MacOS/<bin> 结构中。
func appBundleRoot(exePath string) (string, bool) {
	cleaned := filepath.Clean(exePath)
	macOSDir := filepath.Dir(cleaned)
	if !strings.EqualFold(filepath.Base(macOSDir), "MacOS") {
		return "", false
	}
	contentsDir := filepath.Dir(macOSDir)
	if !strings.EqualFold(filepath.Base(contentsDir), "Contents") {
		return "", false
	}
	bundleRoot := filepath.Dir(contentsDir)
	base := filepath.Base(bundleRoot)
	if len(base) <= len(".app") || !strings.EqualFold(filepath.Ext(base), ".app") {
		return "", false
	}
	return bundleRoot, true
}

// findInstallDefaultsSource 按优先级查找待随 install 复制的 defaults.json 源文件。
func findInstallDefaultsSource(self string, plan darwinInstallPlan) string {
	var candidates []string
	if plan.IsBundle {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(plan.SourceBundle), "defaults.json"),
			filepath.Join(plan.SourceBundle, "Contents", "Resources", "defaults.json"),
		)
	}
	candidates = append(candidates, filepath.Join(filepath.Dir(self), "defaults.json"))
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// renderLaunchAgentPlist 生成用户级 macOS LaunchAgent plist 内容。
// KeepAlive 明确设为 false（与 Windows HKCU Run 一致）：登录拉起一次，避免未配置
// 服务器时死循环重启，也不与 lumen logout / 自更新停 watcher 冲突。
func renderLaunchAgentPlist(label, targetBin, logPath string) ([]byte, error) {
	var buf bytes.Buffer
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	fmt.Fprintf(&buf, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>watch</string>
		<string>--quiet</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<false/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, esc(label), esc(targetBin), esc(logPath), esc(logPath))
	return buf.Bytes(), nil
}

// samePath 判断两个路径是否指向同一位置（Windows 与默认 macOS 大小写不敏感）。
func samePath(a, b string) bool {
	if aa, err := filepath.EvalSymlinks(a); err == nil {
		a = aa
	}
	if bb, err := filepath.EvalSymlinks(b); err == nil {
		b = bb
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "linux" {
		return ca == cb
	}
	return strings.EqualFold(ca, cb)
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

// copyDirAtomic 将整个目录树经同级临时目录原子替换到 dst（保留权限位与符号链接）。
// 覆盖已有 dst 时先移位备份，替换失败自动回滚，成功后再删旧备份。
func copyDirAtomic(src, dst string) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dst)+".new-*")
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.RemoveAll(tmp)
		}
	}()

	if err := copyDirTree(src, tmp); err != nil {
		return err
	}

	var backup string
	if _, err := os.Lstat(dst); err == nil {
		backup = fmt.Sprintf("%s.old-%d", dst, os.Getpid())
		_ = os.RemoveAll(backup)
		if err := os.Rename(dst, backup); err != nil {
			return fmt.Errorf("移走旧目录 %s 失败：%w", dst, err)
		}
	}

	if err := os.Rename(tmp, dst); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dst)
		}
		return fmt.Errorf("换入目录 %s 失败：%w", dst, err)
	}
	cleanupTmp = false
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := dst
		if rel != "." {
			target = filepath.Join(dst, rel)
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		case info.IsDir():
			return os.MkdirAll(target, mode.Perm())
		default:
			return copyFileMode(p, target, mode.Perm())
		}
	})
}

func copyFileMode(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
