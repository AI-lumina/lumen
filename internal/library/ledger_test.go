package library

import (
	"path/filepath"
	"testing"
)

func TestLedgerRoundTrip(t *testing.T) {
	l, err := OpenLedger(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	rec := InstallRecord{Kind: "skill", ShareID: "s1", Name: "demo", Version: 2,
		ContentSHA: "ab", Agents: []string{"claude", "codex"},
		LinkPaths: []string{"/a/claude/skills/demo"}, EntityDir: "/lib/skills/s1/2",
		State: "ok"}
	if err := l.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	got, err := l.Get("s1")
	if err != nil || got == nil || got.Version != 2 || len(got.Agents) != 2 ||
		len(got.LinkPaths) != 1 || got.EntityDir != "/lib/skills/s1/2" {
		t.Fatalf("got = %+v err=%v", got, err)
	}
	// 更新走同一行（ON CONFLICT DO UPDATE）
	rec.Version = 3
	rec.State = "needs_secret"
	rec.Detail = "DEMO_API_KEY"
	if err := l.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	got, _ = l.Get("s1")
	if got.Version != 3 || got.State != "needs_secret" || got.Detail != "DEMO_API_KEY" {
		t.Fatalf("after update = %+v", got)
	}
	// 全列表与删除
	rec2 := InstallRecord{Kind: "mcp", ShareID: "s2", Name: "m", Version: 1,
		ContentSHA: "cd", Agents: []string{"claude"}, EntrySHA: "ee",
		EntrySlots: `{"env":{"K":"{{lumen-secret:K}}"}}`, State: "ok"}
	if err := l.Upsert(rec2); err != nil {
		t.Fatal(err)
	}
	all, err := l.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %d err=%v", len(all), err)
	}
	if err := l.Delete("s1"); err != nil {
		t.Fatal(err)
	}
	all, _ = l.List()
	if len(all) != 1 || all[0].ShareID != "s2" {
		t.Fatalf("after delete = %+v", all)
	}
	// 坏状态拒绝
	if err := l.Upsert(InstallRecord{ShareID: "x", State: "okk"}); err == nil {
		t.Fatal("bad state accepted")
	}
	// 不存在 → (nil, nil)
	if got, err := l.Get("nope"); err != nil || got != nil {
		t.Fatalf("get missing = %+v err=%v", got, err)
	}
	// nil 切片编码为 []
	if err := l.Upsert(InstallRecord{Kind: "skill", ShareID: "s3", Name: "n",
		Version: 1, ContentSHA: "f", State: "ok"}); err != nil {
		t.Fatal(err)
	}
	got3, _ := l.Get("s3")
	if got3.Agents == nil || got3.LinkPaths == nil {
		t.Fatalf("nil slices leaked: %+v", got3)
	}
}
