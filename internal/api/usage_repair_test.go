package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lumen/internal/transcript"
)

// 升级前已有的会话行，两个派生列由启动后的回填补齐：读落盘的 JSON 算压缩次数与活跃日期；
// 文件读不出来就拿行上的起止时间凑日期；完成标记保证只跑一次；扫描期间内容变过的行不碰。
func TestRepairTranscriptDerived(t *testing.T) {
	f := newCollabFixture(t)
	tr := transcript.UnifiedTranscript{V: 1, ID: "sess-backfill", Source: transcript.SourceCodex,
		Timestamp: *tsPtr("2026-12-03T10:00:00Z"),
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Timestamp: tsPtr("2026-12-02T09:00:00Z")},
			{Type: transcript.MsgCompactionSummary, Timestamp: tsPtr("2026-12-03T02:00:00Z")},
		}}
	raw, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := f.ingest(t, "owner", string(raw))
	lost, _ := f.ingest(t, "owner", plainTranscript("sess-lost", "hi", `~\x`))
	if err := os.Remove(filepath.Join(f.s.BlobDir, "transcripts", f.owner.ID, lost+".json")); err != nil {
		t.Fatal(err)
	}
	derived := func(id string) (int, string) {
		t.Helper()
		var compactions int
		var days string
		if err := f.s.DB.QueryRow(`SELECT compaction_count, active_days FROM transcripts WHERE id = ?`, id).
			Scan(&compactions, &days); err != nil {
			t.Fatal(err)
		}
		return compactions, days
	}
	reset := func() {
		t.Helper()
		if _, err := f.s.DB.Exec(`UPDATE transcripts SET compaction_count = 0, active_days = '[]'
			WHERE id IN (?, ?)`, row, lost); err != nil {
			t.Fatal(err)
		}
	}
	reset()

	n, err := f.s.RepairTranscriptDerived()
	if err != nil || n != 2 {
		t.Fatalf("first repair = %d, %v; want 2", n, err)
	}
	if compactions, days := derived(row); compactions != 1 || days != contentDays(&tr) {
		t.Errorf("backfilled row = %d, %s; want 1, %s", compactions, days, contentDays(&tr))
	}
	var created, updated int64
	if err := f.s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE id = ?`, lost).
		Scan(&created, &updated); err != nil {
		t.Fatal(err)
	}
	want := transcript.DaysJSON(transcript.InstantsDays(time.Local, created, updated))
	if compactions, days := derived(lost); compactions != 0 || days != want {
		t.Errorf("row without file = %d, %s; want 0, %s", compactions, days, want)
	}

	// 完成标记生效：再调用不扫描，也不改动数据。
	reset()
	if n, err = f.s.RepairTranscriptDerived(); err != nil || n != 0 {
		t.Fatalf("second repair = %d, %v; want 0", n, err)
	}
	if compactions, days := derived(row); compactions != 0 || days != "[]" {
		t.Errorf("second repair touched the row: %d, %s", compactions, days)
	}

	// 扫描期间行内容变过（并发入库）：sha 对不上就不写——入库已经带着新内容算好了。
	var current string
	if err := f.s.DB.QueryRow(`SELECT sha256 FROM transcripts WHERE id = ?`, row).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.repairDerivedRow(derivedRow{id: row, userID: f.owner.ID, sha: "stale-" + current}); err != nil || n != 0 {
		t.Fatalf("stale sha: wrote %d rows, %v; want 0", n, err)
	}
	if compactions, days := derived(row); compactions != 0 || days != "[]" {
		t.Errorf("stale repair touched the row: %d, %s", compactions, days)
	}

	// 标记被清掉（例如数据目录是从旧备份恢复的）：下次启动重跑，结果一样。
	if _, err := f.s.DB.Exec(`DELETE FROM app_meta WHERE key = ?`, transcriptDerivedRepairKey); err != nil {
		t.Fatal(err)
	}
	if n, err = f.s.RepairTranscriptDerived(); err != nil || n != 2 {
		t.Fatalf("repair after marker cleared = %d, %v; want 2", n, err)
	}
	if compactions, days := derived(row); compactions != 1 || days != contentDays(&tr) {
		t.Errorf("repaired again = %d, %s; want 1, %s", compactions, days, contentDays(&tr))
	}
}
