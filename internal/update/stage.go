package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const besideStageDir = ".lumen-update"

var stageCacheDir = func() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "lumen"), nil
}

// Executable 返回当前运行的可执行文件路径（尽力解析符号链接）。
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		return p, nil
	}
	return filepath.Abs(exe)
}

// Writable 报告当前进程是否允许在 dir 内创建/替换文件。
func Writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lumen-update-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// Replaced 报告磁盘上的 exe 是否已与进程启动时的 FileInfo 不同（例如被外部 CLI 替换）。
func Replaced(exe string, started os.FileInfo) bool {
	now, err := os.Stat(exe)
	return err == nil && started != nil && (now.Size() != started.Size() || !now.ModTime().Equal(started.ModTime()))
}

// StageBinary 下载当前平台的新版资产并准备好待换入的可执行文件。
func StageBinary(ctx context.Context, rel *Release) (string, error) {
	exe, err := Executable()
	if err != nil {
		return "", err
	}
	return StageBinaryFor(ctx, rel, exe, runtime.GOOS, runtime.GOARCH)
}

// StageBinaryFor 是可测试的暂存入口，允许指定 exe 路径与目标平台。
func StageBinaryFor(ctx context.Context, rel *Release, exe, goos, goarch string) (string, error) {
	if rel == nil {
		return "", errors.New("未提供可用的发布信息")
	}
	if strings.TrimSpace(exe) == "" {
		return "", errors.New("可执行文件路径不能为空")
	}
	asset, ok := rel.SelectAsset(goos, goarch)
	if !ok {
		return "", fmt.Errorf("版本 %s 未提供适用于 %s/%s 的安装包", rel.Version, goos, goarch)
	}
	isZip := strings.HasSuffix(strings.ToLower(asset.Name), ".zip")
	if isZip && goos == "darwin" {
		if bundleRoot, relExe, ok := AppBundleRoot(exe); ok {
			return stageAppBundleFor(ctx, asset, bundleRoot, relExe)
		}
	}
	stagePath, err := binaryStagePath(exe)
	if err != nil {
		return "", err
	}
	if !isZip {
		if err := downloadFile(ctx, asset, stagePath); err != nil {
			_ = os.Remove(stagePath)
			dropEmptyStage(stagePath)
			return "", err
		}
		if err := verifyStagedFile(stagePath); err != nil {
			return "", err
		}
		_ = os.Chmod(stagePath, 0o755)
		return stagePath, nil
	}

	zipPath := stagePath + ".zip"
	if err := downloadFile(ctx, asset, zipPath); err != nil {
		_ = os.Remove(zipPath)
		_ = os.Remove(stagePath)
		dropEmptyStage(stagePath)
		return "", err
	}
	defer os.Remove(zipPath)

	emitStep(ctx, StepUnpack)
	wantName := "lumen"
	if goos == "windows" {
		wantName = "lumen.exe"
	}
	if err := extractExeFromZip(zipPath, wantName, stagePath); err != nil {
		_ = os.Remove(zipPath)
		_ = os.Remove(stagePath)
		dropEmptyStage(stagePath)
		return "", err
	}
	_ = os.Remove(zipPath)
	if err := verifyStagedFile(stagePath); err != nil {
		return "", err
	}
	_ = os.Chmod(stagePath, 0o755)
	return stagePath, nil
}

func verifyStagedFile(stagePath string) error {
	fi, err := os.Stat(stagePath)
	if err != nil {
		_ = os.Remove(stagePath)
		dropEmptyStage(stagePath)
		return fmt.Errorf("校验暂存文件失败：%w", err)
	}
	if fi.IsDir() || fi.Size() <= 0 {
		_ = os.Remove(stagePath)
		dropEmptyStage(stagePath)
		return errors.New("暂存的新版本文件为空或无效，已取消更新")
	}
	return nil
}

func binaryStagePath(exe string) (string, error) {
	if strings.TrimSpace(exe) == "" {
		return "", errors.New("可执行文件路径不能为空")
	}
	dir := filepath.Dir(exe)
	name := filepath.Base(exe) + ".new"
	if !Writable(dir) {
		return "", fmt.Errorf("目录 %s 无写入权限，无法就地更新", dir)
	}
	if d := cacheStageFor(exe); d != "" && os.MkdirAll(d, 0o755) == nil {
		if renamesInto(d, dir) {
			return freshStageFile(d, name)
		}
		_ = os.Remove(d)
	}
	d := filepath.Join(dir, besideStageDir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	hidePath(d)
	return freshStageFile(d, name)
}

func cacheStageFor(exe string) string {
	cache, err := stageCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(exe))))
	return filepath.Join(cache, "cache", "update", hex.EncodeToString(sum[:6]))
}

func renamesInto(fromDir, toDir string) bool {
	f, err := os.CreateTemp(fromDir, ".lumen-ren-*")
	if err != nil {
		return false
	}
	src := f.Name()
	_ = f.Close()
	dst := filepath.Join(toDir, filepath.Base(src))
	if err := os.Rename(src, dst); err != nil {
		_ = os.Remove(src)
		return false
	}
	_ = os.Remove(dst)
	return true
}

func freshStageFile(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	if clearDownloadFile(p) == nil {
		return p, nil
	}
	f, err := os.CreateTemp(dir, name+"-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = f.Close()
	return path, nil
}

func dropEmptyStage(staged string) {
	d := filepath.Dir(staged)
	if filepath.Base(d) == besideStageDir || (len(filepath.Base(d)) == 12 && filepath.Base(filepath.Dir(d)) == "update") {
		_ = os.Remove(d)
	}
}

// RemoveOld 清理上次更新遗留的 .old / .old-* 及 .blocked / .blocked-* 文件（及 macOS .app 旧包目录）。
func RemoveOld(exe string) {
	if strings.TrimSpace(exe) == "" {
		return
	}
	if bundleRoot, _, ok := AppBundleRoot(exe); ok {
		removeOldBundle(bundleRoot)
	}
	dir := filepath.Dir(exe)
	base := filepath.Base(exe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	oldExact := base + ".old"
	oldPrefix := base + ".old-"
	blockedExact := base + ".blocked"
	blockedPrefix := base + ".blocked-"
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == oldExact || strings.HasPrefix(name, oldPrefix) ||
			name == blockedExact || strings.HasPrefix(name, blockedPrefix) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// RemoveStaleStage 清理缓存目录与 .lumen-update 中与当前 exe 内容相同的残留暂存文件。
// 没有任何候选暂存文件时仅尝试删除空目录并直接返回，不计算 exe 的 SHA-256。
func RemoveStaleStage(exe string) {
	if strings.TrimSpace(exe) == "" {
		return
	}
	if bundleRoot, relExe, ok := AppBundleRoot(exe); ok {
		removeStaleBundleStage(bundleRoot, exe, relExe)
	}
	dirs := []string{filepath.Join(filepath.Dir(exe), besideStageDir)}
	if d := cacheStageFor(exe); d != "" {
		dirs = append(dirs, d)
	}
	base := filepath.Base(exe) + ".new"
	var candidates []string
	var existingDirs []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		existingDirs = append(existingDirs, d)
		for _, e := range entries {
			if e.IsDir() {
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
				if fileSHA256(p) == curHash {
					_ = os.Remove(p)
				}
			}
		}
	}
	for _, d := range existingDirs {
		_ = os.Remove(d)
	}
}

func isPermissionErr(err error) bool {
	return errors.Is(err, os.ErrPermission)
}
