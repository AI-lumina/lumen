-- Skill / MCP 分享（设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md §5）。
-- 七张表一次建好；后面的里程碑不再改结构。

-- 设备：一个 CLI token 对应一台设备。session_hash 只是 token 的 sha256（UNIQUE），
-- 故意不设外键：session 行可能被删（例如 admin 重置密码），设备记录保留，
-- 网页按 last_seen_at 显示"失活"，重新登录（新 token 新设备）或用户移除后才消失。
-- 孤儿方向安全：用户被删时设备仍随 user_id 级联删除。
CREATE TABLE devices (
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_hash    TEXT NOT NULL UNIQUE,
  name            TEXT NOT NULL,
  platform        TEXT NOT NULL,
  version         TEXT NOT NULL DEFAULT '',
  agents          TEXT NOT NULL DEFAULT '[]',  -- JSON：检测到的受支持 agent
  catalog_enabled INTEGER NOT NULL DEFAULT 1,  -- 客户端清单上报开关的镜像，只用于展示
  auto_sync_own   INTEGER NOT NULL DEFAULT 0,  -- 自己发布的分享有新版本时自动安装
  last_seen_at    INTEGER NOT NULL,
  created_at      INTEGER NOT NULL
);
CREATE INDEX idx_devices_user ON devices(user_id);

-- 设备清单：设备上报的 skill 与 MCP 元数据，以最后一次全量上报为准。
CREATE TABLE device_catalog (
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  item_key    TEXT NOT NULL,   -- 设备内唯一：skill 是真实路径，mcp 是 <agent>/<name>
  name        TEXT NOT NULL,
  content_sha TEXT NOT NULL,
  meta        TEXT NOT NULL,   -- JSON：share.CatalogItem
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (device_id, kind, item_key)
);
CREATE INDEX idx_catalog_lookup ON device_catalog(kind, name, content_sha);

-- 分享：一个被分享的 skill 或 MCP。shared 是开关，visibility 两档。
CREATE TABLE shares (
  id              TEXT PRIMARY KEY,
  kind            TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  owner_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  visibility      TEXT NOT NULL CHECK (visibility IN ('team','private')),
  shared          INTEGER NOT NULL DEFAULT 1,
  current_version INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_shares_list ON shares(kind, shared, visibility);
CREATE INDEX idx_shares_owner ON shares(owner_id, kind);

-- 分享的版本。content_sha 是内容指纹，判断"内容是否变化"用它；archive_sha 是
-- skill 包的 sha256，同时是 blobs 主键，MCP 为 NULL。
CREATE TABLE share_versions (
  share_id         TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version          INTEGER NOT NULL,
  content_sha      TEXT NOT NULL,
  archive_sha      TEXT,
  definition       TEXT NOT NULL,  -- skill 是 manifest JSON，MCP 是中立定义 JSON
  secrets          TEXT NOT NULL,  -- JSON：密钥槽名数组
  size             INTEGER NOT NULL,
  source_device_id TEXT REFERENCES devices(id) ON DELETE SET NULL,
  created_at       INTEGER NOT NULL,
  PRIMARY KEY (share_id, version)
);

-- 发布两阶段之间的草稿，仅发布者可见。
CREATE TABLE drafts (
  id          TEXT PRIMARY KEY,
  owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  share_id    TEXT REFERENCES shares(id) ON DELETE CASCADE,  -- NULL 表示新分享
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  name        TEXT NOT NULL,
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  item_key    TEXT NOT NULL,
  state       TEXT NOT NULL CHECK (state IN ('pending','ready','failed')),
  content_sha TEXT,
  archive_sha TEXT,
  definition  TEXT,
  secrets     TEXT,
  error       TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL
);

-- 指令。share_id 故意不加外键："撤回并卸载"要先建好 uninstall 指令再删分享。
-- user_id 是设备所有者，created_by 是发起人，admin 下架时两者不同。
CREATE TABLE jobs (
  id         TEXT PRIMARY KEY,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('prepare','install','uninstall')),
  share_id   TEXT NOT NULL,
  version    INTEGER NOT NULL DEFAULT 0,
  draft_id   TEXT REFERENCES drafts(id) ON DELETE SET NULL,
  reason     TEXT NOT NULL DEFAULT '',  -- uninstall：user 或 revoked
  state      TEXT NOT NULL CHECK (state IN ('pending','done','failed','expired')),
  result     TEXT NOT NULL DEFAULT '',  -- JSON：status 与 detail
  created_by TEXT REFERENCES users(id) ON DELETE SET NULL,  -- 发起人被删后审计留空，指令本身必须保留并可执行
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  done_at    INTEGER
);
CREATE INDEX idx_jobs_device ON jobs(device_id, state);

-- 设备上的安装状态，以客户端最后一次全量上报为准。
CREATE TABLE device_installs (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  -- 分享被删而设备未卸载时，设备下次全量上报不得包含该 share_id
  -- （S4 的上报 handler 负责过滤未知 share_id）。
  share_id   TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  state      TEXT NOT NULL CHECK (state IN ('ok','modified','missing','needs_secret','conflict','source_revoked')),
  agents     TEXT NOT NULL,  -- JSON：装到了哪些 agent
  detail     TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, share_id)
);
CREATE INDEX idx_installs_share ON device_installs(share_id);
