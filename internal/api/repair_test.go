package api

import (
	"testing"
	"time"
)

func TestRepairTranscriptTimes(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, tsrv, "alice", "pw123456")

	raw := `{"v":1,"id":"sess-repair","source":"codex","timestamp":"2026-11-19T10:30:00Z",
	"git":{"repo":"github.com/o/r","branch":"main"},"cwd":"~/x",
	"tokenUsage":{},"messages":[
		{"type":"user","text":"hi","timestamp":"2026-11-19T10:00:00Z"},
		{"type":"agent","text":"ok","timestamp":"2026-11-19T10:20:00Z"}]}`
	body, ctype := ingestBody(t, raw, "")
	resp := postIngest(t, tsrv.URL, token, body, ctype)
	resp.Body.Close()

	wantStart, wantLast := mustMillis(t, "2026-11-19T10:00:00Z"), mustMillis(t, "2026-11-19T10:30:00Z")
	// 模拟修复前的历史行：时间都是入库时刻。
	legacy := time.Now().UnixMilli()
	if _, err := s.DB.Exec(`UPDATE transcripts SET created_at=?, updated_at=? WHERE transcript_id='sess-repair'`,
		legacy, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE repos SET last_activity=? WHERE repo='github.com/o/r'`, legacy); err != nil {
		t.Fatal(err)
	}

	n, err := s.RepairTranscriptTimes()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("repaired = %d, want 1", n)
	}
	var gotStart, gotLast, repoActivity int64
	if err := s.DB.QueryRow(`SELECT created_at, updated_at FROM transcripts WHERE transcript_id='sess-repair'`).
		Scan(&gotStart, &gotLast); err != nil {
		t.Fatal(err)
	}
	if gotStart != wantStart || gotLast != wantLast {
		t.Fatalf("times = %d..%d, want %d..%d", gotStart, gotLast, wantStart, wantLast)
	}
	if err := s.DB.QueryRow(`SELECT last_activity FROM repos WHERE repo='github.com/o/r'`).
		Scan(&repoActivity); err != nil {
		t.Fatal(err)
	}
	if repoActivity != wantLast {
		t.Fatalf("repo last_activity = %d, want %d", repoActivity, wantLast)
	}

	// app_meta 标记生效：再次调用不再扫描，也不会改动数据。
	if _, err := s.DB.Exec(`UPDATE transcripts SET created_at=?, updated_at=? WHERE transcript_id='sess-repair'`,
		legacy, legacy); err != nil {
		t.Fatal(err)
	}
	n, err = s.RepairTranscriptTimes()
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("second repair = %d, want 0", n)
	}
	if err := s.DB.QueryRow(`SELECT created_at FROM transcripts WHERE transcript_id='sess-repair'`).
		Scan(&gotStart); err != nil {
		t.Fatal(err)
	}
	if gotStart != legacy {
		t.Fatalf("second repair touched row: created_at = %d, want %d", gotStart, legacy)
	}
}
