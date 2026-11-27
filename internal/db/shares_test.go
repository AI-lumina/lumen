package db

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"testing"
	"time"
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

// 迁移 0002 建了七张表，schema 版本是 2。
func TestShareMigrationCreatesTables(t *testing.T) {
	d := openShareTestDB(t)
	for _, table := range []string{"devices", "device_catalog", "shares", "share_versions", "drafts", "jobs", "device_installs"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("表 %s 不存在：%d, %v", table, n, err)
		}
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 2 {
		t.Errorf("schema 版本 = %d, %v；want 2", version, err)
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

	// 同一个 token 再来：还是那一行，字段刷新，自动同步开关不被重置。
	if _, err := d.UpdateDevice(first.ID, nil, ptrBool(true)); err != nil {
		t.Fatal(err)
	}
	again, err := d.UpsertDevice(alice.ID, hashA, DeviceUpsert{
		Name: "pc-renamed", Platform: "windows", Version: "1.3.0", Agents: []string{"claude"}, CatalogEnabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Errorf("再次登记生成了新设备：%s vs %s", again.ID, first.ID)
	}
	if again.Name != "pc-renamed" || again.Version != "1.3.0" || again.CatalogEnabled || !again.AutoSyncOwn {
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

	// session 没了，绑在它上面的设备也没了。
	if _, err := d.Exec(`DELETE FROM sessions WHERE token_hash=?`, hashA); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetDevice(first.ID); err != ErrNotFound {
		t.Errorf("session 删除后设备应当 ErrNotFound，得到 %v", err)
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
	// b 最近在线，排在前面。
	time.Sleep(2 * time.Millisecond)
	if err := d.TouchDevice(b.ID); err != nil {
		t.Fatal(err)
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
	a := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"}))
	b := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "b"}))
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
	entries, err := d.ListCatalogForUser(alice.ID)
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

	// 删除设备，清单随之消失。
	if err := d.DeleteDevice(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除设备后清单还在：%d, %v", n, err)
	}
}
