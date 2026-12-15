package api

import (
	"testing"
	"time"

	"lumen/internal/db"
)

// 三个统计接口的参数校验与权限（设计 §5、§8）。口径本身在 internal/db 的测试里。
func TestUsageEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID
	folder := `~\code\a`
	peerTr := mustCreateTranscriptInFolder(t, f.s, f.peer.ID, &folder, time.Now().UnixMilli(), nil)
	// 测试辅助是直接插行的，不走入库：活跃日期要自己补上（真实入库会算）。
	today := time.Now().In(time.Local).Format("2006-01-02")
	if _, err := f.s.DB.Exec(`UPDATE transcripts SET active_days = ? WHERE id = ?`,
		`["`+today+`"]`, peerTr); err != nil {
		t.Fatal(err)
	}
	f.ok(t, "peer", "POST", "/api/projects/"+id+"/folders", map[string]any{"folder": folder}, nil)

	// 每次都用一个新变量解码：omitempty 省掉的键不会把上一次的值清掉。
	overview := func(user, path string) db.UsageOverview {
		t.Helper()
		var o db.UsageOverview
		f.ok(t, user, "GET", path, nil, &o)
		return o
	}

	// 缺省是「我的」：人人可用；响应里只有 me，没有成员表；天数缺省 30。
	o := overview("peer", "/api/stats/usage")
	if o.Scope != "me" || o.Days != 30 || o.Me == nil || o.Me.User.Username != "peer" || o.Me.Sessions != 1 || o.Team != nil {
		t.Fatalf("me overview = %+v / %+v", o.Me, o.Team)
	}
	if o.Tasks != (db.UsageTaskSummary{}) || len(o.Trend.Buckets) == 0 || len(o.Lengths) != 5 || len(o.ToolsPerPrompt) != 4 {
		t.Errorf("empty overview parts = %+v %+v %+v %+v", o.Tasks, o.Trend, o.Lengths, o.ToolsPerPrompt)
	}

	// 全站：只有站点管理员。
	f.want(t, "peer", "GET", "/api/stats/usage?scope=team", nil, 403, "forbidden")
	o = overview("root", "/api/stats/usage?scope=team&days=7")
	if o.Scope != "team" || o.Days != 7 || o.Me != nil || o.Team == nil || o.Team.Total != 4 || o.Team.Active != 1 {
		t.Fatalf("team overview = %+v / %+v", o.Me, o.Team)
	}
	// 按人筛选（user）：成员表还是四个人的花名册，趋势与直方图只剩这个成员的会话。
	sum := func(buckets []db.UsageBucket) int64 {
		var n int64
		for _, b := range buckets {
			n += b.Sessions
		}
		return n
	}
	o = overview("root", "/api/stats/usage?scope=team&days=7&user="+f.peer.ID)
	if o.Team.Total != 4 || len(o.Team.Rows) != 4 || sum(o.Lengths) != 1 || o.Trend.Buckets[6].ActiveSessions != 1 {
		t.Fatalf("team overview filtered to peer = %+v / %+v / %+v", o.Team, o.Lengths, o.Trend)
	}
	o = overview("root", "/api/stats/usage?scope=team&days=7&user="+f.owner.ID)
	if o.Team.Total != 4 || sum(o.Lengths) != 0 || o.Trend.Buckets[6].ActiveSessions != 0 {
		t.Fatalf("team overview filtered to owner = %+v / %+v / %+v", o.Team, o.Lengths, o.Trend)
	}
	// me 范围不认 user：恒为本人。
	o = overview("peer", "/api/stats/usage?user="+f.owner.ID)
	if o.Me == nil || o.Me.User.Username != "peer" || o.Me.Sessions != 1 {
		t.Fatalf("me overview with user = %+v", o.Me)
	}

	// 某个项目：项目管理员与站点管理员可以；普通成员看得到项目但不是管理员（403）；圈外人
	// 连项目都看不到（404）；不带 project 是 400。
	o = overview("owner", "/api/stats/usage?scope=project&project="+id+"&days=90")
	if o.Scope != "project" || o.Days != 90 || o.Team == nil || o.Team.Total != 2 || o.Me != nil {
		t.Fatalf("project overview = %+v / %+v", o.Me, o.Team)
	}
	overview("root", "/api/stats/usage?scope=project&project="+id)
	f.want(t, "peer", "GET", "/api/stats/usage?scope=project&project="+id, nil, 403, "forbidden")
	f.want(t, "outsider", "GET", "/api/stats/usage?scope=project&project="+id, nil, 404, "not_found")
	f.want(t, "owner", "GET", "/api/stats/usage?scope=project", nil, 400, "bad_request")

	// 参数校验：scope、days。
	for _, path := range []string{
		"/api/stats/usage?scope=bogus",
		"/api/stats/usage?days=0",
		"/api/stats/usage?days=366",
		"/api/stats/usage?days=abc",
	} {
		f.want(t, "peer", "GET", path, nil, 400, "bad_request")
	}

	// 会话下钻：汇总全量、下钻受限——owner 是项目管理员，但看不到 peer 的会话。
	sessions := func(user, path string) db.UsageSessionPage {
		t.Helper()
		var sp db.UsageSessionPage
		f.ok(t, user, "GET", path, nil, &sp)
		return sp
	}
	drill := "/api/stats/usage/sessions?scope=project&project=" + id + "&view=started"
	if sp := sessions("owner", drill); sp.Total != 0 || sp.Hidden != 1 || len(sp.Sessions) != 0 {
		t.Fatalf("project admin drilldown = %+v", sp)
	}
	if sp := sessions("root", drill); sp.Total != 1 || sp.Hidden != 0 || len(sp.Sessions) != 1 ||
		sp.Sessions[0].ID != peerTr || sp.Sessions[0].Username != "peer" || sp.Sessions[0].TranscriptID == "" {
		t.Fatalf("site admin drilldown = %+v", sp)
	}
	// 我的：不报归属人（username 被省略，不是空串）。
	if sp := sessions("peer", "/api/stats/usage/sessions?view=started&limit=1"); sp.Total != 1 || sp.Hidden != 0 ||
		len(sp.Sessions) != 1 || sp.Sessions[0].Username != "" {
		t.Fatalf("me drilldown = %+v", sp)
	}
	for _, c := range []struct {
		user, path string
		status     int
		code       string
	}{
		{"peer", "/api/stats/usage/sessions?view=bogus", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?limit=101", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?limit=abc", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?offset=-1", 400, "bad_request"},
		{"peer", "/api/stats/usage/sessions?scope=team", 403, "forbidden"},
		{"outsider", "/api/stats/usage/sessions?scope=project&project=" + id, 404, "not_found"},
	} {
		f.want(t, c.user, "GET", c.path, nil, c.status, c.code)
	}

	// 任务列表：缺省 me + done；五个筛选的校验。
	var tp db.UsageTaskPage
	f.ok(t, "peer", "GET", "/api/stats/usage/tasks", nil, &tp)
	if tp.Total != 0 || tp.Tasks == nil {
		t.Fatalf("me tasks = %+v", tp)
	}
	f.ok(t, "root", "GET", "/api/stats/usage/tasks?scope=team&filter=stalled&idle=7", nil, &tp)
	f.want(t, "peer", "GET", "/api/stats/usage/tasks?scope=team", nil, 403, "forbidden")
	for _, path := range []string{
		"/api/stats/usage/tasks?filter=bogus",
		"/api/stats/usage/tasks?filter=created", // 必须带 user
		"/api/stats/usage/tasks?filter=collab",
		"/api/stats/usage/tasks?filter=stalled&idle=0",
		"/api/stats/usage/tasks?filter=stalled&idle=366",
		"/api/stats/usage/tasks?idle=abc",
		"/api/stats/usage/tasks?limit=500",
	} {
		f.want(t, "peer", "GET", path, nil, 400, "bad_request")
	}
}
