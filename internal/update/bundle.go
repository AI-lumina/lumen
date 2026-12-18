package update

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const maxExtractedBundleSize = 512 << 20

// AppBundleRoot 判断可执行文件 exe 是否位于 macOS .app Bundle 中
// （<parent>/<Name>.app/Contents/MacOS/<bin>）。
// 命中时返回 bundleRoot（<parent>/<Name>.app）与 exe 相对 bundleRoot 的路径（Contents/MacOS/<bin>）。
func AppBundleRoot(exe string) (bundleRoot, relExe string, ok bool) {
	if strings.TrimSpace(exe) == "" {
		return "", "", false
	}
	cleaned := filepath.Clean(exe)
	macOSDir := filepath.Dir(cleaned)
	if !strings.EqualFold(filepath.Base(macOSDir), "MacOS") {
		return "", "", false
	}
	contentsDir := filepath.Dir(macOSDir)
	if !strings.EqualFold(filepath.Base(contentsDir), "Contents") {
		return "", "", false
	}
	root := filepath.Dir(contentsDir)
	base := filepath.Base(root)
	if len(base) <= len(".app") || !strings.EqualFold(filepath.Ext(base), ".app") {
		return "", "", false
	}
	rel, err := filepath.Rel(root, cleaned)
	if err != nil || rel == "" || strings.HasPrefix(rel, "..") {
		return "", "", false
	}
	return root, filepath.Clean(rel), true
}

func stageAppBundleFor(ctx context.Context, asset Asset, bundleRoot, relExe string) (string, error) {
	stageDir, err := bundleStagePath(bundleRoot)
	if err != nil {
		return "", err
	}
	zipPath := stageDir + ".zip"
	if err := downloadFile(ctx, asset, zipPath); err != nil {
		_ = os.Remove(zipPath)
		_ = os.RemoveAll(stageDir)
		dropEmptyStage(stageDir)
		return "", err
	}
	defer os.Remove(zipPath)

	emitStep(ctx, StepUnpack)
	if err := extractAppBundleFromZip(zipPath, relExe, stageDir); err != nil {
		_ = os.Remove(zipPath)
		_ = os.RemoveAll(stageDir)
		dropEmptyStage(stageDir)
		return "", err
	}
	_ = os.Remove(zipPath)
	return stageDir, nil
}

func bundleStagePath(bundleRoot string) (string, error) {
	if strings.TrimSpace(bundleRoot) == "" {
		return "", errors.New("应用包路径不能为空")
	}
	parent := filepath.Dir(bundleRoot)
	name := filepath.Base(bundleRoot) + ".new"
	if !Writable(parent) {
		return "", fmt.Errorf("目录 %s 无写入权限，无法就地更新应用包（可移至 ~/Applications 或手工下载覆盖）", parent)
	}
	if d := cacheStageFor(bundleRoot); d != "" && os.MkdirAll(d, 0o755) == nil {
		if renamesInto(d, parent) {
			return freshStageDir(d, name)
		}
		_ = os.Remove(d)
	}
	d := filepath.Join(parent, besideStageDir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	hidePath(d)
	return freshStageDir(d, name)
}

func freshStageDir(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	if err := os.RemoveAll(p); err == nil {
		return p, nil
	}
	f, err := os.MkdirTemp(dir, name+"-*")
	if err != nil {
		return "", err
	}
	return f, nil
}

// extractAppBundleFromZip 从 zip 中提取单一顶层 .app 目录到 dstBundleDir，
// 强制执行路径穿越检查、symlink 边界校验与总大小限制，并校验内部主可执行文件。
func extractAppBundleFromZip(zipPath, relExe, dstBundleDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开压缩包失败：%w", err)
	}
	defer zr.Close()

	var topApp string
	for _, f := range zr.File {
		if !isSafeZipEntryPath(f.Name) {
			return fmt.Errorf("压缩包包含非法路径 %q", f.Name)
		}
		normalized := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		parts := strings.Split(normalized, "/")
		if len(parts) >= 2 && len(parts[0]) > len(".app") && strings.EqualFold(path.Ext(parts[0]), ".app") {
			if topApp == "" {
				topApp = parts[0]
			} else if topApp != parts[0] {
				return fmt.Errorf("压缩包包含多个 .app 目录（%s、%s）", topApp, parts[0])
			}
		}
	}
	if topApp == "" {
		return errors.New("压缩包中未找到 .app 应用包")
	}

	if err := os.RemoveAll(dstBundleDir); err != nil {
		return fmt.Errorf("清理暂存应用包目录失败：%w", err)
	}
	if err := os.MkdirAll(dstBundleDir, 0o755); err != nil {
		return fmt.Errorf("创建暂存应用包目录失败：%w", err)
	}

	prefix := topApp + "/"
	cleanRoot := filepath.Clean(dstBundleDir)
	var totalWritten int64

	for _, f := range zr.File {
		normalized := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if !strings.HasPrefix(normalized, prefix) {
			continue
		}
		rel := strings.TrimPrefix(normalized, prefix)
		rel = strings.TrimSuffix(rel, "/")
		if rel == "" {
			continue
		}
		target := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		if !pathWithinRoot(cleanRoot, target) {
			return fmt.Errorf("压缩包条目 %q 越界", f.Name)
		}

		mode := f.Mode()
		switch {
		case f.FileInfo().IsDir() || strings.HasSuffix(normalized, "/"):
			perm := mode.Perm()
			if perm == 0 {
				perm = 0o755
			}
			if err := os.MkdirAll(target, perm); err != nil {
				return fmt.Errorf("创建目录 %s 失败：%w", rel, err)
			}
		case mode&os.ModeSymlink != 0:
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("读取符号链接 %s 失败：%w", rel, err)
			}
			linkBytes, rerr := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if rerr != nil {
				return fmt.Errorf("读取符号链接 %s 目标失败：%w", rel, rerr)
			}
			linkTarget := strings.TrimSpace(string(linkBytes))
			if linkTarget == "" || filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") {
				return fmt.Errorf("符号链接 %s 目标 %q 非法", rel, linkTarget)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(linkTarget)))
			if !pathWithinRoot(cleanRoot, resolved) {
				return fmt.Errorf("符号链接 %s 目标 %q 逃出应用包", rel, linkTarget)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(linkTarget, target); err != nil {
				return fmt.Errorf("创建符号链接 %s 失败：%w", rel, err)
			}
		default:
			if f.UncompressedSize64 > maxExtractedExeSize {
				return fmt.Errorf("解压 %s 超过单文件大小上限", rel)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			perm := mode.Perm()
			if perm == 0 {
				perm = 0o644
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("打开压缩包条目 %s 失败：%w", rel, err)
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				rc.Close()
				return fmt.Errorf("创建文件 %s 失败：%w", rel, err)
			}
			limit := maxExtractedBundleSize - totalWritten + 1
			if limit <= 0 {
				out.Close()
				rc.Close()
				return errors.New("解压应用包超过总大小上限")
			}
			n, copyErr := io.Copy(out, io.LimitReader(rc, limit))
			closeErr := out.Close()
			rc.Close()
			if copyErr != nil {
				return fmt.Errorf("解压 %s 失败：%w", rel, copyErr)
			}
			totalWritten += n
			if totalWritten > maxExtractedBundleSize {
				return errors.New("解压应用包超过总大小上限")
			}
			if closeErr != nil {
				return fmt.Errorf("写入 %s 失败：%w", rel, closeErr)
			}
		}
	}

	mainExe := filepath.Join(cleanRoot, relExe)
	fi, err := os.Stat(mainExe)
	if err != nil {
		return fmt.Errorf("压缩包内的应用包缺少可执行文件 %s：%w", relExe, err)
	}
	if fi.IsDir() || fi.Size() <= 0 {
		return fmt.Errorf("压缩包内的可执行文件 %s 无效", relExe)
	}
	_ = os.Chmod(mainExe, 0o755)
	return nil
}

func pathWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// installAppBundleAside 将暂存的新 .app 目录原子换入 bundleRoot，返回旧包移位路径便于启动失败回滚。
func installAppBundleAside(stagedBundle, bundleRoot, relExe string) (string, error) {
	mainExe := filepath.Join(stagedBundle, relExe)
	fi, err := os.Stat(mainExe)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		_ = os.RemoveAll(stagedBundle)
		dropEmptyStage(stagedBundle)
		return "", errors.New("待安装的新版本应用包缺少有效可执行文件，已取消替换")
	}
	_ = os.Chmod(mainExe, 0o755)

	removeOldBundle(bundleRoot)
	old, err := moveAside(bundleRoot)
	if err != nil {
		return "", err
	}
	if err := moveInFn(stagedBundle, bundleRoot); err != nil {
		if restoreErr := moveInFn(old, bundleRoot); restoreErr != nil {
			return "", errors.Join(err, fmt.Errorf("还原旧版本应用包失败：%w", restoreErr))
		}
		return "", err
	}
	dropEmptyStage(stagedBundle)
	return old, nil
}

func putBackAppBundle(bundleRoot, oldBundle string) error {
	var err error
	start := time.Now()
	for i := 0; ; i++ {
		if err = os.RemoveAll(bundleRoot); err == nil || os.IsNotExist(err) {
			break
		}
		if err = renameFile(bundleRoot, nextBlockedName(bundleRoot)); err == nil {
			break
		}
		if i >= len(asideWaits) {
			return fmt.Errorf("无法移出无法启动的新版本应用包 %s：%w", filepath.Base(bundleRoot), err)
		}
		if !waitHeld(i, err, start, true) {
			return fmt.Errorf("无法移出无法启动的新版本应用包 %s：%w", filepath.Base(bundleRoot), err)
		}
	}
	if err := moveInFn(oldBundle, bundleRoot); err != nil {
		return fmt.Errorf("无法还原旧版本应用包 %s：%w", filepath.Base(bundleRoot), err)
	}
	return nil
}

func removeOldBundle(bundleRoot string) {
	if strings.TrimSpace(bundleRoot) == "" {
		return
	}
	parent := filepath.Dir(bundleRoot)
	base := filepath.Base(bundleRoot)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	oldExact := base + ".old"
	oldPrefix := base + ".old-"
	blockedExact := base + ".blocked"
	blockedPrefix := base + ".blocked-"
	for _, e := range entries {
		name := e.Name()
		if name == oldExact || strings.HasPrefix(name, oldPrefix) ||
			name == blockedExact || strings.HasPrefix(name, blockedPrefix) {
			_ = os.RemoveAll(filepath.Join(parent, name))
		}
	}
}

func removeStaleBundleStage(bundleRoot, exe, relExe string) {
	if strings.TrimSpace(bundleRoot) == "" {
		return
	}
	dirs := []string{filepath.Join(filepath.Dir(bundleRoot), besideStageDir)}
	if d := cacheStageFor(bundleRoot); d != "" {
		dirs = append(dirs, d)
	}
	base := filepath.Base(bundleRoot) + ".new"
	var candidates []string
	var existingDirs []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		existingDirs = append(existingDirs, d)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if e.Name() == base || strings.HasPrefix(e.Name(), base+"-") {
				candidates = append(candidates, filepath.Join(d, e.Name()))
			}
		}
	}
	if len(candidates) > 0 {
		if curHash := fileSHA256(exe); curHash != "" {
			for _, p := range candidates {
				if fileSHA256(filepath.Join(p, relExe)) == curHash {
					_ = os.RemoveAll(p)
				}
			}
		}
	}
	for _, d := range existingDirs {
		_ = os.Remove(d)
	}
}
