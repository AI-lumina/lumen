// 图片提取（M4 Task 3）：语义对照 agentlogs codex.ts 的 extractImageReference——
// message content 部件（input_image/image，或带 image_url/url 字段的对象）中的
// data URL 与 output 文本里内嵌的 data URL，提取为 sha256 内容寻址 blob。
package codex

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"lumen/internal/transcript"
)

// reDataURL 匹配 base64 data URL（fork ^data:([^;]+);base64,([\s\S]+)$）。
// 扫描场景把 base64 收紧为 [A-Za-z0-9+/=]+，防止贪婪吞掉 URL 之后的文本。
var reDataURL = regexp.MustCompile(`data:([a-zA-Z0-9.+-]+/[a-zA-Z0-9.+-]+);base64,([A-Za-z0-9+/=]+)`)

// reDataURLAnchored 用于整串匹配（content 部件的 image_url 就是完整 data URL）。
var reDataURLAnchored = regexp.MustCompile(`(?s)^data:([^;]+);base64,(.+)$`)

// decodeBase64 解码内联图片数据：标准编码失败时退回无 padding 的 Raw Std。
func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// storeDataURL 解析并入库一个 data URL。白名单外 / 解码失败 / 超限的图片
// 返回 ok=false（无引用无 blob，fork extractImageReference 的 null 语义）。
func storeDataURL(dataURL string, blobs map[string][]byte) (transcript.ImageRef, bool) {
	m := reDataURLAnchored.FindStringSubmatch(strings.TrimSpace(dataURL))
	if m == nil {
		return transcript.ImageRef{}, false
	}
	data, err := decodeBase64(m[2])
	if err != nil {
		return transcript.ImageRef{}, false
	}
	return transcript.StoreImage(blobs, data, m[1])
}

// contentImages 提取 message content 数组中 input_image/image 部件（或任何带
// image_url/imageUrl/url 字段的对象）的图片引用。image_url 兼容字符串与
// {url:"..."} 对象两种形态。
func contentImages(raw json.RawMessage, blobs map[string][]byte) []transcript.ImageRef {
	if len(raw) == 0 {
		return nil
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	var refs []transcript.ImageRef
	for _, part := range parts {
		for _, key := range []string{"image_url", "imageUrl", "url"} {
			v, ok := part[key]
			if !ok || len(v) == 0 {
				continue
			}
			if ref, ok := rawURLRef(v, blobs); ok {
				refs = append(refs, ref)
			}
			break // 与 fork 一致：取第一个存在的字段，不做多字段叠加
		}
	}
	return refs
}

// rawURLRef 从部件字段值（字符串或 {url:"..."} 对象）提取图片引用。
func rawURLRef(v json.RawMessage, blobs map[string][]byte) (transcript.ImageRef, bool) {
	var s string
	if json.Unmarshal(v, &s) != nil {
		var obj map[string]json.RawMessage
		if json.Unmarshal(v, &obj) != nil {
			return transcript.ImageRef{}, false
		}
		inner, ok := obj["url"]
		if !ok || json.Unmarshal(inner, &s) != nil {
			return transcript.ImageRef{}, false
		}
	}
	return storeDataURL(s, blobs)
}

// attachOutputImages 扫描 output 中的 data URL 并把引用挂到 tool-call 消息上；
// 有提取时用替换后的 Output 覆盖原值，无提取时不动。
func attachOutputImages(m *transcript.Message, out json.RawMessage, blobs map[string][]byte) {
	cleaned, refs := scanOutputImages(out, blobs)
	if cleaned != nil {
		m.Output = cleaned
		m.Images = append(m.Images, refs...)
	}
}

// scanOutputImages 扫描字符串形态 output 中的 data URL：提取入库，并把原 URL
// 替换为 blob:<sha> 引用（避免 base64 与 blob 双份存储）。白名单外 / 超限 /
// 解码失败的 data URL 保留原文（无引用无 blob）。对象形态 output 不处理。
// 无提取时返回 (nil, nil)，调用方保留原 Output。
func scanOutputImages(out json.RawMessage, blobs map[string][]byte) (json.RawMessage, []transcript.ImageRef) {
	if !bytes.Contains(out, []byte("data:")) && !bytes.Contains(out, []byte(`\u`)) {
		return nil, nil
	}
	var text string
	if json.Unmarshal(out, &text) != nil {
		return nil, nil
	}
	matches := reDataURL.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil, nil
	}
	var refs []transcript.ImageRef
	changed := false
	for _, m := range matches {
		data, err := decodeBase64(m[2])
		if err != nil {
			continue
		}
		ref, ok := transcript.StoreImage(blobs, data, m[1])
		if !ok {
			continue
		}
		text = strings.Replace(text, m[0], "blob:"+ref.Sha256, 1)
		refs = append(refs, ref)
		changed = true
	}
	if !changed {
		return nil, nil
	}
	quoted, err := json.Marshal(text)
	if err != nil {
		return nil, nil
	}
	return quoted, refs
}
