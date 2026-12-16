# 管理后台客户端在线监控与时长统计实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 `/admin` 管理后台新增「客户端」标签页，基于现有客户端心跳记录在线时段，供管理员查看全团队每台客户端的实时在线状态、本次连续在线时长、今日/窗口累计时长、每日在线明细、上下线时段流水以及按成员去重汇总。

**Architecture:** 服务端新增 SQLite 表 `device_online_sessions` 与在线时段合并逻辑（3 分钟离线阈值），在现有心跳与设备登记路径（`UpsertDevice` / `TakeoverDevice` / `TouchDevice`）的同一事务中自动续期或新建时段；通过两个挂载在 `requireAdmin` 下的只读接口向管理后台提供全量设备汇总与单设备明细；前端独立拆分 `web/src/lib/devices.ts` 与 `web/src/components/AdminDevicesTab.tsx` 并挂载到 `Admin.tsx`。

**Tech Stack:** Go 1.27, SQLite (`modernc.org/sqlite`), Chi router, React 19, TypeScript, TanStack Query, Tailwind CSS, Bun test

---

## 文件清单与职责边界

| 操作 | 文件路径 | 职责 |
|---|---|---|
| Create | `internal/db/migrations/0015_device_online_sessions.sql` | 建表 `device_online_sessions` 及两张索引 |
| Create | `internal/db/device_online.go` | 离线阈值常量、心跳时段写入合并、`ListAdminDevices` 与 `GetAdminDeviceOnline` 查询及区间计算 |
| Modify | `internal/db/shares.go` | `UpsertDevice`、`TakeoverDevice`、`TouchDevice` 在事务内调用 `recordDevicePresenceTx` |
| Create | `internal/db/device_online_test.go` | DB 层时段合并、跨天切分、多设备并集去重、接管与级联删除单元测试 |
| Create | `internal/api/admin_devices_handlers.go` | `handleAdminListDevices` 与 `handleAdminDeviceOnline` 两个管理后台只读接口 |
| Modify | `internal/api/server.go` | 在 `admin` 路由组挂载 `GET /admin/devices` 与 `GET /admin/devices/{id}/online` |
| Create | `internal/api/admin_devices_test.go` | API 权限、参数校验、404 与心跳端到端集成测试 |
| Modify | `web/src/types.ts` | 新增管理后台客户端监控响应类型 |
| Create | `web/src/lib/devices.ts` | 时长格式化、状态/成员筛选与按成员分组纯函数 |
| Create | `web/test/devices.test.ts` | 前端纯函数 `bun:test` 单元测试 |
| Create | `web/src/components/AdminDevicesTab.tsx` | 管理后台「客户端」Tab UI（概览卡、筛选、列表/分组、行内详情展开） |
| Modify | `web/src/pages/Admin.tsx` | Tab 栏新增「客户端」并接入 `AdminDevicesTab` |

---

### Task 1: 数据库迁移与在线时段写入合并

**Files:**
- Create: `internal/db/migrations/0015_device_online_sessions.sql`
- Create: `internal/db/device_online.go`
- Modify: `internal/db/shares.go:84-151,225-229`
- Test: `internal/db/device_online_test.go`

- [ ] **Step 1: 创建数据库迁移文件**

创建 `internal/db/migrations/0015_device_online_sessions.sql`：

```sql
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
```

- [ ] **Step 2: 编写写入与合并的失败测试**

创建 `internal/db/device_online_test.go`：

```go
package db

import (
	"testing"
	"time"
)

func TestRecordDevicePresenceMergeAndSplit(t *testing.T) {
	d := openShareTestDB(t)
	u := createShareUser(t, d, "alice")
	sHash := createSession(t, d, u.ID)
	dev, err := d.UpsertDevice(u.ID, sHash, DeviceUpsert{
		Name:     "mac-alice",
		Platform: "darwin/arm64",
		Version:  "0.14.0",
		Agents:   []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 清掉 UpsertDevice 写入的当前时间记录，以便用受控时间戳验证合并逻辑。
	if _, err := d.Exec(`DELETE FROM device_online_sessions WHERE device_id=?`, dev.ID); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local).UnixMilli()
	// 首次心跳：新建第 1 条时段
	if err := d.TouchDeviceAt(dev.ID, t0); err != nil {
		t.Fatal(err)
	}
	// 2 分钟后（<= 3 分钟）：原地续期
	t1 := t0 + int64(2*time.Minute/time.Millisecond)
	if err := d.TouchDeviceAt(dev.ID, t1); err != nil {
		t.Fatal(err)
	}
	// 时钟轻微倒退：不应缩减 last_seen_at，也不应新建时段
	tBack := t1 - int64(30*time.Second/time.Millisecond)
	if err := d.TouchDeviceAt(dev.ID, tBack); err != nil {
		t.Fatal(err)
	}
	// 再过 3 分钟刚好在边界：继续续期
	t2 := t1 + int64(DeviceOfflineThreshold/time.Millisecond)
	if err := d.TouchDeviceAt(dev.ID, t2); err != nil {
		t.Fatal(err)
	}
	// 间隔 3 分 1 秒（> 3 分钟）：开启第 2 条时段
	t3 := t2 + int64(DeviceOfflineThreshold/time.Millisecond) + 1000
	if err := d.TouchDeviceAt(dev.ID, t3); err != nil {
		t.Fatal(err)
	}

	type row struct{ start, last int64 }
	var got []row
	rows, err := d.Query(`SELECT started_at, last_seen_at FROM device_online_sessions WHERE device_id=? ORDER BY id ASC`, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.start, &r.last); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 2 {
		t.Fatalf("sessions count = %d, want 2: %+v", len(got), got)
	}
	if got[0].start != t0 || got[0].last != t2 {
		t.Fatalf("session[0] = %+v, want {%d %d}", got[0], t0, t2)
	}
	if got[1].start != t3 || got[1].last != t3 {
		t.Fatalf("session[1] = %+v, want {%d %d}", got[1], t3, t3)
	}
}

func TestDevicePresenceLifecycleTakeoverAndDelete(t *testing.T) {
	d := openShareTestDB(t)
	u := createShareUser(t, d, "bob")
	h1 := createSession(t, d, u.ID)
	dev, err := d.UpsertDevice(u.ID, h1, DeviceUpsert{
		Name: "win-bob", Platform: "windows/amd64", Version: "0.14.0", Agents: []string{"codex"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id=?`, dev.ID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("UpsertDevice should record initial session, got %d", cnt)
	}

	// 新 token 接管旧设备：保留原 device_id 并继续写入其在线时段
	h2 := createSession(t, d, u.ID)
	taken, err := d.TakeoverDevice(u.ID, h2, dev.ID, DeviceUpsert{
		Name: "win-bob", Platform: "windows/amd64", Version: "0.15.0", Agents: []string{"codex"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if taken.ID != dev.ID {
		t.Fatalf("takeover id = %s, want %s", taken.ID, dev.ID)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id=?`, dev.ID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("TakeoverDevice within threshold should merge into same session, got %d", cnt)
	}

	// 删除设备应级联删除在线时段
	if err := d.DeleteDevice(dev.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id=?`, dev.ID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("DeleteDevice should cascade sessions, got %d", cnt)
	}
}
```

- [ ] **Step 3: 运行测试确认失败**

Run: `go test -v ./internal/db -run "TestRecordDevicePresence|TestDevicePresenceLifecycle"`
Expected: FAIL（`TouchDeviceAt`、`DeviceOfflineThreshold` 未定义）

- [ ] **Step 4: 实现 `internal/db/device_online.go` 的写入逻辑并接入 `internal/db/shares.go`**

创建 `internal/db/device_online.go`（本步先含写入合并函数）：

```go
package db

import (
	"database/sql"
	"errors"
	"time"
)

// DeviceOfflineThreshold 是客户端在线/离线的统一判定阈值（3 分钟），
// 与前端原 OFFLINE_MS 保持单一口径。心跳间隔不超过此阈值则续期同一时段。
const DeviceOfflineThreshold = 3 * time.Minute

// recordDevicePresenceTx 在给定事务中记录设备在 now（unix 毫秒）的一次在线心跳：
// 若距该设备最新一条时段的 last_seen_at 不超过离线阈值，则原地续期（不倒退）；
// 否则开启一条新的在线时段。
func recordDevicePresenceTx(tx *sql.Tx, deviceID string, now int64) error {
	var id int64
	var lastSeen int64
	err := tx.QueryRow(`SELECT id, last_seen_at FROM device_online_sessions
		WHERE device_id=? ORDER BY last_seen_at DESC, id DESC LIMIT 1`, deviceID).Scan(&id, &lastSeen)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	thresholdMs := DeviceOfflineThreshold.Milliseconds()
	if err == nil && now-lastSeen <= thresholdMs {
		if now > lastSeen {
			if _, err := tx.Exec(`UPDATE device_online_sessions SET last_seen_at=? WHERE id=?`, now, id); err != nil {
				return err
			}
		}
		return nil
	}
	_, err = tx.Exec(`INSERT INTO device_online_sessions (device_id, started_at, last_seen_at)
		VALUES (?,?,?)`, deviceID, now, now)
	return err
}

// TouchDeviceAt 以指定时刻（unix 毫秒）刷新设备的最近在线时间并记录在线时段。
// 生产路径通过 TouchDevice 传入当前时间；测试可直接传入受控时间戳。
func (d *DB) TouchDeviceAt(id string, now int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, now, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return nil
	}
	if err := recordDevicePresenceTx(tx, id, now); err != nil {
		return err
	}
	return tx.Commit()
}
```

修改 `internal/db/shares.go`：
1. `UpsertDevice` 改用事务：执行原 `INSERT ... ON CONFLICT DO UPDATE`，查出 `deviceID`（`SELECT id FROM devices WHERE session_hash=?`），调用 `recordDevicePresenceTx(tx, devID, now)`，提交后返回 `d.DeviceBySession(sessionHash)`。
2. `TakeoverDevice` 在 `UPDATE devices SET session_hash=...` 成功确认 `RowsAffected > 0` 后，用同一个 `now` 变量调用 `recordDevicePresenceTx(tx, oldID, now)` 再提交。
3. `TouchDevice` 改为 `return d.TouchDeviceAt(id, time.Now().UnixMilli())`。

- [ ] **Step 5: 运行测试验证通过**

Run: `go test -v ./internal/db -run "TestRecordDevicePresence|TestDevicePresenceLifecycle|TestDevice"`
Expected: PASS

- [ ] **Step 6: 提交 Task 1**

```bash
git add internal/db/migrations/0015_device_online_sessions.sql internal/db/device_online.go internal/db/shares.go internal/db/device_online_test.go
git commit -m "feat(db): 新增客户端在线时段表与心跳自动合并写入"
```

---

### Task 2: DB 层全量设备在线汇总与单设备明细查询

**Files:**
- Modify: `internal/db/device_online.go`
- Modify: `internal/db/device_online_test.go`

- [ ] **Step 1: 编写汇总、跨天切分与多设备区间并集去重的失败测试**

在 `internal/db/device_online_test.go` 追加测试：

```go
func TestListAdminDevicesAndUnionByMember(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	_ = createShareUser(t, d, "charlie") // 无设备成员不应出现在 members 中

	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	nowMs := now.UnixMilli()
	today0 := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local).UnixMilli()
	yest := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local).UnixMilli()

	// Alice 两台设备：d1 当前在线（10:00~14:00），d2 已离线但与 d1 有重叠（11:00~13:00）
	// 且 d1 昨天也在线 2 小时（10:00~12:00）。
	d1, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{
		Name: "alice-pc", Platform: "windows/amd64", Version: "1.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{
		Name: "alice-mac", Platform: "darwin/arm64", Version: "1.0", Agents: []string{"codex"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Bob 一台离线设备：今天 08:00~09:30（1.5h）
	d3, err := d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{
		Name: "bob-linux", Platform: "linux/amd64", Version: "1.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 清空默认当前时间记录，精确注入测试时段与 last_seen_at
	if _, err := d.Exec(`DELETE FROM device_online_sessions`); err != nil {
		t.Fatal(err)
	}
	seedSession := func(devID string, start, last int64) {
		t.Helper()
		if _, err := d.Exec(`INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?)`, devID, start, last); err != nil {
			t.Fatal(err)
		}
	}
	setLastSeen := func(devID string, last int64) {
		t.Helper()
		if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, last, devID); err != nil {
			t.Fatal(err)
		}
	}

	h := int64(time.Hour / time.Millisecond)
	m := int64(time.Minute / time.Millisecond)

	// d1: 昨天 10:00-12:00 (2h)；今天 10:00-13:59 (last_seen=now-1m，活跃，有效结束=now=14:00 -> 4h)
	seedSession(d1.ID, yest, yest+2*h)
	seedSession(d1.ID, today0+10*h, nowMs-m)
	setLastSeen(d1.ID, nowMs-m)

	// d2: 今天 11:00-13:00 (2h，已离线，完全落在 d1 今日时段内)
	seedSession(d2.ID, today0+11*h, today0+13*h)
	setLastSeen(d2.ID, today0+13*h)

	// d3: 今天 08:00-09:30 (1.5h，已离线)
	seedSession(d3.ID, today0+8*h, today0+9*h+30*m)
	setLastSeen(d3.ID, today0+9*h+30*m)

	win := NewUsageWindow(7, now)
	res, err := d.ListAdminDevices(win)
	if err != nil {
		t.Fatal(err)
	}

	if res.Summary.TotalDevices != 3 || res.Summary.OnlineDevices != 1 || res.Summary.OfflineDevices != 2 {
		t.Fatalf("device summary mismatch: %+v", res.Summary)
	}
	if res.Summary.TotalMembers != 2 || res.Summary.OnlineMembers != 1 {
		t.Fatalf("member summary mismatch: %+v", res.Summary)
	}
	// Alice 去重后：昨天 2h + 今天 4h = 6h；Bob：今天 1.5h；团队去重总计 = 7.5h
	wantTotal := 7*h + 30*m
	if res.Summary.TotalOnlineMs != wantTotal {
		t.Fatalf("TotalOnlineMs = %d, want %d", res.Summary.TotalOnlineMs, wantTotal)
	}

	// 验证设备排序：在线的 d1 排在最前
	if len(res.Devices) != 3 || res.Devices[0].ID != d1.ID || !res.Devices[0].Online {
		t.Fatalf("devices order/online wrong: %+v", res.Devices)
	}
	if res.Devices[0].CurrentOnlineMs != 4*h || res.Devices[0].TodayOnlineMs != 4*h || res.Devices[0].WindowOnlineMs != 6*h {
		t.Fatalf("d1 metrics wrong: %+v", res.Devices[0])
	}
	// 验证成员去重汇总：Alice 在前且今日 4h、窗口 6h（不是 4h+2h=6h 今日）
	if len(res.Members) != 2 || res.Members[0].User.ID != alice.ID {
		t.Fatalf("members order wrong: %+v", res.Members)
	}
	if res.Members[0].TodayOnlineMs != 4*h || res.Members[0].OnlineMs != 6*h || !res.Members[0].Online {
		t.Fatalf("alice member metrics wrong: %+v", res.Members[0])
	}
}

func TestGetAdminDeviceOnlineCrossMidnight(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	dev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{
		Name: "night-owl", Platform: "linux/amd64", Version: "1.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM device_online_sessions`); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.Local)
	nowMs := now.UnixMilli()
	// 跨午夜时段：12-14 22:00 ~ 12-15 02:59（活跃，有效结束=03:00）
	// 12-14 贡献 2 小时，12-15 贡献 3 小时；12-13 为空天 0。
	start := time.Date(2026, 12, 14, 22, 0, 0, 0, time.Local).UnixMilli()
	last := nowMs - int64(time.Minute/time.Millisecond)
	if _, err := d.Exec(`INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?)`, dev.ID, start, last); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, last, dev.ID); err != nil {
		t.Fatal(err)
	}

	win := NewUsageWindow(3, now) // 12-13, 12-14, 12-15
	detail, err := d.GetAdminDeviceOnline(dev.ID, win, 50)
	if err != nil {
		t.Fatal(err)
	}
	h := int64(time.Hour / time.Millisecond)
	if len(detail.Daily) != 3 {
		t.Fatalf("daily len = %d, want 3", len(detail.Daily))
	}
	if detail.Daily[0].Date != "2026-12-13" || detail.Daily[0].OnlineMs != 0 {
		t.Fatalf("day0 = %+v, want 2026-12-13 0", detail.Daily[0])
	}
	if detail.Daily[1].Date != "2026-12-14" || detail.Daily[1].OnlineMs != 2*h {
		t.Fatalf("day1 = %+v, want 2026-12-14 2h", detail.Daily[1])
	}
	if detail.Daily[2].Date != "2026-12-15" || detail.Daily[2].OnlineMs != 3*h {
		t.Fatalf("day2 = %+v, want 2026-12-15 3h", detail.Daily[2])
	}
	if len(detail.Sessions) != 1 || !detail.Sessions[0].Active || detail.Sessions[0].DurationMs != 5*h {
		t.Fatalf("sessions = %+v, want 1 active session 5h", detail.Sessions)
	}

	// 不存在的设备返回 ErrNotFound
	if _, err := d.GetAdminDeviceOnline("missing-dev", win, 50); err != ErrNotFound {
		t.Fatalf("missing device err = %v, want ErrNotFound", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -v ./internal/db -run "TestListAdminDevices|TestGetAdminDeviceOnline"`
Expected: FAIL（`ListAdminDevices`、`GetAdminDeviceOnline` 未定义）

- [ ] **Step 3: 实现 `ListAdminDevices`、`GetAdminDeviceOnline` 与区间工具函数**

在 `internal/db/device_online.go` 中补充类型定义和查询实现：
- 类型：`AdminDeviceSummary`、`AdminDeviceMember`、`AdminDeviceRow`、`AdminDevicesOverview`、`DeviceDailyOnline`、`DeviceOnlineSessionRow`、`AdminDeviceOnlineDetail`（JSON 字段名与设计文档 §4 完全一一对应）。
- 核心纯函数：
  - `effectiveSessionEnd(start, lastSeen, nowMs, thresholdMs int64) (end int64, active bool)`
  - `clipInterval(start, end, winFrom, winTo int64) (int64, int64, bool)`
  - `sumIntervalUnion(intervals [][2]int64) int64`（按起点排序合并重叠区间后求和）
  - `buildDailyOnline(sessions []onlineSpan, win UsageWindow, nowMs, thresholdMs int64) []DeviceDailyOnline`（按服务器本地时区逐自然日构造 `[dayStart, min(nextDayStart, win.To)]` 并汇总）
- `ListAdminDevices(win UsageWindow) (*AdminDevicesOverview, error)`：
  1. 一次查询全量设备 `JOIN users`（含 `id, user_id, username, display_name, name, platform, version, agents, last_seen_at, created_at`）。
  2. 一次查询与 `win` 或今日窗口有交集的时段（`WHERE last_seen_at >= ? AND started_at <= ?`，下界取 `min(win.From, todayWin.From) - thresholdMs`），同时补查各设备最新活跃时段（如有）。
  3. 组装每台 `AdminDeviceRow`、每位成员的 `AdminDeviceMember`（区间并集去重）、`AdminDeviceSummary` 并按约定排序。
- `GetAdminDeviceOnline(deviceID string, win UsageWindow, limit int) (*AdminDeviceOnlineDetail, error)`：
  1. 查询指定设备 `JOIN users`，不存在返回 `ErrNotFound`。
  2. 查询该设备与窗口（含今日窗口）相关的时段列表。
  3. 计算单设备摘要、`daily` 每日明细、以及按 `started_at DESC, id DESC` 截断到 `limit` 的 `sessions` 流水。

- [ ] **Step 4: 运行 DB 全部测试确认通过**

Run: `go test -v ./internal/db -run "TestRecordDevicePresence|TestDevicePresenceLifecycle|TestListAdminDevices|TestGetAdminDeviceOnline"`
Expected: PASS

- [ ] **Step 5: 提交 Task 2**

```bash
git add internal/db/device_online.go internal/db/device_online_test.go
git commit -m "feat(db): 实现全量客户端在线汇总、每日切分与成员区间并集统计"
```

---

### Task 3: 管理后台客户端在线监控 HTTP 接口

**Files:**
- Create: `internal/api/admin_devices_handlers.go`
- Modify: `internal/api/server.go:158-172`
- Create: `internal/api/admin_devices_test.go`

- [ ] **Step 1: 编写 API 权限、参数校验与端到端心跳测试**

创建 `internal/api/admin_devices_test.go`：

```go
package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"lumen/internal/db"
)

func TestAdminDevicesAuthAndValidation(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "AdminPass1")
	adminUser, err := s.DB.GetUserByLogin("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE users SET role='admin' WHERE id=?`, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	createPasswordUser(t, s, "member", "MemberPass1")

	adminTok := login(t, ts, "admin", "AdminPass1")
	memberTok := login(t, ts, "member", "MemberPass1")

	// 普通成员无权访问 → 403
	authedSend(t, ts, http.MethodGet, memberTok, "/api/admin/devices", "", http.StatusForbidden)
	authedSend(t, ts, http.MethodGet, memberTok, "/api/admin/devices/any/online", "", http.StatusForbidden)

	// 非法参数 → 400
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=0", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=999", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=abc", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/any/online?limit=0", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/any/online?limit=501", "", http.StatusBadRequest)

	// 设备不存在 → 404
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/nonexistent/online?days=7", "", http.StatusNotFound)
}

func TestAdminDevicesHeartbeatEndToEnd(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "AdminPass1")
	adminUser, _ := s.DB.GetUserByLogin("admin")
	_, _ = s.DB.Exec(`UPDATE users SET role='admin' WHERE id=?`, adminUser.ID)
	createPasswordUser(t, s, "alice", "AlicePass1")

	adminTok := login(t, ts, "admin", "AdminPass1")
	aliceTok := login(t, ts, "alice", "AlicePass1")

	// 客户端登记设备 + 拉取指令心跳
	regBody := authedPost(t, ts, aliceTok, "/api/device/register",
		`{"name":"alice-laptop","platform":"windows/amd64","version":"0.14.0","agents":["claude"],"catalogEnabled":true}`,
		http.StatusOK)
	var regResp struct {
		Device struct {
			ID string `json:"id"`
		} `json:"device"`
	}
	if err := json.Unmarshal([]byte(regBody), &regResp); err != nil || regResp.Device.ID == "" {
		t.Fatalf("bad register resp: %s (%v)", regBody, err)
	}
	authedSend(t, ts, http.MethodGet, aliceTok, "/api/device/jobs", "", http.StatusOK)

	// 管理员查询全量客户端
	listBody := authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=7", "", http.StatusOK)
	var listResp db.AdminDevicesOverview
	if err := json.Unmarshal([]byte(listBody), &listResp); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if listResp.Summary.TotalDevices != 1 || listResp.Summary.OnlineDevices != 1 || listResp.Summary.OnlineMembers != 1 {
		t.Fatalf("unexpected summary: %+v", listResp.Summary)
	}
	if len(listResp.Devices) != 1 || listResp.Devices[0].Name != "alice-laptop" || !listResp.Devices[0].Online {
		t.Fatalf("unexpected devices: %+v", listResp.Devices)
	}

	// 管理员查询单台设备在线明细
	detailBody := authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/"+regResp.Device.ID+"/online?days=7", "", http.StatusOK)
	var detailResp db.AdminDeviceOnlineDetail
	if err := json.Unmarshal([]byte(detailBody), &detailResp); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if len(detailResp.Daily) != 7 {
		t.Fatalf("daily len = %d, want 7", len(detailResp.Daily))
	}
	if len(detailResp.Sessions) != 1 || !detailResp.Sessions[0].Active {
		t.Fatalf("unexpected sessions: %+v", detailResp.Sessions)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -v ./internal/api -run "TestAdminDevices"`
Expected: FAIL（404 路由未挂载）

- [ ] **Step 3: 实现 `internal/api/admin_devices_handlers.go` 并在 `internal/api/server.go` 挂载路由**

创建 `internal/api/admin_devices_handlers.go`：

```go
package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

const (
	adminDevicesDefaultDays  = 7
	adminDevicesMaxDays      = 365
	adminDevicesDefaultLimit = 100
	adminDevicesMaxLimit     = 500
)

func parsePositiveRangeInt(raw string, def, minVal, maxVal int) (int, bool) {
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return 0, false
	}
	return n, true
}

// handleAdminListDevices GET /api/admin/devices?days=7
func (s *Server) handleAdminListDevices(w http.ResponseWriter, r *http.Request) {
	days, ok := parsePositiveRangeInt(r.URL.Query().Get("days"), adminDevicesDefaultDays, 1, adminDevicesMaxDays)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.ListAdminDevices(db.NewUsageWindow(days, time.Now()))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}

// handleAdminDeviceOnline GET /api/admin/devices/{id}/online?days=7&limit=100
func (s *Server) handleAdminDeviceOnline(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	q := r.URL.Query()
	days, ok := parsePositiveRangeInt(q.Get("days"), adminDevicesDefaultDays, 1, adminDevicesMaxDays)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	limit, ok := parsePositiveRangeInt(q.Get("limit"), adminDevicesDefaultLimit, 1, adminDevicesMaxLimit)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.GetAdminDeviceOnline(id, db.NewUsageWindow(days, time.Now()), limit)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}
```

在 `internal/api/server.go` 的 `admin` 路由组内追加：

```go
				admin.Get("/admin/devices", s.handleAdminListDevices)
				admin.Get("/admin/devices/{id}/online", s.handleAdminDeviceOnline)
```

- [ ] **Step 4: 运行 API 测试确认通过**

Run: `go test -v ./internal/api -run "TestAdminDevices"`
Expected: PASS

- [ ] **Step 5: 提交 Task 3**

```bash
git add internal/api/admin_devices_handlers.go internal/api/server.go internal/api/admin_devices_test.go
git commit -m "feat(api): 新增管理后台客户端在线状态与时长统计只读接口"
```

---

### Task 4: 前端类型定义与纯函数工具模块

**Files:**
- Modify: `web/src/types.ts`
- Create: `web/src/lib/devices.ts`
- Create: `web/test/devices.test.ts`

- [ ] **Step 1: 在 `web/src/types.ts` 末尾新增接口类型**

```ts
// GET /api/admin/devices 与 GET /api/admin/devices/{id}/online（管理后台客户端在线监控）
export interface AdminDeviceSummary {
  totalDevices: number;
  onlineDevices: number;
  offlineDevices: number;
  totalMembers: number;
  onlineMembers: number;
  totalOnlineMs: number;
}

export interface AdminDeviceMember {
  user: UserRef;
  totalDevices: number;
  onlineDevices: number;
  online: boolean;
  onlineMs: number;
  todayOnlineMs: number;
  lastSeenAt: number;
}

export interface AdminDeviceRow {
  id: string;
  user: UserRef;
  name: string;
  platform: string;
  version: string;
  agents: string[];
  createdAt: number;
  lastSeenAt: number;
  online: boolean;
  currentSessionStartedAt: number | null;
  currentOnlineMs: number;
  todayOnlineMs: number;
  windowOnlineMs: number;
}

export interface AdminDevicesOverview {
  now: number;
  days: number;
  from: number;
  to: number;
  offlineThresholdMs: number;
  summary: AdminDeviceSummary;
  members: AdminDeviceMember[];
  devices: AdminDeviceRow[];
}

export interface DeviceDailyOnline {
  date: string;
  label: string;
  onlineMs: number;
}

export interface DeviceOnlineSessionRow {
  id: number;
  startedAt: number;
  endedAt: number;
  durationMs: number;
  active: boolean;
}

export interface AdminDeviceOnlineDetail {
  now: number;
  days: number;
  from: number;
  to: number;
  device: AdminDeviceRow;
  daily: DeviceDailyOnline[];
  sessions: DeviceOnlineSessionRow[];
}
```

- [ ] **Step 2: 编写 `web/test/devices.test.ts` 失败测试**

```ts
import { expect, test } from "bun:test";
import {
  filterAdminDevices,
  formatDurationMs,
  groupDevicesByMember,
} from "../src/lib/devices";
import type { AdminDeviceMember, AdminDeviceRow } from "../src/types";

const MIN = 60_000;
const HOUR = 60 * MIN;

function makeDevice(extra: Partial<AdminDeviceRow> = {}): AdminDeviceRow {
  return {
    id: "d1",
    user: { id: "u1", username: "alice", displayName: "Alice" },
    name: "pc-1",
    platform: "windows/amd64",
    version: "1.0",
    agents: ["claude"],
    createdAt: 1000,
    lastSeenAt: 2000,
    online: true,
    currentSessionStartedAt: 1500,
    currentOnlineMs: 500,
    todayOnlineMs: HOUR,
    windowOnlineMs: 2 * HOUR,
    ...extra,
  };
}

test("formatDurationMs 覆盖 0、不足一分钟、分钟与小时组合", () => {
  expect(formatDurationMs(0)).toBe("0 分钟");
  expect(formatDurationMs(-500)).toBe("0 分钟");
  expect(formatDurationMs(20_000)).toBe("< 1 分钟");
  expect(formatDurationMs(MIN)).toBe("1 分钟");
  expect(formatDurationMs(45 * MIN)).toBe("45 分钟");
  expect(formatDurationMs(2 * HOUR)).toBe("2 小时");
  expect(formatDurationMs(2 * HOUR + 15 * MIN)).toBe("2 小时 15 分");
  expect(formatDurationMs(26 * HOUR + 5 * MIN)).toBe("26 小时 5 分");
});

test("filterAdminDevices 支持按在线状态与成员筛选", () => {
  const list = [
    makeDevice({ id: "d1", online: true, user: { id: "u1", username: "alice", displayName: "Alice" } }),
    makeDevice({ id: "d2", online: false, user: { id: "u1", username: "alice", displayName: "Alice" } }),
    makeDevice({ id: "d3", online: true, user: { id: "u2", username: "bob", displayName: "Bob" } }),
  ];
  expect(filterAdminDevices(list, "online", "").map((d) => d.id)).toEqual(["d1", "d3"]);
  expect(filterAdminDevices(list, "offline", "").map((d) => d.id)).toEqual(["d2"]);
  expect(filterAdminDevices(list, "all", "u1").map((d) => d.id)).toEqual(["d1", "d2"]);
  expect(filterAdminDevices(list, "offline", "u2").map((d) => d.id)).toEqual([]);
});

test("groupDevicesByMember 按成员顺序分组并跳过筛选后无设备的成员", () => {
  const members: AdminDeviceMember[] = [
    {
      user: { id: "u1", username: "alice", displayName: "Alice" },
      totalDevices: 2,
      onlineDevices: 1,
      online: true,
      onlineMs: 5 * HOUR,
      todayOnlineMs: 3 * HOUR,
      lastSeenAt: 3000,
    },
    {
      user: { id: "u2", username: "bob", displayName: "Bob" },
      totalDevices: 1,
      onlineDevices: 0,
      online: false,
      onlineMs: HOUR,
      todayOnlineMs: HOUR,
      lastSeenAt: 2000,
    },
  ];
  const devices = [
    makeDevice({ id: "d1", online: true, user: members[0].user }),
  ];
  const groups = groupDevicesByMember(members, devices);
  expect(groups.length).toBe(1);
  expect(groups[0].member.user.id).toBe("u1");
  expect(groups[0].devices.map((d) => d.id)).toEqual(["d1"]);
});
```

- [ ] **Step 3: 运行前端测试确认失败**

Run: `bun test test/devices.test.ts`（在 `web` 目录执行）
Expected: FAIL（`../src/lib/devices` 不存在）

- [ ] **Step 4: 实现 `web/src/lib/devices.ts`**

```ts
import type { AdminDeviceMember, AdminDeviceRow } from "../types";

export type DeviceStatusFilter = "all" | "online" | "offline";

export const DEVICE_WINDOW_OPTIONS = [
  { days: 1, label: "今日" },
  { days: 7, label: "近 7 天" },
  { days: 30, label: "近 30 天" },
] as const;

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "0 分钟";
  const totalMinutes = Math.floor(ms / 60_000);
  if (totalMinutes < 1) return "< 1 分钟";
  const hours = Math.floor(totalMinutes / 60);
  const mins = totalMinutes % 60;
  if (hours === 0) return `${mins} 分钟`;
  if (mins === 0) return `${hours} 小时`;
  return `${hours} 小时 ${mins} 分`;
}

export function memberDisplayName(user: { username: string; displayName?: string }): string {
  const dn = (user.displayName ?? "").trim();
  return dn && dn !== user.username ? `${dn} (@${user.username})` : `@${user.username}`;
}

export function filterAdminDevices(
  devices: AdminDeviceRow[],
  status: DeviceStatusFilter,
  userId: string,
): AdminDeviceRow[] {
  return devices.filter((d) => {
    if (status === "online" && !d.online) return false;
    if (status === "offline" && d.online) return false;
    if (userId && d.user.id !== userId) return false;
    return true;
  });
}

export interface MemberDeviceGroup {
  member: AdminDeviceMember;
  devices: AdminDeviceRow[];
}

export function groupDevicesByMember(
  members: AdminDeviceMember[],
  filteredDevices: AdminDeviceRow[],
): MemberDeviceGroup[] {
  const byUser = new Map<string, AdminDeviceRow[]>();
  for (const d of filteredDevices) {
    const arr = byUser.get(d.user.id);
    if (arr) arr.push(d);
    else byUser.set(d.user.id, [d]);
  }
  const out: MemberDeviceGroup[] = [];
  for (const m of members) {
    const list = byUser.get(m.user.id);
    if (list && list.length > 0) {
      out.push({ member: m, devices: list });
    }
  }
  return out;
}
```

- [ ] **Step 5: 运行前端测试确认通过**

Run: `bun test test/devices.test.ts`（在 `web` 目录执行）
Expected: PASS

- [ ] **Step 6: 提交 Task 4**

```bash
git add web/src/types.ts web/src/lib/devices.ts web/test/devices.test.ts
git commit -m "feat(web): 新增客户端在线监控类型定义与时长筛选分组工具函数"
```

---

### Task 5: 管理后台「客户端」Tab UI 与全链路验证

**Files:**
- Create: `web/src/components/AdminDevicesTab.tsx`
- Modify: `web/src/pages/Admin.tsx:17-69`

- [ ] **Step 1: 实现 `web/src/components/AdminDevicesTab.tsx`**

实现完整的客户端监控 Tab 组件，包含：
- `useQuery` 拉取 `GET /api/admin/devices?days=${days}`，`refetchInterval: 30_000`，`placeholderData: keepPreviousData`。
- 顶部 4 张概览指标卡（在线客户端、在线成员、离线客户端、窗口累计在线）+ 自动刷新提示与手动刷新按钮。
- 筛选栏：时间窗口分段按钮（今日 / 近 7 天 / 近 30 天）、在线状态筛选（全部 / 仅在线 / 仅离线）、成员下拉筛选、视图切换（设备列表 / 按成员分组）。
- 可点击展开的单台客户端行 `DeviceMonitorRow`：
  - 状态指示灯（绿色「在线」/ 灰色「离线」）、设备名、所属成员、平台/版本/Agents 标签。
  - 当前状态：在线显示 `已连续在线 X`（悬停显示上线时刻）；离线显示 `上次在线 XX前`（悬停显示精确时间）。
  - 今日累计时长 & 窗口累计时长。
- 展开详情子组件 `DeviceOnlineDetailPanel`：
  - `useQuery` 按需拉取 `GET /api/admin/devices/${deviceId}/online?days=${days}`。
  - 左侧/上部：**每日在线明细**（按窗口内最高单日时长归一化的水平条形图 + 精确时长）。
  - 右侧/下部：**上下线时段流水**（上线时间、下线时间或绿色 `在线中` 徽标、持续时长）。
- 底部小字口径提示与无数据/无匹配空态提示。

- [ ] **Step 2: 在 `web/src/pages/Admin.tsx` 接入「客户端」Tab**

1. `type Tab = "users" | "devices" | "acl" | "window";`
2. 引入 `AdminDevicesTab`。
3. 容器宽度从 `max-w-4xl` 调整为 `max-w-5xl`。
4. Tab 栏在「用户」后增加「客户端」按钮，并在内容区条件渲染 `<AdminDevicesTab />`。

- [ ] **Step 3: 运行全量验证（Go 单测 + 前端单测 + 前端构建）**

Run:
1. `go test ./internal/db ./internal/api`
2. `cd web; bun test`
3. `cd web; bun run build`
Expected: 全部退出码 0，无编译/类型错误，无测试失败。

- [ ] **Step 4: 提交 Task 5**

```bash
git add web/src/components/AdminDevicesTab.tsx web/src/pages/Admin.tsx
git commit -m "feat(web): 管理后台新增客户端在线状态与时长统计标签页"
```
