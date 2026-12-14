package db

import (
	"testing"
)

// 单会话授权：被授权人能看到该会话，看不到同目录的其它会话；「全体成员」行覆盖所有人；
// 重复创建幂等；列表带出 grantee / everyone。
func TestSessionShareSingleAndEveryone(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	alice, _ := d.CreateUser(CreateUserParams{Username: "alice"})
	bob, _ := d.CreateUser(CreateUserParams{Username: "bob"})
	empty := ""

	a := `~\IdeaProjects\A`
	t1 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1000)
	t2 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1100)

	// owner 把自己在 A 的一个会话分享给 alice。
	if _, err := d.CreateSessionShares(owner.ID, "session", &t1, nil, []string{alice.ID}, false); err != nil {
		t.Fatal(err)
	}
	if !d.CanSeeTranscript(alice.ID, t1) {
		t.Fatal("alice should see shared single session")
	}
	if d.CanSeeTranscript(alice.ID, t2) {
		t.Fatal("single-session share must not expose other sessions")
	}
	if d.CanSeeTranscript(bob.ID, t1) {
		t.Fatal("bob must not see alice's share")
	}

	// 再分享给全体成员（grantee_id NULL）→ bob 与 root 之外的新用户都能看到。
	if _, err := d.CreateSessionShares(owner.ID, "session", &t1, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if !d.CanSeeTranscript(bob.ID, t1) {
		t.Fatal("everyone share should reach bob")
	}

	// 重复分享幂等：同一目标同一对象只留一行。
	if _, err := d.CreateSessionShares(owner.ID, "session", &t1, nil, []string{alice.ID}, false); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM session_shares WHERE owner_id=? AND transcript_id=?`,
		owner.ID, t1).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 { // alice + 全体成员
		t.Fatalf("session_shares rows = %d, want 2 (alice + everyone)", n)
	}

	shares, err := d.ListSessionSharesForOwner(owner.ID, SessionShareFilter{Scope: "session", TranscriptID: &t1})
	if err != nil {
		t.Fatal(err)
	}
	if len(shares) != 2 {
		t.Fatalf("shares = %+v", shares)
	}
	var sawEveryone, sawAlice bool
	for _, s := range shares {
		if s.Everyone {
			sawEveryone = true
			continue
		}
		if s.Grantee != nil && s.Grantee.ID == alice.ID && s.Grantee.Username == "alice" {
			sawAlice = true
		}
	}
	if !sawEveryone || !sawAlice {
		t.Fatalf("shares = %+v, want everyone + alice", shares)
	}

	// 撤销 alice 的单独授权：她仍能通过「全体成员」看到；bob 不受影响。
	var aliceShareID, everyoneShareID string
	for _, s := range shares {
		if s.Grantee != nil && s.Grantee.ID == alice.ID {
			aliceShareID = s.ID
		}
		if s.Everyone {
			everyoneShareID = s.ID
		}
	}
	if ok, err := d.DeleteSessionShare(owner.ID, aliceShareID); err != nil || !ok {
		t.Fatalf("delete alice share = %v, %v", ok, err)
	}
	if !d.CanSeeTranscript(alice.ID, t1) {
		t.Fatal("alice should still see via everyone grant")
	}
	if !d.CanSeeTranscript(bob.ID, t1) {
		t.Fatal("everyone grant must survive revoking alice")
	}
	// 撤销全体成员授权：alice / bob 都失去访问。
	if ok, err := d.DeleteSessionShare(owner.ID, everyoneShareID); err != nil || !ok {
		t.Fatalf("delete everyone share = %v, %v", ok, err)
	}
	if d.CanSeeTranscript(alice.ID, t1) || d.CanSeeTranscript(bob.ID, t1) {
		t.Fatal("everyone revocation must remove access")
	}

	// 别的用户不能删 owner 的分享。
	if _, err := d.CreateSessionShares(owner.ID, "session", &t1, nil, []string{alice.ID}, false); err != nil {
		t.Fatal(err)
	}
	var freshID string
	if err := d.QueryRow(`SELECT id FROM session_shares WHERE owner_id=? AND grantee_id=?`, owner.ID, alice.ID).Scan(&freshID); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.DeleteSessionShare(alice.ID, freshID); err != nil || ok {
		t.Fatalf("non-owner delete = %v, %v; want false", ok, err)
	}
	_ = empty
	_ = root
}

// 文件夹授权：覆盖该 cwd 下上传者自己的全部会话（含授权之后新增），不带出同目录
// 别人的会话；撤销后立即失效；删除被授权用户级联清理。
func TestSessionShareFolderDynamicAndCascade(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"})
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	alice, _ := d.CreateUser(CreateUserParams{Username: "alice"})
	bob, _ := d.CreateUser(CreateUserParams{Username: "bob"})

	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	t1 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1000)
	t2 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1100)
	otherInA := d.mustCreateTranscriptInFolder(t, alice.ID, &a, 1200)
	inB := d.mustCreateTranscriptInFolder(t, owner.ID, &b, 1300)

	if _, err := d.CreateSessionShares(owner.ID, "folder", nil, &a, []string{alice.ID}, false); err != nil {
		t.Fatal(err)
	}
	if !d.CanSeeTranscript(alice.ID, t1) || !d.CanSeeTranscript(alice.ID, t2) {
		t.Fatal("folder share should expose owner's sessions in the folder")
	}
	if d.CanSeeTranscript(bob.ID, t1) {
		t.Fatal("folder share to alice must not reach bob")
	}
	if d.CanSeeTranscript(alice.ID, inB) {
		t.Fatal("folder share must not cross folders")
	}
	// 授权后新上传到同目录的会话自动可见（动态）。
	t3 := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1400)
	if !d.CanSeeTranscript(alice.ID, t3) {
		t.Fatal("folder share should cover sessions uploaded later")
	}
	// 同目录别人的会话不会被带出（alice 本来就能看自己的，bob 看不到）。
	if d.CanSeeTranscript(bob.ID, otherInA) {
		t.Fatal("folder share leaked another user's session")
	}

	// 撤销文件夹授权：alice 失去 owner 的会话。
	var shareID string
	if err := d.QueryRow(`SELECT id FROM session_shares WHERE owner_id=? AND scope='folder'`, owner.ID).Scan(&shareID); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.DeleteSessionShare(owner.ID, shareID); err != nil || !ok {
		t.Fatalf("delete folder share = %v, %v", ok, err)
	}
	if d.CanSeeTranscript(alice.ID, t1) || d.CanSeeTranscript(alice.ID, t3) {
		t.Fatal("folder share revocation must remove access")
	}

	// 删除被授权用户：授权行级联清理。
	if _, err := d.CreateSessionShares(owner.ID, "session", &t1, nil, []string{bob.ID}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id = ?`, bob.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.QueryRow(`SELECT COUNT(*) FROM session_shares WHERE grantee_id = ?`, bob.ID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("shares to deleted user = %d, want 0", left)
	}
	_ = root
}

// 用户目录：排除自己、按用户名排序、只含必要字段。
func TestListUserDirectory(t *testing.T) {
	d := newTestDB(t)
	me, _ := d.CreateUser(CreateUserParams{Username: "me"})
	zoe, _ := d.CreateUser(CreateUserParams{Username: "zoe", DisplayName: "Zoe"})
	amy, _ := d.CreateUser(CreateUserParams{Username: "amy", DisplayName: "Amy"})

	users, err := d.ListUserDirectory(me.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].ID != amy.ID || users[0].DisplayName != "Amy" || users[1].ID != zoe.ID {
		t.Fatalf("directory = %+v", users)
	}
}

// 文件夹的 mine 计数只算本人上传的会话。
func TestListVisibleFoldersMineCount(t *testing.T) {
	d := newTestDB(t)
	admin, _ := d.CreateUser(CreateUserParams{Username: "admin"})
	member, _ := d.CreateUser(CreateUserParams{Username: "member"})
	a := `~\IdeaProjects\A`
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 1000)
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 1100)
	d.mustCreateTranscriptInFolder(t, admin.ID, &a, 1200)

	// admin 自己就是站点 admin，能看到全部 3 条，其中自己的 1 条。
	folders, err := d.ListVisibleFolders(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].Sessions != 3 || folders[0].Mine != 1 {
		t.Fatalf("admin folders = %+v", folders)
	}
	memberFolders, err := d.ListVisibleFolders(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(memberFolders) != 1 || memberFolders[0].Sessions != 2 || memberFolders[0].Mine != 2 {
		t.Fatalf("member folders = %+v", memberFolders)
	}
}
