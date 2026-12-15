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

// transcriptDerivedRepairKey 是压缩次数 / 活跃日期回填的完成标记（app_meta 键）。
const transcriptDerivedRepairKey = "transcript_derived_v1"

// transcriptAgentTimeRepairKey 是 agent 工作时长回填的完成标记。与上面分开记：那一列早已
// 回填完的库，这一列是新加的，还得再扫一遍。
const transcriptAgentTimeRepairKey = "transcript_agent_time_v1"

// derivedRow 是回填开始时拍下的行快照：sha 用来做乐观校验，起止时间是文件读不出来时的退化值。
type derivedRow struct {
	id, userID, sha  string
	created, updated int64
}

// RepairTranscriptDerived 一次性回填 transcripts 的两个派生列（compaction_count、active_days）。
//
// 这两列从会话内容里算，入库时写；升级前已有的行缺省是 0 和 []，由这里按落盘的
// UnifiedTranscript 补齐（统计页的「活跃天数」「反复压缩」靠它们）。
//
// 文件缺失、解析失败的行不跳过：active_days 退化成行上起止时间所在的日期，免得这些行的
// 活跃天数凭空是 0。返回写了多少行；做法见 repairTranscripts。
func (s *Server) RepairTranscriptDerived() (int, error) {
	return s.repairTranscripts(transcriptDerivedRepairKey, "transcript derived",
		`UPDATE transcripts SET compaction_count=?, active_days=? WHERE id=? AND sha256=?`,
		func(r derivedRow) []any {
			compactions := 0
			var days []string
			if tr, ok := s.readTranscriptLight(r); ok {
				compactions = transcript.CompactionCount(tr)
				days = transcript.ActiveDays(tr, time.Local)
			}
			if len(days) == 0 {
				days = transcript.InstantsDays(time.Local, r.created, r.updated)
			}
			return []any{compactions, transcript.DaysJSON(days), r.id, r.sha}
		})
}

// RepairTranscriptAgentTime 一次性回填 transcripts.agent_time（统计页趋势图的「agent 累计
// 工作时间」）。入库时写；升级前已有的行缺省是 {}，由这里按落盘的 UnifiedTranscript 补齐。
//
// 文件缺失、解析失败的行写 {}：没有内容就无从算起。回填跑完之前，趋势图里的工作时间偏小。
// 返回写了多少行；做法见 repairTranscripts。
func (s *Server) RepairTranscriptAgentTime() (int, error) {
	return s.repairTranscripts(transcriptAgentTimeRepairKey, "transcript agent time",
		`UPDATE transcripts SET agent_time=? WHERE id=? AND sha256=?`,
		func(r derivedRow) []any {
			value := "{}"
			if tr, ok := s.readTranscriptLight(r); ok {
				value = transcript.AgentTimeJSON(tr, time.Local)
			}
			return []any{value, r.id, r.sha}
		})
}

// repairTranscripts 是派生列回填共用的骨架：轻量反序列化（跳过大文本字段）+ 每 200 行打包
// 一个写事务批量提交，消除逐行独立写锁风暴。成功后写 app_meta 标记，之后直接短路。
func (s *Server) repairTranscripts(marker, name, updateSQL string, buildArgs func(derivedRow) []any) (int, error) {
	if s.BlobDir == "" {
		return 0, fmt.Errorf("repair %s: BlobDir is empty", name)
	}
	var done string
	err := s.DB.QueryRow(`SELECT value FROM app_meta WHERE key=?`, marker).Scan(&done)
	if err == nil {
		return 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	rows, err := s.DB.Query(`SELECT id, user_id, sha256, created_at, updated_at FROM transcripts`)
	if err != nil {
		return 0, err
	}
	var all []derivedRow
	for rows.Next() {
		var r derivedRow
		if err := rows.Scan(&r.id, &r.userID, &r.sha, &r.created, &r.updated); err != nil {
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

	changed, stale := 0, 0
	const batchSize = 200
	for start := 0; start < len(all); start += batchSize {
		end := min(start+batchSize, len(all))
		// 先在写事务外完成磁盘读取与轻量 JSON 解析，事务内仅做纯 SQL 批量更新。
		batchArgs := make([][]any, end-start)
		for i, r := range all[start:end] {
			batchArgs[i] = buildArgs(r)
		}
		tx, err := s.DB.Begin()
		if err != nil {
			return changed, err
		}
		stmt, err := tx.Prepare(updateSQL)
		if err != nil {
			tx.Rollback()
			return changed, err
		}
		for _, args := range batchArgs {
			res, err := stmt.Exec(args...)
			if err != nil {
				stmt.Close()
				tx.Rollback()
				return changed, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed++
			} else {
				stale++
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return changed, err
		}
	}

	if _, err := s.DB.Exec(`INSERT INTO app_meta (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		marker, fmt.Sprintf("%d", time.Now().Unix())); err != nil {
		return changed, err
	}
	if len(all) > 0 {
		log.Printf("%s repair: %d/%d rows filled (%d changed during the scan)",
			name, changed, len(all), stale)
	}
	return changed, nil
}

// repairDerivedRow 回填单行压缩次数与活跃日期（供测试与单行回填调用）。
func (s *Server) repairDerivedRow(r derivedRow) (int, error) {
	compactions := 0
	var days []string
	if tr, ok := s.readTranscriptLight(r); ok {
		compactions = transcript.CompactionCount(tr)
		days = transcript.ActiveDays(tr, time.Local)
	}
	if len(days) == 0 {
		days = transcript.InstantsDays(time.Local, r.created, r.updated)
	}
	res, err := s.DB.Exec(`UPDATE transcripts SET compaction_count=?, active_days=?
		WHERE id=? AND sha256=?`, compactions, transcript.DaysJSON(days), r.id, r.sha)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// repairAgentTimeRow 回填单行 agent 工作时长（供测试与单行回填调用）。
func (s *Server) repairAgentTimeRow(r derivedRow) (int, error) {
	value := "{}"
	if tr, ok := s.readTranscriptLight(r); ok {
		value = transcript.AgentTimeJSON(tr, time.Local)
	}
	res, err := s.DB.Exec(`UPDATE transcripts SET agent_time=? WHERE id=? AND sha256=?`,
		value, r.id, r.sha)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// readTranscriptLight 仅读取并解析落盘 UnifiedTranscript 的时间与消息类型，跳过大文本字段。
func (s *Server) readTranscriptLight(r derivedRow) (*transcript.UnifiedTranscript, bool) {
	data, err := os.ReadFile(filepath.Join(s.BlobDir, "transcripts", r.userID, r.id+".json"))
	if err != nil {
		return nil, false
	}
	tr, err := transcript.ParseLightMeta(data)
	if err != nil {
		return nil, false
	}
	return tr, true
}
