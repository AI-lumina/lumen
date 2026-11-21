package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lumen/internal/db"
)

// ---- Task 6：统计端点 ----
// 测试侧解码结构独立于 handler wire 类型（验证真实 JSON 形状，不信共享类型）。

type statsDecodeModel struct {
	Model    string  `json:"model"`
	Sessions int64   `json:"sessions"`
	Tokens   int64   `json:"tokens"`
	CostUsd  float64 `json:"costUsd"`
}

type statsDecodeDaily struct {
	Date     string `json:"date"`
	Sessions int64  `json:"sessions"`
	Tokens   int64  `json:"tokens"`
}

type statsDecodeRepo struct {
	Repo     string `json:"repo"`
	Sessions int64  `json:"sessions"`
	Tokens   int64  `json:"tokens"`
}

type statsDecodeMember struct {
	Username string  `json:"username"`
	Sessions int64   `json:"sessions"`
	Tokens   int64   `json:"tokens"`
	CostUsd  float64 `json:"costUsd"`
}

type statsDecodeMine struct {
	Sessions    int64              `json:"sessions"`
	TotalTokens int64              `json:"totalTokens"`
	CostUsd     float64            `json:"costUsd"`
	TopModels   []statsDecodeModel `json:"topModels"`
	Daily       []statsDecodeDaily `json:"daily"`
}

type statsDecodeTeam struct {
	Sessions       int64               `json:"sessions"`
	TotalTokens    int64               `json:"totalTokens"`
	CostUsd        float64             `json:"costUsd"`
	ActiveUsers    int64               `json:"activeUsers"`
	TopRepos       []statsDecodeRepo   `json:"topRepos"`
	TopMembers     []statsDecodeMember `json:"topMembers"`
	ModelBreakdown []statsDecodeModel  `json:"modelBreakdown"`
}

type statsDecodeOverview struct {
	Mine statsDecodeMine  `json:"mine"`
	Team *statsDecodeTeam `json:"team"`
}

// mustSeedStatsTranscript 插入带 model/tokens/cost/created_at 的完整 transcript 行
// （mustCreateTranscript 不含统计字段，统计聚合测试用这个）。
func mustSeedStatsTranscript(
	t *testing.T, s *Server, repoID, userID, model string, tokens int64, cost float64, ageDays int,
) string {
	t.Helper()
	id := db.NewID()
	createdAt := time.Now().Add(-time.Duration(ageDays) * 24 * time.Hour).UnixMilli()
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, repo_id, user_id, transcript_id, source, sha256, model, total_tokens, cost_usd, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, repoID, userID, "tid-"+id, "claude-code", "sha256-"+id,
		model, tokens, cost, createdAt, createdAt); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestStatsOverview 行为规格：
//   - admin ?days=30：mine 为自己条数；team 覆盖全员（sessions/tokens/cost/activeUsers/
//     topRepos≤5/topMembers≤5/modelBreakdown）
//   - 缺省 days → 7（10 天前的记录不进 7 天窗口）
//   - member：mine 只含自己可见（他人 + 无授权不算），响应无 team/topMembers/topRepos 键
//   - repo 授权后立进 mine
func TestStatsOverview(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户即 admin
	bob := mustCreateUser(t, s, "bob")
	carol := mustCreateUser(t, s, "carol")
	repoA := mustCreateRepo(t, s, "github.com/o/rA")
	repoB := mustCreateRepo(t, s, "github.com/o/rB")

	// T1: admin/repoA/opus/1000tok/$1.50/2 天前；T2: bob/repoB/opus/500/$0.50/3 天前；
	// T3: carol/repoA/gpt5/200/$0.25/10 天前
	mustSeedStatsTranscript(t, s, repoA, admin.ID, "claude-opus-4", 1000, 1.50, 2)
	mustSeedStatsTranscript(t, s, repoB, bob.ID, "claude-opus-4", 500, 0.50, 3)
	mustSeedStatsTranscript(t, s, repoA, carol.ID, "gpt-5", 200, 0.25, 10)

	adminTok := loginAs(t, ts, admin)

	// admin ?days=30
	code, body := authedGet(t, ts, adminTok, "/api/stats/overview?days=30")
	if code != 200 {
		t.Fatalf("admin stats: status=%d body=%s", code, body)
	}
	var ov statsDecodeOverview
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatalf("bad stats json: %v\n%s", err, body)
	}

	// mine：CanSee 可见范围聚合 —— admin 谓词恒真 → 全部 3 条（与 team 同口径，语义即"我能看到的"）
	if ov.Mine.Sessions != 3 || ov.Mine.TotalTokens != 1700 || ov.Mine.CostUsd != 2.25 {
		t.Fatalf("mine wrong: %+v", ov.Mine)
	}
	if len(ov.Mine.TopModels) != 2 || len(ov.Mine.TopModels) > 3 {
		t.Fatalf("topModels want 2: %+v", ov.Mine.TopModels)
	}
	if ov.Mine.TopModels[0].Model != "claude-opus-4" || ov.Mine.TopModels[0].Tokens != 1500 {
		t.Fatalf("topModels[0] wrong: %+v", ov.Mine.TopModels[0])
	}
	if len(ov.Mine.Daily) != 3 {
		t.Fatalf("mine.daily want 3 dates: %+v", ov.Mine.Daily)
	}
	var dailySessions int64
	for _, d := range ov.Mine.Daily {
		if d.Date == "" {
			t.Fatalf("daily missing date: %+v", ov.Mine.Daily)
		}
		dailySessions += d.Sessions
	}
	if dailySessions != 3 {
		t.Fatalf("daily sessions sum = %d, want 3", dailySessions)
	}

	// team：admin 全见 → 3 条全员聚合
	if ov.Team == nil {
		t.Fatalf("admin response missing team: %s", body)
	}
	tm := ov.Team
	if tm.Sessions != 3 || tm.TotalTokens != 1700 || tm.CostUsd != 2.25 {
		t.Fatalf("team totals wrong: %+v", tm)
	}
	if tm.ActiveUsers != 3 {
		t.Fatalf("activeUsers = %d, want 3", tm.ActiveUsers)
	}
	if len(tm.TopRepos) == 0 || len(tm.TopRepos) > 5 {
		t.Fatalf("topRepos want 1..5: %+v", tm.TopRepos)
	}
	if len(tm.TopMembers) == 0 || len(tm.TopMembers) > 5 {
		t.Fatalf("topMembers want 1..5: %+v", tm.TopMembers)
	}
	if len(tm.ModelBreakdown) != 2 {
		t.Fatalf("modelBreakdown want 2 models: %+v", tm.ModelBreakdown)
	}
	// topMembers 按 tokens DESC：admin(1000) > bob(500) > carol(200)
	if tm.TopMembers[0].Username != "admin" || tm.TopMembers[0].Tokens != 1000 {
		t.Fatalf("topMembers[0] wrong: %+v", tm.TopMembers[0])
	}
	if tm.TopRepos[0].Repo != "github.com/o/rA" || tm.TopRepos[0].Sessions != 2 {
		t.Fatalf("topRepos[0] wrong: %+v", tm.TopRepos[0])
	}

	// 缺省 days → 7：10 天前的 T3（carol）不进窗口，7 天内是 T1+T2（admin 全见 → 2 条）
	code, body = authedGet(t, ts, adminTok, "/api/stats/overview")
	if code != 200 {
		t.Fatalf("default days: status=%d body=%s", code, body)
	}
	ov = statsDecodeOverview{}
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatalf("bad default json: %v\n%s", err, body)
	}
	if ov.Mine.Sessions != 2 || ov.Team == nil || ov.Team.Sessions != 2 {
		t.Fatalf("default days=7 wrong: mine=%+v team=%+v", ov.Mine, ov.Team)
	}

	// member：无授权 → mine 只含自己那条；响应不含 team/topMembers/topRepos 键
	bobTok := loginAs(t, ts, bob)
	code, body = authedGet(t, ts, bobTok, "/api/stats/overview?days=30")
	if code != 200 {
		t.Fatalf("bob stats: status=%d body=%s", code, body)
	}
	for _, key := range []string{"team", "topMembers", "topRepos"} {
		if strings.Contains(body, key) {
			t.Fatalf("member response leaks %q: %s", key, body)
		}
	}
	ov = statsDecodeOverview{}
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatalf("bad bob json: %v\n%s", err, body)
	}
	if ov.Mine.Sessions != 1 || ov.Mine.TotalTokens != 500 || ov.Mine.CostUsd != 0.50 {
		t.Fatalf("bob mine wrong: %+v", ov.Mine)
	}
	if ov.Team != nil {
		t.Fatal("bob team should be absent")
	}

	// 授权 bob 可见 repoA 后，repoA 上的 T1（admin）与 T3（carol）立进 bob 的 mine
	// （1 条自有 + 2 条 repoA = 3，500+1000+200=1700）
	if err := s.DB.GrantRepoAccess(bob.ID, repoA); err != nil {
		t.Fatal(err)
	}
	code, body = authedGet(t, ts, bobTok, "/api/stats/overview?days=30")
	if code != 200 {
		t.Fatalf("bob after grant: status=%d body=%s", code, body)
	}
	ov = statsDecodeOverview{}
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatalf("bad bob-after-grant json: %v\n%s", err, body)
	}
	if ov.Mine.Sessions != 3 || ov.Mine.TotalTokens != 1700 {
		t.Fatalf("bob mine after grant wrong: %+v", ov.Mine)
	}
}

// days 非法（0/负数/非数字/超 365）→ 400；未认证 → 401。
func TestStatsOverviewBadDays(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	tok := loginAs(t, ts, admin)
	for _, d := range []string{"0", "-1", "abc", "366"} {
		code, body := authedGet(t, ts, tok, "/api/stats/overview?days="+d)
		if code != 400 {
			t.Fatalf("days=%q want 400, got %d body=%s", d, code, body)
		}
	}
	code, _ := authedGet(t, ts, "not-a-token", "/api/stats/overview")
	if code != 401 {
		t.Fatalf("unauthed want 401, got %d", code)
	}
}
