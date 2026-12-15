// skill 包的构建与检验（设计文档 §7.3）：tar.gz，规范化（路径排序、固定
// mtime/uid/gid、mode 按清单），相同内容必得相同的包。构建在客户端，检验在
// 服务端，两者共用本文件。
package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// MaxArchiveBytes 是 skill 包的上传上限（主设计 §8：下载上限 20MB，同值）。
// 发布侧解压上限同样 20MB；§7.6 的 100MB 是安装侧闸门，两者是不同阶段的防线。
const MaxArchiveBytes = 20 << 20

// MaxArchiveFiles 是包内文件数上限。
const MaxArchiveFiles = 5000

// archiveTime 是规范化的固定时间戳：包字节只由内容决定。
var archiveTime = time.Unix(0, 0)

// BuildArchive 把内存中的文件集打成规范化的 tar.gz。executable 记录哪些路径
// 在清单里带可执行位（Windows 上由扩展名推断，见 ExecutableByExt）。
func BuildArchive(files map[string][]byte, executable map[string]bool) ([]byte, error) {
	if len(files) == 0 {
		return nil, errors.New("空文件集")
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		p = strings.TrimSuffix(p, "/")
		if strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
			return nil, fmt.Errorf("路径不安全：%s", p)
		}
		paths = append(paths, p)
	}
	// 排序是规范化的一部分：顺序不依赖 map 遍历。
	sort.Strings(paths)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, p := range paths {
		body := files[p]
		mode := int64(0o644)
		if executable[p] {
			mode = 0o755
		}
		hdr := &tar.Header{
			Name:     p,
			Mode:     mode,
			Size:     int64(len(body)),
			ModTime:  archiveTime,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(body); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ArchiveEntry 是检验后的包内条目。
type ArchiveEntry struct {
	Path       string
	SHA256     string
	Size       int64
	Executable bool
}

// InspectArchive 解析并检验一个 skill 包：只允许普通文件、相对安全路径，
// 总量与文件数不超上限。返回按路径排序的条目（含每个文件的 sha256），以及
// 路径 → 文件内容的映射（与条目一一对应；服务端发布时的纵深扫描逐文件
// 跑 redact 用它，见设计文档 §10.4）。
func InspectArchive(data []byte) ([]ArchiveEntry, map[string][]byte, error) {
	if len(data) > MaxArchiveBytes {
		return nil, nil, fmt.Errorf("包大小 %d 超过上限 %d 字节", len(data), MaxArchiveBytes)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("不是 gzip 包：%w", err)
	}
	tr := tar.NewReader(gz)
	var out []ArchiveEntry
	contents := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("包损坏：%w", err)
		}
		name := hdr.Name
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return nil, nil, fmt.Errorf("路径不安全：%s", name)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, nil, fmt.Errorf("只允许普通文件，%s 是链接或其他类型", name)
		}
		// 重复条目拒绝（纵深防御）：发布扫描按路径建 contents 映射，同名双条目
		// 只留后一条，前一条字节会绕过逐文件 redact 扫描。tar 本身允许同名。
		if _, dup := contents[name]; dup {
			return nil, nil, fmt.Errorf("包内有重复条目：%s", name)
		}
		if len(out) >= MaxArchiveFiles {
			return nil, nil, fmt.Errorf("文件数超过上限 %d", MaxArchiveFiles)
		}
		// 每条目限流读取：单条目永远不可能超过剩余配额，否则立即拒绝。
		// 不能先全量缓冲再查总量——恶意包可以声明 200MB 的条目把内存放大百倍。
		body, err := io.ReadAll(io.LimitReader(tr, MaxArchiveBytes-total+1))
		if err != nil {
			return nil, nil, fmt.Errorf("读 %s：%w", name, err)
		}
		if int64(len(body)) > MaxArchiveBytes-total {
			return nil, nil, fmt.Errorf("解包后总量超过上限 %d 字节", MaxArchiveBytes)
		}
		total += int64(len(body))
		sum := sha256.Sum256(body)
		out = append(out, ArchiveEntry{
			Path:       name,
			SHA256:     hex.EncodeToString(sum[:]),
			Size:       int64(len(body)),
			Executable: hdr.Mode&0o111 != 0,
		})
		contents[name] = body
	}
	if len(out) == 0 {
		return nil, nil, errors.New("空包")
	}
	// 排序：调用方逐条与清单比对时顺序确定。contents 按路径索引，不受排序影响。
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, contents, nil
}

// ExtractArchiveFile 流式扫描 tar.gz 归档并提取单个指定路径的文件，命中后立即停止解压，
// 避免像预览 SKILL.md 时将整个 20MB 归档全量读入内存并逐文件计算 SHA256。
func ExtractArchiveFile(r io.Reader, target string) ([]byte, bool, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, false, fmt.Errorf("不是 gzip 包：%w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("包损坏：%w", err)
		}
		if hdr.Name != target {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, false, nil
		}
		body, err := io.ReadAll(io.LimitReader(tr, MaxArchiveBytes+1))
		if err != nil {
			return nil, false, fmt.Errorf("读 %s：%w", target, err)
		}
		if len(body) > MaxArchiveBytes {
			return nil, false, fmt.Errorf("%s 超过上限 %d 字节", target, MaxArchiveBytes)
		}
		return body, true, nil
	}
}
