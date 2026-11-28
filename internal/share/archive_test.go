package share

import (
	"strings"
	"testing"
)

func sampleFiles() map[string][]byte {
	return map[string][]byte{
		"SKILL.md":            []byte("---\nname: demo\n---\nhello"),
		"scripts/run.sh":      []byte("#!/bin/sh\necho hi"),
		"docs/deep/nested.md": []byte("doc"),
	}
}

func TestBuildArchiveThenInspectRoundtrip(t *testing.T) {
	data, err := BuildArchive(sampleFiles(), map[string]bool{"scripts/run.sh": true})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := InspectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	for _, e := range entries {
		want := sampleFiles()[e.Path]
		if shaHexOf(want) != e.SHA256 {
			t.Errorf("%s sha mismatch", e.Path)
		}
		if e.Path == "scripts/run.sh" && !e.Executable {
			t.Errorf("run.sh should be executable")
		}
	}
}

// 规范化：相同内容两次构建字节一致（与 mtime 无关）。
func TestBuildArchiveDeterministic(t *testing.T) {
	a, _ := BuildArchive(sampleFiles(), nil)
	b, _ := BuildArchive(sampleFiles(), nil)
	if string(a) != string(b) {
		t.Fatal("same content produced different archives")
	}
}

func TestInspectArchiveRejectsTraversal(t *testing.T) {
	data := renameEntry("../evil.md")
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "路径") {
		t.Fatalf("want traversal rejected, got %v", err)
	}
}

func TestInspectArchiveRejectsSymlinkEntry(t *testing.T) {
	data := archiveWithSymlink("SKILL.md", "/etc/passwd")
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "链接") {
		t.Fatalf("want symlink rejected, got %v", err)
	}
}

func TestInspectArchiveRejectsOversize(t *testing.T) {
	big := strings.Repeat("A", MaxArchiveBytes+1)
	data, _ := BuildArchive(map[string][]byte{"SKILL.md": []byte(big)}, nil)
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("want oversize rejected, got %v", err)
	}
}
