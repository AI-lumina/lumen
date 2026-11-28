package configedit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAtomicCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "conf.json")
	if err := WriteAtomic(p, []byte("{\"a\":1}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{\"a\":1}" {
		t.Fatalf("got %q", b)
	}
	if err := WriteAtomic(p, []byte("{\"a\":2}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{\"a\":2}" {
		t.Fatalf("got %q", b)
	}
	// 内容相同不写：mtime 不变
	fi1, _ := os.Stat(p)
	if err := WriteAtomic(p, []byte("{\"a\":2}"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi2, _ := os.Stat(p)
	if !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatal("same content rewrote the file")
	}
	// 目录里不留 temp
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left: %v", entries)
	}
}

func TestAtomicallyRollsBackAllFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	os.WriteFile(a, []byte("A0"), 0o644)
	os.WriteFile(b, []byte("B0"), 0o644)

	err := Atomically(func() error {
		if e := os.WriteFile(a, []byte("A1"), 0o644); e != nil {
			return e
		}
		if e := os.WriteFile(b, []byte("B1"), 0o644); e != nil {
			return e
		}
		return errors.New("boom")
	}, a, b)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	for p, want := range map[string]string{a: "A0", b: "B0"} {
		if got, _ := os.ReadFile(p); string(got) != want {
			t.Fatalf("%s = %q, want %q", p, got, want)
		}
	}

	// 新建文件回滚为删除
	err = Atomically(func() error {
		if e := os.WriteFile(a, []byte("A2"), 0o644); e != nil {
			return e
		}
		if e := os.WriteFile(b, []byte("B2"), 0o644); e != nil {
			return e
		}
		return errors.New("boom2")
	}, a, b)
	if err == nil {
		t.Fatal("want error")
	}
	if got, _ := os.ReadFile(a); string(got) != "A0" {
		t.Fatalf("a = %q", got)
	}
}
