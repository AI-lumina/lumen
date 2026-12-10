package db

import "testing"

// mustCreateTranscriptInFolder 插入带 cwd 的最小 transcript 行（文件夹分组测试用）。
// cwd 为 nil 表示 SQL NULL；at 同时作为 created_at/updated_at。
func (d *DB) mustCreateTranscriptInFolder(t *testing.T, userID string, cwd *string, at int64) string {
	t.Helper()
	id := NewID()
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, cwd, total_tokens, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		id, userID, "tid-"+id, "zcode", "sha256-"+id, cwd, 10, at, at); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListVisibleFoldersGroupsCountsAndOrder(t *testing.T) {
	d := newTestDB(t)
	admin, err := d.CreateUser(CreateUserParams{Username: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := d.CreateUser(CreateUserParams{Username: "member"})
	if err != nil {
		t.Fatal(err)
	}

	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	empty := ""
	d.mustCreateTranscriptInFolder(t, admin.ID, &a, 1000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &a, 1100)
	d.mustCreateTranscriptInFolder(t, admin.ID, &b, 2000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &empty, 3000)
	d.mustCreateTranscriptInFolder(t, admin.ID, nil, 4000)
	// member 的 A 会话最后活动最新；admin 可见。
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 5000)

	got, err := d.ListVisibleFolders(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []FolderGroup{
		{Key: a, Path: a, Sessions: 3, Mine: 2, Tokens: 30, LastActivity: 5000},
		{Key: "", Path: "", Sessions: 2, Mine: 2, Tokens: 20, LastActivity: 4000},
		{Key: b, Path: b, Sessions: 1, Mine: 1, Tokens: 10, LastActivity: 2000},
	}
	if len(got) != len(want) {
		t.Fatalf("folders = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("folders[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestListVisibleFoldersACL(t *testing.T) {
	d := newTestDB(t)
	admin, err := d.CreateUser(CreateUserParams{Username: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := d.CreateUser(CreateUserParams{Username: "member"})
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := d.CreateUser(CreateUserParams{Username: "outsider"})
	if err != nil {
		t.Fatal(err)
	}

	a := `~\IdeaProjects\A`
	c := `~\IdeaProjects\C`
	d.mustCreateTranscriptInFolder(t, member.ID, &a, 1000)
	d.mustCreateTranscriptInFolder(t, admin.ID, &c, 2000)

	memberFolders, err := d.ListVisibleFolders(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(memberFolders) != 1 || memberFolders[0].Path != a || memberFolders[0].Sessions != 1 || memberFolders[0].Mine != 1 {
		t.Fatalf("member folders = %+v", memberFolders)
	}
	outsiderFolders, err := d.ListVisibleFolders(outsider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(outsiderFolders) != 0 {
		t.Fatalf("outsider folders = %+v", outsiderFolders)
	}
}
