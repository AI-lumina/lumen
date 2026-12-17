# 客户端设备优先采集与右上角登录后绑定设计

**日期**：2026-12-17　　**状态**：设计定稿，待审阅。核心架构（方案 A）与全部设计章节均经用户确认。
**前置**：桌面壳（`docs/superpowers/specs/2026-12-05-lumen-desktop-shell-design.md`）、设备与分享（`0002_shares.sql`）、客户端在线监控（`docs/superpowers/specs/2026-12-15-admin-device-online-design.md`）、物化日活动表（`0013_perf_indexes_and_daily_activity.sql`）
**一句话**：解耦物理设备身份与用户账号登录态——客户端启动即以持久设备身份向服务端注册并开始采集会话与在线心跳，直接进入客户端主界面；登录入口移至右上角弹窗，登录后将本机设备及未绑定期间采集的历史会话原子绑定到该用户，退出登录则解绑回未绑定设备态且后台采集不中断。

---

## 0. 一页结论

- **独立设备身份与令牌**：客户端首次启动自动生成本机持久 `deviceKey`（`<configDir>/device.json`），免登录调用 `POST /api/device/enroll` 注册设备并获取持久 `device_token`（存入 OS keyring 独立命名空间 `lumen-device`），与用户 `session_token`（`lumen`）完全隔离。
- **启动即进入主界面、即刻开始采集**：`lumen ui` 不再要求先登录，启动即拉起后台 `watcher` 并打开 `/` 会话列表页。`watcher`（含 `library.Run` 与 `hookcap.DrainLoop`）统一持 `device_token` 运行；同服务器登录、退出、切换账号均**不停机、不重启 watcher、不清采集指纹**。
- **服务端双态认证（Principal）与严格隔离**：服务端认证中间件同时识别用户态（`session_token` / Cookie）与设备态（`device_token`）。
  - 采集与心跳接口双态可用：设备态上传时由服务端实时读取 `devices.user_id` 决定写入 `user_id`（已绑定则归用户，未绑定则 `user_id IS NULL`）。
  - 本设备只读接口（会话列表/文件夹/详情、仓库、本机统计、Blob）允许设备态访问，但**严格限定仅返回本设备未归属数据（`device_id = ? AND user_id IS NULL`）**，杜绝退出登录后泄露前任用户会话。
  - 团队协作与管理接口保持严格用户态，设备态返回 `401 {"error":"user_login_required"}`。
- **登录即绑定，退出即解绑**：右上角点「登录」弹出 `LoginModal`，成功后自动调用 `POST /api/device/bind` 将本机设备绑定到登录用户，并把该设备 `user_id IS NULL` 的历史会话合并归属给该用户；点「退出」调用 `POST /api/device/unbind` 解绑并清除用户令牌，保留在客户端内并切回本设备视图。
- **管理员全局可见**：管理后台「客户端」监控页、全局「会话」和「统计」通过 `LEFT JOIN users` 完整展示未绑定设备及其在线时长与采集数据。
- **服务器网页形态不受影响**：直接访问 `lumen-server` 托管网页（`inShell === false`）维持原有 401 跳 `/login` 逻辑不变。

---

## 1. 目标与非目标

| # | 目标 | 验收标准 |
|---|---|---|
| G1 | 启动客户端即按设备维度开始采集 | 全新机器启动 `lumen ui`（具备默认服务器地址）无需登录即可自动 enroll、拉起 `watcher`、上报设备心跳并采集上传本地会话 |
| G2 | 直接进入客户端内部 | 桌面壳内启动默认打开 `/` 会话页，不因未登录强制跳转 `/login`；本设备采集的会话、文件夹、详情、本机统计与 `/local` 本机页均可直接使用 |
| G3 | 右上角登录与绑定用户和设备 | 顶栏右上角提供「登录」入口与登录弹窗；登录后绑定设备与用户，并将该设备未绑定期间采集的历史会话原子归属到该用户 |
| G4 | 退出与切换账号不中断采集且数据隔离 | 退出登录后留在客户端内，后台采集继续以未绑定设备态运行；前任用户的已归属会话保留在其名下且对未登录态/后续其他账号不可见 |
| G5 | 管理员完整监控未绑定设备与数据 | 管理员在「客户端」Tab 可见未绑定设备及在线时长，在全局「会话」与「统计」中可见未绑定设备采集的数据 |
| G6 | 老客户端与老数据库平滑升级 | 已有用户登录态的老客户端升级后自动 enroll 并绑定/复用既有设备记录；已有数据库迁移无外键破坏或级联误删 |

**非目标（本版不做）**：
- 服务器网页端（非桌面壳）的免登录访客访问。
- 面向公网的多租户设备审批/白名单准入流程（沿用当前私有/团队服务器部署假设）。
- 对历史已归属用户 A 的会话在换绑给用户 B 时进行跨用户转移（历史归属不可侵犯，仅未归属会话随绑定转移）。

---

## 2. 数据模型、迁移安全机制与存储路径

### 2.1 SQLite 迁移框架加固（`internal/db/db.go`）

当前 `db.Open` 在 DSN 中启用了 `PRAGMA foreign_keys(1)`，而 SQLite 要求 `PRAGMA foreign_keys = OFF` 必须在事务外、且在同一物理连接上生效；直接重建被子表（`commits`、`transcript_blobs`、`task_sessions`、`device_online_sessions`、`device_catalog` 等）引用的父表 `devices` / `transcripts` 会导致外键报错或触发 `ON DELETE CASCADE` 级联清空子表数据。

因此在 `db.Migrate()` 中增加显式外键安全封装（针对需要重建父表的迁移版本，或统一对迁移执行路径使用专用连接）：
1. 从连接池借出单条物理连接 `conn, err := d.Conn(context.Background())`；
2. 事务外执行 `PRAGMA foreign_keys = OFF`；
3. 开启事务执行迁移 SQL 并写入 `schema_migrations`；
4. 提交事务前执行 `PRAGMA foreign_key_check`，若存在任何违反外键约束的行则立即回滚并返回错误；
5. 提交后在 `defer` 中于同一连接恢复 `PRAGMA foreign_keys = ON`。

### 2.2 数据库迁移（`internal/db/migrations/0019_device_first_capture.sql`）

#### (1) 重建 `devices` 表

```sql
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
```

说明：
- `user_id` 可空，外键改为 `ON DELETE SET NULL`；
- `session_hash` 可空 UNIQUE，继续兼容旧版 CLI 登记逻辑；
- `device_key` 与 `device_token_hash` 均为可空 UNIQUE（SQLite 中多个 `NULL` 互不冲突），新客户端 enroll 后写入。

#### (2) 重建 `transcripts` 表与索引

```sql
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
```

#### (3) 更新 `transcript_daily_activity` 与触发器

为支持未绑定会话（`user_id IS NULL`）正常维护日活与工作时长物化表，并支持设备态统计：
- 给 `transcript_daily_activity` 新增 `device_id TEXT NOT NULL DEFAULT ''`，索引 `idx_tda_day_device ON transcript_daily_activity(day, device_id, is_active)`；
- 三个触发器写入 `user_id` 时统一使用 `COALESCE(NEW.user_id, '')`、`device_id` 使用 `COALESCE(NEW.device_id, '')`；
- `trg_transcripts_au_daily` 监听 `AFTER UPDATE OF active_days, agent_time, user_id, device_id ON transcripts`，因此绑定用户执行 `UPDATE transcripts SET user_id = ?` 时物化日表自动同步更新，无需额外维护代码。

### 2.3 Transcript JSON 落盘路径（零搬迁设计）

- **写入**：服务端 `storeTranscriptJSON(id, raw)` 统一落盘到 `BlobDir/transcripts/_by_id/<rowID>.json`（`rowID` 为全局唯一主键，彻底脱离 `<userID>` 目录依赖）。
- **读取**：`openTranscriptJSON(row)` 优先打开 `BlobDir/transcripts/_by_id/<rowID>.json`；若返回 `os.ErrNotExist` 且 `row.UserID != ""`，回退读取历史路径 `BlobDir/transcripts/<row.UserID>/<rowID>.json`。
- **删除**：删除会话行时同时尝试清理 `_by_id/<rowID>.json` 与历史路径（忽略不存在）。
- **优势**：绑定用户、解绑、换绑纯 SQL 事务原子完成，不存在跨磁盘搬运与事务不一致问题。

---

## 3. 服务端认证、采集与设备绑定/解绑协议

### 3.1 认证主体（Principal）与中间件

在 `internal/api/middleware.go` 中引入统一上下文模型：

- **用户态（User Principal）**：`Authorization: Bearer <sessionToken>` 或 `lumen_session` Cookie 命中 `sessions` 表，注入 `user *db.User`（`UserFrom(r)` 不变）。
- **设备态（Device Principal）**：`Authorization: Bearer <deviceToken>`（**不认 Cookie**）命中 `devices.device_token_hash`，注入 `device *db.Device`（`DeviceFrom(r)`）。

提供三类路由保护：
1. `requireAuth`（仅用户态）：若请求携带有效 `device_token` 但非用户会话，返回 `401 {"error":"user_login_required"}`；其余无效凭据返回 `401 {"error":"unauthorized"}`。
2. `requireAuthOrDevice`（用户态或设备态）：先校验用户态，未命中时再校验 Bearer 设备态；两者皆无返回 `401 {"error":"unauthorized"}`。
3. `requireBearer`（设备端操作门卫）：在 `requireAuthOrDevice` 之后挂载，支持以下两种合法来源：
   - 设备态（`DeviceFrom(r) != nil`）：直接定位该 `device`；
   - 旧版用户 Bearer（`UserFrom(r) != nil`）：兼容旧版 CLI 按 `SessionHashFrom(r)` 定位设备。

### 3.2 新增与改造的设备生命周期端点

| 路由 | 鉴权 | 说明 |
|---|---|---|
| `POST /api/device/enroll` | 免登录 | 客户端免登录登记持久设备并换取 `device_token` |
| `GET /api/device/ping` | `requireAuthOrDevice` | 轻量存活探测（供 watcher `probeServer` 使用），返回 `{"ok":true,"mode":"user"|"device","bound":bool}` |
| `POST /api/device/bind` | `requireAuth` | 将 `deviceToken` 对应的设备绑定到当前登录用户，并合并认领该设备未归属历史会话 |
| `POST /api/device/unbind` | `requireAuthOrDevice` | 解绑设备（`devices.user_id = NULL`） |

#### 各端点详细规则

1. **`POST /api/device/enroll`**
   - 请求体：`{ deviceKey, name, platform, version, agents, catalogEnabled }`，可选请求头 `Authorization: Bearer <existingDeviceToken>`。
   - 校验：`deviceKey` 须为 32~128 位十六进制/ASCII 标识；`validDeviceInfo` 复用现有校验。
   - 逻辑：
     - 若 `device_key` 不存在：生成 32 字节随机 `device_token`，存其 SHA-256 到 `device_token_hash`，插入 `devices`（`user_id = NULL`），记录一次在线心跳，返回 `{ device, deviceToken }`。
     - 若 `device_key` 已存在：必须校验请求头 `Authorization: Bearer <existingDeviceToken>` 与库中 `device_token_hash` 匹配（防止第三方猜测/重放 `deviceKey` 劫持设备）；校验通过则刷新 `platform/version/agents/catalog_enabled/last_seen_at` 并记录心跳，返回 `{ device }`（不重复泄露或轮换原 token）；未带匹配 token 返回 `409 {"error":"device_already_enrolled"}`。

2. **`POST /api/device/bind`**
   - 鉴权：必须已通过 `requireAuth`（获得目标 `user`）。
   - 请求体：`{ deviceToken }`（客户端证明自己实际持有该设备的 `device_token`）。
   - 事务内逻辑：
     1. 按 `TokenHash(deviceToken)` 查 `devices`；不存在返回 `404 {"error":"device_not_found"}`。
     2. **老客户端平滑升级合并**：若本次请求同时带有 Bearer user token（或可查到当前用户同 `session_hash` 的旧设备记录且其 `device_key IS NULL`），将旧设备的 `device_online_sessions` / `device_catalog` / `device_installs` / `share_versions.source_device_id` 合并或将旧设备自定义 `name`/`auto_sync_own` 继承到新设备并清理旧冗余行。
     3. 更新 `UPDATE devices SET user_id = ?, last_seen_at = ? WHERE id = ?`，并记录一次在线心跳。
     4. 认领该设备所有未归属会话（`SELECT id, transcript_id, updated_at, sha256, ... FROM transcripts WHERE device_id = ? AND user_id IS NULL`）：
        - 若目标用户尚无同 `transcript_id` 行：直接 `UPDATE transcripts SET user_id = ? WHERE id = ?`（触发器自动同步 `transcript_daily_activity`），计数 `claimed++`。
        - 若目标用户已存在同 `transcript_id` 行（记为 `existing`）：
          - 事务内判断：若未归属行 `updated_at > existing.updated_at`，则更新 `existing` 的元数据与指标字段，并把 `commits` / `transcript_blobs` 合并至 `existing.id`，同时将需要覆盖的正文路径信息（`FromID -> ToID`）交给 `api` 层在删除冗余行前完成 `_by_id/<FromID>.json` → `_by_id/<ToID>.json` 原子替换（写临时文件再 rename，确保 `db` 包保持纯数据库职责、不直接碰文件系统）；
          - 若 `updated_at <= existing.updated_at`：仅将缺失的 `commits` / `transcript_blobs` 合并到 `existing.id`；
          - 删除冗余未归属行，计数 `merged++`。
   - 返回：`{ device, claimedTranscripts: claimed + merged }`。

3. **`POST /api/device/unbind`**
   - 鉴权：`requireAuthOrDevice`。
   - 请求体：`{ deviceToken }`（当以设备态调用时，直接解绑 `DeviceFrom(r)`；当以用户态调用时，须验证 `deviceToken` 对应设备当前 `user_id == UserFrom(r).ID`，否则返回 `403 forbidden`）。
   - 逻辑：`UPDATE devices SET user_id = NULL WHERE id = ?`。历史已归属该用户的 `transcripts` 保持不变。
   - 返回：`{ ok: true }`。

### 3.3 采集与心跳接口在设备态下的行为

以下接口挂载至 `requireAuthOrDevice`：
- **`POST /api/ingest`**：
  - 确定归属上下文：
    - 若为设备态：`deviceID = device.ID`，`ownerUserID = device.UserID`（可空；每次请求实时查库，确保绑定/解绑立即生效，无需重启 watcher）。
    - 若为旧版用户态：`ownerUserID = &user.ID`，`deviceID = nil`（若 `session_hash` 存在对应设备可附带其 `deviceID`）。
  - 幂等查重与 Upsert：
    - `ownerUserID != nil`：按 `WHERE user_id = ? AND transcript_id = ?` 查重与 upsert，同时更新 `device_id = COALESCE(?, device_id)`。
    - `ownerUserID == nil`：按 `WHERE device_id = ? AND user_id IS NULL AND transcript_id = ?` 查重与 upsert。
  - `checkBlobRefs`：设备态（未绑定）时检查该设备可见的 `transcript_blobs`（`t.device_id = ? AND t.user_id IS NULL`）；已绑定或用户态按现有 `TranscriptCanSeeSQL` 检查。
- **`POST /api/commit-track`**：同理，已绑定按 `(user_id, transcript_id)` 定位行，未绑定按 `(device_id, transcript_id) WHERE user_id IS NULL` 定位行。
- **`POST /api/blobs/exists` & `GET/HEAD /api/blobs/{sha}`**：支持设备态校验 `t.device_id = ? AND t.user_id IS NULL`。
- **`POST /api/device/register`**：设备态按 `device.ID` 更新元数据与心跳（不覆盖已有 `user_id`）；用户态兼容旧逻辑。
- **`PUT /api/device/catalog` / `GET /api/device/jobs` / `POST /api/device/jobs/{id}/result` / `PUT /api/device/installs`**：
  - 设备态下：`device.UserID == nil`（未绑定）时，`GET /api/device/jobs` 直接支持长轮询等待（监听 `DeviceJobCh(device.ID)`，未绑定期间无指令返回空列表 `{"jobs":[]}`，**同时照常刷新在线心跳**）；`PUT /api/device/catalog` 照常记录清单（绑定后即刻可用于分享）；`PUT /api/device/installs` 在未绑定时安全过滤跳过，绝不报 401 打断心跳循环。
  - 绑定后：`device.UserID != nil`，同一条 `library.Run` 循环自动无缝启用分享与安装指令。

### 3.4 只读业务接口在设备态与管理员态下的查询口径

以下只读接口挂载至 `requireAuthOrDevice`：
- `GET /api/transcripts`、`GET /api/transcripts/folders`、`GET /api/transcripts/{id}`、`GET /api/repos`
- `GET /api/stats/overview`、`GET /api/stats/usage`、`GET /api/stats/usage/sessions`、`GET /api/stats/usage/tasks`

查询口径分三种角色：
1. **设备态（未登录客户端）**：
   - 可见范围**严格限定**为 `t.device_id = <currentDeviceID> AND t.user_id IS NULL`；
   - `GET /api/transcripts` 忽略 `project` 筛选（设备态无项目概念）；
   - `GET /api/stats/usage` 仅允许 `scope=me`（其他 scope 返回 `401 user_login_required`），基于 `t.device_id = ? AND t.user_id IS NULL` 与 `transcript_daily_activity.device_id = ? AND user_id = ''` 聚合本机使用统计（任务汇总块全 0）。
   - `TranscriptRow` 响应补充可选字段 `deviceName?: string`；未绑定会话 `username` 为空串，`deviceName` 为当前设备名。
2. **普通用户态（已登录成员）**：与既有 `TranscriptCanSeeSQL` 完全一致（只能看自己已归属会话 + ACL/分享/项目会话；看不到其他未绑定设备的会话）。
3. **管理员用户态（`role = 'admin'`）**：
   - `ListVisibleTranscripts`、`GetTranscriptForUser`、`UsageOverview(scope=team)`、`UsageSessions` 等全部从 `JOIN users u ON u.id = t.user_id` 改为 `LEFT JOIN users u ON u.id = t.user_id LEFT JOIN devices d ON d.id = t.device_id`，填充 `username`（未绑定为空）与 `deviceName`；
   - `TranscriptCanSeeSQL` 中管理员分支（`EXISTS (SELECT 1 FROM users cu WHERE cu.id = ? AND cu.role = 'admin')`）天然覆盖 `t.user_id IS NULL` 的行；
   - `ListAdminDevices` 与 `GetAdminDeviceOnline` 从 `JOIN users u ON u.id = d.user_id` 改为 `LEFT JOIN users u ON u.id = d.user_id`：
     - `AdminDeviceRow.User` 改为指针 `*task.UserRef`（未绑定为 `null`），新增 `Bound bool` 字段；
     - `AdminDeviceSummary` 新增 `UnboundDevices int`；
     - 未绑定设备计入 `TotalDevices`、`OnlineDevices`/`OfflineDevices`、`TotalOnlineMs`，但不计入 `Members` 成员列表与 `TotalMembers`/`OnlineMembers`。

---

## 4. 客户端设备身份、Watcher 零中断采集与桌面壳双态代理

### 4.1 本机设备凭据管理（`internal/client/device_auth.go`）

- **设备身份文件 `<configDir>/device.json`**：
  ```json
  {
    "deviceKey": "64位随机hex",
    "hosts": {
      "https://lumen.example.com": {
        "deviceId": "dev_xxx"
      }
    }
  }
  ```
  首次读取不存在时原子生成 32 字节随机 `deviceKey` 并写入（权限 `0600`）。
- **设备令牌存储**：复用 `SecretStore` 抽象，新增 keyring service `"lumen-device"`（user = `host`），提供：
  - `LoadDeviceAuth(host string) (deviceToken string, err error)`
  - `SaveDeviceToken(host, deviceID, deviceToken string) error`
  - `ResolveTargetHost() string`：按 `server.json.Host` → `LUMEN_UI_DEFAULT_HOST` → `client.DefaultServerURL()` 解析默认服务器地址。
  - `ClearUserToken(host string) error`：仅删除 `"lumen"` service 中的用户 token，**保留 `server.json` 的 `host` 与 `"lumen-device"` 中的 `device_token`**（供退出登录使用）。
- **Enroll 客户端函数**：`client.EnsureDeviceEnrolled(ctx, host, deviceInfo)`：
  - 若本机已有该 `host` 的 `device_token`，直接返回；
  - 否则读/生成 `deviceKey`，调用 `POST /api/device/enroll` 换取 `device_token` 并落盘保存；
  - 若本地同时存在该 `host` 的老用户 `session_token`（老客户端升级场景），顺手调一次 `POST /api/device/bind` 完成静默绑定升级。

### 4.2 `lumen ui` 启动与 `watcher` 零重启生命周期

1. **`cmd/lumen/watcher_boot.go`（`ensureWatcher`）**：
   - 不再因为 `client.LoadAuth()` 未登录而直接跳过；
   - 改为调用 `host := client.ResolveTargetHost()`：只要 `host != ""`（或已有用户登录态），就拉起 `lumen watch --quiet --detach-child`；
   - 如果 `host == ""`（例如裸跑开发二进制且未配 `defaults.json`），暂不拉起，等用户在界面配置服务器地址或登录后再拉起。
2. **`cmd/lumen/cmd_watch.go` 与 `internal/watcher/watch.go`**：
   - 启动时解析目标 `host`（优先 `server.json` → `DefaultServerURL()`）；
   - 获取采集凭据优先级：
     1. 本机 `device_token`（首选，支持未登录/已登录全生命周期）；
     2. 若尚未 enroll，则在 `watcher.Run` 内部（通过注入的 `EnsureToken func(ctx) (string, error)`）结合 `serverGate` 退避自动调用 `EnsureDeviceEnrolled`——**即使开机断网或服务器暂不可达，watcher 也会安静重试直到注册成功并开始采集，不退出、不阻塞 UI**；
     3. 兜底兼容：若显式设置了 `LUMEN_TOKEN` 环境变量（CI/调试场景），直接使用 `LUMEN_TOKEN`。
   - `library.Run`（心跳/清单/指令）与 `hookcap.DrainLoop`（hook 事件上传）共享同一份动态凭据提供函数（优先 `device_token`，无则回退用户 token）。
   - `watcher.probeServer` 改调 `GET /api/device/ping`（遇旧服务端 404 时回退 `GET /api/me` 保证兼容）。

### 4.3 桌面壳（`internal/uiconsole`）双态代理与壳内端点

1. **`handleAPI` 双态代理**：
   - 本机端点（`/api/status`、`/api/hooks*`、`/api/sync*`、`/api/update*`、`/api/ui-theme`、`/api/local/*`、`/api/shell*` 等）不变，未登录直接可用。
   - 其余 `/api/*` 转发策略：
     1. 尝试 `LoadAuth()`：有用户 `(host, userToken)` → 代理到 `host`，带 `Authorization: Bearer <userToken>`；
     2. 否则尝试解析目标 `host` 与 `LoadDeviceAuth(host)`：
        - 若无 `deviceToken` 且 `host != ""`，尝试一次快速同步 `EnsureDeviceEnrolled`（短超时 3s，避免卡顿）；
        - 有 `(host, deviceToken)` → 代理到 `host`，带 `Authorization: Bearer <deviceToken>`；
     3. 若 `host == ""` → 返回 `400 {"error":"server_not_configured","message":"尚未配置服务器地址"}`；
     4. 若 `host != ""` 但设备尚未注册成功（服务器不可达） → 返回 `502 {"error":"server_unreachable","message":"无法连接到服务器"}`。
2. **新增本机端点 `POST /api/shell/server`**：
   - 允许未登录用户在「本机」页手动保存/修改服务器地址（校验合法后写入 `server.json`，尝试 `enroll` 并拉起/重启 watcher），解决无 `defaults.json` 场景下的零登录采集配置。
   - 同步加入 `LocalAPIPaths()` 并保持路由守护测试通过。
3. **`GET /api/shell` 扩展**：
   ```json
   {
     "shell": true,
     "host": "https://lumen.example.com",
     "defaultHost": "https://lumen.example.com",
     "loggedIn": false,
     "deviceReady": true,
     "deviceId": "dev_xxx",
     "watchRunning": true
   }
   ```
4. **`POST /api/shell/login` 流程**：
   1. 校验 `username/password/host`（沿用现有顺序）；
   2. 记录旧 `prevHost := currentTargetHost()`；
   3. 调服务端密码登录获取 `(userToken, user)`；
   4. 调用 `EnsureDeviceEnrolled(ctx, host)` 获取该 `host` 的 `deviceToken`；
   5. 调用服务端 `POST /api/device/bind`（带 `userToken` + `deviceToken`），绑定设备并认领未绑定会话（拿到 `claimedTranscripts`）；若服务端是老版本不支持 `/api/device/bind`（404），记日志降级继续保存登录态，保证向下兼容；
   6. 保存用户凭据 `SaveAuth(host, userToken)`；
   7. 若 `prevHost != "" && prevHost != host` 且 watcher 正在跑：停止旧 watcher 并重新拉起（切服）；否则仅 `StartWatcher()` 确保在跑（**同服不重启**）；
   8. 返回 `{"ok": true, "host": host, "user": user, "claimedTranscripts": n}`。
5. **`POST /api/shell/logout` 流程**：
   1. 读取当前 `(host, userToken)` 与 `deviceToken`；
   2. 若有 `deviceToken`，尽力调用 `POST /api/device/unbind` 解绑设备（失败记日志不阻塞）；
   3. 尽力调用服务端 `POST /api/auth/logout` 吊销用户会话；
   4. 调用 `ClearUserToken(host)` 仅清除用户 token（保留 `server.json` 的 `host`、`device_token`、采集指纹与运行中的 `watcher`）；
   5. 返回 `{"ok": true}`。

---

## 5. 前端交互（右上角登录）与管理后台展示

### 5.1 请求层（`web/src/api.ts`）

- 仅当 `!inShell`（服务器网页形态）时，401 自动 `window.location.assign('/login?next=...')`；
- 在桌面壳（`inShell === true`）中，**取消 401 自动跳转 `/login`**，统一抛出 `ApiError(401, code)`；
- 新增辅助函数 `isLoginRequiredError(err)`：判断 `err instanceof ApiError && err.status === 401 && (err.code === "user_login_required" || err.code === "unauthorized" || err.code === "not_logged_in")`。
- `fetchMe()`：壳内允许 401 返回 `null`（或在 `useAuth` hook 中将 401 映射为未登录状态，避免 Console 报红与重复重试）。

### 5.2 全局登录弹窗与右上角导航（`TopNav.tsx` + `LoginModal.tsx`）

- 引入轻量全局上下文或事件机制（如 `LoginModalProvider` 包裹应用根部），让顶栏与各页面的「立即登录」引导按钮共用同一个弹窗。
- **`TopNav.tsx` 右上角布局**：
  - 保留既有项：页面筛选 children、更新胶囊 `UpdateBanner`、主题切换按钮；
  - **已登录**：显示当前用户名标签 + 「退出」`ConfirmButton`（桌面壳内 tooltip 与确认说明改为「退出账号并解绑本机设备，后台采集将继续按设备运行」）；退出成功后执行 `queryClient.invalidateQueries()`（清空用户态缓存但不整页跳 `/login`），用户原地留在当前界面并切回未登录设备态。
  - **未登录（桌面壳内）**：显示醒目的「登录」按钮（点击打开 `LoginModal`）。
- **`LoginModal.tsx`**：
  - 包含用户名、密码输入框，以及「服务器地址」栏（已配置有效地址时可折叠显示当前地址并支持点击修改；未配置地址时默认展开）；
  - 复用现有错误文案映射与回车提交、ESC 关闭、遮罩点击关闭；
  - 登录成功后：清除并刷新所有查询缓存（`queryClient.clear()` 后重拉 `["me"]`、`["shell"]` 等），若 `claimedTranscripts > 0` 在顶栏弹出一次性轻量 toast（如「登录成功，已绑定本机并归属 N 条历史会话」），原地停留在当前页面。

### 5.3 未登录时各业务页面的表现

- **`/`（`List.tsx`）与 `/t/:id`（`Detail.tsx`）**：
  - 直接请求 `/api/transcripts`、`/api/transcripts/folders`、`/api/repos`、`/api/transcripts/:id`，服务端在设备态下直接返回本设备未归属会话；
  - 未登录时隐藏「分享」「关联任务」等依赖用户身份的写操作按钮；
  - 若返回 `server_not_configured`，显示简洁引导卡片（「请先配置服务器地址或点击右上角登录」+ 按钮）。
- **`/stats`（`Stats.tsx`）**：
  - 未登录时默认 `scope=me` 正常展示本设备采集统计；隐藏「全站 / 项目」切换或点击时提示登录。
- **`/local`（`Local.tsx`）**：
  - 新增「设备与采集身份」状态行：展示当前设备 ID、绑定状态（未绑定 / 已绑定某用户）、当前服务器地址与修改入口（支持未登录时直接修改服务器地址立即开始采集）。
- **需账号身份的页面（`/projects`、`/projects/:id`、`/tasks/:id`、`/shares`、`/experts`、`/admin`）**：
  - 收到 `isLoginRequiredError(err)` 时，渲染统一的 `<LoginPrompt title="..." description="..." />` 组件（含「立即登录」主按钮，点击直接唤起 `LoginModal`），替代报错红框。

### 5.4 管理员视角展示

- **`AdminDevicesTab.tsx`（`/admin?tab=devices`）**：
  - 设备表格中 `row.user == null` 时，所属成员列显示灰色徽标「未绑定」；
  - 筛选栏增加绑定状态筛选（「全部 / 已绑定 / 未绑定」）；
  - 顶部汇总卡片展示未绑定设备数量（如总设备 X 台，其中未绑定 Y 台）。
- **全局会话列表（`List.tsx`）、详情（`Detail.tsx`）与统计（`UsageList.tsx`）**：
  - 当会话 `username` 为空且存在 `deviceName` 时，作者位置显示 `未绑定 · <deviceName>`（或 `<deviceName>` 徽标），搜索框同样支持按 `deviceName` 检索。

---

## 6. 边界场景与兼容性处理

1. **老客户端（仅有用户 `session_token`）**：
   - 服务端保留 `session_hash` 路径，旧版 `lumen watch` / `lumen ui` 继续正常工作。
   - 客户端升级到新版后，首次启动检测到存在 `server.json` + 用户 token 但无 `device_token`，自动完成 `enroll` + `bind`，并继承/合并旧设备记录，不产生重复设备。
2. **新客户端连旧服务端（尚未升级 `lumen-server`）**：
   - `POST /api/device/enroll` 返回 404 时：客户端进入温和降级态，提示需升级服务端或先点击右上角登录；登录时 `POST /api/device/bind` 返回 404 不阻断登录，仍按旧版用户 token 工作。
3. **断网启动客户端**：
   - `lumen ui` 秒开主界面，不阻塞等待网络；
   - `watcher` 后台按 `serverGate` 指数退避重试 `enroll`，网络恢复即自动注册并开始采集上传。
4. **退出登录后，用户重新修改同一本地会话文件**：
   - 绑定期间已上传的会话留在原用户 A 名下（`user_id = A`）；
   - 退出后（`device.user_id = NULL`），本地会话若产生新消息，watcher 以设备态再次上传时，服务端按 `WHERE device_id = D AND user_id IS NULL AND transcript_id = T` 写入一条未归属记录（不影响 A 的历史快照）；
   - 若后续原用户 A 再次登录绑定，`bind` 的冲突合并逻辑会识别同一 `transcript_id`，将较新内容合并回 A 名下；若换用户 B 登录绑定，则该未归属记录归属 B，A 的原快照仍归 A。
5. **切换不同服务器地址**：
   - 在登录弹窗或本机页把服务器地址从 Server 1 改为 Server 2 时：每个 `host` 拥有独立的 `device_token`；检测到 `host` 变更时自动重启 `watcher` 切换目标服务器。
6. **本机 Keyring 凭据丢失自愈**：
   - 若用户手动清除了系统凭据库（导致有 `device.json` 但缺失 `device_token`），首次 `POST /api/device/enroll` 会因缺少旧令牌校验而收到 `409 device_already_enrolled`。客户端收到该错误时自动重新生成新的 `deviceKey` 写入 `device.json` 并重试注册一次，避免陷入永久 409 死循环。

---

## 7. 测试与验收计划

1. **数据库与迁移测试（`internal/db`）**：
   - 从 0001..0018 构造含真实设备、会话、commits、blobs、device_online_sessions、transcript_daily_activity 的老库，执行 `0019` 迁移，验证外键完整性与历史数据零丢失；
   - 测试 `EnrollDevice`（首登、重复带 token、无 token 防劫持 409）、`BindDevice`（纯认领、同 `transcript_id` 新旧冲突合并、老 `session_hash` 设备平滑合并）、`UnbindDevice`；
   - 测试 `transcript_daily_activity` 触发器在 `user_id = NULL` 插入以及 `UPDATE user_id` 绑定后的自动同步；
   - 测试 `ListAdminDevices`、`ListVisibleTranscripts`、`UsageOverview` 对未绑定设备及数据的聚合口径。
2. **服务端 API 与隔离测试（`internal/api`）**：
   - 设备态免登录全流程：`enroll` → `ingest` → `commit-track` → `GET /api/transcripts` / `folders` / `detail` / `stats/usage`；
   - 严格隔离测试：设备 A 无法读取设备 B 的未归属会话；设备解绑后，设备态完全无法读取原绑定用户的历史会话；设备态访问 `/api/projects`、`/api/shares`、`/api/admin/*` 均返回 `401 user_login_required`；
   - 绑定与切换账号测试：未绑定采集 → 用户 A 登录绑定（认领成功）→ A 退出解绑 → 新采集 → 用户 B 登录绑定（只认领退出后的新采集，A 的历史会话保持归 A）。
3. **客户端与桌面壳测试（`internal/client`、`internal/watcher`、`internal/uiconsole`）**：
   - `client` 设备凭据读写、`ClearUserToken` 保留 host 与设备凭据；
   - `watcher` 使用 `device_token` 启动、断网退避重试 `enroll` 后恢复采集；
   - `uiconsole` 双态代理（未登录走设备令牌、已登录走用户令牌）、`POST /api/shell/login` 绑定不重启同服 watcher、`POST /api/shell/logout` 解绑不停止 watcher；
   - 路由守护测试（`shell_routes_test.go`）全绿。
4. **前端单测与构建验证（`web/`）**：
   - `TopNav` 未登录显示「登录」按钮、已登录显示用户名与「退出」；`LoginModal` 登录提交与成功后原地刷新；
   - `api.ts` 在 `inShell` 下 401 不跳转 `/login`，非壳下保持跳转；
   - `AdminDevicesTab` 正确渲染未绑定设备标签与筛选；
   - 完整运行 `go test ./...` 与 `npm test` / `npm run build` 确认全部通过。
