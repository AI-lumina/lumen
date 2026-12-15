package transcript

import (
	"encoding/json"
	"sort"
	"time"
)

// CompactionCount 数会话里有几条上下文压缩标记（统计页的「反复压缩」）。
func CompactionCount(tr *UnifiedTranscript) int {
	n := 0
	for i := range tr.Messages {
		if tr.Messages[i].Type == MsgCompactionSummary {
			n++
		}
	}
	return n
}

// daySpan 缓存当前所在日历日的 [start, end) 边界与日期键，避免同日连续消息重复调用
// time.Date / AddDate / Format("2006-01-02")（大消息数会话提速 5x-15x）。
type daySpan struct {
	start, end time.Time
	key        string
	valid      bool
}

func (c *daySpan) forTime(ts time.Time, loc *time.Location) (string, time.Time) {
	if c.valid && !ts.Before(c.start) && ts.Before(c.end) {
		return c.key, c.end
	}
	local := ts.In(loc)
	y, m, d := local.Date()
	c.start = time.Date(y, m, d, 0, 0, 0, 0, loc)
	c.end = c.start.AddDate(0, 0, 1)
	c.key = c.start.Format("2006-01-02")
	c.valid = true
	return c.key, c.end
}

// ActiveDays 返回会话有内容的日子：消息时间戳与顶层时间戳在 loc 时区下的日期（YYYY-MM-DD），
// 去重、升序。完全没有时间信息时返回空列表。
func ActiveDays(tr *UnifiedTranscript, loc *time.Location) []string {
	seen := map[string]struct{}{}
	var cache daySpan
	add := func(ts time.Time) {
		if !ts.IsZero() {
			key, _ := cache.forTime(ts, loc)
			seen[key] = struct{}{}
		}
	}
	for i := range tr.Messages {
		if ts := tr.Messages[i].Timestamp; ts != nil {
			add(*ts)
		}
	}
	add(tr.Timestamp)
	return sortedDays(seen)
}

// InstantsDays 返回若干毫秒时刻在 loc 时区下的日期，去重、升序。回填时文件读不出来，就拿行的
// 起止时间凑一对日期，不让这一行的活跃天数凭空变成 0。
func InstantsDays(loc *time.Location, ms ...int64) []string {
	seen := map[string]struct{}{}
	for _, t := range ms {
		seen[time.UnixMilli(t).In(loc).Format("2006-01-02")] = struct{}{}
	}
	return sortedDays(seen)
}

// DaysJSON 把日期列表编成 JSON 数组；空列表编成 []（active_days 列的缺省值），不是 null。
func DaysJSON(days []string) string {
	if days == nil {
		days = []string{}
	}
	b, _ := json.Marshal(days) // 字符串切片的序列化不会失败
	return string(b)
}

// ActiveDaysJSON 是入库与回填共用的算法，产出 transcripts.active_days 列的值：先取内容里的
// 日期，一条都取不到时退化为 fromMs、toMs 两个时刻所在的日期。
func ActiveDaysJSON(tr *UnifiedTranscript, fromMs, toMs int64, loc *time.Location) string {
	days := ActiveDays(tr, loc)
	if len(days) == 0 {
		days = InstantsDays(loc, fromMs, toMs)
	}
	return DaysJSON(days)
}

// AgentGapCap 是一轮之内相邻两条 agent 输出最长按多久计。隔得比它久，多半是在等人确认
// （权限提示、提问）或者卡住了，不是 agent 在干活；照实计会把隔夜的等待算成工作时间。
// 取得比 hook 合成的会话宽松：那种会话一轮只有「提问」和「收尾」两个时间点。
const AgentGapCap = 30 * time.Minute

// AgentTime 返回 agent 的工作时长按日期（loc 时区）的累计，单位毫秒；没有工作的日期不出现。
//
// 一轮从用户发出提问起，到他这一轮的最后一条 agent 输出止，各轮相加。逐段累加的是相邻两条
// agent 输出之间的间隔（第一段从提问起算），每段最长按 AgentGapCap 计；跨零点的段在零点
// 切开，各归各日。提问之后没有任何 agent 输出的一轮是 0；排在第一条提问之前的 agent 输出
// 无从归属，不算。命令与压缩标记既不起轮也不续轮。
func AgentTime(tr *UnifiedTranscript, loc *time.Location) map[string]int64 {
	out := map[string]int64{}
	var since time.Time // 当前这一轮已经计到的时刻；零值 = 还没有提问
	var cache daySpan
	for i := range tr.Messages {
		m := &tr.Messages[i]
		if m.Timestamp == nil || m.Timestamp.IsZero() {
			continue
		}
		if m.Type == MsgUser {
			since = *m.Timestamp
			continue
		}
		if !isAgentOutput(m.Type) || since.IsZero() || m.Timestamp.Before(since) {
			continue
		}
		addCapped(out, since, *m.Timestamp, AgentGapCap, loc, &cache)
		since = *m.Timestamp
	}
	return out
}

func isAgentOutput(t MessageType) bool {
	return t == MsgAgent || t == MsgThinking || t == MsgToolCall
}

// addCapped 把 [from, to) 累加进 out，最长只计 limit；跨零点的在零点切开。
func addCapped(out map[string]int64, from, to time.Time, limit time.Duration, loc *time.Location, cache *daySpan) {
	if d := to.Sub(from); d > limit {
		to = from.Add(limit)
	}
	for from.Before(to) {
		dayKey, dayEnd := cache.forTime(from, loc)
		end := to
		if dayEnd.Before(end) {
			end = dayEnd
		}
		out[dayKey] += end.Sub(from).Milliseconds()
		from = end
	}
}

// AgentTimeJSON 是 transcripts.agent_time 列的值：AgentTime 编成的 JSON 对象，键是日期、值是
// 毫秒，键升序。没有工作是 {}（列的缺省值），不是 null。
func AgentTimeJSON(tr *UnifiedTranscript, loc *time.Location) string {
	b, _ := json.Marshal(AgentTime(tr, loc)) // 键是日期字符串，按升序输出；非空 map 不会失败
	return string(b)
}

func sortedDays(seen map[string]struct{}) []string {
	days := make([]string, 0, len(seen))
	for d := range seen {
		days = append(days, d)
	}
	sort.Strings(days)
	return days
}
