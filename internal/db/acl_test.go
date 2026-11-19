package db

import (
	"testing"
	"time"
)

// mustCreateRepo 直接插入最小 repos 行（acl 测试辅助）。
func (d *DB) mustCreateRepo(t *testing.T, repo string) string {
	t.Helper()
	id := NewID()
	if _, err := d.Exec(`INSERT INTO repos (id, repo, created_at) VALUES (?,?,?)`,
		id, repo, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	return id
}

// mustCreateTranscript 直接插入最小 transcripts 行（acl 测试辅助）。
func (d *DB) mustCreateTranscript(t *testing.T, repoID, userID string) string {
	t.Helper()
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		id, repoID, userID, "tid-"+id, "claude-code", "sha256-"+id, now, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCanSee(t *testing.T) {
	d := newTestDB(t)
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"}) // 第一个用户 = admin
	member, _ := d.CreateUser(CreateUserParams{Username: "member"})
	outsider, _ := d.CreateUser(CreateUserParams{Username: "outsider"})
	admin2, _ := d.CreateUser(CreateUserParams{Username: "admin2"})
	if err := d.SetUserRole(admin2.ID, "admin"); err != nil {
		t.Fatal(err)
	}

	repo := d.mustCreateRepo(t, "github.com/o/r")
	tid := d.mustCreateTranscript(t, repo, owner.ID)

	cases := []struct {
		name string
		user string
		want bool
	}{
		{"owner sees own", owner.ID, true},
		{"admin sees all", owner.ID, true}, // owner 即 admin（与上条同分支，矩阵保底）
		{"other admin sees others transcript", admin2.ID, true},
		{"outsider denied", outsider.ID, false},
		{"member no acl", member.ID, false},
		{"unknown user denied", "no-such-user", false},
	}
	for _, c := range cases {
		if got := d.CanSeeTranscript(c.user, tid); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}

	if err := d.GrantRepoAccess(member.ID, repo); err != nil {
		t.Fatal(err)
	}
	if err := d.GrantRepoAccess(member.ID, repo); err != nil { // ON CONFLICT DO NOTHING 幂等
		t.Fatal(err)
	}
	if !d.CanSeeTranscript(member.ID, tid) {
		t.Error("member with acl should see")
	}
	if err := d.RevokeRepoAccess(member.ID, repo); err != nil {
		t.Fatal(err)
	}
	if d.CanSeeTranscript(member.ID, tid) {
		t.Error("member after revoke should be denied")
	}
}
