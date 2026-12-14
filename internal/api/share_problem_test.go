package api

import (
	"net/http"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 进不了清单的 skill（目录里有链接、超过体积上限……）也上报，带着原因、没有
// 内容指纹：网页上显示成灰色的行，用户才知道有这个 skill、为什么分享不了。
// 服务端原样存、按设备单独列出（两台设备的同名问题不合并——原因未必一样），
// 并且不接受对它的发布。
func TestCatalogProblemItems(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	bad := share.CatalogItem{
		Key: "C:\\u\\skills\\with-link", Name: "with-link", ContentSHA: "",
		Agents: []string{share.AgentClaude}, Problem: "sub：skill 目录里有链接，无法分享",
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, share.CatalogReport{
		Skills: []share.CatalogItem{bad},
		MCPs:   []share.CatalogItem{},
	}); err != nil {
		t.Fatalf("带着问题的条目应被接受：%v", err)
	}

	type entry struct {
		Name    string `json:"name"`
		Problem string `json:"problem"`
		Devices []struct {
			DeviceID string `json:"deviceId"`
			ItemKey  string `json:"itemKey"`
		} `json:"devices"`
	}
	code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken, "/api/shares/catalog", nil)
	view := decode[struct {
		Skills []entry `json:"skills"`
	}](t, raw)
	if code != 200 || len(view.Skills) != 1 {
		t.Fatalf("catalog = %d %s", code, raw)
	}
	if got := view.Skills[0]; got.Name != "with-link" || got.Problem != bad.Problem ||
		len(got.Devices) != 1 || got.Devices[0].DeviceID != env.deviceID || got.Devices[0].ItemKey != bad.Key {
		t.Errorf("problem entry = %+v", got)
	}

	// 不能对它发起发布
	code, raw = jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.userToken, "/api/shares/prepare",
		map[string]any{"kind": share.KindSkill, "deviceId": env.deviceID, "itemKey": bad.Key})
	if code != http.StatusConflict || !strings.Contains(string(raw), "catalog_mismatch") {
		t.Errorf("prepare problem item = %d %s; want 409 catalog_mismatch", code, raw)
	}
}
