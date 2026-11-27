package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// 目录链接（设计文档 §7.2、§2「skill 落盘」）。真实环境里 skill 以链接的形式
// 出现是常态：本机实测 Claude Code 的 skills 目录条目全是 junction。
//
// Windows 上的 junction 与类 Unix 的 symlink 行为不同，下面每条都在 Windows 11
// 上用 Go 1.27 实测过：
//
//	DirEntry.IsDir()   junction 是 false（ModeIrregular），symlink 是 true
//	Lstat().Mode()     junction 是 ModeIrregular，symlink 是 ModeSymlink
//	filepath.EvalSymlinks   不认 junction，原样返回
//	os.Readlink        两者都返回目标路径
//	os.Remove          两者都只删链接，目标完好

// SkillEntry 是 skills 目录里的一个条目。Name 是目录里的名字，Path 是它在
// 目录里的路径，RealDir 是解析链接之后的真实目录。
type SkillEntry struct {
	Name    string
	Path    string
	RealDir string
	IsLink  bool
}

// Resolve 判断 path 是不是目录链接，是则返回它的真实目标（绝对路径）。
// 不是链接时返回 path 本身。
func Resolve(path string) (real string, isLink bool, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", false, err
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return path, false, nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		// irregular 但不是链接：当普通条目处理。
		return path, false, nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), true, nil
}

// ListSkillDirs 列出目录下的 skill 条目：目录与目录链接，名字以点开头的跳过，
// 普通文件与悬空的链接跳过。目录不存在返回空切片。
func ListSkillDirs(dir string) ([]SkillEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SkillEntry
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		real, isLink, err := Resolve(p)
		if err != nil {
			continue // 列出之后被删了
		}
		if !isDir(real) {
			continue
		}
		out = append(out, SkillEntry{Name: name, Path: p, RealDir: real, IsLink: isLink})
	}
	return out, nil
}
