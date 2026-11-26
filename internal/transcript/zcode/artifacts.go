package zcode

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"lumen/internal/transcript"
)

const (
	// maxArtifactFileBytes 是 artifact 文件的读取上限：10MB 图片的 base64 约 13.3MB，
	// 留余量到 15MB；超过直接跳过，不把大文件读进内存。
	maxArtifactFileBytes = 15 << 20
	artifactScheme       = "zcode-artifact://"
)

// reArtifactToken 约束 URI 里的会话 id 与 artifact 名：只允许字母数字下划线连字符，
// 从源头排除路径分隔符与 ".."。
var reArtifactToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// zcFile 是图片引用：part 表的 file 行，或 tool.state.attachments 数组的元素。
type zcFile struct {
	Type     string `json:"type"`
	Mime     string `json:"mime"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
}

// imageStats 统计没能入库的图片：missing 是取不到（文件不存在、过大），
// rejected 是取到了但不合规（类型不符、越界路径、不支持的引用形态）。
type imageStats struct{ missing, rejected int }

// imageLoader 解析 ZCode 的图片引用并写入 blobs（内容寻址，同内容只存一份）。
type imageLoader struct {
	zcodeDir string
	blobs    map[string][]byte
	stats    imageStats
}

func newImageLoader(zcodeDir string) *imageLoader {
	return &imageLoader{zcodeDir: zcodeDir, blobs: map[string][]byte{}}
}

func isImageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}

// store 解析一个图片引用。成功返回单元素切片；任何失败返回 nil 并计数——
// 图片问题绝不影响会话本身的上传。
func (l *imageLoader) store(f zcFile) []transcript.ImageRef {
	if l.zcodeDir == "" {
		return nil // 未配置 ZCode 根目录：不采集图片
	}
	raw, ok := l.read(f.URL)
	if !ok {
		return nil
	}
	mediaType, data := f.Mime, raw
	if bytes.HasPrefix(raw, []byte("data:")) {
		declared, decoded, ok := decodeDataURL(raw)
		if !ok {
			l.stats.rejected++
			return nil
		}
		if declared != "" {
			mediaType = declared // data URL 自己声明的类型优先
		}
		data = decoded
	}
	// 必须校验文件头：StoreImage 只信 mediaType，而字节来自本地文件。
	if sniffImage(data) != strings.ToLower(strings.TrimSpace(mediaType)) {
		l.stats.rejected++
		return nil
	}
	ref, ok := transcript.StoreImage(l.blobs, data, mediaType)
	if !ok {
		l.stats.rejected++
		return nil
	}
	return []transcript.ImageRef{ref}
}

// read 按 url 取回文件内容：zcode-artifact://<会话>/<名> 或 ZCode 根目录内的绝对路径。
func (l *imageLoader) read(rawURL string) ([]byte, bool) {
	var path string
	switch {
	case strings.HasPrefix(rawURL, artifactScheme):
		p, ok := l.artifactPath(strings.TrimPrefix(rawURL, artifactScheme))
		if !ok {
			l.stats.missing++
			return nil, false
		}
		path = p
	case filepath.IsAbs(rawURL):
		// 旧版粘贴附件：只读 ZCode 根目录之内的文件
		if !underDir(l.zcodeDir, rawURL) {
			l.stats.rejected++
			return nil, false
		}
		path = rawURL
	default:
		l.stats.rejected++
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxArtifactFileBytes {
		l.stats.missing++
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		l.stats.missing++
		return nil, false
	}
	return data, true
}

// artifactPath 把 zcode-artifact:// 后的部分映射到磁盘。落盘名是
// <前缀>-<名>.<扩展名>，前缀不可预知，按后缀匹配；会话 id 取 URI 里的
// （fork 会话会引用父会话 id 下的图片，与当前会话不同）。
func (l *imageLoader) artifactPath(rest string) (string, bool) {
	sess, name, ok := strings.Cut(rest, "/")
	if !ok || !reArtifactToken.MatchString(sess) || !reArtifactToken.MatchString(name) {
		return "", false
	}
	matches, err := filepath.Glob(filepath.Join(l.zcodeDir, "cli", "artifacts", sess, "*-"+name+".*"))
	if err != nil || len(matches) == 0 {
		return "", false
	}
	return matches[0], true // Glob 结果已按字典序排序：多命中取最小
}

// underDir 报告 path 是否位于 root 之内（防越界读取）。
func underDir(root, path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// decodeDataURL 解析 "data:<类型>;base64,<数据>"。非 base64 或解码失败返回 ok=false。
func decodeDataURL(s []byte) (mediaType string, data []byte, ok bool) {
	if !bytes.HasPrefix(s, []byte("data:")) {
		return "", nil, false
	}
	comma := bytes.IndexByte(s, ',')
	if comma < 0 {
		return "", nil, false
	}
	params := strings.Split(string(s[len("data:"):comma]), ";")
	base64Encoded := false
	for _, p := range params[1:] {
		if strings.EqualFold(p, "base64") {
			base64Encoded = true
		}
	}
	if !base64Encoded {
		return "", nil, false
	}
	payload := strings.TrimSpace(string(s[comma+1:]))
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
	}
	if err != nil {
		return "", nil, false
	}
	return params[0], decoded, true
}

// sniffImage 按文件头识别图片类型；不认识返回空串。
func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}
