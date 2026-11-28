//go:build windows

package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestDirLinkWindowsJunctionShape 断言本机真跑出来的 junction 形态（AGENTS.md
// Gotchas 的实测结论）：Lstat 是 ModeIrregular 而非 ModeSymlink，os.Readlink
// 能解析目标，ListSkillDirs 认得它，删除只删链接本身。
func TestDirLinkWindowsJunctionShape(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "skills", "link")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := dirLink(target, link); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeIrregular == 0 || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("mode = %v；junction 应是 ModeIrregular 且非 ModeSymlink", fi.Mode())
	}
	if !isDirLink(fi.Mode()) {
		t.Fatalf("isDirLink(%v) = false", fi.Mode())
	}
	got, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if !samePath(got, filepath.Clean(target)) {
		t.Fatalf("Readlink = %q, want %q", got, filepath.Clean(target))
	}
	entries, err := ListSkillDirs(filepath.Dir(link))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if !entries[0].IsLink || !samePath(entries[0].RealDir, filepath.Clean(target)) {
		t.Fatalf("entry = %+v", entries[0])
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("目标内容被删")
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("链接还在")
	}
}

// TestJunctionRejectsNonLocalVolume：junction 不能指向网络路径；失败时 link 处
// 不留东西。
func TestJunctionRejectsNonLocalVolume(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "link")
	if err := junction(`\\server\share\dir`, link); !errors.Is(err, errNotLocalVolume) {
		t.Fatalf("err = %v; want errNotLocalVolume", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("失败时 link 处不应留东西")
	}
}
