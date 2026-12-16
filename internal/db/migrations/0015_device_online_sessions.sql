-- 客户端在线时段记录（设计文档 docs/superpowers/specs/2026-12-15-admin-device-online-design.md）。
-- 每次心跳若距该设备最新时段未超过离线阈值（3 分钟）则原地续期，超过则开启新时段。
CREATE TABLE device_online_sessions (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id    TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  started_at   INTEGER NOT NULL, -- unix 毫秒
  last_seen_at INTEGER NOT NULL  -- unix 毫秒
);

CREATE INDEX idx_device_online_sessions_dev_last
  ON device_online_sessions(device_id, last_seen_at DESC);
CREATE INDEX idx_device_online_sessions_window
  ON device_online_sessions(last_seen_at, started_at);
