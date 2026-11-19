package watcher

import (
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
