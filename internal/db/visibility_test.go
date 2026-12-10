package db

import "testing"

// 管理员设置查看时间下限后：普通用户的全部授权途径都要求会话「最后活动」落在
// 窗口内（本人上传的旧会话也会被隐藏），站点 admin 不受限；清除后恢复全部可见。
func TestSessionVisibilityWindow(t *testing.T) {
	d := newTestDB(t)
	root, _ := d.CreateUser(CreateUserParams{Username: "root"}) // 站点 admin
	owner, _ := d.CreateUser(CreateUserParams{Username: "owner"})
	outsider, _ := d.CreateUser(CreateUserParams{Username: "outsider"})

	a := `~\IdeaProjects\A`
	old := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 1000)
	recent := d.mustCreateTranscriptInFolder(t, owner.ID, &a, 9000)

	// 未设置：全部可见。
	if !d.CanSeeTranscript(owner.ID, old) || !d.CanSeeTranscript(owner.ID, recent) {
		t.Fatal("owner should see both sessions before the window is set")
	}

	// 设置窗口 5000：owner 的旧会话被隐藏（本人的也算），新的可见；admin 不受限。
	if err := d.SetSessionVisibilitySince(5000); err != nil {
		t.Fatal(err)
	}
	if ms, set, err := d.GetSessionVisibilitySince(); err != nil || !set || ms != 5000 {
		t.Fatalf("get = %d, %v, %v", ms, set, err)
	}
	if d.CanSeeTranscript(owner.ID, old) {
		t.Fatal("own old session must be hidden for ordinary users")
	}
	if !d.CanSeeTranscript(owner.ID, recent) {
		t.Fatal("recent session must stay visible")
	}
	if !d.CanSeeTranscript(root.ID, old) {
		t.Fatal("site admin must bypass the window")
	}

	// 授权途径不能绕过窗口：repo ACL 与单会话分享都不行。
	repo := d.mustCreateRepo(t, "github.com/o/r")
	if _, err := d.Exec(`UPDATE transcripts SET repo_id=? WHERE id=?`, repo, old); err != nil {
		t.Fatal(err)
	}
	if err := d.GrantRepoAccess(outsider.ID, repo); err != nil {
		t.Fatal(err)
	}
	if d.CanSeeTranscript(outsider.ID, old) {
		t.Fatal("repo ACL must not bypass the window")
	}
	if _, err := d.CreateSessionShares(owner.ID, "session", &old, nil, []string{outsider.ID}, false); err != nil {
		t.Fatal(err)
	}
	if d.CanSeeTranscript(outsider.ID, old) {
		t.Fatal("session share must not bypass the window")
	}

	// 文件夹列表跟随窗口：owner 只剩 1 条（且是自己的）。
	folders, err := d.ListVisibleFolders(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].Sessions != 1 || folders[0].Mine != 1 {
		t.Fatalf("owner folders = %+v, want 1 folder with 1 own session", folders)
	}

	// 影响面计数。
	total, visible, err := d.CountTranscriptsForWindow(5000)
	if err != nil || total != 2 || visible != 1 {
		t.Fatalf("counts = %d/%d, %v; want 2 total 1 visible", total, visible, err)
	}

	// 清除（ms<=0）：恢复全部可见。
	if err := d.SetSessionVisibilitySince(0); err != nil {
		t.Fatal(err)
	}
	if _, set, _ := d.GetSessionVisibilitySince(); set {
		t.Fatal("window should be cleared")
	}
	if !d.CanSeeTranscript(owner.ID, old) || !d.CanSeeTranscript(outsider.ID, old) {
		t.Fatal("access should be restored after clearing the window")
	}
}
