package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"lumen/internal/db"
)

// mustCreateTranscriptInFolder 插入带 cwd 的最小 transcript 行。
// repoID 为 nil 表示不关联仓库；at 同时作为 created_at/updated_at。
func mustCreateTranscriptInFolder(
	t *testing.T, s *Server, userID string, cwd *string, at int64, repoID *string,
) string {
	t.Helper()
	id := db.NewID()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, cwd, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		id, repoID, userID, "tid-"+id, "zcode", "sha256-"+id, cwd, at, at); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListFolders(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户 = admin
	member := mustCreateUser(t, s, "member")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustCreateTranscriptInFolder(t, s, member.ID, &a, 2900, nil)
	mustCreateTranscriptInFolder(t, s, member.ID, &a, 3000, nil)
	mustCreateTranscriptInFolder(t, s, member.ID, &b, 2000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, nil, 4000, nil)

	type folderWire struct {
		Key          string `json:"key"`
		Path         string `json:"path"`
		Sessions     int64  `json:"sessions"`
		Mine         int64  `json:"mine"`
		Tokens       int64  `json:"tokens"`
		LastActivity int64  `json:"lastActivity"`
	}

	memberTok := loginAs(t, ts, member)
	code, body := authedGet(t, ts, memberTok, "/api/transcripts/folders")
	if code != 200 {
		t.Fatalf("member folders: status=%d body=%s", code, body)
	}
	var memberOut struct {
		Folders []folderWire `json:"folders"`
	}
	if err := json.Unmarshal([]byte(body), &memberOut); err != nil {
		t.Fatalf("bad member folders json: %v\n%s", err, body)
	}
	if len(memberOut.Folders) != 2 {
		t.Fatalf("member folders = %+v", memberOut.Folders)
	}
	if got := memberOut.Folders[0]; got.Path != a || got.Sessions != 2 || got.Mine != 2 || got.LastActivity != 3000 {
		t.Fatalf("member folder A = %+v", got)
	}
	if got := memberOut.Folders[0]; got.Key != got.Path {
		t.Fatalf("key/path mismatch: %+v", got)
	}

	adminTok := loginAs(t, ts, admin)
	code, body = authedGet(t, ts, adminTok, "/api/transcripts/folders")
	if code != 200 {
		t.Fatalf("admin folders: status=%d body=%s", code, body)
	}
	var adminOut struct {
		Folders []folderWire `json:"folders"`
	}
	if err := json.Unmarshal([]byte(body), &adminOut); err != nil {
		t.Fatalf("bad admin folders json: %v\n%s", err, body)
	}
	if len(adminOut.Folders) != 3 {
		t.Fatalf("admin folders = %+v", adminOut.Folders)
	}

	// 未登录 401
	resp, err := http.Get(ts.URL + "/api/transcripts/folders")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous folders want 401, got %d", resp.StatusCode)
	}
}

func TestListTranscriptsFolderFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1100, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, &b, 2000, nil)
	mustCreateTranscriptInFolder(t, s, admin.ID, nil, 3000, nil)
	tok := loginAs(t, ts, admin)

	cases := []struct {
		name string
		path string
		want int
	}{
		{"all", "/api/transcripts", 4},
		{"folder A", "/api/transcripts?folder=" + url.QueryEscape(a), 2},
		{"folder B", "/api/transcripts?folder=" + url.QueryEscape(b), 1},
		{"uncategorized", "/api/transcripts?folder=", 1},
	}
	for _, c := range cases {
		code, body := authedGet(t, ts, tok, c.path)
		if code != 200 {
			t.Fatalf("%s: status=%d body=%s", c.name, code, body)
		}
		if got := len(decodeListTranscripts(t, body).Transcripts); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestListTranscriptsFolderWithRepoFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	repo := mustCreateRepo(t, s, "github.com/o/r")
	a := `~\IdeaProjects\A`
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1000, &repo)
	mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1100, nil)
	tok := loginAs(t, ts, admin)

	code, body := authedGet(t, ts, tok,
		"/api/transcripts?folder="+url.QueryEscape(a)+"&repo="+repo)
	if code != 200 {
		t.Fatalf("folder+repo: status=%d body=%s", code, body)
	}
	if got := len(decodeListTranscripts(t, body).Transcripts); got != 1 {
		t.Fatalf("folder+repo got %d, want 1", got)
	}
}
