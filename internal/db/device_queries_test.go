package db

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestDeviceScopedReadQueriesIsolation(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	devA, _, err := d.EnrollDevice("key-iso-a", "tok-iso-a", "", DeviceUpsert{
		Name: "WorkPC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	devB, _, err := d.EnrollDevice("key-iso-b", "tok-iso-b", "", DeviceUpsert{
		Name: "OtherPC", Platform: "darwin", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.Exec(`INSERT INTO repos (id, repo, last_activity, created_at) VALUES
		('repo-a', 'org/a', 3000, 1000),
		('repo-b', 'org/b', 5000, 1000),
		('repo-owned', 'org/owned', 4000, 1000)`); err != nil {
		t.Fatal(err)
	}

	if _, err := d.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, device_id, transcript_id, source, sha256, cwd, total_tokens, created_at, updated_at)
		VALUES
		('tr-a1', 'repo-a',     NULL, ?, 'tid-a1', 'claude', 's1', '/proj/a',     100, 1000, 1500),
		('tr-a2', 'repo-a',     NULL, ?, 'tid-a2', 'claude', 's2', '/proj/a',     200, 2000, 2500),
		('tr-a3', 'repo-a',     NULL, ?, 'tid-a3', 'codex',  's3', NULL,           50, 3000, 3000),
		('tr-own','repo-owned', ?,    ?, 'tid-ow', 'claude', 's4', '/proj/owned', 999, 4000, 4000),
		('tr-b1', 'repo-b',     NULL, ?, 'tid-b1', 'claude', 's5', '/proj/b',     500, 5000, 5000)`,
		devA.ID, devA.ID, devA.ID, alice.ID, devA.ID, devB.ID); err != nil {
		t.Fatal(err)
	}

	// 1. 分页列出 devA 的未归属会话
	page1, err := d.ListDeviceTranscripts(devA.ID, nil, nil, "", 2)
	if err != nil {
		t.Fatalf("ListDeviceTranscripts page1: %v", err)
	}
	if len(page1) != 2 || page1[0].ID != "tr-a3" || page1[1].ID != "tr-a2" {
		t.Fatalf("page1 = %+v, want [tr-a3, tr-a2]", page1)
	}
	for _, r := range page1 {
		if r.Username != "" || r.DeviceID != devA.ID || r.DeviceName != "WorkPC" {
			t.Fatalf("unexpected row fields: username=%q deviceID=%q deviceName=%q", r.Username, r.DeviceID, r.DeviceName)
		}
	}

	page2, err := d.ListDeviceTranscripts(devA.ID, nil, nil, TranscriptCursor(&page1[1]), 2)
	if err != nil {
		t.Fatalf("ListDeviceTranscripts page2: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != "tr-a1" {
		t.Fatalf("page2 = %+v, want [tr-a1]", page2)
	}

	// 2. folder & repo 过滤
	folderA := "/proj/a"
	byFolder, err := d.ListDeviceTranscripts(devA.ID, nil, &folderA, "", 10)
	if err != nil || len(byFolder) != 2 {
		t.Fatalf("byFolder = %d (%v), want 2", len(byFolder), err)
	}
	emptyFolder := ""
	byEmpty, err := d.ListDeviceTranscripts(devA.ID, nil, &emptyFolder, "", 10)
	if err != nil || len(byEmpty) != 1 || byEmpty[0].ID != "tr-a3" {
		t.Fatalf("byEmpty = %+v (%v), want [tr-a3]", byEmpty, err)
	}
	repoOwned := "repo-owned"
	byOwnedRepo, err := d.ListDeviceTranscripts(devA.ID, &repoOwned, nil, "", 10)
	if err != nil || len(byOwnedRepo) != 0 {
		t.Fatalf("byOwnedRepo = %+v (%v), want empty", byOwnedRepo, err)
	}

	// 3. GetTranscriptForDevice 严格隔离
	got, err := d.GetTranscriptForDevice(devA.ID, "tr-a1")
	if err != nil {
		t.Fatalf("GetTranscriptForDevice tr-a1: %v", err)
	}
	if got.ID != "tr-a1" || got.Username != "" || got.DeviceID != devA.ID || got.DeviceName != "WorkPC" {
		t.Fatalf("got = %+v", got)
	}
	if _, err := d.GetTranscriptForDevice(devA.ID, "tr-own"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owned transcript should be ErrNotFound, got %v", err)
	}
	if _, err := d.GetTranscriptForDevice(devA.ID, "tr-b1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other device transcript should be ErrNotFound, got %v", err)
	}

	// 4. ListDeviceFolders（Mine 恒为 0）
	folders, err := d.ListDeviceFolders(devA.ID)
	if err != nil {
		t.Fatalf("ListDeviceFolders: %v", err)
	}
	if len(folders) != 2 {
		t.Fatalf("folders len = %d, want 2: %+v", len(folders), folders)
	}
	if folders[0].Path != "" || folders[0].Sessions != 1 || folders[0].Mine != 0 || folders[0].Tokens != 50 {
		t.Fatalf("folders[0] = %+v, want empty folder 1 session 50 tokens", folders[0])
	}
	if folders[1].Path != "/proj/a" || folders[1].Sessions != 2 || folders[1].Mine != 0 || folders[1].Tokens != 300 {
		t.Fatalf("folders[1] = %+v, want /proj/a 2 sessions 300 tokens", folders[1])
	}

	// 5. ListDeviceRepos
	repos, err := d.ListDeviceRepos(devA.ID)
	if err != nil {
		t.Fatalf("ListDeviceRepos: %v", err)
	}
	if len(repos) != 1 || repos[0].ID != "repo-a" {
		t.Fatalf("repos = %+v, want [repo-a]", repos)
	}
}

func TestAdminAndMemberVisibilityOfUnboundTranscripts(t *testing.T) {
	d := openShareTestDB(t)
	admin := createShareUser(t, d, "admin")
	if _, err := d.Exec(`UPDATE users SET role='admin' WHERE id=?`, admin.ID); err != nil {
		t.Fatal(err)
	}
	alice := createShareUser(t, d, "alice")

	dev, _, err := d.EnrollDevice("key-vis", "tok-vis", "", DeviceUpsert{
		Name: "WorkPC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES
		('tr-unbound', NULL, ?, 'tid-u', 'claude', 'su', 2000, 2000),
		('tr-alice',   ?,    ?, 'tid-a', 'claude', 'sa', 1000, 1000)`,
		dev.ID, alice.ID, dev.ID); err != nil {
		t.Fatal(err)
	}

	// 管理员可见未绑定会话与已绑定会话
	adminList, err := d.ListVisibleTranscripts(admin.ID, nil, nil, nil, false, "", 20)
	if err != nil {
		t.Fatalf("admin ListVisibleTranscripts: %v", err)
	}
	if len(adminList) != 2 {
		t.Fatalf("admin visible len = %d, want 2: %+v", len(adminList), adminList)
	}
	if adminList[0].ID != "tr-unbound" || adminList[0].Username != "" || adminList[0].DeviceName != "WorkPC" || adminList[0].DeviceID != dev.ID {
		t.Fatalf("admin unbound row = %+v", adminList[0])
	}
	if adminList[1].ID != "tr-alice" || adminList[1].Username != "alice" || adminList[1].DeviceName != "WorkPC" {
		t.Fatalf("admin bound row = %+v", adminList[1])
	}

	gotAdmin, err := d.GetTranscriptForUser(admin.ID, "tr-unbound")
	if err != nil {
		t.Fatalf("admin GetTranscriptForUser: %v", err)
	}
	if gotAdmin.Username != "" || gotAdmin.DeviceName != "WorkPC" {
		t.Fatalf("gotAdmin = %+v", gotAdmin)
	}

	// 普通成员不可见未绑定会话
	aliceList, err := d.ListVisibleTranscripts(alice.ID, nil, nil, nil, false, "", 20)
	if err != nil {
		t.Fatalf("alice ListVisibleTranscripts: %v", err)
	}
	if len(aliceList) != 1 || aliceList[0].ID != "tr-alice" {
		t.Fatalf("alice visible = %+v, want only [tr-alice]", aliceList)
	}
	if _, err := d.GetTranscriptForUser(alice.ID, "tr-unbound"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("alice GetTranscriptForUser unbound err = %v, want ErrNotFound", err)
	}
}

func TestAdminDevicesWithUnboundDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	now := time.Date(2026, 12, 17, 15, 0, 0, 0, time.Local)
	nowMs := now.UnixMilli()
	today0 := time.Date(2026, 12, 17, 0, 0, 0, 0, time.Local).UnixMilli()
	h := int64(time.Hour / time.Millisecond)
	m := int64(time.Minute / time.Millisecond)

	boundDev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{
		Name: "AliceMac", Platform: "darwin", Version: "1.0.0", Agents: []string{"claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	unboundDev, _, err := d.EnrollDevice("key-admin-unbound", "tok-admin-unbound", "", DeviceUpsert{
		Name: "WorkPC", Platform: "windows", Version: "1.0.0", Agents: []string{"codex"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.Exec(`DELETE FROM device_online_sessions`); err != nil {
		t.Fatal(err)
	}
	// boundDev: 10:00 ~ 11:00 (1h, 离线)
	if _, err := d.Exec(`INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?)`,
		boundDev.ID, today0+10*h, today0+11*h); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, today0+11*h, boundDev.ID); err != nil {
		t.Fatal(err)
	}
	// unboundDev: 13:00 ~ 14:59 (last_seen=now-1m, 在线, 有效结束=15:00 -> 2h)
	if _, err := d.Exec(`INSERT INTO device_online_sessions(device_id, started_at, last_seen_at) VALUES (?,?,?)`,
		unboundDev.ID, today0+13*h, nowMs-m); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, nowMs-m, unboundDev.ID); err != nil {
		t.Fatal(err)
	}

	win := NewUsageWindow(7, now)
	ov, err := d.ListAdminDevices(win)
	if err != nil {
		t.Fatalf("ListAdminDevices: %v", err)
	}
	if ov.Summary.TotalDevices != 2 || ov.Summary.OnlineDevices != 1 || ov.Summary.OfflineDevices != 1 || ov.Summary.UnboundDevices != 1 {
		t.Fatalf("summary = %+v", ov.Summary)
	}
	if ov.Summary.TotalMembers != 1 || ov.Summary.OnlineMembers != 0 {
		t.Fatalf("member summary = %+v", ov.Summary)
	}
	if ov.Summary.TotalOnlineMs != 3*h {
		t.Fatalf("TotalOnlineMs = %d, want %d (1h bound + 2h unbound)", ov.Summary.TotalOnlineMs, 3*h)
	}
	if len(ov.Members) != 1 || ov.Members[0].User.ID != alice.ID {
		t.Fatalf("members = %+v, want only alice", ov.Members)
	}
	// 在线设备排在最前：应为 unboundDev
	if len(ov.Devices) != 2 || ov.Devices[0].ID != unboundDev.ID {
		t.Fatalf("devices = %+v", ov.Devices)
	}
	if ov.Devices[0].User != nil || ov.Devices[0].Bound {
		t.Fatalf("unbound device row should have User==nil and Bound==false: %+v", ov.Devices[0])
	}
	if ov.Devices[1].User == nil || ov.Devices[1].User.ID != alice.ID || !ov.Devices[1].Bound {
		t.Fatalf("bound device row should have User==alice and Bound==true: %+v", ov.Devices[1])
	}

	// 单台未绑定设备在线明细
	detail, err := d.GetAdminDeviceOnline(unboundDev.ID, win, 50)
	if err != nil {
		t.Fatalf("GetAdminDeviceOnline unbound: %v", err)
	}
	if detail.Device.User != nil || detail.Device.Bound || !detail.Device.Online || detail.Device.WindowOnlineMs != 2*h {
		t.Fatalf("detail.Device = %+v", detail.Device)
	}
	if len(detail.Sessions) != 1 || !detail.Sessions[0].Active || detail.Sessions[0].DurationMs != 2*h {
		t.Fatalf("detail.Sessions = %+v", detail.Sessions)
	}
}

func TestUsageStatsDeviceScopeAndAdminTeamWithUnbound(t *testing.T) {
	d := openShareTestDB(t)
	admin := createShareUser(t, d, "admin")
	if _, err := d.Exec(`UPDATE users SET role='admin' WHERE id=?`, admin.ID); err != nil {
		t.Fatal(err)
	}
	alice := createShareUser(t, d, "alice")

	workPC, _, err := d.EnrollDevice("key-usage-1", "tok-usage-1", "", DeviceUpsert{
		Name: "WorkPC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherPC, _, err := d.EnrollDevice("key-usage-2", "tok-usage-2", "", DeviceUpsert{
		Name: "OtherPC", Platform: "linux", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 17, 16, 0, 0, 0, time.Local)
	win := NewUsageWindow(7, now)
	day1 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local).UnixMilli()
	day2 := time.Date(2026, 12, 17, 11, 0, 0, 0, time.Local).UnixMilli()

	// WorkPC 未绑定会话（活跃 2 天，工时 30s + 60s，压缩 2 次，删行 60 / 加行 80）
	// WorkPC 已归属 alice 会话（设备态不可见，team 可见）
	// OtherPC 未绑定会话（设备态不可见，team 可见）
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256,
		 message_count, tool_count, user_msg_count, compaction_count, lines_added, lines_removed,
		 created_at, updated_at, active_days, agent_time)
		VALUES
		('tr-w-un', NULL, ?, 'tid-wu', 'claude', 'swu',
		 30, 8, 4, 2, 80, 60,
		 ?, ?, '["2026-12-16","2026-12-17"]', '{"2026-12-16":30000,"2026-12-17":60000}'),
		('tr-w-al', ?,    ?, 'tid-wa', 'claude', 'swa',
		 15, 2, 2, 1, 120, 20,
		 ?, ?, '["2026-12-17"]', '{"2026-12-17":20000}'),
		('tr-o-un', NULL, ?, 'tid-ou', 'codex',  'sou',
		 10, 1, 1, 0, 10, 5,
		 ?, ?, '["2026-12-17"]', '{"2026-12-17":15000}')`,
		workPC.ID, day1, day2,
		alice.ID, workPC.ID, day2, day2,
		otherPC.ID, day2, day2); err != nil {
		t.Fatal(err)
	}

	// 1. 设备态统计（WorkPC）
	devScope := ResolveDeviceUsageScope(workPC.ID)
	ov, err := d.UsageOverview(devScope, win)
	if err != nil {
		t.Fatalf("device UsageOverview: %v", err)
	}
	if ov.Scope != "me" || ov.Team != nil || ov.Me == nil {
		t.Fatalf("device overview shape wrong: scope=%q team=%v me=%v", ov.Scope, ov.Team, ov.Me)
	}
	if ov.Me.ActiveDays != 2 || ov.Me.Sessions != 1 || ov.Me.Prompts != 4 || ov.Me.CompactedSessions != 1 {
		t.Fatalf("device Me summary = %+v, want activeDays=2 sessions=1 prompts=4 compacted=1", ov.Me)
	}
	if ov.Me.ToolsPerPrompt == nil || *ov.Me.ToolsPerPrompt != 2.0 {
		t.Fatalf("device ToolsPerPrompt = %v, want 2.0", ov.Me.ToolsPerPrompt)
	}
	if ov.Tasks.Done != 0 || ov.Tasks.WithDue != 0 || ov.Tasks.OnTime != 0 || ov.Tasks.LinkedDone != 0 ||
		ov.Tasks.SessionsPerDoneTask != nil || ov.Tasks.CycleMedianDays != nil {
		t.Fatalf("device Tasks should be all zero: %+v", ov.Tasks)
	}
	var totalWorkMs, totalStarted int64
	for _, b := range ov.Trend.Buckets {
		totalWorkMs += b.WorkMs
		totalStarted += b.Sessions
	}
	if totalWorkMs != 90000 || totalStarted != 1 {
		t.Fatalf("device trend workMs=%d started=%d, want 90000 and 1", totalWorkMs, totalStarted)
	}
	if len(ov.TopCompactions) != 1 || ov.TopCompactions[0].ID != "tr-w-un" ||
		ov.TopCompactions[0].Username != "" || ov.TopCompactions[0].DeviceName != "WorkPC" {
		t.Fatalf("device TopCompactions = %+v", ov.TopCompactions)
	}
	if len(ov.TopDeletions) != 1 || ov.TopDeletions[0].ID != "tr-w-un" || ov.TopDeletions[0].DeviceName != "WorkPC" {
		t.Fatalf("device TopDeletions = %+v", ov.TopDeletions)
	}

	// 设备态 UsageSessions & UsageTasks
	sessPage, err := d.UsageSessions(devScope, win, alice.ID, "started", 20, 0)
	if err != nil {
		t.Fatalf("device UsageSessions: %v", err)
	}
	if sessPage.Total != 1 || sessPage.Hidden != 0 || len(sessPage.Sessions) != 1 ||
		sessPage.Sessions[0].ID != "tr-w-un" || sessPage.Sessions[0].Username != "" || sessPage.Sessions[0].DeviceName != "WorkPC" {
		t.Fatalf("device UsageSessions = %+v", sessPage)
	}
	taskPage, err := d.UsageTasks(devScope, win, alice.ID, "done", 7, 20, 0)
	if err != nil {
		t.Fatalf("device UsageTasks: %v", err)
	}
	if taskPage.Total != 0 || len(taskPage.Tasks) != 0 {
		t.Fatalf("device UsageTasks = %+v, want empty", taskPage)
	}

	// 2. 管理员 team 范围包含未绑定会话，成员表仅含真实注册用户
	teamScope, err := d.ResolveUsageScope(admin.ID, "team", "")
	if err != nil {
		t.Fatalf("ResolveUsageScope team: %v", err)
	}
	teamOv, err := d.UsageOverview(teamScope, win)
	if err != nil {
		t.Fatalf("team UsageOverview: %v", err)
	}
	if teamOv.Team == nil || teamOv.Team.Total != 2 || len(teamOv.Team.Rows) != 2 {
		t.Fatalf("team rows should only list real users (admin, alice): %+v", teamOv.Team)
	}
	for _, r := range teamOv.Team.Rows {
		if r.User.ID == "" {
			t.Fatalf("team rows should not contain empty user: %+v", r)
		}
	}
	var teamWorkMs, teamStarted int64
	for _, b := range teamOv.Trend.Buckets {
		teamWorkMs += b.WorkMs
		teamStarted += b.Sessions
	}
	// 90000 (tr-w-un) + 20000 (tr-w-al) + 15000 (tr-o-un) = 125000, 3 sessions
	if teamWorkMs != 125000 || teamStarted != 3 {
		t.Fatalf("team trend workMs=%d started=%d, want 125000 and 3", teamWorkMs, teamStarted)
	}
	if len(teamOv.TopCompactions) != 2 || teamOv.TopCompactions[0].ID != "tr-w-un" ||
		teamOv.TopCompactions[0].Username != "" || teamOv.TopCompactions[0].DeviceName != "WorkPC" {
		t.Fatalf("team TopCompactions = %+v", teamOv.TopCompactions)
	}

	teamSess, err := d.UsageSessions(teamScope, win, "", "started", 20, 0)
	if err != nil {
		t.Fatalf("team UsageSessions: %v", err)
	}
	if teamSess.Total != 3 || teamSess.Hidden != 0 || len(teamSess.Sessions) != 3 {
		t.Fatalf("team UsageSessions = %+v, want 3 visible", teamSess)
	}
	foundUnbound := false
	for _, s := range teamSess.Sessions {
		if s.ID == "tr-w-un" {
			foundUnbound = true
			if s.Username != "" || s.DeviceName != "WorkPC" {
				t.Fatalf("team unbound session = %+v", s)
			}
		}
	}
	if !foundUnbound {
		t.Fatalf("team UsageSessions missing tr-w-un: %+v", teamSess.Sessions)
	}
}

func TestHardeningUnboundDeviceJobsAndLegacyTranscriptMigration(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	unboundDev, _, err := d.EnrollDevice("key-hard", "tok-hard", "", DeviceUpsert{
		Name: "UnboundPC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. CreatePrepareJob / CreateInstallJob / CreateUninstallJob 传入未绑定设备不得报 SQL NULL scan 错
	if _, _, err := d.CreatePrepareJob(alice.ID, unboundDev.ID, "", "skill", "/a"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("CreatePrepareJob unbound err = %v, want ErrNotAllowed", err)
	}
	if _, _, err := d.CreateInstallJob(alice.ID, unboundDev.ID, "sh-x", "skill"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateInstallJob unbound err = %v, want ErrNotFound", err)
	}
	if _, err := d.CreateUninstallJob(alice.ID, unboundDev.ID, "sh-x", "skill"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateUninstallJob unbound err = %v, want ErrNotFound", err)
	}

	// 2. BindDevice 合并老 session_hash 设备时，挂在老设备上的已归属会话也应迁移 device_id
	legacyHash := createSession(t, d, alice.ID)
	oldDev, err := d.UpsertDevice(alice.ID, legacyHash, DeviceUpsert{
		Name: "LegacyMac", Platform: "darwin", Version: "0.9.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-leg', ?, ?, 'tid-leg', 'claude', 'sleg', 1000, 1000)`,
		alice.ID, oldDev.ID); err != nil {
		t.Fatal(err)
	}
	newDev, _, err := d.EnrollDevice("key-hard-new", "tok-hard-new", "", DeviceUpsert{
		Name: "NewMac", Platform: "darwin", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.BindDevice(alice.ID, "tok-hard-new", legacyHash); err != nil {
		t.Fatalf("BindDevice legacy merge: %v", err)
	}
	var gotDevID sql.NullString
	if err := d.QueryRow(`SELECT device_id FROM transcripts WHERE id='tr-leg'`).Scan(&gotDevID); err != nil {
		t.Fatal(err)
	}
	if !gotDevID.Valid || gotDevID.String != newDev.ID {
		t.Fatalf("legacy transcript device_id = %+v, want %q", gotDevID, newDev.ID)
	}
}
