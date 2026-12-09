-- 会话页按工作目录归类：文件夹列表按 cwd 分组，会话列表按 cwd 精确过滤。
-- 索引主要服务 folder 精确过滤；分组聚合走一次扫描。
CREATE INDEX IF NOT EXISTS idx_transcripts_cwd
  ON transcripts(cwd, updated_at DESC);
