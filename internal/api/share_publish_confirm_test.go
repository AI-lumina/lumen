package api

import (
	"net/http"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 同名但内容不同的另一份走「开启分享」：发布者已经分享过这个名字 → 409
// name_in_use（草稿留着）；带 replace 才作为那个分享的新版本发布。列表行同时
// 带上新版本的内容指纹（「发布新版本」入口靠它判断）。
func TestPublishSameNameNeedsConfirm(t *testing.T) {
	_, tsrv, env := newShareEnv(t)

	// 第一份 demo：开启分享并发布（v1）
	draftID := prepareKind(t, tsrv, env.userToken, share.KindSkill, env.deviceID, "C:\\u\\skills\\demo")
	if st, resp := uploadSkillDraft(t, tsrv, env.userToken, draftID, "demo", []byte("hello")); st != 200 {
		t.Fatalf("upload = %d %s", st, resp)
	}
	if code := publishDraft(t, tsrv, env.userToken, draftID, "team"); code != 200 {
		t.Fatalf("publish v1 = %d", code)
	}

	// 设备上多了一份同名、内容不同的 demo
	other := share.SkillManifest{
		Name: "demo", Description: "d",
		Files: []share.SkillFile{{Path: "SKILL.md", SHA256: shaHexTest("goodbye"), Size: 7, Executable: false}},
	}
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{
			{Key: "C:\\u\\skills\\demo", Name: "demo", ContentSHA: demoContentSHA(),
				Agents: []string{"claude"}, Description: "d", Size: 5, FileCount: 1},
			{Key: "C:\\u\\skills2\\demo", Name: "demo", ContentSHA: other.ContentSHA(),
				Agents: []string{"claude"}, Description: "d", Size: 7, FileCount: 1},
		},
		MCPs: []share.CatalogItem{},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	draft2 := prepareKind(t, tsrv, env.userToken, share.KindSkill, env.deviceID, "C:\\u\\skills2\\demo")
	if st, resp := uploadSkillDraft(t, tsrv, env.userToken, draft2, "demo", []byte("goodbye")); st != 200 {
		t.Fatalf("upload = %d %s", st, resp)
	}

	// 没确认：409 name_in_use，分享还是 v1
	code, raw := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.userToken,
		"/api/shares/drafts/"+draft2+"/publish", map[string]any{"visibility": "team"})
	if code != http.StatusConflict || !strings.Contains(string(raw), "name_in_use") {
		t.Fatalf("publish without confirm = %d %s; want 409 name_in_use", code, raw)
	}
	type row struct {
		Name           string `json:"name"`
		CurrentVersion int    `json:"currentVersion"`
		ContentSHA     string `json:"contentSha"`
	}
	list := func() []row {
		code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken, "/api/shares?kind=skill", nil)
		if code != 200 {
			t.Fatalf("list = %d %s", code, raw)
		}
		return decode[struct {
			Shares []row `json:"shares"`
		}](t, raw).Shares
	}
	if got := list(); len(got) != 1 || got[0].CurrentVersion != 1 || got[0].ContentSHA != demoContentSHA() {
		t.Fatalf("shares before confirm = %+v; want demo v1", got)
	}

	// 确认：作为同一个分享的新版本发布
	code, raw = jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.userToken,
		"/api/shares/drafts/"+draft2+"/publish", map[string]any{"visibility": "team", "replace": true})
	if code != 200 {
		t.Fatalf("publish with confirm = %d %s", code, raw)
	}
	if got := list(); len(got) != 1 || got[0].CurrentVersion != 2 || got[0].ContentSHA != other.ContentSHA() {
		t.Fatalf("shares after confirm = %+v; want demo v2", got)
	}
}
