package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	entries, contents, err := InspectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	// contents 与条目一一对应：路径集合相同，内容逐字节一致（服务端纵深
	// 扫描逐文件跑 redact 靠它）。
	if len(contents) != len(entries) {
		t.Fatalf("contents = %d, want %d", len(contents), len(entries))
	}
	for _, e := range entries {
		want := sampleFiles()[e.Path]
		if shaHexOf(want) != e.SHA256 {
			t.Errorf("%s sha mismatch", e.Path)
		}
		if got, ok := contents[e.Path]; !ok || string(got) != string(want) {
			t.Errorf("%s content mismatch", e.Path)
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
	_, _, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "路径") {
		t.Fatalf("want traversal rejected, got %v", err)
	}
}

func TestInspectArchiveRejectsSymlinkEntry(t *testing.T) {
	data := archiveWithSymlink("SKILL.md", "/etc/passwd")
	_, _, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "链接") {
		t.Fatalf("want symlink rejected, got %v", err)
	}
}

// 同名双条目（内容不同）必须整体拒绝：contents 按路径建映射会让前一条绕过
// 发布时的逐文件 redact 扫描；错误信息含路径、不含内容。
func TestInspectArchiveRejectsDuplicateEntry(t *testing.T) {
	data := archiveWithDuplicate("SKILL.md")
	entries, contents, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "重复") || !strings.Contains(err.Error(), "SKILL.md") {
		t.Fatalf("want duplicate entry rejected with path, got %v", err)
	}
	if entries != nil || contents != nil {
		t.Fatalf("rejected archive must return nil results, got %d entries", len(entries))
	}
}

func TestInspectArchiveRejectsOversize(t *testing.T) {
	big := strings.Repeat("A", MaxArchiveBytes+1)
	data, _ := BuildArchive(map[string][]byte{"SKILL.md": []byte(big)}, nil)
	_, _, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("want oversize rejected, got %v", err)
	}
}

func TestInspectArchiveRejectionBranches(t *testing.T) {
	// 非 gzip
	if _, _, err := InspectArchive([]byte("not a gzip")); err == nil || !strings.Contains(err.Error(), "gzip") {
		t.Fatalf("non-gzip: %v", err)
	}
	// 空 tar（只有结束块）
	var empty bytes.Buffer
	gz := gzip.NewWriter(&empty)
	tw := tar.NewWriter(gz)
	tw.Close()
	gz.Close()
	if _, _, err := InspectArchive(empty.Bytes()); err == nil || !strings.Contains(err.Error(), "空包") {
		t.Fatalf("empty tar: %v", err)
	}
	// 压缩后的外部上限：>20MB 的非 gzip 字节
	if _, _, err := InspectArchive(make([]byte, MaxArchiveBytes+1)); err == nil || !strings.Contains(err.Error(), "包大小") {
		t.Fatalf("compressed cap: %v", err)
	}
}
