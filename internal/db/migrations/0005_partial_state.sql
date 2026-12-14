-- 部分成功：25 家工具后，一个 agent 写失败/冲突不再阻断其他 agent。
-- SQLite 不能改 CHECK，只能重建表；数据原样搬过去。
CREATE TABLE device_installs_new (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  share_id   TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  state      TEXT NOT NULL CHECK (state IN ('ok','partial','modified','missing','needs_secret','conflict','source_revoked')),
  agents     TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, share_id)
);
INSERT INTO device_installs_new (device_id, share_id, version, state, agents, detail, updated_at)
  SELECT device_id, share_id, version, state, agents, detail, updated_at FROM device_installs;
DROP TABLE device_installs;
ALTER TABLE device_installs_new RENAME TO device_installs;
CREATE INDEX idx_installs_share ON device_installs(share_id);
