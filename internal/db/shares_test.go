package db

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"lumen/internal/share"
)

func openShareTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func createShareUser(t *testing.T, d *DB, username string) *User {
	t.Helper()
	u, err := d.CreateUser(CreateUserParams{Username: username, DisplayName: username})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// createSession 插一行 sessions 并返回它的 token_hash。设备必须绑在真实的
// session 上（外键），所以测试不能编造哈希。
func createSession(t *testing.T, d *DB, userID string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(NewID()))
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at)
		VALUES (?,?,?,?)`, hash, userID, now+3_600_000, now); err != nil {
		t.Fatal(err)
	}
	return hash
}

func ptrBool(b bool) *bool { return &b }

func ptrString(s string) *string { return &s }

// 迁移 0002 建了七张表；之后每加一个迁移，这里的版本号都要跟着改（现在是 0019）。
func TestShareMigrationCreatesTables(t *testing.T) {
	d := openShareTestDB(t)
	for _, table := range []string{"devices", "device_online_sessions", "device_catalog", "shares", "share_versions", "drafts", "jobs", "device_installs"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("表 %s 不存在：%d, %v", table, n, err)
		}
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 20 {
		t.Errorf("schema 版本 = %d, %v；want 20", version, err)
	}
}

// 迁移 0014 把分享流里的 MCP 历史数据整表清掉：jobs → versions → installs → drafts
// → shares → catalog 按依赖顺序删，skill 数据原样保留。
func TestMigration0014PurgesMCPShares(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	if _, err := d.UpsertDevice(alice.ID, "hash-a", DeviceUpsert{Name: "pc-1", Platform: "windows"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	later := now + 86_400_000
	devID := d.deviceIDBySessionForTest(t, "hash-a")
	seed := []string{
		fmt.Sprintf(`INSERT INTO shares (id, kind, owner_id, name, visibility, shared, current_version, created_at, updated_at)
		 VALUES ('s-skill','skill','%s','demo','team',1,1,%d,%d)`, alice.ID, now, now),
		fmt.Sprintf(`INSERT INTO shares (id, kind, owner_id, name, visibility, shared, current_version, created_at, updated_at)
		 VALUES ('s-mcp','mcp','%s','github','team',1,1,%d,%d)`, alice.ID, now, now),
		fmt.Sprintf(`INSERT INTO share_versions (share_id, version, content_sha, archive_sha, definition, secrets, size, created_at)
		 VALUES ('s-skill',1,'sha-demo',NULL,'{}','[]',10,%d),('s-mcp',1,'sha-mcp',NULL,'{}','[]',10,%d)`, now, now),
		fmt.Sprintf(`INSERT INTO device_catalog (device_id, kind, item_key, name, content_sha, meta, updated_at)
		 VALUES ('%s','skill','/demo','demo','sha-demo','{}',%d),('%s','mcp','claude/github','github','sha-mcp','{}',%d)`, devID, now, devID, now),
		fmt.Sprintf(`INSERT INTO drafts (id, owner_id, share_id, kind, name, device_id, item_key, state, created_at, expires_at)
		 VALUES ('d-mcp','%s',NULL,'mcp','github','%s','claude/github','pending',%d,%d)`, alice.ID, devID, now, later),
		fmt.Sprintf(`INSERT INTO jobs (id, device_id, user_id, share_id, draft_id, kind, version, reason, state, created_by, created_at, expires_at)
		 VALUES ('j-install','%s','%s','s-mcp',NULL,'install',1,'','pending','%s',%d,%d),
				('j-prepare','%s','%s','s-skill','d-mcp','prepare',0,'','pending','%s',%d,%d)`, devID, alice.ID, alice.ID, now, later, devID, alice.ID, alice.ID, now, later),
		fmt.Sprintf(`INSERT INTO device_installs (device_id, share_id, version, state, agents, detail, updated_at)
		 VALUES ('%s','s-mcp',1,'ok','[]','',%d)`, devID, now),
	}
	for _, q := range seed {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	body, err := migrationsFS.ReadFile("migrations/0014_drop_mcp_shares.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(string(body)); err != nil {
		t.Fatalf("重放 0014：%v", err)
	}
	var n int
	for _, q := range []string{
		"SELECT COUNT(*) FROM shares WHERE kind='mcp'",
		"SELECT COUNT(*) FROM drafts WHERE kind='mcp'",
		"SELECT COUNT(*) FROM device_catalog WHERE kind='mcp'",
		"SELECT COUNT(*) FROM jobs",
		"SELECT COUNT(*) FROM device_installs",
	} {
		if err := d.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s：剩 %d，%v", q, n, err)
		}
	}
	if err := d.QueryRow("SELECT COUNT(*) FROM shares WHERE kind='skill'").Scan(&n); err != nil || n != 1 {
		t.Errorf("skill 分享不该被清：%d, %v", n, err)
	}
	if err := d.QueryRow("SELECT COUNT(*) FROM device_catalog WHERE kind='skill'").Scan(&n); err != nil || n != 1 {
		t.Errorf("skill catalog 不该被清：%d, %v", n, err)
	}
}

func TestUpsertDeviceIsIdempotentPerToken(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	hashA := createSession(t, d, alice.ID)

	first, err := d.UpsertDevice(alice.ID, hashA, DeviceUpsert{
		Name: "pc-1", Platform: "windows", Version: "1.2.0", Agents: []string{"claude", "codex"}, CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.UserID != alice.ID || !first.CatalogEnabled || first.AutoSyncOwn || first.ID == "" {
		t.Errorf("首次登记 = %+v", first)
	}

	// 同一个 token 再来：还是那一行，平台/版本/agents/开关刷新，自动同步开关不被
	// 重置；网页改的名字不被登记覆盖（名字只在首登记写入，登记不得覆盖用户的
	// 显式改名，见 UpsertDevice 注释）。
	if _, err := d.UpdateDevice(first.ID, ptrString("home-pc"), ptrBool(true)); err != nil {
		t.Fatal(err)
	}
	again, err := d.UpsertDevice(alice.ID, hashA, DeviceUpsert{
		Name: "pc-1", Platform: "windows", Version: "1.3.0", Agents: []string{"claude"}, CatalogEnabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Errorf("再次登记生成了新设备：%s vs %s", again.ID, first.ID)
	}
	if again.Name != "home-pc" || again.Version != "1.3.0" || again.CatalogEnabled || !again.AutoSyncOwn {
		t.Errorf("再次登记 = %+v", again)
	}
	if !reflect.DeepEqual(again.Agents, []string{"claude"}) {
		t.Errorf("agents = %v", again.Agents)
	}

	// 另一个 token 是另一台设备；nil agents 存成 []。
	second, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "pc-2", Platform: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || !reflect.DeepEqual(second.Agents, []string{}) {
		t.Errorf("第二台设备 = %+v", second)
	}

	got, err := d.DeviceBySession(hashA)
	if err != nil || got.ID != first.ID {
		t.Errorf("DeviceBySession = %+v, %v", got, err)
	}
	if _, err := d.DeviceBySession("never-registered"); err != ErrNotFound {
		t.Errorf("未登记的 token 应当 ErrNotFound，得到 %v", err)
	}

	// session 行没了（例如 admin 重置密码），设备记录保留：网页按 last_seen_at
	// 显示"失活"，重新登录（新 token 新设备）或用户移除后才消失。
	// （对原计划任务书"session 行没了，绑在它上面的设备也没了"的行为反转，
	// 控制器核准，spec §15.1 留痕。）
	if _, err := d.Exec(`DELETE FROM sessions WHERE token_hash=?`, hashA); err != nil {
		t.Fatal(err)
	}
	got2, err := d.GetDevice(first.ID)
	if err != nil || got2.ID != first.ID {
		t.Errorf("session 删除后设备应当幸存（失活状态），得到 %+v, %v", got2, err)
	}
}

func TestListDevicesOnlyMine(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	a, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{Name: "c"}); err != nil {
		t.Fatal(err)
	}
	// b 最近在线，排在前面。last_seen_at 是毫秒时间戳，可能与 a 同值，
	// 循环 Touch 直到严格大于 a（封顶 100 次，防死循环）。
	for i := 0; ; i++ {
		if err := d.TouchDevice(b.ID); err != nil {
			t.Fatal(err)
		}
		var seen int64
		if err := d.QueryRow(`SELECT last_seen_at FROM devices WHERE id=?`, b.ID).Scan(&seen); err != nil {
			t.Fatal(err)
		}
		if seen > a.LastSeenAt {
			break
		}
		if i >= 100 {
			t.Fatalf("100 次 TouchDevice 后 b.last_seen_at 仍未严格大于 a：%d vs %d", seen, a.LastSeenAt)
		}
	}

	devs, err := d.ListDevices(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 || devs[0].ID != b.ID || devs[1].ID != a.ID {
		t.Errorf("ListDevices = %+v", devs)
	}
	empty, err := d.ListDevices("nobody")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("没有设备时应返回空切片，得到 %v, %v", empty, err)
	}
}

func TestUpdateAndDeleteDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	dev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := d.UpdateDevice(dev.ID, ptrString("new"), nil)
	if err != nil || got.Name != "new" || got.AutoSyncOwn {
		t.Errorf("改名 = %+v, %v", got, err)
	}
	got, err = d.UpdateDevice(dev.ID, nil, ptrBool(true))
	if err != nil || got.Name != "new" || !got.AutoSyncOwn {
		t.Errorf("开自动同步 = %+v, %v", got, err)
	}
	if _, err := d.UpdateDevice("missing", ptrString("x"), nil); err != ErrNotFound {
		t.Errorf("改不存在的设备应当 ErrNotFound，得到 %v", err)
	}

	if err := d.DeleteDevice(dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetDevice(dev.ID); err != ErrNotFound {
		t.Errorf("删除后应当 ErrNotFound，得到 %v", err)
	}
	if err := d.DeleteDevice(dev.ID); err != ErrNotFound {
		t.Errorf("重复删除应当 ErrNotFound，得到 %v", err)
	}
}

func TestReplaceCatalog(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	must := func(dev *Device, err error) *Device {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	a := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a", CatalogEnabled: true}))
	b := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "b", CatalogEnabled: true}))
	c := must(d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{Name: "c"}))

	rows := []CatalogRow{
		{Kind: "skill", ItemKey: "/home/a/.agents/skills/x", Name: "x", ContentSHA: "sha1", Meta: `{"a":1}`},
		{Kind: "mcp", ItemKey: "claude/github", Name: "github", ContentSHA: "sha2", Meta: `{"b":2}`},
	}
	if err := d.ReplaceCatalog(a.ID, rows); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(b.ID, rows[:1]); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(c.ID, []CatalogRow{{Kind: "skill", ItemKey: "z", Name: "z", ContentSHA: "sha9", Meta: `{}`}}); err != nil {
		t.Fatal(err)
	}

	// 只有 alice 的设备；a 有两行，b 有一行。
	entries, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("条目数 = %d, want 3：%+v", len(entries), entries)
	}
	if entries[0].UpdatedAt <= 0 || entries[0].Meta == "" {
		t.Errorf("条目缺少 updated_at 或 meta：%+v", entries[0])
	}

	// 再次上报是整体替换：a 的 mcp 行留下，skill 行消失。
	if err := d.ReplaceCatalog(a.ID, rows[1:]); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("替换后 a 的行数 = %d, %v；want 1", n, err)
	}
	var key string
	if err := d.QueryRow(`SELECT item_key FROM device_catalog WHERE device_id=?`, a.ID).Scan(&key); err != nil || key != "claude/github" {
		t.Errorf("替换后留下的是 %q, %v；want claude/github", key, err)
	}

	// 空上报=清空："以最后一次全量上报为准"最尖锐的边界，行数为空时全部清掉。
	if err := d.ReplaceCatalog(a.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("空上报后 a 的行数 = %d, %v；want 0", n, err)
	}

	// 删除设备，清单随之消失。
	if err := d.DeleteDevice(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除设备后清单还在：%d, %v", n, err)
	}
}

// ListCatalogMerged 的返回顺序必须是 (kind, name, content_sha, device_id,
// item_key) 的字典序——这是跨设备归并算法依赖的契约，这里钉死。只列开着
// 清单上报的设备（F9）。
func TestListCatalogMergedOrderedByKindNameSHADevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	a1, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a1", CatalogEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	a2, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a2", CatalogEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(a1.ID, []CatalogRow{
		{Kind: "skill", ItemKey: "p1", Name: "alpha", ContentSHA: "sha1", Meta: "{}"},
		{Kind: "skill", ItemKey: "p2", Name: "beta", ContentSHA: "shaB", Meta: "{}"},
		{Kind: "skill", ItemKey: "p3", Name: "gamma", ContentSHA: "shaG", Meta: "{}"},
		{Kind: "mcp", ItemKey: "srv/alpha-mcp", Name: "alpha-mcp", ContentSHA: "shaM", Meta: "{}"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(a2.ID, []CatalogRow{
		{Kind: "skill", ItemKey: "p4", Name: "beta", ContentSHA: "shaA", Meta: "{}"},
		{Kind: "skill", ItemKey: "p3", Name: "gamma", ContentSHA: "shaG", Meta: "{}"},
	}); err != nil {
		t.Fatal(err)
	}

	entries, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	first, second := a1.ID, a2.ID
	if second < first {
		first, second = second, first
	}
	want := []CatalogEntry{
		{Kind: "mcp", Name: "alpha-mcp", ContentSHA: "shaM", DeviceID: a1.ID},
		{Kind: "skill", Name: "alpha", ContentSHA: "sha1", DeviceID: a1.ID},
		{Kind: "skill", Name: "beta", ContentSHA: "shaA", DeviceID: a2.ID},
		{Kind: "skill", Name: "beta", ContentSHA: "shaB", DeviceID: a1.ID},
		{Kind: "skill", Name: "gamma", ContentSHA: "shaG", DeviceID: first},
		{Kind: "skill", Name: "gamma", ContentSHA: "shaG", DeviceID: second},
	}
	if len(entries) != len(want) {
		t.Fatalf("条目数 = %d, want %d：%+v", len(entries), len(want), entries)
	}
	for i, w := range want {
		e := entries[i]
		if e.Kind != w.Kind || e.Name != w.Name || e.ContentSHA != w.ContentSHA || e.DeviceID != w.DeviceID {
			t.Errorf("第 %d 项 = (%s,%s,%s,%s), want (%s,%s,%s,%s)；ORDER BY kind, name, content_sha, device_id, item_key",
				i+1, e.Kind, e.Name, e.ContentSHA, e.DeviceID, w.Kind, w.Name, w.ContentSHA, w.DeviceID)
		}
	}
}

// 指令必须比发起人活得久：created_by ON DELETE SET NULL，发起人被删后
// 指令保留、审计字段置空；DELETE 发起人不得被 jobs 阻塞。
func TestDeleteAuthorKeepsJob(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	carol := createShareUser(t, d, "carol")
	dev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, state, created_by, created_at, expires_at)
		VALUES ('job-1', ?, ?, 'install', 'share-x', 'pending', ?, ?, ?)`,
		dev.ID, alice.ID, carol.ID, now, now+86_400_000); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteUser(carol.ID); err != nil {
		t.Fatalf("删除发起人不应被 jobs 阻塞：%v", err)
	}
	var createdBy *string
	var state string
	if err := d.QueryRow(`SELECT created_by, state FROM jobs WHERE id='job-1'`).Scan(&createdBy, &state); err != nil {
		t.Fatal(err)
	}
	if createdBy != nil || state != "pending" {
		t.Errorf("指令应幸存且 created_by 置空：created_by=%v, state=%s", createdBy, state)
	}
}

// device_installs.state 的 CHECK 白名单要真的生效。
func TestDeviceInstallsStateCheck(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO shares (id, kind, owner_id, name, visibility, created_at, updated_at)
		VALUES ('share-1', 'skill', ?, 's', 'team', ?, ?)`, alice.ID, now, now); err != nil {
		t.Fatal(err)
	}
	dev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	inst := func(state string) error {
		_, err := d.Exec(`INSERT INTO device_installs (device_id, share_id, version, state, agents, detail, updated_at)
			VALUES (?, 'share-1', 1, ?, '[]', '', ?)`, dev.ID, state, now)
		return err
	}
	if err := inst("ok"); err != nil {
		t.Fatalf("合法 state 不应报错：%v", err)
	}
	if _, err := d.Exec(`DELETE FROM device_installs`); err != nil {
		t.Fatal(err)
	}
	if err := inst("bogus"); err == nil {
		t.Errorf("非法 state 应当被 CHECK 拒绝")
	}
}

// ListPendingJobs 的 item_key 与草稿 kind 经 LEFT JOIN 从草稿带出（Task 6，
// prepare 客户端靠 item_key 定位文件、靠 kind 分流打包路径）；草稿被丢弃后
// draft_id 置空，两列必须归一成空串而不是让 NULL 卡死扫描——否则用户丢弃草稿
// 后设备的取指令端点会 500 到指令过期。
func TestListPendingJobsItemKey(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	hash := createSession(t, d, alice.ID)
	dev, err := d.UpsertDevice(alice.ID, hash, DeviceUpsert{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(dev.ID, []CatalogRow{
		{Kind: share.KindSkill, ItemKey: "k1", Name: "demo", ContentSHA: "sha", Meta: "{}"},
	}); err != nil {
		t.Fatal(err)
	}
	jobID, draftID, err := d.CreatePrepareJob(alice.ID, dev.ID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := d.ListPendingJobs(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != jobID || jobs[0].DraftID != draftID || jobs[0].ItemKey != "k1" {
		t.Fatalf("jobs = %+v; want one job with item_key k1", jobs)
	}
	if jobs[0].DraftKind != share.KindSkill {
		t.Fatalf("jobs[0].DraftKind = %q; want %q", jobs[0].DraftKind, share.KindSkill)
	}
	// 丢弃草稿：指令仍 pending，item_key 空串
	if err := d.DeleteDraft(draftID); err != nil {
		t.Fatal(err)
	}
	after, err := d.ListPendingJobs(dev.ID)
	if err != nil {
		t.Fatalf("丢弃草稿后取指令不应报错：%v", err)
	}
	if len(after) != 1 || after[0].ItemKey != "" {
		t.Fatalf("丢弃草稿后 jobs = %+v; want item_key 归一为空串", after)
	}
	if after[0].DraftKind != "" {
		t.Fatalf("丢弃草稿后 DraftKind = %q; want 空串", after[0].DraftKind)
	}
}

// HasPendingJob 是等待式取指令的轮询探针：有待取的指令为真，回报之后为假；
// 只看这一台设备的。
func TestHasPendingJob(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	otherID := seedCatalog(t, d, alice.ID, "sess-b", "dev2", true, "k1", "demo", "sha-1")

	if pending, err := d.HasPendingJob(devID); err != nil || pending {
		t.Fatalf("没有指令时 = %v, %v", pending, err)
	}
	jobID, _, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if pending, err := d.HasPendingJob(devID); err != nil || !pending {
		t.Fatalf("有指令时 = %v, %v", pending, err)
	}
	if pending, err := d.HasPendingJob(otherID); err != nil || pending {
		t.Fatalf("别的设备的指令不该算进来：%v, %v", pending, err)
	}
	if err := d.SetJobResult(jobID, "failed", "x"); err != nil {
		t.Fatal(err)
	}
	if pending, err := d.HasPendingJob(devID); err != nil || pending {
		t.Fatalf("回报之后 = %v, %v", pending, err)
	}
}

// deviceIDBySessionForTest 按 session_hash 取设备 id（迁移测试种子用）。
func (d *DB) deviceIDBySessionForTest(t *testing.T, sessionHash string) string {
	t.Helper()
	var id string
	if err := d.QueryRow(`SELECT id FROM devices WHERE session_hash=?`, sessionHash).Scan(&id); err != nil {
		t.Fatalf("device by session %s: %v", sessionHash, err)
	}
	return id
}
