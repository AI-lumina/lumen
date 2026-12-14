package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// 普通成员的会话分享：单会话 / 文件夹（含以后新增）/ 全体成员，可见性与撤销。
func TestSessionShareEndpoints(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	owner := mustCreateUser(t, s, "owner")
	peer := mustCreateUser(t, s, "peer")
	outsider := mustCreateUser(t, s, "outsider")

	a := `~\IdeaProjects\A`
	b := `~\IdeaProjects\B`
	t1 := mustCreateTranscriptInFolder(t, s, owner.ID, &a, 1000, nil)
	t2 := mustCreateTranscriptInFolder(t, s, owner.ID, &a, 1100, nil)
	peerA := mustCreateTranscriptInFolder(t, s, peer.ID, &a, 1200, nil)
	t4 := mustCreateTranscriptInFolder(t, s, owner.ID, &b, 1300, nil)
	for id, uid := range map[string]string{t1: owner.ID, t2: owner.ID, peerA: peer.ID, t4: owner.ID} {
		mustStoreTranscriptJSON(t, s, id, uid, `{"v":1}`)
	}

	ownerTok := loginAs(t, ts, owner)
	peerTok := loginAs(t, ts, peer)
	outsiderTok := loginAs(t, ts, outsider)

	// 用户目录：排除自己，包含其它成员（含 admin）。
	code, body := authedGet(t, ts, ownerTok, "/api/users/directory")
	if code != 200 {
		t.Fatalf("directory: status=%d body=%s", code, body)
	}
	var dir struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := json.Unmarshal([]byte(body), &dir); err != nil {
		t.Fatal(err)
	}
	if len(dir.Users) != 3 {
		t.Fatalf("directory users = %+v, want admin/peer/outsider", dir.Users)
	}
	for _, u := range dir.Users {
		if u.ID == owner.ID {
			t.Fatalf("directory must exclude self: %+v", dir.Users)
		}
	}
	_ = admin

	// 单会话分享给 peer。
	code, body = authedPostJSON(t, ts, ownerTok, "/api/session-shares", map[string]any{
		"scope": "session", "transcriptId": t1, "grantees": []string{peer.ID},
	})
	if code != 200 {
		t.Fatalf("share session: status=%d body=%s", code, body)
	}
	if code, _ := authedGet(t, ts, peerTok, "/api/transcripts/"+t1); code != 200 {
		t.Fatalf("peer should read shared session, got %d", code)
	}
	if code, _ := authedGet(t, ts, peerTok, "/api/transcripts/"+t2); code != 404 {
		t.Fatalf("single-session share must not expose t2, got %d", code)
	}
	if code, _ := authedGet(t, ts, outsiderTok, "/api/transcripts/"+t1); code != 404 {
		t.Fatalf("outsider must not see peer's share, got %d", code)
	}

	// 整个文件夹分享给 outsider：owner 在 A 的两条可见，peer 在同目录的会话不被带出。
	code, body = authedPostJSON(t, ts, ownerTok, "/api/session-shares", map[string]any{
		"scope": "folder", "folder": a, "grantees": []string{outsider.ID},
	})
	if code != 200 {
		t.Fatalf("share folder: status=%d body=%s", code, body)
	}
	code, body = authedGet(t, ts, outsiderTok, "/api/transcripts")
	if code != 200 {
		t.Fatalf("outsider list: status=%d body=%s", code, body)
	}
	page := decodeListTranscripts(t, body)
	if len(page.Transcripts) != 2 {
		t.Fatalf("outsider sees %d sessions, want owner's 2 in folder A: %+v", len(page.Transcripts), page.Transcripts)
	}
	// 被分享的会话也进被授权人的文件夹侧栏；mine 只算他自己上传的（0）。
	code, body = authedGet(t, ts, outsiderTok, "/api/transcripts/folders")
	if code != 200 {
		t.Fatalf("outsider folders: status=%d body=%s", code, body)
	}
	var folders struct {
		Folders []struct {
			Path     string `json:"path"`
			Sessions int64  `json:"sessions"`
			Mine     int64  `json:"mine"`
		} `json:"folders"`
	}
	if err := json.Unmarshal([]byte(body), &folders); err != nil {
		t.Fatal(err)
	}
	if len(folders.Folders) != 1 || folders.Folders[0].Path != a ||
		folders.Folders[0].Sessions != 2 || folders.Folders[0].Mine != 0 {
		t.Fatalf("outsider folders = %s, want folder A with 2 sessions / mine 0", body)
	}
	if code, _ := authedGet(t, ts, outsiderTok, "/api/transcripts/"+peerA); code != 404 {
		t.Fatalf("folder share leaked peer's session, got %d", code)
	}

	// 授权之后新增到同目录的会话自动可见（动态文件夹授权）。
	t5 := mustCreateTranscriptInFolder(t, s, owner.ID, &a, 1400, nil)
	mustStoreTranscriptJSON(t, s, t5, owner.ID, `{"v":1}`)
	if code, _ := authedGet(t, ts, outsiderTok, "/api/transcripts/"+t5); code != 200 {
		t.Fatalf("folder share should cover sessions uploaded later, got %d", code)
	}

	// 全体成员：分享 t4（B 目录），之后新建的用户也能看到。
	code, body = authedPostJSON(t, ts, ownerTok, "/api/session-shares", map[string]any{
		"scope": "session", "transcriptId": t4, "everyone": true,
	})
	if code != 200 {
		t.Fatalf("share everyone: status=%d body=%s", code, body)
	}
	var created struct {
		Shares []struct {
			Everyone bool `json:"everyone"`
		} `json:"shares"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Shares) != 1 || !created.Shares[0].Everyone {
		t.Fatalf("everyone share response = %s", body)
	}
	late := mustCreateUser(t, s, "late")
	lateTok := loginAs(t, ts, late)
	if code, _ := authedGet(t, ts, lateTok, "/api/transcripts/"+t4); code != 200 {
		t.Fatalf("everyone share should reach later-created users, got %d", code)
	}
	if code, _ := authedGet(t, ts, lateTok, "/api/transcripts/"+t1); code != 404 {
		t.Fatalf("late user must not see unrelated folder share, got %d", code)
	}

	// 列表过滤：scope=folder&folder=A 只有一条（给 outsider 的那条）。
	code, body = authedGet(t, ts, ownerTok, "/api/session-shares?scope=folder&folder="+url.QueryEscape(a))
	if code != 200 {
		t.Fatalf("list folder shares: status=%d body=%s", code, body)
	}
	var listed struct {
		Shares []struct {
			ID     string `json:"id"`
			Scope  string `json:"scope"`
			Folder string `json:"folder"`
		} `json:"shares"`
	}
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Shares) != 1 || listed.Shares[0].Scope != "folder" || listed.Shares[0].Folder != a {
		t.Fatalf("folder shares = %s", body)
	}

	// 撤销文件夹授权：outsider 立即失去 owner 的会话。
	delCode, delBody, _ := authedDo(t, ts, http.MethodDelete, ownerTok, "/api/session-shares/"+listed.Shares[0].ID)
	if delCode != 200 {
		t.Fatalf("delete folder share: status=%d body=%s", delCode, delBody)
	}
	if code, _ := authedGet(t, ts, outsiderTok, "/api/transcripts/"+t1); code != 404 {
		t.Fatalf("outsider should lose folder access after revoke, got %d", code)
	}
	if code, _ := authedGet(t, ts, outsiderTok, "/api/transcripts/"+t5); code != 404 {
		t.Fatalf("outsider should lose new folder session after revoke, got %d", code)
	}
	// peer 的单会话授权不受影响。
	if code, _ := authedGet(t, ts, peerTok, "/api/transcripts/"+t1); code != 200 {
		t.Fatalf("peer share should survive folder revoke, got %d", code)
	}

	// 非 owner 不能撤销别人的分享。
	var sessionShareID string
	code, body = authedGet(t, ts, ownerTok, "/api/session-shares?scope=session&transcriptId="+t1)
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Shares) != 1 {
		t.Fatalf("session shares = %s", body)
	}
	sessionShareID = listed.Shares[0].ID
	if code, _, _ := authedDo(t, ts, http.MethodDelete, peerTok, "/api/session-shares/"+sessionShareID); code != 404 {
		t.Fatalf("non-owner delete want 404, got %d", code)
	}
	// owner 自己可以撤销。
	if code, body, _ := authedDo(t, ts, http.MethodDelete, ownerTok, "/api/session-shares/"+sessionShareID); code != 200 {
		t.Fatalf("owner delete: status=%d body=%s", code, body)
	}
	if code, _ := authedGet(t, ts, peerTok, "/api/transcripts/"+t1); code != 404 {
		t.Fatalf("peer should lose access after revoke, got %d", code)
	}

	// 非法输入。
	for name, in := range map[string]map[string]any{
		"bad scope":          {"scope": "org", "grantees": []string{peer.ID}},
		"missing transcript": {"scope": "session", "grantees": []string{peer.ID}},
		"empty folder":       {"scope": "folder", "folder": "", "grantees": []string{peer.ID}},
		"unknown grantee":    {"scope": "session", "transcriptId": t1, "grantees": []string{"no-such-user"}},
		"self only":          {"scope": "session", "transcriptId": t1, "grantees": []string{owner.ID}},
		"everyone+grantees":  {"scope": "session", "transcriptId": t1, "grantees": []string{peer.ID}, "everyone": true},
	} {
		if code, body := authedPostJSON(t, ts, ownerTok, "/api/session-shares", in); code != 400 {
			t.Fatalf("%s: status=%d body=%s, want 400", name, code, body)
		}
	}

	// 不能分享别人的会话（peer 的会话）——即使 peer 把它分享给 owner 也不行。
	if code, body := authedPostJSON(t, ts, ownerTok, "/api/session-shares", map[string]any{
		"scope": "session", "transcriptId": peerA, "grantees": []string{outsider.ID},
	}); code != 404 {
		t.Fatalf("share someone else's session: status=%d body=%s, want 404", code, body)
	}
	// 非法列表过滤。
	if code, _ := authedGet(t, ts, ownerTok, "/api/session-shares?scope=bogus"); code != 400 {
		t.Fatalf("bad scope filter want 400, got %d", code)
	}
}
