package db

import (
	"database/sql"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"
)

func TestEnrollDevice(t *testing.T) {
	d := openShareTestDB(t)

	// 1. 首次注册创建未绑定设备
	dev, created, err := d.EnrollDevice("dev-key-001", "tok-hash-001", "", DeviceUpsert{
		Name:           "Workstation",
		Platform:       "windows",
		Version:        "1.0.0",
		Agents:         []string{"claude", "codex"},
		CatalogEnabled: true,
	})
	if err != nil {
		t.Fatalf("EnrollDevice create failed: %v", err)
	}
	if !created {
		t.Fatalf("expected created=true on first enroll")
	}
	if dev.UserID != "" {
		t.Fatalf("expected empty UserID for unbound device, got %q", dev.UserID)
	}
	if dev.Name != "Workstation" || dev.Platform != "windows" || dev.Version != "1.0.0" {
		t.Fatalf("unexpected device fields: %+v", dev)
	}
	if !reflect.DeepEqual(dev.Agents, []string{"claude", "codex"}) {
		t.Fatalf("unexpected agents: %+v", dev.Agents)
	}
	if !dev.CatalogEnabled || dev.AutoSyncOwn {
		t.Fatalf("unexpected flags: catalogEnabled=%v autoSyncOwn=%v", dev.CatalogEnabled, dev.AutoSyncOwn)
	}

	// 验证 scanDevice 通过 GetDevice 可正常读取 user_id IS NULL 的设备
	got, err := d.GetDevice(dev.ID)
	if err != nil {
		t.Fatalf("GetDevice for unbound device failed: %v", err)
	}
	if got.ID != dev.ID || got.UserID != "" {
		t.Fatalf("GetDevice mismatch: %+v", got)
	}

	// 验证记录了在线时段
	var onlineCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id=?`, dev.ID).Scan(&onlineCount); err != nil {
		t.Fatalf("query online sessions: %v", err)
	}
	if onlineCount != 1 {
		t.Fatalf("expected 1 online session after enroll, got %d", onlineCount)
	}

	// 2. 缺少 existingTokenHash 返回 ErrDeviceAlreadyEnrolled
	if _, _, err := d.EnrollDevice("dev-key-001", "tok-hash-new", "", DeviceUpsert{
		Name:     "Hijack",
		Platform: "linux",
		Version:  "9.9.9",
	}); !errors.Is(err, ErrDeviceAlreadyEnrolled) {
		t.Fatalf("expected ErrDeviceAlreadyEnrolled with empty existing token, got %v", err)
	}

	// 3. 错误 existingTokenHash 返回 ErrDeviceAlreadyEnrolled
	if _, _, err := d.EnrollDevice("dev-key-001", "tok-hash-new", "wrong-tok-hash", DeviceUpsert{
		Name:     "Hijack",
		Platform: "linux",
		Version:  "9.9.9",
	}); !errors.Is(err, ErrDeviceAlreadyEnrolled) {
		t.Fatalf("expected ErrDeviceAlreadyEnrolled with wrong existing token, got %v", err)
	}

	// 4. 匹配 existingTokenHash 刷新元数据但不覆盖 name / user_id / auto_sync_own / device_token_hash
	alice := createShareUser(t, d, "alice")
	if _, err := d.Exec(`UPDATE devices SET user_id=?, auto_sync_own=1 WHERE id=?`, alice.ID, dev.ID); err != nil {
		t.Fatalf("prepare bound device: %v", err)
	}
	updated, created, err := d.EnrollDevice("dev-key-001", "tok-hash-ignored", "tok-hash-001", DeviceUpsert{
		Name:           "ShouldNotOverwrite",
		Platform:       "darwin",
		Version:        "2.0.0",
		Agents:         []string{"cursor"},
		CatalogEnabled: false,
	})
	if err != nil {
		t.Fatalf("EnrollDevice refresh failed: %v", err)
	}
	if created {
		t.Fatalf("expected created=false on existing device refresh")
	}
	if updated.ID != dev.ID {
		t.Fatalf("device ID changed: got %q want %q", updated.ID, dev.ID)
	}
	if updated.Name != "Workstation" {
		t.Fatalf("name should not be overwritten, got %q", updated.Name)
	}
	if updated.UserID != alice.ID || !updated.AutoSyncOwn {
		t.Fatalf("user_id/auto_sync_own should not change: user=%q autoSync=%v", updated.UserID, updated.AutoSyncOwn)
	}
	if updated.Platform != "darwin" || updated.Version != "2.0.0" || updated.CatalogEnabled {
		t.Fatalf("metadata not updated: %+v", updated)
	}
	if !reflect.DeepEqual(updated.Agents, []string{"cursor"}) {
		t.Fatalf("agents not updated: %+v", updated.Agents)
	}
	// 原 token hash 不应被 newTokenHash 覆盖
	if _, err := d.DeviceByTokenHash("tok-hash-001"); err != nil {
		t.Fatalf("original token hash should still work: %v", err)
	}
	if _, err := d.DeviceByTokenHash("tok-hash-ignored"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("new token hash should not be stored on refresh: %v", err)
	}
}

func TestDeviceByTokenHashAndUpdateMetadata(t *testing.T) {
	d := openShareTestDB(t)

	if _, err := d.DeviceByTokenHash("nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing token hash, got %v", err)
	}

	dev, _, err := d.EnrollDevice("dev-key-meta", "tok-hash-meta", "", DeviceUpsert{
		Name:           "InitialName",
		Platform:       "windows",
		Version:        "1.0.0",
		Agents:         []string{"claude"},
		CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	byTok, err := d.DeviceByTokenHash("tok-hash-meta")
	if err != nil {
		t.Fatalf("DeviceByTokenHash failed: %v", err)
	}
	if byTok.ID != dev.ID || byTok.UserID != "" {
		t.Fatalf("unexpected DeviceByTokenHash result: %+v", byTok)
	}

	alice := createShareUser(t, d, "alice")
	if _, err := d.Exec(`UPDATE devices SET user_id=?, auto_sync_own=1 WHERE id=?`, alice.ID, dev.ID); err != nil {
		t.Fatal(err)
	}

	updated, err := d.UpdateDeviceMetadataByID(dev.ID, DeviceUpsert{
		Name:           "IgnoredName",
		Platform:       "linux",
		Version:        "1.2.3",
		Agents:         []string{"codex", "gemini"},
		CatalogEnabled: false,
	})
	if err != nil {
		t.Fatalf("UpdateDeviceMetadataByID failed: %v", err)
	}
	if updated.Name != "InitialName" || updated.UserID != alice.ID || !updated.AutoSyncOwn {
		t.Fatalf("protected fields modified: %+v", updated)
	}
	if updated.Platform != "linux" || updated.Version != "1.2.3" || updated.CatalogEnabled {
		t.Fatalf("metadata not updated: %+v", updated)
	}
	if !reflect.DeepEqual(updated.Agents, []string{"codex", "gemini"}) {
		t.Fatalf("agents not updated: %+v", updated.Agents)
	}

	if _, err := d.UpdateDeviceMetadataByID("missing-dev-id", DeviceUpsert{
		Platform: "linux",
		Version:  "1.0.0",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing deviceID, got %v", err)
	}
}

func TestBindDeviceClaimAndDailyActivity(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	// 不存在的 token 返回 ErrNotFound
	if _, err := d.BindDevice(alice.ID, "missing-tok-hash", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing device token, got %v", err)
	}

	dev, _, err := d.EnrollDevice("dev-key-claim", "tok-hash-claim", "", DeviceUpsert{
		Name:     "DevClaim",
		Platform: "darwin",
		Version:  "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 插入两条未归属会话（含 active_days 和 agent_time）
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at, active_days, agent_time)
		VALUES
			('tr-u1', NULL, ?, 'tid-1', 'claude', 'sha-1', 1000, 1000, '["2026-12-17"]', '{"2026-12-17":30000}'),
			('tr-u2', NULL, ?, 'tid-2', 'codex',  'sha-2', 2000, 2000, '["2026-12-16"]', '{"2026-12-16":45000}')
	`, dev.ID, dev.ID); err != nil {
		t.Fatalf("insert unbound transcripts: %v", err)
	}

	// 绑定前确认 daily activity 的 user_id 为空
	var uidBefore, devBefore string
	if err := d.QueryRow(`SELECT user_id, device_id FROM transcript_daily_activity WHERE transcript_id='tr-u1' AND day='2026-12-17'`).
		Scan(&uidBefore, &devBefore); err != nil {
		t.Fatalf("query daily activity before bind: %v", err)
	}
	if uidBefore != "" || devBefore != dev.ID {
		t.Fatalf("before bind daily activity mismatch: uid=%q dev=%q", uidBefore, devBefore)
	}

	res, err := d.BindDevice(alice.ID, "tok-hash-claim", "")
	if err != nil {
		t.Fatalf("BindDevice failed: %v", err)
	}
	if res.Device == nil || res.Device.ID != dev.ID || res.Device.UserID != alice.ID {
		t.Fatalf("unexpected bound device: %+v", res.Device)
	}
	if res.ClaimedTranscripts != 2 || res.MergedTranscripts != 0 {
		t.Fatalf("unexpected counts: claimed=%d merged=%d", res.ClaimedTranscripts, res.MergedTranscripts)
	}
	if len(res.BodyReplacements) != 0 || len(res.RemovedIDs) != 0 {
		t.Fatalf("unexpected replacements/removed: %+v %+v", res.BodyReplacements, res.RemovedIDs)
	}

	// 确认两条会话均归属 alice，且 transcript_daily_activity 已同步
	for _, tc := range []struct {
		id     string
		day    string
		workMs int
	}{
		{"tr-u1", "2026-12-17", 30000},
		{"tr-u2", "2026-12-16", 45000},
	} {
		var owner string
		if err := d.QueryRow(`SELECT user_id FROM transcripts WHERE id=?`, tc.id).Scan(&owner); err != nil {
			t.Fatalf("query transcript %s: %v", tc.id, err)
		}
		if owner != alice.ID {
			t.Fatalf("transcript %s owner = %q, want %q", tc.id, owner, alice.ID)
		}
		var daUser, daDev string
		var isActive, workMs int
		if err := d.QueryRow(`SELECT user_id, device_id, is_active, work_ms FROM transcript_daily_activity WHERE transcript_id=? AND day=?`, tc.id, tc.day).
			Scan(&daUser, &daDev, &isActive, &workMs); err != nil {
			t.Fatalf("query daily activity after bind for %s: %v", tc.id, err)
		}
		if daUser != alice.ID || daDev != dev.ID || isActive != 1 || workMs != tc.workMs {
			t.Fatalf("daily activity mismatch for %s: user=%q dev=%q active=%d workMs=%d", tc.id, daUser, daDev, isActive, workMs)
		}
	}
}

func TestBindDeviceConflictMerge(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")

	dev, _, err := d.EnrollDevice("dev-key-merge", "tok-hash-merge", "", DeviceUpsert{
		Name:     "DevMerge",
		Platform: "windows",
		Version:  "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO repos (id, repo, created_at) VALUES ('repo-old', 'org/old', ?), ('repo-new', 'org/new', ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES
		('blob-shared', 'image/png', 10, ?),
		('blob-u1-only', 'image/png', 20, ?),
		('blob-u2-only', 'image/png', 30, ?)`, now, now, now); err != nil {
		t.Fatal(err)
	}

	// 用户已有两条会话：existing-newer 将被较新的未归属会话覆盖；existing-older 比未归属会话更新将被保留
	if _, err := d.Exec(`
		INSERT INTO transcripts (
			id, repo_id, user_id, device_id, transcript_id, source, sha256, model, cwd,
			blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, total_tokens,
			created_at, updated_at, compaction_count, active_days, agent_time
		) VALUES
		('ex-1', 'repo-old', ?, NULL, 'tid-newer', 'claude', 'sha-old', 'claude-3', '/old',
		 100, 0.5, 4, 1, 2, 1, 5, 2, 50, 10, 40, 0, 100,
		 900, 1000, 0, '["2026-12-15"]', '{"2026-12-15":1000}'),
		('ex-2', 'repo-old', ?, NULL, 'tid-older', 'claude', 'sha-keep', 'claude-4', '/keep',
		 500, 2.5, 20, 8, 6, 4, 50, 10, 200, 50, 250, 0, 500,
		 800, 3000, 2, '["2026-12-16"]', '{"2026-12-16":5000}')
	`, alice.ID, alice.ID); err != nil {
		t.Fatalf("insert existing transcripts: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES ('ex-1', 'blob-shared')`); err != nil {
		t.Fatal(err)
	}

	// 未绑定设备上有两条同 transcript_id 的未归属会话
	if _, err := d.Exec(`
		INSERT INTO transcripts (
			id, repo_id, user_id, device_id, transcript_id, source, sha256, model, cwd,
			blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, total_tokens,
			created_at, updated_at, compaction_count, active_days, agent_time
		) VALUES
		('un-1', 'repo-new', NULL, ?, 'tid-newer', 'claude', 'sha-new', 'claude-4.5', '/new',
		 250, 1.75, 12, 5, 4, 3, 40, 12, 120, 30, 80, 20, 250,
		 850, 2000, 1, '["2026-12-17"]', '{"2026-12-17":2500}'),
		('un-2', 'repo-new', NULL, ?, 'tid-older', 'claude', 'sha-stale', 'claude-2', '/stale',
		 50, 0.1, 2, 0, 1, 0, 0, 0, 20, 0, 30, 0, 50,
		 700, 2500, 0, '["2026-12-14"]', '{"2026-12-14":500}')
	`, dev.ID, dev.ID); err != nil {
		t.Fatalf("insert unbound conflicting transcripts: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO commits (id, transcript_id, repo_path, sha, title, branch, committed_at, created_at) VALUES
		('c-1', 'un-1', '/new', 'abc111', 'feat 1', 'main', 1500, 1500),
		('c-2', 'un-2', '/stale', 'abc222', 'feat 2', 'main', 1600, 1600)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES
		('un-1', 'blob-shared'),
		('un-1', 'blob-u1-only'),
		('un-2', 'blob-u2-only')`); err != nil {
		t.Fatal(err)
	}

	res, err := d.BindDevice(alice.ID, "tok-hash-merge", "")
	if err != nil {
		t.Fatalf("BindDevice merge failed: %v", err)
	}
	if res.ClaimedTranscripts != 0 || res.MergedTranscripts != 2 {
		t.Fatalf("unexpected counts: claimed=%d merged=%d", res.ClaimedTranscripts, res.MergedTranscripts)
	}
	wantRep := []TranscriptBodyReplace{{FromID: "un-1", ToID: "ex-1"}}
	if !reflect.DeepEqual(res.BodyReplacements, wantRep) {
		t.Fatalf("BodyReplacements = %+v, want %+v", res.BodyReplacements, wantRep)
	}
	removed := append([]string(nil), res.RemovedIDs...)
	sort.Strings(removed)
	if !reflect.DeepEqual(removed, []string{"un-1", "un-2"}) {
		t.Fatalf("RemovedIDs = %+v, want [un-1 un-2]", removed)
	}

	// 冗余行已删除
	var remain int
	if err := d.QueryRow(`SELECT COUNT(*) FROM transcripts WHERE id IN ('un-1','un-2')`).Scan(&remain); err != nil {
		t.Fatal(err)
	}
	if remain != 0 {
		t.Fatalf("expected redundant rows deleted, got %d", remain)
	}

	// 验证 ex-1 已被较新的 un-1 覆盖，且 created_at 取 MIN(900, 850) = 850
	var (
		repoID, sha, model, cwd, activeDays, agentTime, devID string
		blended, inTok, cacheTok, outTok, reasonTok, totTok   int64
		cost                                                  float64
		msgC, toolC, userMsgC, filesC, added, removedL, comp  int
		createdAt, updatedAt                                  int64
	)
	if err := d.QueryRow(`
		SELECT repo_id, sha256, model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
		       files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens, output_tokens,
		       reasoning_tokens, total_tokens, created_at, updated_at, compaction_count, active_days, agent_time, device_id
		FROM transcripts WHERE id='ex-1'
	`).Scan(&repoID, &sha, &model, &cwd, &blended, &cost, &msgC, &toolC, &userMsgC,
		&filesC, &added, &removedL, &inTok, &cacheTok, &outTok,
		&reasonTok, &totTok, &createdAt, &updatedAt, &comp, &activeDays, &agentTime, &devID); err != nil {
		t.Fatalf("query ex-1: %v", err)
	}
	if repoID != "repo-new" || sha != "sha-new" || model != "claude-4.5" || cwd != "/new" ||
		blended != 250 || cost != 1.75 || msgC != 12 || toolC != 5 || userMsgC != 4 ||
		filesC != 3 || added != 40 || removedL != 12 ||
		inTok != 120 || cacheTok != 30 || outTok != 80 || reasonTok != 20 || totTok != 250 ||
		createdAt != 850 || updatedAt != 2000 || comp != 1 ||
		activeDays != `["2026-12-17"]` || agentTime != `{"2026-12-17":2500}` || devID != dev.ID {
		t.Fatalf("ex-1 not overwritten as expected: repo=%q sha=%q model=%q cwd=%q created=%d updated=%d dev=%q",
			repoID, sha, model, cwd, createdAt, updatedAt, devID)
	}

	// 验证 ex-1 的 daily activity 已同步为新数据
	var daDay string
	var daWork int
	if err := d.QueryRow(`SELECT day, work_ms FROM transcript_daily_activity WHERE transcript_id='ex-1'`).Scan(&daDay, &daWork); err != nil {
		t.Fatalf("query ex-1 daily activity: %v", err)
	}
	if daDay != "2026-12-17" || daWork != 2500 {
		t.Fatalf("ex-1 daily activity = (%q, %d), want (2026-12-17, 2500)", daDay, daWork)
	}

	// 验证 ex-2 保留原行数据未被较旧的 un-2 覆盖
	var ex2Sha string
	var ex2Tot, ex2Created, ex2Updated int64
	if err := d.QueryRow(`SELECT sha256, total_tokens, created_at, updated_at FROM transcripts WHERE id='ex-2'`).
		Scan(&ex2Sha, &ex2Tot, &ex2Created, &ex2Updated); err != nil {
		t.Fatal(err)
	}
	if ex2Sha != "sha-keep" || ex2Tot != 500 || ex2Created != 800 || ex2Updated != 3000 {
		t.Fatalf("ex-2 should be preserved, got sha=%q tot=%d created=%d updated=%d", ex2Sha, ex2Tot, ex2Created, ex2Updated)
	}

	// 验证 commits 均已迁移
	var c1Tid, c2Tid string
	if err := d.QueryRow(`SELECT transcript_id FROM commits WHERE id='c-1'`).Scan(&c1Tid); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT transcript_id FROM commits WHERE id='c-2'`).Scan(&c2Tid); err != nil {
		t.Fatal(err)
	}
	if c1Tid != "ex-1" || c2Tid != "ex-2" {
		t.Fatalf("commits not migrated: c-1->%q c-2->%q", c1Tid, c2Tid)
	}

	// 验证 transcript_blobs 均已迁移
	for _, tc := range []struct {
		tid  string
		want []string
	}{
		{"ex-1", []string{"blob-shared", "blob-u1-only"}},
		{"ex-2", []string{"blob-u2-only"}},
	} {
		rows, err := d.Query(`SELECT sha256 FROM transcript_blobs WHERE transcript_id=? ORDER BY sha256`, tc.tid)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		rows.Close()
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("blobs for %s = %v, want %v", tc.tid, got, tc.want)
		}
	}
}

func TestBindDeviceRebindPreservesPreviousOwnerTranscripts(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")

	dev, _, err := d.EnrollDevice("dev-key-rebind", "tok-hash-rebind", "", DeviceUpsert{
		Name:     "SharedMachine",
		Platform: "darwin",
		Version:  "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Alice 绑定设备并产生归属会话
	if _, err := d.BindDevice(alice.ID, "tok-hash-rebind", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-alice', ?, ?, 'tid-alice', 'claude', 'sha-a', 1000, 1000)
	`, alice.ID, dev.ID); err != nil {
		t.Fatal(err)
	}

	// 解绑设备后，未登录期间采集新会话
	if err := d.UnbindDevice(dev.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-unbound', NULL, ?, 'tid-new', 'claude', 'sha-n', 2000, 2000)
	`, dev.ID); err != nil {
		t.Fatal(err)
	}

	// Bob 绑定该设备
	res, err := d.BindDevice(bob.ID, "tok-hash-rebind", "")
	if err != nil {
		t.Fatalf("BindDevice bob failed: %v", err)
	}
	if res.Device.UserID != bob.ID || res.ClaimedTranscripts != 1 || res.MergedTranscripts != 0 {
		t.Fatalf("unexpected rebind result: dev=%+v claimed=%d merged=%d", res.Device, res.ClaimedTranscripts, res.MergedTranscripts)
	}

	// Alice 的历史会话保持不变，新会话归属 Bob
	var aliceOwner, bobOwner string
	if err := d.QueryRow(`SELECT user_id FROM transcripts WHERE id='tr-alice'`).Scan(&aliceOwner); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT user_id FROM transcripts WHERE id='tr-unbound'`).Scan(&bobOwner); err != nil {
		t.Fatal(err)
	}
	if aliceOwner != alice.ID || bobOwner != bob.ID {
		t.Fatalf("ownership mismatch: tr-alice=%q (want %q), tr-unbound=%q (want %q)", aliceOwner, alice.ID, bobOwner, bob.ID)
	}
}

func TestBindDeviceMergesLegacySessionDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	legacyHash := createSession(t, d, alice.ID)

	// 创建旧 session_hash 设备（device_key IS NULL）并自定义名称与 auto_sync_own=1
	oldDev, err := d.UpsertDevice(alice.ID, legacyHash, DeviceUpsert{
		Name:     "Old Custom Mac",
		Platform: "darwin",
		Version:  "0.9.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateDevice(oldDev.ID, ptrString("Old Custom Mac"), ptrBool(true)); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	// 给旧设备添加历史在线时段、share_versions、device_catalog、device_installs、drafts、jobs
	if _, err := d.Exec(`INSERT INTO device_online_sessions (device_id, started_at, last_seen_at) VALUES (?, ?, ?)`,
		oldDev.ID, now-3_600_000, now-3_500_000); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO shares (id, kind, owner_id, name, visibility, shared, current_version, created_at, updated_at)
		VALUES ('sh-1', 'skill', ?, 'my-skill', 'team', 1, 1, ?, ?)`, alice.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO share_versions (share_id, version, content_sha, archive_sha, definition, secrets, size, source_device_id, created_at)
		VALUES ('sh-1', 1, 'csha-1', NULL, '{}', '[]', 10, ?, ?)`, oldDev.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO device_catalog (device_id, kind, item_key, name, content_sha, meta, updated_at) VALUES
		(?, 'skill', '/skills/old-only', 'old-only', 'sha-old', '{}', ?),
		(?, 'skill', '/skills/shared',   'shared-old', 'sha-old-s', '{}', ?)`,
		oldDev.ID, now, oldDev.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO device_installs (device_id, share_id, version, state, agents, detail, updated_at)
		VALUES (?, 'sh-1', 1, 'ok', '["claude"]', '', ?)`, oldDev.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO drafts (id, owner_id, share_id, kind, name, device_id, item_key, state, created_at, expires_at)
		VALUES ('dr-1', ?, 'sh-1', 'skill', 'my-skill', ?, '/skills/old-only', 'pending', ?, ?)`,
		alice.ID, oldDev.ID, now, now+600_000); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, version, draft_id, reason, state, created_by, created_at, expires_at)
		VALUES ('job-1', ?, ?, 'install', 'sh-1', 1, 'dr-1', '', 'pending', ?, ?, ?)`,
		oldDev.ID, alice.ID, alice.ID, now, now+600_000); err != nil {
		t.Fatal(err)
	}

	// 新设备 enroll，并预先在 device_catalog 中存在一条同 item_key 记录验证 INSERT OR IGNORE
	newDev, _, err := d.EnrollDevice("dev-key-upgrade", "tok-hash-upgrade", "", DeviceUpsert{
		Name:     "Default Host",
		Platform: "darwin",
		Version:  "1.1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO device_catalog (device_id, kind, item_key, name, content_sha, meta, updated_at)
		VALUES (?, 'skill', '/skills/shared', 'shared-new', 'sha-new-s', '{}', ?)`, newDev.ID, now); err != nil {
		t.Fatal(err)
	}

	res, err := d.BindDevice(alice.ID, "tok-hash-upgrade", legacyHash)
	if err != nil {
		t.Fatalf("BindDevice legacy merge failed: %v", err)
	}

	// 旧设备应已删除
	if _, err := d.GetDevice(oldDev.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected old legacy device deleted, got %v", err)
	}

	// 新设备继承了名称与 auto_sync_own
	if res.Device.ID != newDev.ID || res.Device.UserID != alice.ID {
		t.Fatalf("unexpected device after merge: %+v", res.Device)
	}
	if res.Device.Name != "Old Custom Mac" || !res.Device.AutoSyncOwn {
		t.Fatalf("expected inherited name & auto_sync_own, got name=%q autoSync=%v", res.Device.Name, res.Device.AutoSyncOwn)
	}

	// 验证在线时段迁移（旧设备原本的 2 条 + 新设备 enroll 的 1 条，至少 >= 2 条且含历史时段）
	var oldSpanCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_online_sessions WHERE device_id=? AND started_at=?`,
		newDev.ID, now-3_600_000).Scan(&oldSpanCount); err != nil {
		t.Fatal(err)
	}
	if oldSpanCount != 1 {
		t.Fatalf("expected legacy online session migrated to new device, count=%d", oldSpanCount)
	}

	// 验证 share_versions.source_device_id 迁移
	var srcDev sql.NullString
	if err := d.QueryRow(`SELECT source_device_id FROM share_versions WHERE share_id='sh-1' AND version=1`).Scan(&srcDev); err != nil {
		t.Fatal(err)
	}
	if srcDev.String != newDev.ID {
		t.Fatalf("share_versions.source_device_id = %q, want %q", srcDev.String, newDev.ID)
	}

	// 验证 device_catalog 合并（不冲突的迁入，冲突的保留新设备版本）
	var catCount int
	var sharedName string
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, newDev.ID).Scan(&catCount); err != nil {
		t.Fatal(err)
	}
	if catCount != 2 {
		t.Fatalf("expected 2 catalog entries on new device, got %d", catCount)
	}
	if err := d.QueryRow(`SELECT name FROM device_catalog WHERE device_id=? AND item_key='/skills/shared'`, newDev.ID).Scan(&sharedName); err != nil {
		t.Fatal(err)
	}
	if sharedName != "shared-new" {
		t.Fatalf("expected existing new device catalog entry preserved, got %q", sharedName)
	}

	// 验证 device_installs、drafts、jobs 迁移
	var instCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_installs WHERE device_id=? AND share_id='sh-1'`, newDev.ID).Scan(&instCount); err != nil {
		t.Fatal(err)
	}
	if instCount != 1 {
		t.Fatalf("expected device_installs migrated, count=%d", instCount)
	}
	var draftDev, jobDev string
	if err := d.QueryRow(`SELECT device_id FROM drafts WHERE id='dr-1'`).Scan(&draftDev); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT device_id FROM jobs WHERE id='job-1'`).Scan(&jobDev); err != nil {
		t.Fatal(err)
	}
	if draftDev != newDev.ID || jobDev != newDev.ID {
		t.Fatalf("drafts/jobs not migrated: draft=%q job=%q want=%q", draftDev, jobDev, newDev.ID)
	}
}

func TestUnbindDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")

	// 不存在的设备返回 ErrNotFound
	if err := d.UnbindDevice("missing-dev", alice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	dev, _, err := d.EnrollDevice("dev-key-unbind", "tok-hash-unbind", "", DeviceUpsert{
		Name:     "DevUnbind",
		Platform: "linux",
		Version:  "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.BindDevice(alice.ID, "tok-hash-unbind", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`
		INSERT INTO transcripts (id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-keep', ?, ?, 'tid-keep', 'claude', 'sha-k', 1000, 1000)
	`, alice.ID, dev.ID); err != nil {
		t.Fatal(err)
	}

	// requireUserID 不匹配返回 ErrForbidden，不修改绑定关系
	if err := d.UnbindDevice(dev.ID, bob.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when user mismatches, got %v", err)
	}
	got, err := d.GetDevice(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != alice.ID {
		t.Fatalf("device should remain bound to alice, got %q", got.UserID)
	}

	// 正常解绑（匹配 requireUserID）
	if err := d.UnbindDevice(dev.ID, alice.ID); err != nil {
		t.Fatalf("UnbindDevice with matching user failed: %v", err)
	}
	got, err = d.GetDevice(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != "" {
		t.Fatalf("expected unbound device (UserID=''), got %q", got.UserID)
	}
	// 历史归属会话保持不变
	var owner string
	if err := d.QueryRow(`SELECT user_id FROM transcripts WHERE id='tr-keep'`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != alice.ID {
		t.Fatalf("expected historical transcript to stay owned by alice, got %q", owner)
	}

	// 重新绑定后再以 requireUserID=""（设备态）解绑
	if _, err := d.BindDevice(bob.ID, "tok-hash-unbind", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.UnbindDevice(dev.ID, ""); err != nil {
		t.Fatalf("UnbindDevice with empty requireUserID failed: %v", err)
	}
	got, err = d.GetDevice(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != "" {
		t.Fatalf("expected unbound device after device-mode unbind, got %q", got.UserID)
	}
}
