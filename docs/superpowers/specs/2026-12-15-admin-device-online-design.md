# 管理后台客户端在线监控与时长统计

**日期**：2026-12-15　　**状态**：设计定稿，待审阅。方案与两节设计均经用户确认。
**前置**：设备登记与长轮询（`0002_shares.sql`、`internal/api/share_handlers.go`）、管理后台（`internal/api/admin_handlers.go`、`web/src/pages/Admin.tsx`）、自然日统计窗口（`internal/db/usage_stats.go`）
**一句话**：在管理后台新增「客户端」标签页，基于现有客户端后台保活心跳记录在线时段，供管理员查看全团队每台客户端的实时在线状态、本次连续在线时长、今日/窗口累计时长、每日在线明细、上下线时段流水以及按成员汇总视图。

## 0. 一页结论

- **仅管理员可见**：全部新接口挂载在 `requireAdmin` 路由组；前端作为 `/admin` 的新标签页「客户端」呈现，普通成员无权访问。
- **沿用现有客户端心跳**：以客户端后台保活（`watcher` 进程发出的 `register` / `takeover` / `jobs` 长轮询）作为在线信号，完全兼容已部署的旧版客户端，无需改动客户端协议。
- **在线时段合并表**：新增 `device_online_sessions` 表，每次心跳落库时若距该设备最近时段未超过 3 分钟则原地续期，超过则新建时段。单一数据源派生全部指标，SQLite 写入量极小。
- **两个只读管理接口**：`GET /api/admin/devices`（全量客户端与按成员汇总）和 `GET /api/admin/devices/{id}/online`（单台设备的每日在线明细与上下线时段流水）。

## 1. 目标与非目标

| # | 目标 | 验收标准 |
|---|---|---|
| G1 | 管理员可一眼查看全团队客户端在线状态 | 管理后台「客户端」Tab 展示所有成员的全部已登记客户端，标明在线/离线与当前状态时长 |
| G2 | 支持多维度在线时长统计 | 支持今日 / 近 7 天 / 近 30 天窗口；支持单设备本次连续在线、今日累计、窗口累计、每日明细、上下线时段流水 |
| G3 | 支持按成员查看与汇总 | 支持按成员筛选与按成员分组视图；单人多设备重叠时段按区间并集去重汇总 |
| G4 | 兼容存量客户端与低写入开销 | 不改客户端协议；沿用现有 60 秒节流写库；重登接管旧设备自动延续历史统计 |
| G5 | 权限与口径严格一致 | 非管理员访问返回 403；服务端统一下发离线阈值与时间戳，所有口径有单元测试覆盖 |

**非目标**（本版不做）：
- 区分桌面窗口与 CLI watcher 的独立心跳。
- 管理后台远程删除或踢出其他成员的设备（保持只读监控）。
- 自定义任意起止日期、CSV/Excel 导出、离线告警通知。
- 对本功能启用前的历史时间进行补算（在线时长自启用后的心跳开始累计）。

## 2. 数据模型与采集机制

### 2.1 数据库迁移（`internal/db/migrations/0015_device_online_sessions.sql`）

```sql
-- 客户端在线时段记录：每次心跳若距该设备最新时段未超过离线阈值（3 分钟）则续期，
-- 超过则开启新时段。设备被删除时级联清理。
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
```

### 2.2 在线时段写入与合并

在 `internal/db/device_online.go` 中定义单一离线阈值常量：

```go
const DeviceOfflineThreshold = 3 * time.Minute // 180_000 ms，与现有前端离线口径一致
```

封装事务内辅助方法 `recordDevicePresenceTx(tx *sql.Tx, deviceID string, now int64) error`：
1. 查询 `SELECT id, last_seen_at FROM device_online_sessions WHERE device_id=? ORDER BY last_seen_at DESC, id DESC LIMIT 1`。
2. 若查到记录且 `now - last_seen_at <= DeviceOfflineThreshold.Milliseconds()`：
   - 当 `now > last_seen_at` 时执行 `UPDATE device_online_sessions SET last_seen_at=? WHERE id=?`（时钟倒退时保持原值不变）。
3. 否则：
   - 执行 `INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?)`（起止均为 `now`）。

**触发入口**（全部复用现有心跳与登记路径，同一事务内更新 `devices.last_seen_at` 与 `device_online_sessions`）：
- `TouchDevice(id string)`：由 `GET /api/device/jobs` 触发（继续沿用 `handleDeviceJobs` 现有的 60 秒节流保护，避免长轮询空转写库）。
- `UpsertDevice(...)`：由 `POST /api/device/register` 触发，首次登记或重连登记时立即可见在线起点。
- `TakeoverDevice(...)`：由 `POST /api/device/takeover` 触发，旧设备保留原 `device_id`，续写其历史时段。

**边界处理**：
- **升级前已有老设备**：尚无 `device_online_sessions` 行，首次心跳到来时自然新建第一条时段；在收到新心跳前，其在线状态仍按 `devices.last_seen_at` 判定（通常已离线），时长为 `0`。
- **异常断网/关机/服务端重启**：无需客户端发下线事件，超过 3 分钟无新心跳自动视为离线，该时段按最后一次心跳 `last_seen_at` 封口。
- **短暂网络抖动**：3 分钟内恢复心跳会自动合并到同一时段，不产生碎片记录。

## 3. 统计口径

### 3.1 时间窗口与有效时段
- 复用 `db.NewUsageWindow(days, now)`：
  - `days` 合法范围 `1..365`，页面提供 `1`（今日）、`7`（近 7 天，默认）、`30`（近 30 天）。
  - `from` 为服务器本地时区（`time.Local`）下「今天减 `(days - 1)` 天」的零点，`to` 为请求时刻 `now`。
  - 「今日窗口」固定为 `NewUsageWindow(1, now)`（当天零点至 `now`）。
- 单条时段 `(started_at, last_seen_at)` 的有效结束时间 `effectiveEnd(now)`：
  - 若 `now - last_seen_at <= offlineThresholdMs`（当前活跃在线）：`effectiveEnd = max(now, last_seen_at)`。
  - 否则（已离线）：`effectiveEnd = max(last_seen_at, started_at)`。
- 时段对窗口 `[winFrom, winTo]` 的贡献：`clipStart = max(started_at, winFrom)`，`clipEnd = min(effectiveEnd, winTo)`，当 `clipEnd > clipStart` 时贡献 `clipEnd - clipStart`，否则为 `0`。

### 3.2 各指标定义
- **是否在线（`online`）**：`now - device.LastSeenAt <= offlineThresholdMs`。
- **本次连续在线时长（`currentOnlineMs`）**：
  - 设备在线且存在最近活跃时段（`now - session.last_seen_at <= offlineThresholdMs`）时，为 `max(0, now - session.started_at)`，`currentSessionStartedAt = &session.started_at`。
  - 设备离线时为 `0`，`currentSessionStartedAt = nil`。
- **设备今日累计（`todayOnlineMs`）与窗口累计（`windowOnlineMs`）**：该设备所有时段分别与今日窗口、所选窗口的交集时长之和。
- **按成员汇总在线时长（`member.onlineMs`）**：收集该成员名下所有设备在所选窗口内裁切后的有效区间 `[clipStart, clipEnd]`，按 `clipStart` 升序合并重叠区间后求和（区间并集，确保单人单日不超过 24 小时）。
- **概览「窗口累计在线」（`summary.totalOnlineMs`）**：所有成员去重后的 `member.onlineMs` 之和。
- **每日在线明细（`daily`）**：遍历窗口内每一自然日 `[dayStart, min(nextDayStart, now)]`，将设备全部时段与该日区间求交集累加，空天保留 `onlineMs: 0`，按日期升序返回。
- **上下线时段流水（`sessions`）**：返回与所选窗口有交集（`last_seen_at >= from - offlineThresholdMs` 且 `started_at <= to`）的时段，按 `started_at DESC, id DESC` 排序，受 `limit` 限制；每条包含 `startedAt`、`endedAt`（活跃时段为 `now`，否则为 `last_seen_at`）、`durationMs`（`endedAt - startedAt`）、`active`（是否当前在线中）。

## 4. API 设计

全部新增路由挂载在 `internal/api/server.go` 的 `admin` 路由组（`s.requireAdmin`），非管理员请求统一返回 `403 forbidden`。

### 4.1 `GET /api/admin/devices`

查询参数：
- `days`：可选整数，`1..365`，缺省 `7`。非法值返回 `400 bad_request`。

响应 `200 OK`：
```json
{
  "now": 1797340200000,
  "days": 7,
  "from": 1796745600000,
  "to": 1797340200000,
  "offlineThresholdMs": 180000,
  "summary": {
    "totalDevices": 12,
    "onlineDevices": 5,
    "offlineDevices": 7,
    "totalMembers": 6,
    "onlineMembers": 4,
    "totalOnlineMs": 288000000
  },
  "members": [
    {
      "user": { "id": "u1", "username": "alice", "displayName": "Alice" },
      "totalDevices": 2,
      "onlineDevices": 1,
      "online": true,
      "onlineMs": 86400000,
      "todayOnlineMs": 18000000,
      "lastSeenAt": 1797340180000
    }
  ],
  "devices": [
    {
      "id": "d1",
      "user": { "id": "u1", "username": "alice", "displayName": "Alice" },
      "name": "DESKTOP-ALICE",
      "platform": "windows/amd64",
      "version": "0.14.0",
      "agents": ["claude", "codex"],
      "createdAt": 1796000000000,
      "lastSeenAt": 1797340180000,
      "online": true,
      "currentSessionStartedAt": 1797331200000,
      "currentOnlineMs": 9000000,
      "todayOnlineMs": 18000000,
      "windowOnlineMs": 86400000
    }
  ]
}
```
排序规则：
- `devices`：在线设备在前，其次按 `lastSeenAt DESC`、`createdAt DESC`。
- `members`：仅包含至少有 1 台已登记设备的成员；在线成员在前，其次按 `onlineMs DESC`、`lastSeenAt DESC`。

### 4.2 `GET /api/admin/devices/{id}/online`

查询参数：
- `days`：可选整数，`1..365`，缺省 `7`。非法值返回 `400 bad_request`。
- `limit`：可选整数，`1..500`，缺省 `100`。非法值返回 `400 bad_request`。

错误：设备不存在返回 `404 not_found`。

响应 `200 OK`：
```json
{
  "now": 1797340200000,
  "days": 7,
  "from": 1796745600000,
  "to": 1797340200000,
  "device": { "...同列表中单台设备结构..." },
  "daily": [
    { "date": "2026-12-09", "label": "12-09", "onlineMs": 28800000 },
    { "date": "2026-12-15", "label": "12-15", "onlineMs": 18000000 }
  ],
  "sessions": [
    {
      "id": 42,
      "startedAt": 1797331200000,
      "endedAt": 1797340200000,
      "durationMs": 9000000,
      "active": true
    }
  ]
}
```

## 5. 前端界面设计

### 5.1 路由与模块拆分
- [TopNav.tsx](file:///c:/Users/jige/IdeaProjects/orther/Atlas/lumen/web/src/components/TopNav.tsx)：管理员登录后顶部导航栏直接展示 **「客户端」** 一级入口（指向 `/admin?tab=devices`，客户端 exe 与服务端网页统一生效），并按 `?tab=devices` 与 **「管理」**（`/admin`）区分高亮状态。
- [Admin.tsx](file:///c:/Users/jige/IdeaProjects/orther/Atlas/lumen/web/src/pages/Admin.tsx)：Tab 栏调整为 `用户 | 客户端 | 权限矩阵 | 查看范围`，与 URL 参数 `?tab=` 双向同步，容器宽度微调至 `max-w-5xl` 以便清晰展示设备列表与明细。
- `web/src/components/AdminDevicesTab.tsx`：客户端监控 Tab 的完整 UI 组件。
- `web/src/lib/devices.ts`：纯函数模块（时长格式化 `formatDurationMs`、设备筛选与排序、按成员分组构建），与 React 解耦并独立测试。
- `web/src/types.ts`：补充管理后台客户端监控的响应类型定义。

### 5.2 交互与视觉细节
1. **顶部概览栏**：
   - 4 张指标卡：**在线客户端**（`onlineDevices / totalDevices`）、**在线成员**（`onlineMembers / totalMembers`）、**离线客户端**（`offlineDevices`）、**窗口累计在线**（`totalOnlineMs`）。
   - 右侧状态条：显示「每 30 秒自动刷新」与手动「刷新」按钮。
2. **工具筛选栏**：
   - 时间窗口切换：**今日**（`1`）/ **近 7 天**（`7`，默认）/ **近 30 天**（`30`），使用 `keepPreviousData` 避免切换闪白。
   - 在线状态筛选：**全部** / **仅在线** / **仅离线**。
   - 成员筛选下拉：**全部成员** 或指定成员（标注成员当前是否在线）。
   - 视图切换：**设备列表** / **按成员分组**。
3. **设备列表与按成员分组视图**：
   - **设备列表**：每行包含状态圆点（绿色在线 / 灰色离线）、设备名、成员名（显示名 + `@username`）、平台/版本/Agents 标签、当前状态文案（在线：`已连续在线 X小时Y分`；离线：`上次在线 XX前`）、今日在线时长、窗口累计在线时长。
   - **按成员分组**：按成员聚合卡片，卡片头部展示成员在线状态、在线/总设备数、成员去重汇总的今日与窗口在线时长，下方列出该成员名下所有客户端行。
4. **行内展开详情**：
   - 点击任意设备行切换展开态，按需请求 `GET /api/admin/devices/{id}/online?days={days}`。
   - **每日在线明细**：展示所选窗口内每一天的日期标签、按该设备最高单日时长归一化的水平进度条、以及精确时长。
   - **上下线时段流水**：紧凑表格展示 `上线时间`、`下线时间`（活跃中显示绿色 `在线中` 徽标）、`持续时长`，支持滚屏查看多条记录。
5. **口径提示与空态**：
   - 列表底部一行小字说明：「按客户端后台保活心跳统计，3 分钟无心跳记为离线；在线时长自功能启用后开始累计。」
   - 无设备或筛选无结果时展示明确提示，不显示空白表格。

## 6. 测试与验证计划

1. **DB 单元测试**（`internal/db/device_online_test.go`）：
   - 首次登记/心跳开启时段、3 分钟内续期合并、超过 3 分钟新开时段、时钟倒退不缩减 `last_seen_at`。
   - 跨午夜自然日切分、窗口边界交集截断、单台设备今日与窗口统计准确性。
   - 单成员多设备存在重叠在线时段时的区间并集去重计算。
   - `TakeoverDevice` 接管旧设备后历史在线记录连续保留；`DeleteDevice` 删除设备时在线时段级联清理。
2. **API 集成测试**（`internal/api/admin_devices_test.go`）：
   - 非管理员访问 `/api/admin/devices` 和 `/api/admin/devices/{id}/online` 返回 403。
   - 合法与非法 `days`/`limit` 参数校验（400）、不存在设备（404）。
   - 端到端链路：设备 `register` → `jobs` 心跳 → 管理员查询全量列表与单设备每日/时段明细。
3. **前端单元测试与构建**（`web/test/devices.test.ts`）：
   - `formatDurationMs` 边界格式（`0`、`< 1 分钟`、`45 分钟`、`2 小时 15 分`、`26 小时 5 分`）。
   - 状态筛选、成员筛选与按成员分组逻辑。
   - 执行 `go test ./internal/db ./internal/api`、`bun test` 与 `bun run build` 全部通过。
