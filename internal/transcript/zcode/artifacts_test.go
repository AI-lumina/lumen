package zcode

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// 两种引用形态都能取到字节：artifact URI（data-URL 文本）与根目录内的绝对路径（原始字节）。
// 同一字节被引用两次只存一份 blob。
func TestImageLoaderResolvesArtifactAndRawFile(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	img := zcodetest.PNG()
	want := shaOf(img)
	// URI 里的会话 id 不是当前会话：fork 会话引用父会话的图片
	zcodetest.WriteArtifact(t, root, "s-parent", "call_01c41e71", "tool-result-9f", zcodetest.DataURL("image/png", img))
	rawPath := filepath.Join(root, "tmp", "paste.png")
	if err := os.MkdirAll(filepath.Dir(rawPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawPath, img, 0o644); err != nil {
		t.Fatal(err)
	}

	l := newImageLoader(root)
	for _, u := range []string{"zcode-artifact://s-parent/tool-result-9f", rawPath} {
		refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: u})
		if len(refs) != 1 || refs[0].Sha256 != want || refs[0].MediaType != "image/png" {
			t.Fatalf("store(%q) = %+v", u, refs)
		}
	}
	if len(l.blobs) != 1 {
		t.Fatalf("blobs = %d, want 1 (same bytes referenced twice)", len(l.blobs))
	}
	if _, ok := l.blobs[want]; !ok {
		t.Fatalf("blob key mismatch; want %s", want)
	}
}

// 落盘名的前缀不可预知：按后缀匹配，多命中取字典序最小；非法 token（含路径穿越）被拒。
func TestArtifactPathMatching(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	zcodetest.WriteArtifact(t, root, "s1", "b-prefix", "x", "data:")
	zcodetest.WriteArtifact(t, root, "s1", "a-prefix", "x", "data:")

	l := newImageLoader(root)
	p, ok := l.artifactPath("s1/x")
	if !ok || filepath.Base(p) != "a-prefix-x.txt" {
		t.Fatalf("artifactPath = %q, %v; want a-prefix-x.txt", p, ok)
	}
	for _, bad := range []string{"../s1/x", "s1/..", "s1", "s1/", "s 1/x", ""} {
		if _, ok := l.artifactPath(bad); ok {
			t.Errorf("artifactPath(%q) accepted", bad)
		}
	}
	if _, ok := l.artifactPath("s1/no-such-name"); ok {
		t.Error("missing artifact accepted")
	}
}

// 取不到、类型不符、越界的图片只跳过并计数，不产生 blob。
func TestImageLoaderRejectsBadImages(t *testing.T) {
	root, _ := zcodetest.NewDB(t)
	// 声明 png，内容不是图片
	zcodetest.WriteArtifact(t, root, "s1", "p", "not-image", zcodetest.DataURL("image/png", []byte("hello")))
	// data URL 自己声明 bmp（白名单外），内容其实是 PNG → 与文件头不符
	zcodetest.WriteArtifact(t, root, "s1", "p", "bmp", zcodetest.DataURL("image/bmp", zcodetest.PNG()))
	// 超过读取上限的文件
	bigPath := filepath.Join(root, "tmp", "big.png")
	if err := os.MkdirAll(filepath.Dir(bigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigPath, make([]byte, maxArtifactFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	// ZCode 根目录之外的绝对路径
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, zcodetest.PNG(), 0o644); err != nil {
		t.Fatal(err)
	}

	l := newImageLoader(root)
	cases := map[string]string{
		"missing":    "zcode-artifact://s1/missing",
		"not image":  "zcode-artifact://s1/not-image",
		"wrong type": "zcode-artifact://s1/bmp",
		"too large":  bigPath,
		"outside":    outside,
		"relative":   "relative/path.png",
	}
	for name, u := range cases {
		if refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: u}); refs != nil {
			t.Errorf("%s: store(%q) = %+v, want nil", name, u, refs)
		}
	}
	if len(l.blobs) != 0 {
		t.Fatalf("blobs = %d, want 0", len(l.blobs))
	}
	// missing 与 too large 归"取不到"；其余四个归"被拒"
	if l.stats.missing != 2 || l.stats.rejected != 4 {
		t.Fatalf("stats = %+v; want missing=2 rejected=4", l.stats)
	}
}

// ZcodeDir 未配置时不采集图片，也不计失败。
func TestImageLoaderWithoutZcodeDir(t *testing.T) {
	l := newImageLoader("")
	if refs := l.store(zcFile{Type: "file", Mime: "image/png", URL: "zcode-artifact://s1/x"}); refs != nil {
		t.Fatalf("refs = %+v, want nil", refs)
	}
	if l.stats != (imageStats{}) {
		t.Fatalf("stats = %+v, want zero", l.stats)
	}
}

func TestDecodeDataURL(t *testing.T) {
	mt, data, ok := decodeDataURL([]byte("data:image/jpeg;base64,/9j/AAQ="))
	if !ok || mt != "image/jpeg" || string(data) != "\xff\xd8\xff\x00\x04" {
		t.Fatalf("got %q %x %v", mt, data, ok)
	}
	// 文件末尾的换行不影响
	if _, data, ok := decodeDataURL([]byte("data:image/png;base64,iVBORw0K\r\n")); !ok || len(data) != 6 {
		t.Fatalf("trailing newline: %x %v", data, ok)
	}
	for _, bad := range []string{"data:image/png,rawbytes", "not a data url", "data:;base64,!!!"} {
		if _, _, ok := decodeDataURL([]byte(bad)); ok {
			t.Errorf("decodeDataURL(%q) accepted", bad)
		}
	}
}

func TestSniffImage(t *testing.T) {
	cases := map[string]string{
		"png":  "\x89PNG\r\n\x1a\n" + "00000000",
		"jpeg": "\xff\xd8\xff\xe0" + "00000000",
		"gif":  "GIF89a00000000",
		"webp": "RIFF0000WEBP0000",
	}
	for want, b := range cases {
		if got := sniffImage([]byte(b)); got != "image/"+want {
			t.Errorf("sniffImage(%s) = %q", want, got)
		}
	}
	for _, b := range []string{"", "hello world", "RIFF0000XXXX"} {
		if got := sniffImage([]byte(b)); got != "" {
			t.Errorf("sniffImage(%q) = %q, want empty", b, got)
		}
	}
}
