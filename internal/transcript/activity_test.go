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

const minute = int64(time.Minute / time.Millisecond)

func TestAgentTime(t *testing.T) {
	// 两轮：09:00–09:10 与 11:00–11:03。中间等用户的那一段不算。
	tr := &UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},     // 09:00
		{Type: MsgThinking, Timestamp: at("2026-12-10T01:05:00Z")}, // 09:05
		{Type: MsgToolCall, Timestamp: at("2026-12-10T01:10:00Z")}, // 09:10
		{Type: MsgUser, Timestamp: at("2026-12-10T03:00:00Z")},     // 11:00
		{Type: MsgAgent, Timestamp: at("2026-12-10T03:03:00Z")},    // 11:03
	}}
	if got := AgentTime(tr, cst); len(got) != 1 || got["2026-12-10"] != 13*minute {
		t.Errorf("two turns = %v, want 13 minutes on 12-10", got)
	}

	// 跨零点：23:50–00:10 的 20 分钟，前后两天各 10 分钟。
	tr = &UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-10T15:50:00Z")},  // 23:50
		{Type: MsgAgent, Timestamp: at("2026-12-10T16:10:00Z")}, // 次日 00:10
	}}
	if got := AgentTime(tr, cst); len(got) != 2 || got["2026-12-10"] != 10*minute || got["2026-12-11"] != 10*minute {
		t.Errorf("across midnight = %v, want 10 minutes on each day", got)
	}

	// 轮内隔了 15 个小时（多半是等人确认留到了第二天）：这一段最长按 AgentGapCap 计，
	// 前面那 1 分钟照算。
	tr = &UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-10T10:00:00Z")},     // 18:00
		{Type: MsgToolCall, Timestamp: at("2026-12-10T10:01:00Z")}, // 18:01
		{Type: MsgAgent, Timestamp: at("2026-12-11T01:01:00Z")},    // 次日 09:01
	}}
	if want := int64(AgentGapCap / time.Millisecond); AgentTime(tr, cst)["2026-12-10"] != minute+want {
		t.Errorf("overnight wait = %v, want 1 minute + the gap cap on 12-10", AgentTime(tr, cst))
	}

	// 只有提问、没有 agent 输出的一轮是 0；排在第一条提问之前的输出不算；命令与压缩标记不续轮；
	// 没有时间戳的消息跳过；早于这一轮已计到的时刻的输出不认（不会算出负数，也不重复计）。
	tr = &UnifiedTranscript{Messages: []Message{
		{Type: MsgAgent, Timestamp: at("2026-12-10T01:00:00Z")}, // 没有提问在前
		{Type: MsgUser, Timestamp: at("2026-12-10T01:10:00Z")},  // 09:10
		{Type: MsgAgent}, // 没有时间戳
		{Type: MsgAgent, Timestamp: at("2026-12-10T01:20:00Z")},   // 09:20：这一轮 10 分钟
		{Type: MsgAgent, Timestamp: at("2026-12-10T01:15:00Z")},   // 倒流到 09:15
		{Type: MsgCommand, Timestamp: at("2026-12-10T01:40:00Z")}, // 09:40 的斜杠命令
		{Type: MsgCompactionSummary, Timestamp: at("2026-12-10T01:50:00Z")},
		{Type: MsgUser, Timestamp: at("2026-12-10T02:00:00Z")}, // 10:00 提问后没有输出
	}}
	if got := AgentTime(tr, cst); len(got) != 1 || got["2026-12-10"] != 10*minute {
		t.Errorf("edges = %v, want 10 minutes on 12-10", got)
	}

	// 没有任何时间信息：空的 JSON 对象，不是 null。
	if got := AgentTimeJSON(&UnifiedTranscript{}, cst); got != "{}" {
		t.Errorf("no time info = %s, want {}", got)
	}
	// 值是毫秒，键升序。两轮故意不按时间先后给：每一轮都从它自己的提问起算，输出不跟着输入的
	// 先后乱。
	if got := AgentTimeJSON(&UnifiedTranscript{Messages: []Message{
		{Type: MsgUser, Timestamp: at("2026-12-11T01:00:00Z")},
		{Type: MsgAgent, Timestamp: at("2026-12-11T01:01:00Z")},
		{Type: MsgUser, Timestamp: at("2026-12-10T01:00:00Z")},
		{Type: MsgAgent, Timestamp: at("2026-12-10T01:02:00Z")},
	}}, cst); got != `{"2026-12-10":120000,"2026-12-11":60000}` {
		t.Errorf("AgentTimeJSON = %s", got)
	}
}
