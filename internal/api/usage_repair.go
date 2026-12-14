package api

import (
	"database/sql"
	"encoding/json"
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

// derivedRow 是回填开始时拍下的行快照：sha 用来做乐观校验，起止时间是文件读不出来时的退化值。
type derivedRow struct {
	id, userID, sha  string
	created, updated int64
}

// RepairTranscriptDerived 一次性回填 transcripts 的两个派生列（compaction_count、active_days）。
//
// 这两列从会话内容里算，入库时写；升级前已有的行缺省是 0 和 []，由这里按落盘的
// UnifiedTranscript 补齐（统计页的「活跃天数」「反复压缩」靠它们）。与 RepairTranscriptTimes
// 同一套做法：逐份读 JSON，不能每次启动都做——成功后写 app_meta 标记，之后直接短路。
//
// 文件缺失、解析失败的行不跳过：active_days 退化成行上起止时间所在的日期，免得这些行的
// 活跃天数凭空是 0。更新带 sha 乐观校验：扫描期间行内容变过的，并发入库已经带着新内容
// 算好了，不去覆盖。返回写了多少行；中途出错不写标记，下次启动重跑。
func (s *Server) RepairTranscriptDerived() (int, error) {
	if s.BlobDir == "" {
		return 0, errors.New("repair transcript derived: BlobDir is empty")
	}
	var done string
	err := s.DB.QueryRow(`SELECT value FROM app_meta WHERE key=?`, transcriptDerivedRepairKey).Scan(&done)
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
	for _, r := range all {
		n, err := s.repairDerivedRow(r)
		if err != nil {
			return changed, err
		}
		if n > 0 {
			changed++
		} else {
			stale++
		}
	}

	if _, err := s.DB.Exec(`INSERT INTO app_meta (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		transcriptDerivedRepairKey, fmt.Sprintf("%d", time.Now().Unix())); err != nil {
		return changed, err
	}
	if len(all) > 0 {
		log.Printf("transcript derived repair: %d/%d rows filled (%d changed during the scan)",
			changed, len(all), stale)
	}
	return changed, nil
}

// repairDerivedRow 回填一行，返回写了几行（0 = 行内容在扫描期间变过）。
func (s *Server) repairDerivedRow(r derivedRow) (int, error) {
	compactions := 0
	var days []string
	data, err := os.ReadFile(filepath.Join(s.BlobDir, "transcripts", r.userID, r.id+".json"))
	if err == nil {
		var tr transcript.UnifiedTranscript
		if json.Unmarshal(data, &tr) == nil {
			compactions = transcript.CompactionCount(&tr)
			days = transcript.ActiveDays(&tr, time.Local)
		}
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
