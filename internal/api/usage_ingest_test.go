package api

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func tsPtr(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// contentDays 是入库算法的期望值：消息时间戳与顶层时间戳在服务器时区下的日期，去重、升序、
// 编成 JSON——与 transcript.ActiveDaysJSON 的「有内容日期」分支同一个口径。
func contentDays(tr *transcript.UnifiedTranscript) string {
	seen := map[string]struct{}{}
	add := func(ts time.Time) {
		if !ts.IsZero() {
			seen[ts.In(time.Local).Format("2006-01-02")] = struct{}{}
		}
	}
	for i := range tr.Messages {
		if ts := tr.Messages[i].Timestamp; ts != nil {
			add(*ts)
		}
	}
	add(tr.Timestamp)
	days := []string{}
	for d := range seen {
		days = append(days, d)
	}
	sort.Strings(days)
	b, _ := json.Marshal(days)
	return string(b)
}

// 入库时顺手算好统计页要用的两列：压缩次数、有内容的日期（服务器时区）。新建和内容变了
// 的重传（updated）都写，两列跟着内容走。
func TestIngestWritesDerivedColumns(t *testing.T) {
	f := newCollabFixture(t)
	tr := transcript.UnifiedTranscript{V: 1, ID: "sess-derived", Source: transcript.SourceCodex,
		Timestamp: *tsPtr("2026-12-03T10:00:00Z"),
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Text: "先看看", Timestamp: tsPtr("2026-12-02T09:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-02T12:00:00Z")},
			{Type: transcript.MsgUser, Text: "继续", Timestamp: tsPtr("2026-12-03T01:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-03T02:00:00Z")},
		}}
	raw := func(tr transcript.UnifiedTranscript) string {
		b, err := json.Marshal(tr)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	derived := func(row string) (int, string) {
		t.Helper()
		var compactions int
		var days string
		if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, row).
			Scan(&compactions, &days); err != nil {
			t.Fatal(err)
		}
		return compactions, days
	}
	check := func(step string, row string, wantCompactions int, tr transcript.UnifiedTranscript) {
		t.Helper()
		compactions, days := derived(row)
		if compactions != wantCompactions || days != contentDays(&tr) {
			t.Fatalf("%s: derived = %d, %s; want %d, %s", step, compactions, days, wantCompactions, contentDays(&tr))
		}
	}

	row, status := f.ingest(t, "owner", raw(tr))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	check("created", row, 2, tr)

	tr.Messages = tr.Messages[1:] // 少一条用户消息（也少了一个日期），压缩还是 2 条
	if _, status = f.ingest(t, "owner", raw(tr)); status != "updated" {
		t.Fatalf("second upload status = %q", status)
	}
	check("updated", row, 2, tr)

	tr.Messages = tr.Messages[1:] // 再少一条压缩
	if _, status = f.ingest(t, "owner", raw(tr)); status != "updated" {
		t.Fatalf("third upload status = %q", status)
	}
	check("updated again", row, 1, tr)
}

// 完全没有时间信息的会话：活跃日期退化成起止时刻所在的日期（入库时起止都是现在），不会留下 []。
func TestIngestDerivedColumnsWithoutTimestamps(t *testing.T) {
	f := newCollabFixture(t)
	row, _ := f.ingest(t, "owner", `{"v":1,"id":"sess-notime","source":"codex","messages":[]}`)
	var compactions int
	var days string
	if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, row).
		Scan(&compactions, &days); err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(time.Local).Format("2006-01-02")
	if compactions != 0 || days != `["`+today+`"]` {
		t.Fatalf("derived = %d, %s; want 0, [%s]", compactions, days, today)
	}
	// 没有 agent 输出，也就没有工作时间：{}，不是 null。
	if got := agentTimeOf(t, f, row); got != "{}" {
		t.Fatalf("agent_time = %s, want {}", got)
	}
}

// agent 工作时长（agent_time）同样是入库时从内容里算：新建和内容变了的重传都写，跟着内容走。
// 时间取在 UTC 的上午，服务器落在哪个常见时区，这一天都是 12-02。
func TestIngestWritesAgentTime(t *testing.T) {
	f := newCollabFixture(t)
	tr := transcript.UnifiedTranscript{V: 1, ID: "sess-agent-time", Source: transcript.SourceClaudeCode,
		Timestamp: *tsPtr("2026-12-02T04:10:00Z"),
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Text: "看看", Timestamp: tsPtr("2026-12-02T04:00:00Z")},
			{Type: transcript.MsgToolCall, Timestamp: tsPtr("2026-12-02T04:05:00Z")},
			{Type: transcript.MsgAgent, Text: "好了", Timestamp: tsPtr("2026-12-02T04:10:00Z")},
		}}
	raw := func(tr transcript.UnifiedTranscript) string {
		b, err := json.Marshal(tr) // 这个结构体的序列化不会失败
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	row, status := f.ingest(t, "owner", raw(tr))
	if status != "created" {
		t.Fatalf("status = %q", status)
	}
	if got := agentTimeOf(t, f, row); got != `{"2026-12-02":600000}` {
		t.Fatalf("created: agent_time = %s, want 10 minutes on 12-02", got)
	}

	tr.Messages = tr.Messages[:2] // 收尾那条没了：这一轮到 04:05 为止
	if _, status = f.ingest(t, "owner", raw(tr)); status != "updated" {
		t.Fatalf("second upload status = %q", status)
	}
	if got := agentTimeOf(t, f, row); got != `{"2026-12-02":300000}` {
		t.Fatalf("updated: agent_time = %s, want 5 minutes on 12-02", got)
	}
}

func agentTimeOf(t *testing.T, f *collabFixture, row string) string {
	t.Helper()
	var v string
	if err := f.s.DB.QueryRow(`SELECT agent_time FROM transcripts WHERE id = ?`, row).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}
