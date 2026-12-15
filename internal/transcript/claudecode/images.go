// 图片提取（M4 Task 3）：语义对照 agentlogs claudecode.ts 的 sanitizeImagesInValue /
// extractImageReferencesFromValue——递归扫描 JSON 值中的 base64 图片块，提取为
// sha256 内容寻址 blob，并把原块改写为引用形态，避免 base64 随 transcript 膨胀。
package claudecode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"

	"lumen/internal/transcript"
)

// decodeBase64 解码内联图片数据：标准编码失败时退回无 padding 的 Raw Std。
func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// extractBlockImage 提取 content 数组里直接出现的 image 块（用户内嵌图片）。
// 白名单外 / 解码失败 / 超限的图片返回 ok=false（无引用无 blob）。
func extractBlockImage(src *imageSource, blobs map[string][]byte) (transcript.ImageRef, bool) {
	if src == nil || src.Data == "" {
		return transcript.ImageRef{}, false
	}
	data, err := decodeBase64(src.Data)
	if err != nil {
		return transcript.ImageRef{}, false
	}
	return transcript.StoreImage(blobs, data, src.MediaType)
}

// sanitizeImagesInJSON 递归扫描 JSON 值中的 image 块
// （{type:"image", source:{type:"base64", media_type, data}}）：
//   - base64 解码 → sha256 入库 blobs → 引用追加 refs，原块 source 替换为
//     {"type":"sha256","mediaType","sha256"}；
//   - 白名单外 / 解码失败 / 超限的图片仅剥离 data（source 替换为
//     {"type":"stripped","mediaType"}），不产生引用与 blob。
//
// 值中无任何图片块时返回 (nil, nil)，调用方保留原 JSON 原文（避免无谓的
// key 重排与数字格式变更）。media_type 字段兼容 snake_case / camelCase。
func sanitizeImagesInJSON(raw []byte, blobs map[string][]byte) (json.RawMessage, []transcript.ImageRef) {
	// 快速字节预筛：绝大多数 tool_result（Read/Grep/Bash）不含任何内联图片块，
	// 跳过整棵 any 树解码与递归（提速 4x-10x、堆分配减 70%+）。
	if !bytes.Contains(raw, []byte(`"image"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // 保真回写数字，避免大整数经 float64 损耗
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, nil
	}
	s := &imageSanitize{blobs: blobs}
	if !s.walk(v) {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // 与原始 JSONL 的字面量保持一致（< > & 不转义）
	if err := enc.Encode(v); err != nil {
		return nil, nil
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), s.refs
}

// imageSanitize 携带 blob 入库目标并收集提取出的引用。
type imageSanitize struct {
	blobs map[string][]byte
	refs  []transcript.ImageRef
}

// walk 递归扫描并原地改写；返回是否发生过修改（提取或剥离均算）。
func (s *imageSanitize) walk(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		if src, ok := imageBlockSource(t); ok {
			t["source"] = s.replace(src)
			return true
		}
		modified := false
		for _, val := range t {
			if s.walk(val) {
				modified = true
			}
		}
		return modified
	case []any:
		modified := false
		for _, val := range t {
			if s.walk(val) {
				modified = true
			}
		}
		return modified
	}
	return false
}

// imageBlockSource 判断对象是否为带 base64 data 的 image 块，是则返回其 source。
func imageBlockSource(obj map[string]any) (map[string]any, bool) {
	if typ, _ := obj["type"].(string); typ != "image" {
		return nil, false
	}
	src, _ := obj["source"].(map[string]any)
	if src == nil {
		return nil, false
	}
	if data, _ := src["data"].(string); data == "" {
		return nil, false
	}
	return src, true
}

// replace 提取单个图片块并返回替换用的 source 对象。
func (s *imageSanitize) replace(src map[string]any) map[string]any {
	mediaType, _ := src["media_type"].(string)
	if mediaType == "" {
		mediaType, _ = src["mediaType"].(string)
	}
	raw, _ := src["data"].(string)
	if decoded, err := decodeBase64(raw); err == nil {
		if ref, ok := transcript.StoreImage(s.blobs, decoded, mediaType); ok {
			s.refs = append(s.refs, ref)
			return map[string]any{"type": "sha256", "mediaType": ref.MediaType, "sha256": ref.Sha256}
		}
	}
	return map[string]any{"type": "stripped", "mediaType": strings.ToLower(strings.TrimSpace(mediaType))}
}
