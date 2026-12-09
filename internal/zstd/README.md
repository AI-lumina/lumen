# internal/zstd

纯 Go 的 zstd **解压**实现，只读不写、不支持字典。用于 Codex 的
`rollout-*.jsonl.zst` 归档：Codex 会把较早的会话压缩成 zstd，`lumen` 需要在
发现与转换阶段读回第一行 / 全文。

来源：`github.com/go-json-experiment/json/internal/zstd`
（`v0.0.0-20251027170946-4849db3c2f7e`），Copyright 2023 The Go Authors，
BSD-3-Clause，许可证见同目录 `LICENSE`。

只依赖标准库（`encoding/binary`、`errors`、`fmt`、`io`、`math/bits`），
没有引入 `github.com/klauspost/compress` 这类体积很大的模块。
