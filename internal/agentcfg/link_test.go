package agentcfg

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	mkdir(t, plain)

	if real, isLink, err := Resolve(plain); err != nil || isLink || !samePath(real, plain) {
		t.Errorf("普通目录 = %q, %v, %v", real, isLink, err)
	}
	if _, _, err := Resolve(filepath.Join(root, "missing")); err == nil {
		t.Error("不存在的路径应当报错")
	}

	target := filepath.Join(root, "target")
	mkdir(t, target)
	link := filepath.Join(root, "link")
	makeDirLink(t, target, link)
	real, isLink, err := Resolve(link)
	if err != nil || !isLink || !samePath(real, target) {
		t.Errorf("目录链接 = %q, %v, %v；want %q, true", real, isLink, err, target)
	}
}

func TestResolveRelativeLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("相对目标的 junction 不好构造，symlink 又要特权")
	}
	root := t.TempDir()
	mkdir(t, filepath.Join(root, "elsewhere", "real"))
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join("elsewhere", "real"), link); err != nil {
		t.Fatal(err)
	}
	real, isLink, err := Resolve(link)
	if err != nil || !isLink || !samePath(real, filepath.Join(root, "elsewhere", "real")) {
		t.Errorf("相对链接 = %q, %v, %v", real, isLink, err)
	}
}

// TestResolveFollowsChain 覆盖本机实测到的形态：agent 目录 → 工具的 library
// 目录 → 共享目录，中间那个链接自己也是链接。真实目录是最后一跳，不是中间
// 那个——拿链接当根去走目录什么都走不到。
func TestResolveFollowsChain(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "shared", "real")
	mkdir(t, real)
	mid := filepath.Join(root, "library", "mid")
	mkdir(t, filepath.Dir(mid))
	makeDirLink(t, real, mid)
	link := filepath.Join(root, "link")
	makeDirLink(t, mid, link)

	got, isLink, err := Resolve(link)
	if err != nil || !isLink || !samePath(got, real) {
		t.Errorf("两跳链接 = %q, %v, %v；want %q, true", got, isLink, err, real)
	}
	if got, isLink, err := Resolve(mid); err != nil || !isLink || !samePath(got, real) {
		t.Errorf("一跳链接 = %q, %v, %v；want %q, true", got, isLink, err, real)
	}
}

// 成环的链接要报错停下来，不能死循环。
func TestResolveStopsOnLoop(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	makeDirLink(t, b, a)
	makeDirLink(t, a, b)
	if _, _, err := Resolve(a); err == nil {
		t.Error("成环的链接应当报错")
	}
}

// TestListSkillDirs 覆盖本机实测到的形态：junction 形式的 skill 必须被列出来，
// 解析出真实目录；点开头的名字、普通文件、悬空的链接都不算。
func TestListSkillDirs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "skills")
	mkdir(t, filepath.Join(dir, "skill-a"))
	mkdir(t, filepath.Join(dir, ".hidden"))
	mkdir(t, filepath.Join(dir, ".git"))
	writeFile(t, filepath.Join(dir, "notes.txt"), "x")

	// 真实在别处、目录里只有一个链接的 skill：本机 22 个条目都是这个形态。
	real := filepath.Join(root, "elsewhere", "real")
	mkdir(t, real)
	makeDirLink(t, real, filepath.Join(dir, "skill-b"))
	// 指向不存在目标的链接。
	makeDirLink(t, filepath.Join(root, "gone"), filepath.Join(dir, "dangling"))

	got, err := ListSkillDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []SkillEntry{
		{Name: "skill-a", Path: filepath.Join(dir, "skill-a"), RealDir: filepath.Join(dir, "skill-a"), IsLink: false},
		{Name: "skill-b", Path: filepath.Join(dir, "skill-b"), RealDir: real, IsLink: true},
	}
	if len(got) != len(want) {
		t.Fatalf("列出了 %d 个：%+v；want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].IsLink != want[i].IsLink ||
			!samePath(got[i].Path, want[i].Path) || !samePath(got[i].RealDir, want[i].RealDir) {
			t.Errorf("第 %d 个 = %+v, want %+v", i, got[i], want[i])
		}
	}

	// 目录不存在不是错误。
	empty, err := ListSkillDirs(filepath.Join(root, "nope"))
	if err != nil || len(empty) != 0 {
		t.Errorf("目录不存在 = %v, %v", empty, err)
	}
}

// TestRemoveLinkKeepsTarget 是卸载的安全前提：删链接只删链接本身。
func TestRemoveLinkKeepsTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	mkdir(t, filepath.Join(target, "inner"))
	keep := filepath.Join(target, "inner", "keep.txt")
	writeFile(t, keep, "keep")
	link := filepath.Join(root, "link")
	makeDirLink(t, target, link)

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("删链接把目标也删了：%v", err)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("链接还在")
	}
}

// makeDirLink 建一个目录链接：Windows 用 junction（普通用户就能建；符号链接要
// 特权），类 Unix 用 symlink。
func makeDirLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J %s %s: %v: %s", link, target, err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
