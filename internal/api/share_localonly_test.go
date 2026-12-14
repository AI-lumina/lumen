package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"testing"

	"lumen/internal/share"
)

// 「仅本机可用」的 MCP：清单归并视图把设备打的标带出来（清单行的提示）；版本
// 定义接口按定义自己再算一遍（导入确认框用——它看不到设备清单）。判定在
// share.MCPLocalOnly，两端同源。
func TestLocalOnlyMCPPassthrough(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	proxy := share.MCPSpec{Name: "proxy", Transport: share.TransportHTTP, URL: "http://127.0.0.1:3425/mcp"}

	rep := share.CatalogReport{
		Skills: []share.CatalogItem{},
		MCPs: []share.CatalogItem{{
			Key: "claude/proxy", Name: "proxy", ContentSHA: proxy.ContentSHA(),
			Agents: []string{share.AgentClaude}, Transport: share.TransportHTTP,
			Secrets: []string{}, LocalOnly: true,
		}},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken, "/api/shares/catalog", nil)
	view := decode[struct {
		MCPs []struct {
			Name      string `json:"name"`
			LocalOnly bool   `json:"localOnly"`
		} `json:"mcps"`
	}](t, raw)
	if code != 200 || len(view.MCPs) != 1 || view.MCPs[0].Name != "proxy" || !view.MCPs[0].LocalOnly {
		t.Fatalf("catalog = %d %s；want the proxy row flagged localOnly", code, raw)
	}

	// 发布它，取版本定义：localOnly 由定义自己算出来
	def, err := json.Marshal(proxy)
	if err != nil {
		t.Fatal(err)
	}
	draftID := prepareKind(t, tsrv, env.userToken, share.KindMCP, env.deviceID, "claude/proxy")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{
		"kind":       share.KindMCP,
		"name":       "proxy",
		"contentSha": proxy.ContentSHA(),
		"definition": string(def),
		"secrets":    `[]`,
	} {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	mw.Close()
	if st, resp := uploadDraftRaw(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType()); st != 200 {
		t.Fatalf("upload mcp = %d %s", st, resp)
	}
	if st := publishDraft(t, tsrv, env.userToken, draftID, "team"); st != 200 {
		t.Fatalf("publish mcp = %d", st)
	}
	localOnly := func(id string) bool {
		code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken,
			"/api/shares/mcp/"+id+"/versions/1", nil)
		if code != 200 {
			t.Fatalf("version = %d %s", code, raw)
		}
		return decode[struct {
			LocalOnly bool `json:"localOnly"`
		}](t, raw).LocalOnly
	}
	proxyID := findShareID(t, tsrv, env.userToken, share.KindMCP, "proxy")
	if !localOnly(proxyID) {
		t.Error("回环地址的 MCP，版本定义应标 localOnly")
	}
	// 对照：裸命令名的 github 是可移植的
	if localOnly(setupMCPShare(t, tsrv, env)) {
		t.Error("github 可以装到别的机器上，不该标 localOnly")
	}
}
