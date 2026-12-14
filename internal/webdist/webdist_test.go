package webdist

import (
	"io/fs"
	"strings"
	"testing"
)

// FS 的根就是构建产物：index.html 在根上，包自己的 Go 源文件不在树里。
func TestFSRootIsDist(t *testing.T) {
	f := FS()
	if _, err := fs.Stat(f, "index.html"); err != nil {
		t.Fatalf("index.html missing from embedded FS: %v", err)
	}
	err := fs.WalkDir(f, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, ".go") {
			t.Errorf("Go source leaked into embedded FS: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Built 与 index.html 的内容一致：占位页 → false，真实产物 → true。
func TestBuiltMatchesIndex(t *testing.T) {
	data, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	isPlaceholder := strings.Contains(string(data), placeholderMark)
	if Built() == isPlaceholder {
		t.Fatalf("Built() = %v, but index.html placeholder = %v", Built(), isPlaceholder)
	}
}
