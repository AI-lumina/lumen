package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"lumen/internal/transcript"
)

// transcriptTimesRepairKey 是历史会话时间回填的完成标记（app_meta 键）。
const transcriptTimesRepairKey = "transcript_times_v1"

// RepairTranscriptTimes 一次性修正历史 transcripts 行的会话时间。
//
// 早期 ingest 把 created_at/updated_at 直接写成了入库时刻，于是历史会话补传后
// 「开始」显示成同步当天、「最后活动」也跟着重传漂移。这里按落盘的
// UnifiedTranscript 重新计算内容时间边界，回填行字段与 repos.last_activity。
//
// 完整扫描要逐份读 transcript JSON，不能每次启动都做：成功后写 app_meta 标记，
// 之后直接短路。缺失/解析失败的文件、没时间信息的会话跳过；更新时带上原时间
// 做乐观校验，避免覆盖扫描期间并发 ingest 写入的新值。
func (s *Server) RepairTranscriptTimes() (int, error) {
	if s.BlobDir == "" {
		return 0, errors.New("repair transcript times: BlobDir is empty")
	}
	var done string
	err := s.DB.QueryRow(`SELECT value FROM app_meta WHERE key=?`, transcriptTimesRepairKey).Scan(&done)
	if err == nil {
		return 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	type repairRow struct {
		id, userID       string
		created, updated int64
	}
	rows, err := s.DB.Query(`SELECT id, user_id, created_at, updated_at FROM transcripts`)
	if err != nil {
		return 0, err
	}
	var all []repairRow
	for rows.Next() {
		var r repairRow
		if err := rows.Scan(&r.id, &r.userID, &r.created, &r.updated); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	changed, skipped := 0, 0
	type pendingTimeUpdate struct {
		startMs, lastMs int64
		r               repairRow
	}
	flushBatch := func(batch []pendingTimeUpdate) error {
		if len(batch) == 0 {
			return nil
		}
		tx, err := s.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		stmt, err := tx.Prepare(`UPDATE transcripts SET created_at=?, updated_at=?
			WHERE id=? AND created_at=? AND updated_at=?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, item := range batch {
			res, err := stmt.Exec(item.startMs, item.lastMs, item.r.id, item.r.created, item.r.updated)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed++
			}
		}
		return tx.Commit()
	}

	const batchSize = 200
	batch := make([]pendingTimeUpdate, 0, batchSize)
	for _, r := range all {
		data, err := os.ReadFile(filepath.Join(s.BlobDir, "transcripts", r.userID, r.id+".json"))
		if err != nil {
			skipped++
			continue
		}
		tr, err := transcript.ParseLightMeta(data)
		if err != nil {
			skipped++
			continue
		}
		start, last := tr.SessionTimes()
		if start.IsZero() || last.IsZero() {
			skipped++
			continue
		}
		startMs, lastMs := start.UnixMilli(), last.UnixMilli()
		if startMs == r.created && lastMs == r.updated {
			continue
		}
		batch = append(batch, pendingTimeUpdate{startMs: startMs, lastMs: lastMs, r: r})
		if len(batch) >= batchSize {
			if err := flushBatch(batch); err != nil {
				return changed, err
			}
			batch = batch[:0]
		}
	}
	if err := flushBatch(batch); err != nil {
		return changed, err
	}

	// 行时间修正后按会话重算仓库的最后活动；没有会话的仓库保持原值。
	if _, err := s.DB.Exec(`UPDATE repos SET last_activity=(
			SELECT MAX(t.updated_at) FROM transcripts t WHERE t.repo_id = repos.id)
		WHERE EXISTS (SELECT 1 FROM transcripts t WHERE t.repo_id = repos.id)`); err != nil {
		return changed, err
	}
	if _, err := s.DB.Exec(`INSERT INTO app_meta (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		transcriptTimesRepairKey, fmt.Sprintf("%d", time.Now().Unix())); err != nil {
		return changed, err
	}
	if len(all) > 0 {
		log.Printf("transcript times repair: %d/%d rows corrected (%d unreadable/skipped)",
			changed, len(all), skipped)
	}
	return changed, nil
}
