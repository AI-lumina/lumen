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

// ActiveDays 返回会话有内容的日子：消息时间戳与顶层时间戳在 loc 时区下的日期（YYYY-MM-DD），
// 去重、升序。完全没有时间信息时返回空列表。
func ActiveDays(tr *UnifiedTranscript, loc *time.Location) []string {
	seen := map[string]struct{}{}
	add := func(ts time.Time) {
		if !ts.IsZero() {
			seen[ts.In(loc).Format("2006-01-02")] = struct{}{}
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

func sortedDays(seen map[string]struct{}) []string {
	days := make([]string, 0, len(seen))
	for d := range seen {
		days = append(days, d)
	}
	sort.Strings(days)
	return days
}
