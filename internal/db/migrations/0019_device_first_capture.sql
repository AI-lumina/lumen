-- 客户端设备优先采集与右上角登录后绑定（设计文档 docs/superpowers/specs/2026-12-17-device-first-capture-design.md §2）。
-- 1) 重建 devices 表：支持未绑定设备（user_id 可空）与独立持久设备身份（device_key / device_token_hash）。
-- 2) 重建 transcripts 表：支持未归属会话（user_id 可空、新增 device_id）及双部分唯一索引。
-- 3) 更新 transcript_daily_activity 与三个触发器：支持 user_id IS NULL 与绑定后自动同步。

-- 1. 重建 devices 表
CREATE TABLE devices_new (
  id                TEXT PRIMARY KEY,
  user_id           TEXT REFERENCES users(id) ON DELETE SET NULL,
  session_hash      TEXT UNIQUE,
  device_key        TEXT UNIQUE,
  device_token_hash TEXT UNIQUE,
  name              TEXT NOT NULL,
  platform          TEXT NOT NULL,
  version           TEXT NOT NULL DEFAULT '',
  agents            TEXT NOT NULL DEFAULT '[]',
  catalog_enabled   INTEGER NOT NULL DEFAULT 1,
  auto_sync_own     INTEGER NOT NULL DEFAULT 0,
  last_seen_at      INTEGER NOT NULL,
  created_at        INTEGER NOT NULL
);

INSERT INTO devices_new
  (id, user_id, session_hash, device_key, device_token_hash, name, platform, version,
   agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
SELECT id, user_id, session_hash, NULL, NULL, name, platform, version,
   agents, catalog_enabled, auto_sync_own, last_seen_at, created_at
FROM devices;

DROP TABLE devices;
ALTER TABLE devices_new RENAME TO devices;
CREATE INDEX idx_devices_user ON devices(user_id);

-- 2. 重建 transcripts 表与索引
DROP TRIGGER IF EXISTS trg_transcripts_ai_daily;
DROP TRIGGER IF EXISTS trg_transcripts_au_daily;
DROP TRIGGER IF EXISTS trg_transcripts_ad_daily;

CREATE TABLE transcripts_new (
  id                    TEXT PRIMARY KEY,
  repo_id               TEXT REFERENCES repos(id) ON DELETE SET NULL,
  user_id               TEXT REFERENCES users(id) ON DELETE CASCADE,
  device_id             TEXT REFERENCES devices(id) ON DELETE SET NULL,
  transcript_id         TEXT NOT NULL,
  source                TEXT NOT NULL,
  sha256                TEXT NOT NULL,
  model                 TEXT,
  cwd                   TEXT,
  blended_tokens        INTEGER NOT NULL DEFAULT 0,
  cost_usd              REAL NOT NULL DEFAULT 0,
  message_count         INTEGER NOT NULL DEFAULT 0,
  tool_count            INTEGER NOT NULL DEFAULT 0,
  user_msg_count        INTEGER NOT NULL DEFAULT 0,
  files_changed         INTEGER NOT NULL DEFAULT 0,
  lines_added           INTEGER NOT NULL DEFAULT 0,
  lines_removed         INTEGER NOT NULL DEFAULT 0,
  input_tokens          INTEGER NOT NULL DEFAULT 0,
  cached_input_tokens   INTEGER NOT NULL DEFAULT 0,
  output_tokens         INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens      INTEGER NOT NULL DEFAULT 0,
  total_tokens          INTEGER NOT NULL DEFAULT 0,
  created_at            INTEGER NOT NULL,
  updated_at            INTEGER NOT NULL,
  compaction_count      INTEGER NOT NULL DEFAULT 0,
  active_days           TEXT NOT NULL DEFAULT '[]',
  agent_time            TEXT NOT NULL DEFAULT '{}'
);

INSERT INTO transcripts_new
  (id, repo_id, user_id, device_id, transcript_id, source, sha256, model, cwd,
   blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed,
   lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens,
   reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time)
SELECT id, repo_id, user_id, NULL, transcript_id, source, sha256, model, cwd,
   blended_tokens, cost_usd, message_count, tool_count, user_msg_count, files_changed,
   lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens,
   reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time
FROM transcripts;

DROP TABLE transcripts;
ALTER TABLE transcripts_new RENAME TO transcripts;

-- 部分唯一索引：已归属按 (user_id, transcript_id) 唯一，未归属按 (device_id, transcript_id) 唯一
CREATE UNIQUE INDEX idx_transcripts_user_tid
  ON transcripts(user_id, transcript_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX idx_transcripts_device_tid
  ON transcripts(device_id, transcript_id) WHERE user_id IS NULL AND device_id IS NOT NULL;

-- 恢复全部既有查询索引并新增设备维度索引
CREATE INDEX idx_transcripts_repo ON transcripts(repo_id, created_at DESC);
CREATE INDEX idx_transcripts_user ON transcripts(user_id, created_at DESC);
CREATE INDEX idx_transcripts_device ON transcripts(device_id, created_at DESC) WHERE user_id IS NULL;
CREATE INDEX idx_transcripts_created ON transcripts(created_at DESC, id DESC);
CREATE INDEX idx_transcripts_cwd ON transcripts(cwd, updated_at DESC);
CREATE INDEX idx_transcripts_updated ON transcripts(updated_at DESC, id DESC);
CREATE INDEX idx_transcripts_user_cwd ON transcripts(user_id, COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX idx_transcripts_cwd_created ON transcripts(COALESCE(cwd, ''), created_at DESC, id DESC);
CREATE INDEX idx_transcripts_user_created_id ON transcripts(user_id, created_at DESC, id DESC);

-- 3. 更新 transcript_daily_activity 与三个触发器
ALTER TABLE transcript_daily_activity ADD COLUMN device_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_tda_day_device ON transcript_daily_activity(day, device_id, is_active);

CREATE TRIGGER IF NOT EXISTS trg_transcripts_ai_daily
AFTER INSERT ON transcripts
WHEN NEW.active_days <> '[]' OR NEW.agent_time <> '{}'
BEGIN
    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.value, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET is_active = 1, user_id = excluded.user_id, device_id = excluded.device_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.key, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET work_ms = excluded.work_ms, user_id = excluded.user_id, device_id = excluded.device_id;
END;

CREATE TRIGGER IF NOT EXISTS trg_transcripts_au_daily
AFTER UPDATE OF active_days, agent_time, user_id, device_id ON transcripts
WHEN OLD.active_days IS NOT NEW.active_days
  OR OLD.agent_time IS NOT NEW.agent_time
  OR OLD.user_id IS NOT NEW.user_id
  OR OLD.device_id IS NOT NEW.device_id
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.value, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 1, 0
    FROM json_each(NEW.active_days) j
    WHERE NEW.active_days <> '[]' AND json_valid(NEW.active_days) AND j.type = 'text'
    ON CONFLICT(day, transcript_id) DO UPDATE SET is_active = 1, user_id = excluded.user_id, device_id = excluded.device_id;

    INSERT INTO transcript_daily_activity(day, transcript_id, user_id, device_id, is_active, work_ms)
    SELECT j.key, NEW.id, COALESCE(NEW.user_id, ''), COALESCE(NEW.device_id, ''), 0, CAST(j.value AS INTEGER)
    FROM json_each(NEW.agent_time) j
    WHERE NEW.agent_time <> '{}' AND json_valid(NEW.agent_time) AND j.type IN ('integer', 'real')
    ON CONFLICT(day, transcript_id) DO UPDATE SET work_ms = excluded.work_ms, user_id = excluded.user_id, device_id = excluded.device_id;
END;

CREATE TRIGGER IF NOT EXISTS trg_transcripts_ad_daily
AFTER DELETE ON transcripts
BEGIN
    DELETE FROM transcript_daily_activity WHERE transcript_id = OLD.id;
END;
