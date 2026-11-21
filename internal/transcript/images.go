// 图片入库的共享规则（spec §2）：白名单 media type、10MB 上限、内容寻址去重。
// claudecode（base64 source 块）与 codex（data URL）两个转换器共用。
package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// MaxImageBytes 是单张图片入库上限：解码后超过 10MB 拒绝（无引用无 blob）。
const MaxImageBytes = 10 << 20

// allowedImageMediaTypes 是图片 blob 的 media type 白名单（spec §2：png/jpeg/gif/webp）。
// 与服务端内联回放白名单（internal/api blobInlineMediaTypes 的图片子集）对齐：
// 白名单外的引用直接丢弃，避免存储永远无法内联展示的字节。
var allowedImageMediaTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

// StoreImage 校验并按内容寻址入库一张图片。media type 白名单外、空数据或
// 解码后超过 MaxImageBytes 的图片被拒绝（ok=false，不产生引用与 blob）；
// 同一内容重复入库只保留一份（sha256 键去重）。mediaType 大小写不敏感，
// 入库统一小写。
func StoreImage(blobs map[string][]byte, data []byte, mediaType string) (ImageRef, bool) {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if !allowedImageMediaTypes[mediaType] || len(data) == 0 || len(data) > MaxImageBytes {
		return ImageRef{}, false
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if _, exists := blobs[sha]; !exists {
		blobs[sha] = data
	}
	return ImageRef{Sha256: sha, MediaType: mediaType}, true
}
