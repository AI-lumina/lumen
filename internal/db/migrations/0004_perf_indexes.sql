-- 性能索引（2026-12-05 性能审查）。只加索引，不改结构、不改数据。
--
-- 会话列表按 (created_at, id) 倒序做 keyset 分页。原先 transcripts 只有
-- (repo_id, created_at) 与 (user_id, created_at) 两个索引，首页查询只能全表扫描再
-- 用临时 B 树排序（10 万行合成数据实测 0.4–0.6s）。有了它，查询从最新一行起顺着
-- 索引读，凑够一页就停。
CREATE INDEX idx_transcripts_created ON transcripts(created_at DESC, id DESC);

-- blob 可见性（每个图片请求、每次 ingest 的引用预检）都按 sha 反查关联的会话。
-- transcript_blobs 只有 (transcript_id, sha256) 主键，按 sha 查是全表扫描。
CREATE INDEX idx_transcript_blobs_sha ON transcript_blobs(sha256);
