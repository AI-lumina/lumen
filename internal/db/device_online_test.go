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
	if _, err := d.Exec(`DELETE FROM device_online_sessions WHERE device_id=?`, dev.ID); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local).UnixMilli()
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

func TestListAdminDevicesAndUnionByMember(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	_ = createShareUser(t, d, "charlie") // 无设备成员不应出现在 members 中

	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	nowMs := now.UnixMilli()
	today0 := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local).UnixMilli()
	yest := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local).UnixMilli()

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
	d3, err := d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{
		Name: "bob-linux", Platform: "linux/amd64", Version: "1.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}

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

	if len(res.Devices) != 3 || res.Devices[0].ID != d1.ID || !res.Devices[0].Online {
		t.Fatalf("devices order/online wrong: %+v", res.Devices)
	}
	if !res.Devices[0].Bound || res.Devices[0].User == nil || res.Devices[0].User.ID != alice.ID {
		t.Fatalf("d1 bound/user wrong: %+v", res.Devices[0])
	}
	if res.Devices[0].CurrentOnlineMs != 4*h || res.Devices[0].TodayOnlineMs != 4*h || res.Devices[0].WindowOnlineMs != 6*h {
		t.Fatalf("d1 metrics wrong: %+v", res.Devices[0])
	}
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

	if _, err := d.GetAdminDeviceOnline("missing-dev", win, 50); err != ErrNotFound {
		t.Fatalf("missing device err = %v, want ErrNotFound", err)
	}
}

func TestListAdminDevicesIncludesUnboundOnlineDuration(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	nowMs := now.UnixMilli()
	today0 := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local).UnixMilli()
	h := int64(time.Hour / time.Millisecond)
	m := int64(time.Minute / time.Millisecond)

	boundDev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{
		Name: "alice-pc", Platform: "windows/amd64", Version: "1.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	unboundDev, _, err := d.EnrollDevice("key-online-unbound", "tok-online-unbound", "", DeviceUpsert{
		Name: "kiosk-pc", Platform: "linux/amd64", Version: "1.0", Agents: []string{"codex"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.Exec(`DELETE FROM device_online_sessions`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?), (?,?,?)`,
		boundDev.ID, today0+9*h, today0+10*h,
		unboundDev.ID, today0+11*h, nowMs-m); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, today0+10*h, boundDev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, nowMs-m, unboundDev.ID); err != nil {
		t.Fatal(err)
	}

	win := NewUsageWindow(7, now)
	res, err := d.ListAdminDevices(win)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.TotalDevices != 2 || res.Summary.UnboundDevices != 1 || res.Summary.OnlineDevices != 1 || res.Summary.OfflineDevices != 1 {
		t.Fatalf("summary mismatch: %+v", res.Summary)
	}
	if res.Summary.TotalMembers != 1 || res.Summary.OnlineMembers != 0 {
		t.Fatalf("members summary mismatch: %+v", res.Summary)
	}
	// bound: 1h, unbound: 3h (11:00 ~ 14:00)
	if res.Summary.TotalOnlineMs != 4*h {
		t.Fatalf("TotalOnlineMs = %d, want %d", res.Summary.TotalOnlineMs, 4*h)
	}
	if len(res.Devices) != 2 || res.Devices[0].ID != unboundDev.ID || res.Devices[0].User != nil || res.Devices[0].Bound {
		t.Fatalf("unbound row mismatch: %+v", res.Devices)
	}
	if res.Devices[1].ID != boundDev.ID || res.Devices[1].User == nil || !res.Devices[1].Bound {
		t.Fatalf("bound row mismatch: %+v", res.Devices)
	}

	detail, err := d.GetAdminDeviceOnline(unboundDev.ID, win, 50)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Device.User != nil || detail.Device.Bound || detail.Device.WindowOnlineMs != 3*h {
		t.Fatalf("unbound detail mismatch: %+v", detail.Device)
	}
}
