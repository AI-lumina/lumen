package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLinkAndRemoveSkillLink(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude"),
		CodexDir:  filepath.Join(t.TempDir(), "codex"),
		AgentsDir: filepath.Join(t.TempDir(), "agents")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "3")
	if err := os.MkdirAll(entity, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entity, "SKILL.md"), []byte("---\nname: x\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity); err != nil {
		t.Fatal(err)
	}
	// 链接可列出、可解析
	entries, err := ListSkillDirs(c.SkillsDir("claude"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if entries[0].RealDir != filepath.Clean(entity) {
		t.Fatalf("real = %s want %s", entries[0].RealDir, entity)
	}
	if !entries[0].IsLink {
		t.Fatal("should be link")
	}
	// 是我们的链接
	p := filepath.Join(c.SkillsDir("claude"), "demo")
	if !IsOurSkillLink(p, lib) {
		t.Fatal("should be ours")
	}
	// 重装（先删后建）成功
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity); err != nil {
		t.Fatal(err)
	}
	// 用户换指向：不再算我们的
	other := filepath.Join(t.TempDir(), "other")
	os.MkdirAll(other, 0o755)
	os.Remove(p)
	dirLink(other, p)
	if IsOurSkillLink(p, lib) {
		t.Fatal("repointed link should not be ours")
	}
	removed, repointed, err := RemoveSkillLink(p, lib)
	if err != nil || removed || !repointed {
		t.Fatalf("removed=%v repointed=%v err=%v", removed, repointed, err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("repointed target must survive")
	}
	// 正常删除：只删链接
	os.Remove(p)
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity); err != nil {
		t.Fatal(err)
	}
	removed, repointed, err = RemoveSkillLink(p, filepath.Join(lib, "skills", "s1"))
	if err != nil || !removed || repointed {
		t.Fatalf("removed=%v repointed=%v err=%v", removed, repointed, err)
	}
	if _, err := os.Stat(entity); err != nil {
		t.Fatal("entity must survive link removal")
	}
}

// TestSkillLinkPointsInto：认「链接是不是这个分享的」要看到它指向哪里。两个
// 分享的实体都在 library 里，只看在不在 library 里分不出谁是谁。
func TestSkillLinkPointsInto(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	lib := filepath.Join(t.TempDir(), "library")
	mine := filepath.Join(lib, "skills", "share-a", "1")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(c.SkillsDir("claude"), "demo")
	if err := LinkSkill(c.SkillsDir("claude"), "demo", mine); err != nil {
		t.Fatal(err)
	}
	if !SkillLinkPointsInto(p, filepath.Join(lib, "skills", "share-a")) {
		t.Error("指向 share-a 的链接应该算 share-a 的")
	}
	if SkillLinkPointsInto(p, filepath.Join(lib, "skills", "share-b")) {
		t.Error("不该算 share-b 的")
	}
	if SkillLinkPointsInto(filepath.Join(c.SkillsDir("claude"), "missing"), lib) {
		t.Error("不存在的路径不该算")
	}
}

// 链接已经是别的分享的（指向 library 里另一个分享的实体目录）时不能改指向：
// 那是别人的安装。同一个分享换版本照常先删后建。
func TestLinkSkillRefusesOtherShareLink(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	lib := filepath.Join(t.TempDir(), "library")
	theirs := filepath.Join(lib, "skills", "share-b", "1")
	theirsNext := filepath.Join(lib, "skills", "share-b", "2")
	mine := filepath.Join(lib, "skills", "share-a", "1")
	for _, e := range []string{theirs, theirsNext, mine} {
		if err := os.MkdirAll(e, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := LinkSkill(c.SkillsDir("claude"), "demo", theirs); err != nil {
		t.Fatal(err)
	}
	if err := LinkSkill(c.SkillsDir("claude"), "demo", mine); !errors.Is(err, ErrConflict) {
		t.Fatalf("改指向别的分享的链接：err = %v，want ErrConflict", err)
	}
	p := filepath.Join(c.SkillsDir("claude"), "demo")
	if real, isLink, err := Resolve(p); err != nil || !isLink || real != theirs {
		t.Fatalf("链接被动了：%q %v %v", real, isLink, err)
	}
	if err := LinkSkill(c.SkillsDir("claude"), "demo", theirsNext); err != nil {
		t.Fatalf("同一个分享换版本：%v", err)
	}
}

func TestSkillConflicts(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude"),
		CodexDir:  filepath.Join(t.TempDir(), "codex"),
		AgentsDir: filepath.Join(t.TempDir(), "agents")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "1")
	os.MkdirAll(entity, 0o755)
	os.MkdirAll(c.SkillsDir("codex"), 0o755)

	// 干净：无同名
	conf, err := c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 0 {
		t.Fatalf("conf=%v err=%v", conf, err)
	}
	// 用户目录里已有同名（普通目录）→ 冲突
	os.MkdirAll(filepath.Join(c.SkillsDir("codex"), "demo"), 0o755)
	conf, err = c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 1 {
		t.Fatalf("conf=%v err=%v", conf, err)
	}
	// 我们的链接不算冲突
	os.Remove(filepath.Join(c.SkillsDir("codex"), "demo"))
	if err := LinkSkill(c.SkillsDir("codex"), "demo", entity); err != nil {
		t.Fatal(err)
	}
	conf, err = c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 0 {
		t.Fatalf("our link flagged: conf=%v err=%v", conf, err)
	}
	// 共享目录（~/.agents/skills）只读：里面的同名条目不算安装冲突——安装
	// 不往共享目录建链接，拿它做冲突检查会误伤别家。
	os.Remove(filepath.Join(c.SkillsDir("codex"), "demo"))
	os.MkdirAll(filepath.Join(c.AgentsDir, "demo"), 0o755)
	conf, err = c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 0 {
		t.Fatalf("shared dir should not conflict: conf=%v err=%v", conf, err)
	}
}

func TestLinkSkillRefusesForeignConflict(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "1")
	os.MkdirAll(entity, 0o755)
	os.MkdirAll(c.SkillsDir("claude"), 0o755)
	os.MkdirAll(filepath.Join(c.SkillsDir("claude"), "demo"), 0o755)
	err := LinkSkill(c.SkillsDir("claude"), "demo", entity)
	if err == nil || !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
}

// TestLinkToLibraryParentNotOurs 钉住 isUnder 的 rel == ".." 分支：链接指向
// libraryRoot 的父目录本身（不是父目录之下的兄弟），filepath.Rel 恰好返回
// ".."，只靠 "..\\" 前缀判断会漏判成我们的。§10.1 红线：这不是我们的链接，
// 删除时不动它。
func TestLinkToLibraryParentNotOurs(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	root := t.TempDir()
	lib := filepath.Join(root, "library")
	keep := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 实体就是 libraryRoot 的父目录（root 本身）
	if err := LinkSkill(c.SkillsDir("claude"), "demo", root); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(c.SkillsDir("claude"), "demo")
	if IsOurSkillLink(p, lib) {
		t.Fatal("link to libraryRoot's parent must not be ours")
	}
	removed, repointed, err := RemoveSkillLink(p, filepath.Join(lib, "skills", "s1"))
	if err != nil || removed || !repointed {
		t.Fatalf("removed=%v repointed=%v err=%v", removed, repointed, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("target directory must survive untouched")
	}
	if _, err := os.Lstat(p); err != nil {
		t.Fatal("repointed link must be left alone")
	}
}
