-- 应用级一次性任务的完成标记（如历史会话时间回填）。
-- 修复逻辑需要读 BlobDir 下的 transcript JSON，SQL 迁移只负责建表。
CREATE TABLE app_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
