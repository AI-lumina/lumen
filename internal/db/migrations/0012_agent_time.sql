-- 统计页趋势图的「agent 累计工作时间」。入库时从会话内容里算（internal/transcript 的
-- AgentTimeJSON）；升级前已有的行由服务启动后的 RepairTranscriptAgentTime 回填一次
-- （internal/api/usage_repair.go）。
-- agent_time：agent 工作时长按日期累计的 JSON 对象，键是日期（YYYY-MM-DD，服务器时区），
--             值是毫秒，如 {"2026-12-09":1860000,"2026-12-10":720000}；{} 表示没有。
ALTER TABLE transcripts ADD COLUMN agent_time TEXT NOT NULL DEFAULT '{}';
