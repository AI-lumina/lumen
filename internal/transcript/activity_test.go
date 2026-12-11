package transcript

import (
	"testing"
	"time"
)

// 东八区：日期边界落在 UTC 的 16:00，能测出「按哪个时区取日期」。
var cst = time.FixedZone("CST", 8*3600)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	t = t.In(cst)
	return &t
}

func TestCompactionCount(t *testing.T) {
	tr := &UnifiedTranscript{Messages: []Message{
		{Type: MsgUser}, {Type: MsgCompactionSummary}, {Type: MsgAgent}, {Type: MsgCompactionSummary},
	}}
	if got := CompactionCount(tr); got != 2 {
		t.Errorf("CompactionCount = %d, want 2", got)
	}
	if got := CompactionCount(&UnifiedTranscript{}); got != 0 {
		t.Errorf("empty transcript: CompactionCount = %d, want 0", got)
	}
}

func TestActiveDays(t *testing.T) {
	// 去重、升序；并入顶层时间戳；UTC 的 17:30 在东八区已经是第二天。
	tr := &UnifiedTranscript{
		Timestamp: *at("2026-12-12T01:00:00Z"), // 东八区 12-12 09:00
		Messages: []Message{
			{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},  // 12-10 09:00
			{Type: MsgAgent, Timestamp: at("2026-12-10T09:00:00Z")}, // 12-10 17:00，同一天
			{Type: MsgUser, Timestamp: at("2026-12-10T17:30:00Z")},  // 12-11 01:30
			{Type: MsgAgent}, // 没有时间戳
		},
	}
	got := ActiveDays(tr, cst)
	want := []string{"2026-12-10", "2026-12-11", "2026-12-12"}
	if len(got) != len(want) {
		t.Fatalf("ActiveDays = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ActiveDays[%d] = %s, want %s", i, got[i], want[i])
		}
	}
	// 同一组时间戳换一个时区，日期可以不同：UTC-10 下第一条落在 12-09。
	if got := ActiveDays(&UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},
	}}, time.FixedZone("HST", -10*3600)); got[0] != "2026-12-09" {
		t.Errorf("ActiveDays in UTC-10 = %v, want first day 2026-12-09", got)
	}
}

func TestActiveDaysWithoutTimestamps(t *testing.T) {
	if got := ActiveDays(&UnifiedTranscript{}, cst); len(got) != 0 {
		t.Errorf("no time info at all: ActiveDays = %v, want empty", got)
	}
}

func TestActiveDaysJSON(t *testing.T) {
	a, _ := time.Parse(time.RFC3339, "2026-12-09T20:00:00Z") // 东八区 12-10 04:00
	b, _ := time.Parse(time.RFC3339, "2026-12-11T20:00:00Z") // 东八区 12-12 04:00
	// 没有任何时间信息：退化成起止两个时刻所在的日期。
	got := ActiveDaysJSON(&UnifiedTranscript{}, a.UnixMilli(), b.UnixMilli(), cst)
	if want := `["2026-12-10","2026-12-12"]`; got != want {
		t.Errorf("fallback = %s, want %s", got, want)
	}
	// 起止是同一时刻：只有一个日期。
	if got := ActiveDaysJSON(&UnifiedTranscript{}, a.UnixMilli(), a.UnixMilli(), cst); got != `["2026-12-10"]` {
		t.Errorf("same instant = %s, want [\"2026-12-10\"]", got)
	}
	// 有内容日期时不用退化值。
	tr := &UnifiedTranscript{Messages: []Message{{Type: MsgUser, Timestamp: at("2026-12-01T01:00:00Z")}}}
	if got := ActiveDaysJSON(tr, a.UnixMilli(), b.UnixMilli(), cst); got != `["2026-12-01"]` {
		t.Errorf("content days = %s, want [\"2026-12-01\"]", got)
	}
	// 空列表编成 []，不是 null——这是列的缺省值，查询靠它判断。
	if got := DaysJSON(nil); got != "[]" {
		t.Errorf("DaysJSON(nil) = %s, want []", got)
	}
}
