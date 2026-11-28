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
