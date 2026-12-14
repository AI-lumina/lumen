package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// 管理员设置查看时间下限：成员端列表/详情/统计随之收紧，/api/me 带上下限；
// admin 不受限；清除后恢复。成员无权设置。
func TestVisibilityWindowAdminAPI(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 首个用户 = admin
	member := mustCreateUser(t, s, "member")
	a := `~\IdeaProjects\A`
	t1 := mustCreateTranscriptInFolder(t, s, member.ID, &a, 1000, nil)
	t2 := mustCreateTranscriptInFolder(t, s, member.ID, &a, 9000, nil)
	mustStoreTranscriptJSON(t, s, t1, member.ID, `{"v":1}`)
	mustStoreTranscriptJSON(t, s, t2, member.ID, `{"v":1}`)
	adminTok := loginAs(t, ts, admin)
	memberTok := loginAs(t, ts, member)

	putJSON := func(tok, body string) (int, string) {
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/admin/visibility-window",
			strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(data)
	}

	// 成员无权设置。
	if code, body := putJSON(memberTok, `{"sinceMs":5000}`); code != 403 {
		t.Fatalf("member set want 403, got %d body=%s", code, body)
	}
	// 非法值。
	if code, _ := putJSON(adminTok, `{"sinceMs":-1}`); code != 400 {
		t.Fatalf("negative sinceMs want 400")
	}

	// admin 设置窗口 5000：member 的旧会话隐藏、新的可见；admin 全部可见。
	if code, body := putJSON(adminTok, `{"sinceMs":5000}`); code != 200 {
		t.Fatalf("admin set: status=%d body=%s", code, body)
	}
	code, body := authedGet(t, ts, adminTok, "/api/admin/visibility-window")
	if code != 200 {
		t.Fatalf("get window: status=%d body=%s", code, body)
	}
	var info struct {
		SinceMs         *int64 `json:"sinceMs"`
		TotalSessions   int64  `json:"totalSessions"`
		VisibleSessions int64  `json:"visibleSessions"`
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatal(err)
	}
	if info.SinceMs == nil || *info.SinceMs != 5000 || info.TotalSessions != 2 || info.VisibleSessions != 1 {
		t.Fatalf("window info = %s", body)
	}

	code, body = authedGet(t, ts, memberTok, "/api/transcripts")
	if code != 200 {
		t.Fatalf("member list: status=%d body=%s", code, body)
	}
	page := decodeListTranscripts(t, body)
	if len(page.Transcripts) != 1 || page.Transcripts[0].ID != t2 {
		t.Fatalf("member list = %+v, want only the recent session", page.Transcripts)
	}
	if code, _ := authedGet(t, ts, memberTok, "/api/transcripts/"+t1); code != 404 {
		t.Fatalf("member detail of hidden session want 404, got %d", code)
	}
	code, body = authedGet(t, ts, adminTok, "/api/transcripts")
	if code != 200 {
		t.Fatalf("admin list: status=%d body=%s", code, body)
	}
	if got := len(decodeListTranscripts(t, body).Transcripts); got != 2 {
		t.Fatalf("admin sees %d sessions, want 2", got)
	}

	// /api/me 带上下限（成员端据此显示提示条）。
	code, body = authedGet(t, ts, memberTok, "/api/me")
	if code != 200 {
		t.Fatalf("member me: status=%d body=%s", code, body)
	}
	var me struct {
		VisibilitySince *int64 `json:"visibilitySince"`
	}
	if err := json.Unmarshal([]byte(body), &me); err != nil {
		t.Fatal(err)
	}
	if me.VisibilitySince == nil || *me.VisibilitySince != 5000 {
		t.Fatalf("me.visibilitySince = %s", body)
	}

	// 清除：恢复全部可见。
	if code, body := putJSON(adminTok, `{"sinceMs":null}`); code != 200 {
		t.Fatalf("admin clear: status=%d body=%s", code, body)
	}
	code, body = authedGet(t, ts, adminTok, "/api/admin/visibility-window")
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatal(err)
	}
	if info.SinceMs != nil || info.VisibleSessions != 2 {
		t.Fatalf("window after clear = %s", body)
	}
	code, body = authedGet(t, ts, memberTok, "/api/transcripts")
	if got := len(decodeListTranscripts(t, body).Transcripts); got != 2 {
		t.Fatalf("member sees %d sessions after clear, want 2", got)
	}
}
