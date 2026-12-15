-- 高性能复合索引与物化日活动表（消除统计页全表 json_each 与核心接口 FULL TABLE SCAN）。

-- 1. transcripts 核心缺失索引（含表达式索引匹配 COALESCE(cwd, '')）
CREATE INDEX IF NOT EXISTS idx_transcripts_updated ON transcripts(updated_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transcripts_user_cwd ON transcripts(user_id, COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transcripts_cwd_created ON transcripts(COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transcripts_user_created_id ON transcripts(user_id, created_at DESC, id DESC);

-- 2. tasks 统计与动态流索引
CREATE INDEX IF NOT EXISTS idx_tasks_done ON tasks(done_at DESC, id DESC) WHERE deleted_at IS NULL AND done_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_by, created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_stalled ON tasks(status, updated_at ASC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_project_status ON tasks(project_id, status) WHERE deleted_at IS NULL;

-- 3. project_events 全局 keyset 分页 + todo_id 表达式索引
CREATE INDEX IF NOT EXISTS idx_project_events_created ON project_events(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_project_events_todo ON project_events(json_extract(data, '$.todo_id')) WHERE task_id IS NULL;

-- 4. project_folders / session_shares / drafts / jobs / shares 索引
CREATE INDEX IF NOT EXISTS idx_project_folders_user ON project_folders(user_id, folder);
CREATE INDEX IF NOT EXISTS idx_session_shares_folder ON session_shares(owner_id, scope, folder, grantee_id);
CREATE INDEX IF NOT EXISTS idx_drafts_owner_exp ON drafts(owner_id, expires_at);
CREATE INDEX IF NOT EXISTS idx_drafts_device_pending ON drafts(device_id, kind, item_key) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS idx_jobs_draft ON jobs(draft_id) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS idx_jobs_pending_exp ON jobs(expires_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS idx_shares_updated ON shares(updated_at DESC, id DESC);

-- 5. 物化日活动表：把 transcripts.active_days 与 transcripts.agent_time 展开成按 day 索引的窄表。
-- 统计页查 7/30/90 天窗口时直接走 B-tree 范围查询，无需扫描全表历史 transcripts 做 json_each。
CREATE TABLE IF NOT EXISTS transcript_daily_activity (
    day           TEXT    NOT NULL,
    transcript_id TEXT    NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
    user_id       TEXT    NOT NULL,
    is_active     INTEGER NOT NULL DEFAULT 0,
    work_ms       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, transcript_id)
);

CREATE INDEX IF NOT EXISTS idx_tda_day_user ON transcript_daily_activity(day, user_id, is_active);
CREATE INDEX IF NOT EXISTS idx_tda_transcript ON transcript_daily_activity(transcript_id);

-- 一次性回填历史 transcripts 数据
INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
SELECT j.value, t.id, t.user_id, 1, 0
FROM transcripts t, json_each(t.active_days) j
WHERE t.active_days <> '[]' AND json_valid(t.active_days) AND j.type = 'text'
ON CONFLICT(day, transcript_id) DO UPDATE SET is_active = 1, user_id = excluded.user_id;

INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
SELECT j.key, t.id, t.user_id, 0, CAST(j.value AS INTEGER)
FROM transcripts t, json_each(t.agent_time) j
WHERE t.agent_time <> '{}' AND json_valid(t.agent_time) AND j.type IN ('integer', 'real')
ON CONFLICT(day, transcript_id) DO UPDATE SET work_ms = excluded.work_ms, user_id = excluded.user_id;

-- 触发器：任意路径（ingest / repair / SQL 测试）写入或更新 transcripts 时自动保持日表强一致
CREATE TRIGGER IF NOT EXISTS trg_transcripts_ai_daily
AFTER INSERT ON transcripts
WHEN NEW.active_days <> '[]' OR NEW.agent_time <> '{}'
BEGIN
    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
    SELECT j.value, NEW.id, NEW.user_id, 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET is_active = 1, user_id = excluded.user_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
    SELECT j.key, NEW.id, NEW.user_id, 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET work_ms = excluded.work_ms, user_id = excluded.user_id;
END;

CREATE TRIGGER IF NOT EXISTS trg_transcripts_au_daily
AFTER UPDATE OF active_days, agent_time, user_id ON transcripts
WHEN OLD.active_days IS NOT NEW.active_days OR OLD.agent_time IS NOT NEW.agent_time OR OLD.user_id IS NOT NEW.user_id
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
    SELECT j.value, NEW.id, NEW.user_id, 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET is_active = 1, user_id = excluded.user_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, is_active, work_ms)
    SELECT j.key, NEW.id, NEW.user_id, 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET work_ms = excluded.work_ms, user_id = excluded.user_id;
END;

CREATE TRIGGER IF NOT EXISTS trg_transcripts_ad_daily
AFTER DELETE ON transcripts
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;
END;
