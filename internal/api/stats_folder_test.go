package api

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"lumen/internal/db"
)

// mustSeedStatsTranscriptInFolder 插入带 cwd / model / tokens 的完整 transcript 行，
// 统计聚合的 folder 过滤测试用。
func mustSeedStatsTranscriptInFolder(
	t *testing.T, s *Server, userID string, cwd *string, tokens int64, ageDays int,
) string {
	t.Helper()
	id := db.NewID()
	createdAt := time.Now().Add(-time.Duration(ageDays) * 24 * time.Hour).UnixMilli()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, model, cwd, total_tokens, cost_usd, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, userID, "tid-"+id, "claude-code", "sha256-"+id, "gpt-5", cwd,
		tokens, 0.1, createdAt, createdAt); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStatsOverviewFolderFilter(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &a, 1000, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &a, 200, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, &b, 500, 1)
	mustSeedStatsTranscriptInFolder(t, s, admin.ID, nil, 300, 1)
	tok := loginAs(t, ts, admin)

	cases := []struct {
		name       string
		path       string
		wantSess   int64
		wantTokens int64
	}{
		{"all", "/api/stats/overview?days=30", 4, 2000},
		{"folder A", "/api/stats/overview?days=30&folder=" + url.QueryEscape(a), 2, 1200},
		{"folder B", "/api/stats/overview?days=30&folder=" + url.QueryEscape(b), 1, 500},
		{"uncategorized", "/api/stats/overview?days=30&folder=", 1, 300},
	}
	for _, c := range cases {
		code, body := authedGet(t, ts, tok, c.path)
		if code != 200 {
			t.Fatalf("%s: status=%d body=%s", c.name, code, body)
		}
		var ov statsDecodeOverview
		if err := json.Unmarshal([]byte(body), &ov); err != nil {
			t.Fatalf("%s: bad json: %v\n%s", c.name, err, body)
		}
		if ov.Mine.Sessions != c.wantSess || ov.Mine.TotalTokens != c.wantTokens {
			t.Errorf("%s: mine = %+v, want sessions=%d tokens=%d", c.name, ov.Mine, c.wantSess, c.wantTokens)
		}
		if ov.Team == nil || ov.Team.Sessions != c.wantSess || ov.Team.TotalTokens != c.wantTokens {
			t.Errorf("%s: team = %+v, want sessions=%d tokens=%d", c.name, ov.Team, c.wantSess, c.wantTokens)
		}
	}
}
