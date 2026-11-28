package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
)

func shaHexOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// renameEntry 构造一个含路径穿越条目的包（单文件，1 字节内容）。
func renameEntry(to string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: to, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}
	tw.WriteHeader(hdr)
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	return out.Bytes()
}

// archiveWithSymlink 构造含符号链接条目的包。
func archiveWithSymlink(name, target string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink}
	tw.WriteHeader(hdr)
	tw.Close()
	gz.Close()
	return out.Bytes()
}

// archiveWithDuplicate 构造含两条同名条目的包（内容不同）：tar 本身允许同名，
// contents[e.Path] 式扫描只留后一条，前一条字节会绕过逐文件扫描。
func archiveWithDuplicate(name string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, body := range [][]byte{[]byte("first"), []byte("second")} {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
		tw.WriteHeader(hdr)
		tw.Write(body)
	}
	tw.Close()
	gz.Close()
	return out.Bytes()
}
