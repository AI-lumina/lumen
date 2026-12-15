-- 移除分享流里的 MCP（MCP 只保留团队仓库对账与 lumen mcp 两条路）：
-- 清掉资源库里 kind='mcp' 的历史数据。表结构与 CHECK 约束不动——约束留置无害，
-- 新代码已不再写入 mcp 行。
-- 顺序按依赖来：jobs 无外键、必须先于 shares 删；drafts 可能 share_id 为空
-- （新分享的 pending 草稿），按 kind 单独清。

DELETE FROM jobs
 WHERE share_id IN (SELECT id FROM shares WHERE kind = 'mcp')
    OR draft_id IN (SELECT id FROM drafts WHERE kind = 'mcp');

DELETE FROM share_versions WHERE share_id IN (SELECT id FROM shares WHERE kind = 'mcp');
DELETE FROM device_installs WHERE share_id IN (SELECT id FROM shares WHERE kind = 'mcp');
DELETE FROM drafts  WHERE kind = 'mcp';
DELETE FROM shares  WHERE kind = 'mcp';
DELETE FROM device_catalog WHERE kind = 'mcp';
