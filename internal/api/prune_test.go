package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func authedPostJSON(t *testing.T, ts *httptest.Server, token, path string, body any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data := make([]byte, 0, 1024)
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		data = append(data, buf[:n]...)
		if rerr != nil {
			break
		}
	}
	return resp.StatusCode, string(data)
}

func transcriptIDOf(t *testing.T, s *Server, rowID string) string {
	t.Helper()
	var tid string
	if err := s.DB.QueryRow(`SELECT transcript_id FROM transcripts WHERE id=?`, rowID).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	return tid
}

func countTranscripts(t *testing.T, s *Server, rowID string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM transcripts WHERE id=?`, rowID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPruneTranscripts(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户 = admin
	member := mustCreateUser(t, s, "member")
	a := `~\IdeaProjects\A`
	adminSub := mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1000, nil)
	adminKeep := mustCreateTranscriptInFolder(t, s, admin.ID, &a, 1100, nil)
	memberRow := mustCreateTranscriptInFolder(t, s, member.ID, &a, 1200, nil)
	adminSubTID := transcriptIDOf(t, s, adminSub)
	adminKeepTID := transcriptIDOf(t, s, adminKeep)
	memberTID := transcriptIDOf(t, s, memberRow)

	adminTok := loginAs(t, ts, admin)
	code, body := authedPostJSON(t, ts, adminTok, "/api/transcripts/prune", pruneRequest{
		TranscriptIDs: []string{adminSubTID, memberTID, adminSubTID},
	})
	if code != 200 {
		t.Fatalf("prune: status=%d body=%s", code, body)
	}
	var out struct {
		Deleted int64 `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("bad prune json: %v\n%s", err, body)
	}
	if out.Deleted != 1 {
		t.Fatalf("deleted = %d, want 1 (只能删自己的)", out.Deleted)
	}
	if countTranscripts(t, s, adminSub) != 0 {
		t.Fatal("admin subagent row still exists")
	}
	if countTranscripts(t, s, adminKeep) != 1 {
		t.Fatal("admin keep row was deleted")
	}
	if countTranscripts(t, s, memberRow) != 1 {
		t.Fatal("member row was deleted by admin")
	}

	// member 不能删 admin 的行。
	memberTok := loginAs(t, ts, member)
	code, body = authedPostJSON(t, ts, memberTok, "/api/transcripts/prune", pruneRequest{
		TranscriptIDs: []string{adminKeepTID},
	})
	if code != 200 {
		t.Fatalf("member prune: status=%d body=%s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Deleted != 0 || countTranscripts(t, s, adminKeep) != 1 {
		t.Fatalf("member deleted admin row: deleted=%d count=%d", out.Deleted, countTranscripts(t, s, adminKeep))
	}

	// 空列表 / 超过 1000 个 → 400。
	if code, _ := authedPostJSON(t, ts, adminTok, "/api/transcripts/prune", pruneRequest{}); code != 400 {
		t.Fatalf("empty prune want 400, got %d", code)
	}
	tooMany := make([]string, 1001)
	for i := range tooMany {
		tooMany[i] = "tid-" + strconv.Itoa(i)
	}
	if code, _ := authedPostJSON(t, ts, adminTok, "/api/transcripts/prune", pruneRequest{TranscriptIDs: tooMany}); code != 400 {
		t.Fatalf("too-many prune want 400, got %d", code)
	}
}
