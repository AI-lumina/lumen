package transcript

// blob 存在性的批量探测（两端共享的 wire 类型）：客户端上传前要确认哪些内容寻址的
// blob 服务端已经有了。原先逐个 HEAD /api/blobs/<sha>（并发 4），图片多的会话每次
// 重传都要串好几轮往返；现在一次 POST 问完。旧服务端不认识这个端点，客户端回退到
// 逐个 HEAD（见 watcher.filterExistingBlobs）。

// BlobExistsMaxShas 是单次询问的 sha 上限；超过直接 400。
const BlobExistsMaxShas = 2000

// BlobExistsRequest 是 POST /api/blobs/exists 的请求体。
type BlobExistsRequest struct {
	Shas []string `json:"shas"` // 小写 sha256 十六进制
}

// BlobExistsResponse：Existing 是「已存在且对当前用户可见」的 sha 子集——与逐个
// HEAD 返回 200 是同一个判定（blobs 行存在，且有可见 transcript 关联）。
type BlobExistsResponse struct {
	Existing []string `json:"existing"`
}
