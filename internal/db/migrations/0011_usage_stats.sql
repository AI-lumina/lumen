-- 统计页（AI 使用观察）用的两个派生列。都在入库时从会话内容算出；升级前已有的行由服务
-- 启动后的 RepairTranscriptDerived 回填一次（internal/api/usage_repair.go）。
-- compaction_count：会话里上下文压缩标记（type = compaction-summary）的条数。
-- active_days：有内容的日期（YYYY-MM-DD，服务器时区）去重升序的 JSON 数组，
--              如 ["2026-12-09","2026-12-10"]；[] 表示还没有算过。
ALTER TABLE transcripts ADD COLUMN compaction_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE transcripts ADD COLUMN active_days TEXT NOT NULL DEFAULT '[]';
