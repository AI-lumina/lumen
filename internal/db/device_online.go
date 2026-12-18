package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"lumen/internal/task"
)

// DeviceOfflineThreshold 是客户端在线/离线的统一判定阈值（3 分钟），
// 与前端原 OFFLINE_MS 保持单一口径。心跳间隔不超过此阈值则续期同一时段。
const DeviceOfflineThreshold = 3 * time.Minute

// ---- 管理后台客户端在线监控 wire 类型（设计 2026-12-15 §4）----

type AdminDeviceSummary struct {
	TotalDevices   int   `json:"totalDevices"`
	OnlineDevices  int   `json:"onlineDevices"`
	OfflineDevices int   `json:"offlineDevices"`
	UnboundDevices int   `json:"unboundDevices"`
	TotalMembers   int   `json:"totalMembers"`
	OnlineMembers  int   `json:"onlineMembers"`
	TotalOnlineMs  int64 `json:"totalOnlineMs"`
}

type AdminDeviceMember struct {
	User          task.UserRef `json:"user"`
	TotalDevices  int          `json:"totalDevices"`
	OnlineDevices int          `json:"onlineDevices"`
	Online        bool         `json:"online"`
	OnlineMs      int64        `json:"onlineMs"`
	TodayOnlineMs int64        `json:"todayOnlineMs"`
	LastSeenAt    int64        `json:"lastSeenAt"`
}

type AdminDeviceRow struct {
	ID                      string        `json:"id"`
	User                    *task.UserRef `json:"user"`
	Bound                   bool          `json:"bound"`
	DepartmentID            *string       `json:"departmentId,omitempty"`
	DepartmentPath          string        `json:"departmentPath,omitempty"`
	Name                    string        `json:"name"`
	Platform                string        `json:"platform"`
	Version                 string        `json:"version"`
	Agents                  []string      `json:"agents"`
	CreatedAt               int64         `json:"createdAt"`
	LastSeenAt              int64         `json:"lastSeenAt"`
	Online                  bool          `json:"online"`
	CurrentSessionStartedAt *int64        `json:"currentSessionStartedAt"`
	CurrentOnlineMs         int64         `json:"currentOnlineMs"`
	TodayOnlineMs           int64         `json:"todayOnlineMs"`
	WindowOnlineMs          int64         `json:"windowOnlineMs"`
}

type AdminDevicesOverview struct {
	Now                int64               `json:"now"`
	Days               int                 `json:"days"`
	From               int64               `json:"from"`
	To                 int64               `json:"to"`
	OfflineThresholdMs int64               `json:"offlineThresholdMs"`
	Summary            AdminDeviceSummary  `json:"summary"`
	Members            []AdminDeviceMember `json:"members"`
	Devices            []AdminDeviceRow    `json:"devices"`
}

type DeviceDailyOnline struct {
	Date     string `json:"date"`
	Label    string `json:"label"`
	OnlineMs int64  `json:"onlineMs"`
}

type DeviceOnlineSessionRow struct {
	ID         int64 `json:"id"`
	StartedAt  int64 `json:"startedAt"`
	EndedAt    int64 `json:"endedAt"`
	DurationMs int64 `json:"durationMs"`
	Active     bool  `json:"active"`
}

type AdminDeviceOnlineDetail struct {
	Now      int64                    `json:"now"`
	Days     int                      `json:"days"`
	From     int64                    `json:"from"`
	To       int64                    `json:"to"`
	Device   AdminDeviceRow           `json:"device"`
	Daily    []DeviceDailyOnline      `json:"daily"`
	Sessions []DeviceOnlineSessionRow `json:"sessions"`
}

// ---- 在线时段写入与合并 ----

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

// ---- 内部计算辅助 ----

type onlineSpan struct {
	id       int64
	deviceID string
	start    int64
	lastSeen int64
}

type adminDeviceRaw struct {
	id           string
	user         *task.UserRef
	departmentID *string
	name         string
	platform     string
	version      string
	agents       []string
	lastSeenAt   int64
	createdAt    int64
}

func scanAdminDeviceRaw(sc func(...any) error) (*adminDeviceRaw, error) {
	var r adminDeviceRaw
	var uid, uname, udisplay, deptID sql.NullString
	var agentsJSON string
	err := sc(&r.id, &uid, &uname, &udisplay, &deptID,
		&r.name, &r.platform, &r.version, &agentsJSON, &r.lastSeenAt, &r.createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if uid.Valid && uid.String != "" {
		r.user = &task.UserRef{
			ID:          uid.String,
			Username:    uname.String,
			DisplayName: udisplay.String,
		}
	}
	if deptID.Valid && deptID.String != "" {
		v := deptID.String
		r.departmentID = &v
	}
	r.agents = []string{}
	if err := json.Unmarshal([]byte(agentsJSON), &r.agents); err != nil {
		return nil, err
	}
	return &r, nil
}

func effectiveSessionEnd(start, lastSeen, nowMs, thresholdMs int64) (int64, bool) {
	if nowMs-lastSeen <= thresholdMs {
		end := nowMs
		if lastSeen > end {
			end = lastSeen
		}
		if end < start {
			end = start
		}
		return end, true
	}
	end := lastSeen
	if end < start {
		end = start
	}
	return end, false
}

func clipInterval(start, end, winFrom, winTo int64) (int64, int64, bool) {
	if start < winFrom {
		start = winFrom
	}
	if end > winTo {
		end = winTo
	}
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

// sumIntervalUnion 计算一组半开/闭区间的并集总长度，自动排序并合并重叠区间。
func sumIntervalUnion(intervals [][2]int64) int64 {
	if len(intervals) == 0 {
		return 0
	}
	sorted := make([][2]int64, len(intervals))
	copy(sorted, intervals)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i][0] != sorted[j][0] {
			return sorted[i][0] < sorted[j][0]
		}
		return sorted[i][1] < sorted[j][1]
	})
	var total int64
	curStart, curEnd := sorted[0][0], sorted[0][1]
	for _, iv := range sorted[1:] {
		if iv[0] <= curEnd {
			if iv[1] > curEnd {
				curEnd = iv[1]
			}
			continue
		}
		total += curEnd - curStart
		curStart, curEnd = iv[0], iv[1]
	}
	total += curEnd - curStart
	return total
}

func buildDeviceRow(
	raw adminDeviceRaw,
	spans []onlineSpan,
	win UsageWindow,
	todayWin UsageWindow,
	nowMs, thresholdMs int64,
) (AdminDeviceRow, [][2]int64, [][2]int64) {
	online := nowMs-raw.lastSeenAt <= thresholdMs
	var winIntervals [][2]int64
	var todayIntervals [][2]int64
	var activeStart *int64

	for _, sp := range spans {
		effEnd, active := effectiveSessionEnd(sp.start, sp.lastSeen, nowMs, thresholdMs)
		if online && active {
			if activeStart == nil || sp.start > *activeStart {
				v := sp.start
				activeStart = &v
			}
		}
		if cs, ce, ok := clipInterval(sp.start, effEnd, win.From, win.To); ok {
			winIntervals = append(winIntervals, [2]int64{cs, ce})
		}
		if cs, ce, ok := clipInterval(sp.start, effEnd, todayWin.From, todayWin.To); ok {
			todayIntervals = append(todayIntervals, [2]int64{cs, ce})
		}
	}

	var currentOnlineMs int64
	if online && activeStart != nil && nowMs > *activeStart {
		currentOnlineMs = nowMs - *activeStart
	}

	row := AdminDeviceRow{
		ID:                      raw.id,
		User:                    raw.user,
		Bound:                   raw.user != nil,
		Name:                    raw.name,
		Platform:                raw.platform,
		Version:                 raw.version,
		Agents:                  raw.agents,
		CreatedAt:               raw.createdAt,
		LastSeenAt:              raw.lastSeenAt,
		Online:                  online,
		CurrentSessionStartedAt: activeStart,
		CurrentOnlineMs:         currentOnlineMs,
		TodayOnlineMs:           sumIntervalUnion(todayIntervals),
		WindowOnlineMs:          sumIntervalUnion(winIntervals),
	}
	return row, winIntervals, todayIntervals
}

// ListAdminDevices 返回全团队全部已登记客户端的在线状态、窗口统计及按成员去重汇总。
func (d *DB) ListAdminDevices(win UsageWindow) (*AdminDevicesOverview, error) {
	nowMs := win.To
	thresholdMs := DeviceOfflineThreshold.Milliseconds()
	todayWin := NewUsageWindow(1, time.UnixMilli(nowMs))

	devRows, err := d.Query(`SELECT d.id, u.id, u.username, u.display_name,
		COALESCE(CASE WHEN d.user_id IS NOT NULL THEN u.department_id ELSE d.department_id END, ''),
		d.name, d.platform, d.version, d.agents, d.last_seen_at, d.created_at
		FROM devices d LEFT JOIN users u ON u.id = d.user_id`)
	if err != nil {
		return nil, err
	}
	defer devRows.Close()

	var rawDevices []adminDeviceRaw
	for devRows.Next() {
		r, err := scanAdminDeviceRaw(devRows.Scan)
		if err != nil {
			return nil, err
		}
		rawDevices = append(rawDevices, *r)
	}
	if err := devRows.Err(); err != nil {
		return nil, err
	}

	minFrom := win.From
	if todayWin.From < minFrom {
		minFrom = todayWin.From
	}
	spansByDev := make(map[string][]onlineSpan, len(rawDevices))
	spanRows, err := d.Query(`SELECT id, device_id, started_at, last_seen_at
		FROM device_online_sessions
		WHERE last_seen_at >= ? AND started_at <= ?
		ORDER BY started_at ASC, id ASC`, minFrom-thresholdMs, nowMs)
	if err != nil {
		return nil, err
	}
	defer spanRows.Close()
	for spanRows.Next() {
		var sp onlineSpan
		if err := spanRows.Scan(&sp.id, &sp.deviceID, &sp.start, &sp.lastSeen); err != nil {
			return nil, err
		}
		spansByDev[sp.deviceID] = append(spansByDev[sp.deviceID], sp)
	}
	if err := spanRows.Err(); err != nil {
		return nil, err
	}

	type memberAcc struct {
		user           task.UserRef
		totalDevices   int
		onlineDevices  int
		lastSeenAt     int64
		winIntervals   [][2]int64
		todayIntervals [][2]int64
	}
	memberMap := make(map[string]*memberAcc)

	devices := make([]AdminDeviceRow, 0, len(rawDevices))
	var summary AdminDeviceSummary
	summary.TotalDevices = len(rawDevices)

	deptPaths, err := d.DepartmentPathMap()
	if err != nil {
		return nil, err
	}

	for _, raw := range rawDevices {
		row, winIvs, todayIvs := buildDeviceRow(raw, spansByDev[raw.id], win, todayWin, nowMs, thresholdMs)
		row.DepartmentID = raw.departmentID
		if raw.departmentID != nil {
			row.DepartmentPath = deptPaths[*raw.departmentID]
		}
		devices = append(devices, row)
		if row.Online {
			summary.OnlineDevices++
		} else {
			summary.OfflineDevices++
		}

		if raw.user == nil {
			summary.UnboundDevices++
			summary.TotalOnlineMs += row.WindowOnlineMs
			continue
		}

		acc, ok := memberMap[raw.user.ID]
		if !ok {
			acc = &memberAcc{user: *raw.user}
			memberMap[raw.user.ID] = acc
		}
		acc.totalDevices++
		if row.Online {
			acc.onlineDevices++
		}
		if row.LastSeenAt > acc.lastSeenAt {
			acc.lastSeenAt = row.LastSeenAt
		}
		acc.winIntervals = append(acc.winIntervals, winIvs...)
		acc.todayIntervals = append(acc.todayIntervals, todayIvs...)
	}

	// 设备排序：在线在前，其次最近活跃倒序，再按创建时间倒序。
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Online != devices[j].Online {
			return devices[i].Online
		}
		if devices[i].LastSeenAt != devices[j].LastSeenAt {
			return devices[i].LastSeenAt > devices[j].LastSeenAt
		}
		return devices[i].CreatedAt > devices[j].CreatedAt
	})

	members := make([]AdminDeviceMember, 0, len(memberMap))
	for _, acc := range memberMap {
		onlineMs := sumIntervalUnion(acc.winIntervals)
		todayMs := sumIntervalUnion(acc.todayIntervals)
		mOnline := acc.onlineDevices > 0
		if mOnline {
			summary.OnlineMembers++
		}
		summary.TotalOnlineMs += onlineMs
		members = append(members, AdminDeviceMember{
			User:          acc.user,
			TotalDevices:  acc.totalDevices,
			OnlineDevices: acc.onlineDevices,
			Online:        mOnline,
			OnlineMs:      onlineMs,
			TodayOnlineMs: todayMs,
			LastSeenAt:    acc.lastSeenAt,
		})
	}
	summary.TotalMembers = len(members)

	// 成员排序：在线在前，其次窗口在线时长倒序，再按最近活跃倒序。
	sort.Slice(members, func(i, j int) bool {
		if members[i].Online != members[j].Online {
			return members[i].Online
		}
		if members[i].OnlineMs != members[j].OnlineMs {
			return members[i].OnlineMs > members[j].OnlineMs
		}
		if members[i].LastSeenAt != members[j].LastSeenAt {
			return members[i].LastSeenAt > members[j].LastSeenAt
		}
		return members[i].User.Username < members[j].User.Username
	})

	return &AdminDevicesOverview{
		Now:                nowMs,
		Days:               win.Days,
		From:               win.From,
		To:                 win.To,
		OfflineThresholdMs: thresholdMs,
		Summary:            summary,
		Members:            members,
		Devices:            devices,
	}, nil
}

// GetAdminDeviceOnline 返回单台客户端在窗口内的每日在线时长明细与上下线时段流水。
func (d *DB) GetAdminDeviceOnline(deviceID string, win UsageWindow, limit int) (*AdminDeviceOnlineDetail, error) {
	nowMs := win.To
	thresholdMs := DeviceOfflineThreshold.Milliseconds()
	todayWin := NewUsageWindow(1, time.UnixMilli(nowMs))

	raw, err := scanAdminDeviceRaw(d.QueryRow(`SELECT d.id, u.id, u.username, u.display_name,
		COALESCE(CASE WHEN d.user_id IS NOT NULL THEN u.department_id ELSE d.department_id END, ''),
		d.name, d.platform, d.version, d.agents, d.last_seen_at, d.created_at
		FROM devices d LEFT JOIN users u ON u.id = d.user_id
		WHERE d.id=?`, deviceID).Scan)
	if err != nil {
		return nil, err
	}

	minFrom := win.From
	if todayWin.From < minFrom {
		minFrom = todayWin.From
	}
	spanRows, err := d.Query(`SELECT id, device_id, started_at, last_seen_at
		FROM device_online_sessions
		WHERE device_id=? AND last_seen_at >= ? AND started_at <= ?
		ORDER BY started_at ASC, id ASC`, deviceID, minFrom-thresholdMs, nowMs)
	if err != nil {
		return nil, err
	}
	defer spanRows.Close()

	var spans []onlineSpan
	for spanRows.Next() {
		var sp onlineSpan
		if err := spanRows.Scan(&sp.id, &sp.deviceID, &sp.start, &sp.lastSeen); err != nil {
			return nil, err
		}
		spans = append(spans, sp)
	}
	if err := spanRows.Err(); err != nil {
		return nil, err
	}

	devRow, _, _ := buildDeviceRow(*raw, spans, win, todayWin, nowMs, thresholdMs)
	devRow.DepartmentID = raw.departmentID
	if raw.departmentID != nil {
		if deptPaths, err := d.DepartmentPathMap(); err == nil {
			devRow.DepartmentPath = deptPaths[*raw.departmentID]
		}
	}
	daily := buildDailyOnline(spans, win, nowMs, thresholdMs)

	// 上下线时段流水：筛选与 [win.From, win.To] 有交集的时段，倒序返回最多 limit 条。
	sessions := make([]DeviceOnlineSessionRow, 0, len(spans))
	for i := len(spans) - 1; i >= 0; i-- {
		sp := spans[i]
		effEnd, active := effectiveSessionEnd(sp.start, sp.lastSeen, nowMs, thresholdMs)
		if effEnd < win.From || sp.start > win.To {
			continue
		}
		dur := effEnd - sp.start
		if dur < 0 {
			dur = 0
		}
		sessions = append(sessions, DeviceOnlineSessionRow{
			ID:         sp.id,
			StartedAt:  sp.start,
			EndedAt:    effEnd,
			DurationMs: dur,
			Active:     active,
		})
		if limit > 0 && len(sessions) >= limit {
			break
		}
	}

	return &AdminDeviceOnlineDetail{
		Now:      nowMs,
		Days:     win.Days,
		From:     win.From,
		To:       win.To,
		Device:   devRow,
		Daily:    daily,
		Sessions: sessions,
	}, nil
}

func buildDailyOnline(spans []onlineSpan, win UsageWindow, nowMs, thresholdMs int64) []DeviceDailyOnline {
	startDay := time.UnixMilli(win.From).In(time.Local)
	startMidnight := time.Date(startDay.Year(), startDay.Month(), startDay.Day(), 0, 0, 0, 0, time.Local)

	daily := make([]DeviceDailyOnline, 0, win.Days)
	for i := 0; i < win.Days; i++ {
		dayStart := startMidnight.AddDate(0, 0, i)
		nextDay := dayStart.AddDate(0, 0, 1)
		dayFrom := dayStart.UnixMilli()
		dayTo := nextDay.UnixMilli()
		if dayTo > win.To {
			dayTo = win.To
		}
		var intervals [][2]int64
		for _, sp := range spans {
			effEnd, _ := effectiveSessionEnd(sp.start, sp.lastSeen, nowMs, thresholdMs)
			if cs, ce, ok := clipInterval(sp.start, effEnd, dayFrom, dayTo); ok {
				intervals = append(intervals, [2]int64{cs, ce})
			}
		}
		daily = append(daily, DeviceDailyOnline{
			Date:     dayStart.Format("2006-01-02"),
			Label:    dayStart.Format("01-02"),
			OnlineMs: sumIntervalUnion(intervals),
		})
	}
	return daily
}
