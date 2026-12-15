package agentcfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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

// maxLinkHops 是 Resolve 最多跟几跳链接。两跳在真实环境里就有（agent 目录 →
// 工具的 library 目录 → 共享目录）；上限是为了在成环时停下来。
const maxLinkHops = 32

// Resolve 判断 path 是不是目录链接，是则返回它的真实目标（绝对路径）。目标自己
// 也是链接时继续跟下去，返回最后一跳：只有它才是磁盘上的目录，拿链接当根去走
// 目录什么都走不到。不是链接时返回 path 本身。
func Resolve(path string) (real string, isLink bool, err error) {
	real, isLink, err = resolveLink(path)
	if err != nil || !isLink {
		return real, isLink, err
	}
	for hops := 1; isLink; hops++ {
		if hops >= maxLinkHops {
			return "", false, fmt.Errorf("%s: 目录链接超过 %d 跳，可能成环", path, maxLinkHops)
		}
		if real, isLink, err = resolveLink(real); err != nil {
			return "", false, err
		}
	}
	return real, true, nil
}

// resolveLink 只跟一跳链接：path 是目录链接时返回它的目标（绝对路径）。
func resolveLink(path string) (real string, isLink bool, err error) {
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
		t := e.Type()
		// 复用 ReadDir 已拿到的文件类型：普通文件零 syscall 直接跳过；普通目录零 Lstat/Stat 直接返回；
		// 只有 symlink / Windows junction（ModeIrregular）才进入 Resolve + isDir。
		if t.IsRegular() {
			continue
		}
		p := filepath.Join(dir, name)
		if e.IsDir() && t&(os.ModeSymlink|os.ModeIrregular) == 0 {
			out = append(out, SkillEntry{Name: name, Path: p, RealDir: filepath.Clean(p), IsLink: false})
			continue
		}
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

// IsOurSkillLink 判断 path 是不是指向 libraryRoot 之下实体目录的链接（§10.1
// "只动自己的"：lumen 只收回自己建的链接；用户把链接换指向了别处就不是我们的）。
// path 不是链接、或解析失败，都返回 false。
func IsOurSkillLink(path, libraryRoot string) bool {
	return SkillLinkPointsInto(path, libraryRoot)
}

// SkillLinkPointsInto 报告 path 是不是指向 root 之下的目录链接。安装、卸载与
// 状态核对用它认「这个链接是不是这个分享的」，root 传这个分享的实体目录的
// 上一级：各分享的实体都在 library 里，只看在不在 library 里（IsOurSkillLink）
// 分不出是哪一个分享的。path 不是链接、或解析失败，都返回 false。
func SkillLinkPointsInto(path, root string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !isDirLink(fi.Mode()) {
		return false
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return isUnder(root, filepath.Clean(target))
}

func isUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// SkillConflicts 做 §7.6 步骤 3 的冲突检查：对 detected 里每个 agent 的自有
// skills 目录，已有同名条目且不是我们的链接 → 冲突。共享目录只读，不往里建
// 链接，所以不参与冲突检查（否则会拿别家的条目误伤）。返回冲突路径列表
// （空 = 全部干净，可以落盘）。调用方先全量检查再落盘。
func (c Config) SkillConflicts(detected []string, name, libraryRoot string) ([]string, error) {
	dirs := map[string]bool{}
	for _, a := range detected {
		for _, dir := range c.OwnSkillsDirs(a) {
			dirs[dir] = true
		}
	}
	var conflicts []string
	for dir := range dirs {
		p := filepath.Join(dir, name)
		_, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if IsOurSkillLink(p, libraryRoot) {
			continue
		}
		conflicts = append(conflicts, p)
	}
	sort.Strings(conflicts)
	return conflicts, nil
}

// LinkSkill 在 dir 下建指向 target 的链接 name。已存在且是这个分享的链接时先删
// 再建（重装/换版本）；已存在且不是这个分享的 → 返回 ErrConflict。
var ErrConflict = errors.New("agentcfg: 已有同名的非 lumen 内容")

func LinkSkill(dir, name, target string) error {
	p := filepath.Join(dir, name)
	if _, err := os.Lstat(p); err == nil {
		// target 是 <library>/skills/<shareID>/<version>：上一级就是这个分享的根。
		// 指向 library 里别的分享的链接也是「别人的」，不能借重装之名改指向。
		if !SkillLinkPointsInto(p, filepath.Dir(target)) {
			return fmt.Errorf("%w: %s", ErrConflict, p)
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return dirLink(target, p)
}

// RemoveSkillLink 删除 path 处指向 shareRoot 之下的链接（§7.7：只删链接本身，
// 禁止 RemoveAll）。返回 (repointed, err)：链接存在但不指向这个分享的实体
// （被用户换了指向，或被别的同名分享占了）→ 不动它，repointed=true。
// path 不是链接或不存在 → removed=false。
func RemoveSkillLink(path, shareRoot string) (removed, repointed bool, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !isDirLink(fi.Mode()) {
		return false, false, nil
	}
	if !SkillLinkPointsInto(path, shareRoot) {
		return false, true, nil
	}
	// os.Remove：目录链接只删链接本身，目标完好（Windows junction 与 Unix
	// symlink 同语义；绝不对它用 RemoveAll，§10.1）
	if err := os.Remove(path); err != nil {
		return false, false, err
	}
	return true, false, nil
}
