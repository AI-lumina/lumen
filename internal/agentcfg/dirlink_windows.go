//go:build windows

package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
)

// 目录链接（设计文档 §7.6 步骤 4）。Windows 上一律 junction：免特权、不依赖
// 开发者模式（AGENTS.md Gotchas 的既定裁决；本机 22 个 skill 条目全是 junction，
// 这是 agent 生态的事实标准形态）。junction 只能指向本地卷路径。

func dirLink(target, link string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	return junction(abs, link)
}

// isDirLink 判断 Lstat 出的模式是否链接形态（symlink 或 junction/ModeIrregular）。
func isDirLink(mode os.FileMode) bool {
	return mode&(os.ModeSymlink|os.ModeIrregular) != 0
}

var errNotLocalVolume = errors.New("junction 需要本地卷路径")
