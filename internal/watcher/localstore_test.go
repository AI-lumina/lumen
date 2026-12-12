package watcher

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *LocalStore {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// Open 建立 kv 表；SetFingerprint/GetFingerprint 往返一致，未写入的键返回空串。
func TestLocalStoreFingerprints(t *testing.T) {
	store := openTestStore(t)

	if got, err := store.GetFingerprint("/missing.jsonl"); err != nil || got != "" {
		t.Fatalf("missing key: got %q err %v, want empty", got, err)
	}

	if err := store.SetFingerprint("/a.jsonl", "1000:200"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetFingerprint("/a.jsonl"); err != nil || got != "1000:200" {
		t.Fatalf("roundtrip: got %q err %v, want %q", got, err, "1000:200")
	}

	if err := store.SetFingerprint("/a.jsonl", "3000:400"); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.GetFingerprint("/a.jsonl"); got != "3000:400" {
		t.Fatalf("overwrite: got %q, want 3000:400", got)
	}
}

// KnownCommit/AddCommit 幂等去重，且跨进程重启（重开库）仍生效。
func TestLocalStoreCommits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if store.KnownCommit("abc1234") {
		t.Fatal("unknown commit reported as known")
	}
	if err := store.AddCommit("abc1234"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCommit("abc1234"); err != nil { // 幂等：重复写入不报错
		t.Fatal(err)
	}
	if !store.KnownCommit("abc1234") {
		t.Fatal("commit not known after AddCommit")
	}
	store.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !reopened.KnownCommit("abc1234") {
		t.Fatal("commit dedup lost after reopen")
	}
	if reopened.KnownCommit("deadbeef") {
		t.Fatal("unrelated sha reported as known")
	}
}

// ClearLocalState 清空采集状态（kv 表），且不动同一个库里的其它表、不删文件——
// lumen logout 用它换身份后重新采集；安装账本（installed）与登录的是谁无关，
// 而且 lumen ui 自己开着这个库（Windows 下删正在使用的文件会失败）。
func TestClearLocalState(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, stateDBName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetFingerprint("some-file", "1:2"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCommit("abc123"); err != nil {
		t.Fatal(err)
	}
	// 同库里放一张「安装账本」形状的表并插一行；另一个连接全程开着（lumen ui 的处境）。
	holder, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.Exec(`CREATE TABLE IF NOT EXISTS installed (share_id TEXT PRIMARY KEY); INSERT INTO installed VALUES ('git/team/x')`); err != nil {
		t.Fatal(err)
	}

	if err := ClearLocalState(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("state.db must survive (it holds the install ledger): %v", err)
	}
	// 指纹与 commit 去重都是进程内缓存（Open 时从 kv 预热），所以清空之后要紧的
	// 是：下一个打开库的 watcher（重新登录后拉起的那个）看到的必须是空状态。已经
	// 开着的旧句柄不会跨句柄感知这次清空——调用方保证先停掉 watcher 再清（lumen
	// logout 与界面注销都是如此，watcher 停不下来就不清）。
	store.Close()
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if fp, err := reopened.GetFingerprint("some-file"); err != nil || fp != "" {
		t.Fatalf("fingerprint survived clear: %q %v", fp, err)
	}
	if reopened.KnownCommit("abc123") {
		t.Fatal("commit dedup survived clear")
	}
	reopened.Close()
	var n int
	if err := holder.QueryRow(`SELECT count(*) FROM installed`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("install ledger must be untouched: n=%d err=%v", n, err)
	}
	// 幂等：再清一次不报错；库不存在也不报错。
	if err := ClearLocalState(); err != nil {
		t.Fatalf("second clear: %v", err)
	}
	holder.Close()
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	if err := ClearLocalState(); err != nil {
		t.Fatalf("clear without db: %v", err)
	}
}
