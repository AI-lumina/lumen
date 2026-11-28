// Package configedit 是 lumen 写用户 agent 配置文件的唯一工具层（主设计 §7.6
// "三件保障"、§10.6）。设计移植自 magpie 的 internal/edit + internal/claudelock
// （MIT），按 lumen 的需要裁剪：不引 gjson（JSON 只做两级键 splice，见 json.go），
// 不做硬链接原地写与读缓存。
//
// 铁律：这里只提供机制，不认识任何具体配置；调用方（internal/agentcfg）负责
// 键名与格式。
package configedit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// WriteAtomic 原子替换文件内容：同目录 temp 文件 → fsync → rename。目标与
// 现内容相同则不写（避免无谓地动别人的 watcher）。Windows 上 rename 遇目标
// 被其他进程打开会报错，按 magpie/steady 的做法重试等它结束。
func WriteAtomic(path string, data []byte, mode fs.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, mode); err != nil {
			return err
		}
	}
	if err := renameRetry(tmpName, path); err != nil {
		return err
	}
	tmpName = "" // rename 成功，temp 已不存在
	if runtime.GOOS == "windows" {
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
	}
	return nil
}

// renameRetry 是 os.Rename，Windows 上对非 ErrNotExist 错误重试 50×10ms：
// 目标被杀毒/编辑器/另一个 lumen 短暂打开时等它放手。
func renameRetry(oldpath, newpath string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(oldpath, newpath)
	}
	var err error
	for i := 0; i < 50; i++ {
		if err = os.Rename(oldpath, newpath); err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// Atomically 跑 fn，fn 可以分多步写 paths 里的文件；fn 失败时把每个动过的
// 文件放回原样（内容与 mode，或"不存在"）——半途失败的编辑不留半个文件。
// 只回滚内容确实变了的文件；回滚自身的失败用 errors.Join 合并，不吞原错误。
func Atomically(fn func() error, paths ...string) error {
	type saved struct {
		path   string
		data   []byte
		mode   fs.FileMode
		exists bool
	}
	var before []saved
	for _, p := range paths {
		st, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			before = append(before, saved{path: p})
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue // 读不了就没法负责回滚它；fn 对它失败时整体失败
		}
		before = append(before, saved{p, b, st.Mode().Perm(), true})
	}
	err := fn()
	if err == nil {
		return nil
	}
	for _, s := range before {
		now, rerr := os.ReadFile(s.path)
		switch {
		case !s.exists:
			if !errors.Is(rerr, fs.ErrNotExist) {
				if e := os.Remove(s.path); e != nil && !errors.Is(e, fs.ErrNotExist) {
					err = errors.Join(err, fmt.Errorf("回滚 %s: %w", s.path, e))
				}
			}
		case rerr != nil || !bytes.Equal(now, s.data):
			if e := WriteAtomic(s.path, s.data, s.mode); e != nil {
				err = errors.Join(err, fmt.Errorf("回滚 %s: %w", s.path, e))
			}
		}
	}
	return err
}
