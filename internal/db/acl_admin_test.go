package db

import "testing"

func TestSyncACLFullMatrix(t *testing.T) {
	d := newTestDB(t)
	u1, _ := d.CreateUser(CreateUserParams{Username: "a"})
	u2, _ := d.CreateUser(CreateUserParams{Username: "b"})
	r1 := d.mustCreateRepo(t, "github.com/o/r1")
	r2 := d.mustCreateRepo(t, "github.com/o/r2")
	// 初始：u1→r1；同步到 {u1→r2, u2→r1, u2→r2}：删 u1r1、增 3 条、r1r2 都在 repos
	if err := d.SyncACL([]Grant{{u1.ID, r1}}); err != nil {
		t.Fatal(err)
	}
	err := d.SyncACL([]Grant{{u1.ID, r2}, {u2.ID, r1}, {u2.ID, r2}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.ListAllACL()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("grants=%v", got)
	}
	// 集合精确断言（len 不够，还要防错行）
	want := map[Grant]bool{{u1.ID, r2}: true, {u2.ID, r1}: true, {u2.ID, r2}: true}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("unexpected grant %v (want %v)", g, want)
		}
		delete(want, g)
	}
	if len(want) != 0 {
		t.Fatalf("missing grants: %v", want)
	}
	// 幂等：重复同矩阵 → 零变化
	if err := d.SyncACL([]Grant{{u1.ID, r2}, {u2.ID, r1}, {u2.ID, r2}}); err != nil {
		t.Fatal(err)
	}
	got2, _ := d.ListAllACL()
	if len(got2) != 3 {
		t.Fatalf("not idempotent: %v", got2)
	}
	// 清空矩阵：同步空 → repo_acl 全删
	if err := d.SyncACL(nil); err != nil {
		t.Fatal(err)
	}
	got3, _ := d.ListAllACL()
	if len(got3) != 0 {
		t.Fatalf("want empty matrix, got %v", got3)
	}
}

func TestSyncACLRejectsUnknownRefs(t *testing.T) {
	d := newTestDB(t)
	if err := d.SyncACL([]Grant{{"no-user", "no-repo"}}); err == nil {
		t.Fatal("expected FK error surfaced")
	}
}
