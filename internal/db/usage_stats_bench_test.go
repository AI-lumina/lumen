package db

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkUsageOverviewScale 在 10,000 条历史会话（跨 365 天）下对比：
// - OldFullTableJsonEach：模拟优化前 3 次全表 transcripts + json_each 扫描
// - NewDailyActivityOverview：优化后完整 UsageOverview（物化日表索引范围查 + 合并扫表）
func BenchmarkUsageOverviewScale(b *testing.B) {
	d, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { d.Close() })

	admin, err := d.CreateUser(CreateUserParams{Username: "admin", DisplayName: "Admin"})
	if err != nil {
		b.Fatal(err)
	}
	users := make([]string, 20)
	users[0] = admin.ID
	for i := 1; i < len(users); i++ {
		u, err := d.CreateUser(CreateUserParams{Username: fmt.Sprintf("u%02d", i), DisplayName: fmt.Sprintf("User %d", i)})
		if err != nil {
			b.Fatal(err)
		}
		users[i] = u.ID
	}

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	const totalRows = 10000

	tx, err := d.Begin()
	if err != nil {
		b.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO transcripts
		(id, user_id, transcript_id, source, sha256, cwd, message_count, tool_count, user_msg_count,
		 lines_added, lines_removed, compaction_count, active_days, created_at, updated_at, agent_time)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < totalRows; i++ {
		daysAgo := i % 365
		ts := now.AddDate(0, 0, -daysAgo)
		dayStr := ts.Format("2006-01-02")
		ms := ts.UnixMilli()
		id := fmt.Sprintf("t%06d", i)
		uid := users[i%len(users)]
		daysJSON := fmt.Sprintf(`["%s"]`, dayStr)
		agentJSON := fmt.Sprintf(`{"%s":%d}`, dayStr, 120000+(i%60)*1000)
		if _, err := stmt.Exec(id, uid, "tid-"+id, "claude-code", "sha-"+id, "/repo/app",
			30+(i%180), 20+(i%100), 10+(i%20), 80, 30, i%3, daysJSON, ms, ms+600000, agentJSON); err != nil {
			b.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}

	scope := &UsageScope{Kind: "team", UserID: admin.ID}
	w := NewUsageWindow(7, now)
	fromDay, toDay := usageDay(w.From), usageDay(w.To)

	b.Run("NewUsageOverview_10kHistory_7d", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ov, err := d.UsageOverview(scope, w)
			if err != nil || ov.Team == nil {
				b.Fatalf("UsageOverview: %v", err)
			}
		}
	})

	b.Run("NewDailyStatsOnly_10kHistory_7d", func(b *testing.B) {
		bs, unit := usageTrendBuckets(w)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, _, err := d.usageDailyStats(scope, w, bs, unit); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Legacy3xJsonEach_10kHistory_7d", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows1, err := d.Query(`SELECT t.user_id, j.value FROM transcripts t, json_each(t.active_days) j
				WHERE j.value >= ? AND j.value <= ? GROUP BY t.user_id, j.value`, fromDay, toDay)
			if err != nil {
				b.Fatal(err)
			}
			for rows1.Next() {
				var a, c string
				_ = rows1.Scan(&a, &c)
			}
			rows1.Close()

			rows2, err := d.Query(`SELECT t.id, j.value FROM transcripts t, json_each(t.active_days) j
				WHERE j.value >= ? AND j.value <= ?`, fromDay, toDay)
			if err != nil {
				b.Fatal(err)
			}
			for rows2.Next() {
				var a, c string
				_ = rows2.Scan(&a, &c)
			}
			rows2.Close()

			rows3, err := d.Query(`SELECT j.key, j.value FROM transcripts t, json_each(t.agent_time) j
				WHERE j.key >= ? AND j.key <= ?`, fromDay, toDay)
			if err != nil {
				b.Fatal(err)
			}
			for rows3.Next() {
				var a string
				var ms int64
				_ = rows3.Scan(&a, &ms)
			}
			rows3.Close()
		}
	})
}
