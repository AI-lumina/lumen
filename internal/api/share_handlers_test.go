package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/share"
)

// 分享功能：设备与清单的端点（设计文档 2026-11-27-lumen-share-design.md §6、§8）。

// jsonRequest 带上认证发一个 JSON 请求，返回状态码与响应体。auth 为空表示不带
// 认证；它可以是 "Bearer <token>"，也可以是 "cookie <token>"。
func jsonRequest(t *testing.T, ts *httptest.Server, method, auth, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case strings.HasPrefix(auth, "Bearer "):
		req.Header.Set("Authorization", auth)
	case strings.HasPrefix(auth, "cookie "):
		req.AddCookie(&http.Cookie{Name: "lumen_session", Value: strings.TrimPrefix(auth, "cookie ")})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// registerDevice 用 Bearer 登记一台设备，返回设备 ID。
func registerDevice(t *testing.T, ts *httptest.Server, token, name string) string {
	t.Helper()
	code, body := jsonRequest(t, ts, http.MethodPost, "Bearer "+token, "/api/device/register",
		share.DeviceInfo{Name: name, Platform: "windows", Version: "test", Agents: bothAgents(), CatalogEnabled: true})
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	var out struct {
		Device share.Device `json:"device"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out.Device.ID
}

func bothAgents() []string { return []string{share.AgentClaude, share.AgentCodex} }

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

// 设备端点只认 Bearer：持 cookie 的网页会话得到 401，不会被登记成设备。
func TestDeviceEndpointsRejectCookie(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/device/register"},
		{http.MethodGet, "/api/device/jobs"},
		{http.MethodPut, "/api/device/catalog"},
	} {
		if code, _ := jsonRequest(t, ts, c.method, "cookie "+token, c.path, nil); code != 401 {
			t.Errorf("cookie 访问 %s %s = %d，want 401", c.method, c.path, code)
		}
		if code, _ := jsonRequest(t, ts, c.method, "", c.path, nil); code != 401 {
			t.Errorf("未认证访问 %s %s = %d，want 401", c.method, c.path, code)
		}
	}
	// 网页自己的端点认 cookie。
	if code, _ := jsonRequest(t, ts, http.MethodGet, "cookie "+token, "/api/shares/catalog", nil); code != 200 {
		t.Errorf("cookie 访问 /api/shares/catalog = %d，want 200", code)
	}
}

// 登录接管面：similar 探测同名同平台的旧设备（登录后、登记前就能探到）；
// takeover 把旧登记改绑到新 token 并删掉本次登记的重复行。名字或平台不一致
// 409；别人的设备 404（不泄露存在性）；接管后旧 token 失效、新 token 顶上。
func TestDeviceSimilarAndTakeover(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")

	oldToken := loginAs(t, ts, alice)
	oldID := registerDevice(t, ts, oldToken, "pc-1")
	newToken := loginAs(t, ts, alice)

	// 探测：登记前的新 token 就能探到旧设备；名字或平台对不上回 null；缺参 400。
	similar := func(token, name, platform string) (int, []byte) {
		return jsonRequest(t, ts, http.MethodGet, "Bearer "+token,
			"/api/device/similar?name="+name+"&platform="+platform, nil)
	}
	code, body := similar(newToken, "pc-1", "windows")
	if code != 200 {
		t.Fatalf("similar = %d %s", code, body)
	}
	if got := decode[struct {
		Device *share.Device `json:"device"`
	}](t, body).Device; got == nil || got.ID != oldID {
		t.Errorf("similar.device = %+v，want 旧设备 %s", got, oldID)
	}
	if code, body := similar(newToken, "other", "windows"); code != 200 ||
		decode[struct{ Device *share.Device }](t, body).Device != nil {
		t.Errorf("名字对不上 = %d %s，want device null", code, body)
	}
	if code, _ := similar(newToken, "", "windows"); code != 400 {
		t.Errorf("缺名字 = %d，want 400", code)
	}

	// 接管：名字与平台不一致 409；别人的设备 404。
	takeoverBody := func(info share.DeviceInfo, deviceID string) any {
		return struct {
			DeviceID string `json:"deviceId"`
			share.DeviceInfo
		}{DeviceID: deviceID, DeviceInfo: info}
	}
	if code, body := jsonRequest(t, ts, http.MethodPost, "Bearer "+newToken, "/api/device/takeover",
		takeoverBody(share.DeviceInfo{Name: "renamed-pc", Platform: "windows", Version: "v2"}, oldID)); code != 409 {
		t.Errorf("名字不一致接管 = %d %s，want 409", code, body)
	}
	bobToken := loginAs(t, ts, bob)
	if code, _ := jsonRequest(t, ts, http.MethodPost, "Bearer "+bobToken, "/api/device/takeover",
		takeoverBody(share.DeviceInfo{Name: "pc-1", Platform: "windows", Version: "v2"}, oldID)); code != 404 {
		t.Errorf("跨用户接管 = %d，want 404", code)
	}

	// 正确接管：返回并保留旧设备；本次 token 随后的设备端点不再有重复行。
	code, body = jsonRequest(t, ts, http.MethodPost, "Bearer "+newToken, "/api/device/takeover",
		takeoverBody(share.DeviceInfo{Name: "pc-1", Platform: "windows", Version: "v2"}, oldID))
	if code != 200 {
		t.Fatalf("接管 = %d %s", code, body)
	}
	if got := decode[struct{ Device share.Device }](t, body).Device; got.ID != oldID || got.Version != "v2" {
		t.Errorf("接管后的设备 = %+v", got)
	}
	if code, body = jsonRequest(t, ts, http.MethodGet, "Bearer "+newToken, "/api/device/jobs", nil); code != 200 {
		t.Errorf("接管后新 token 取指令 = %d %s，want 200", code, body)
	}
	if code, _ = jsonRequest(t, ts, http.MethodGet, "Bearer "+oldToken, "/api/device/jobs", nil); code != 404 {
		t.Errorf("旧 token 接管后取指令 = %d，want 404", code)
	}
	// 设备列表只剩一台，且再探测没有同类旧设备。
	code, body = jsonRequest(t, ts, http.MethodGet, "cookie "+newToken, "/api/devices", nil)
	if devs := decode[struct {
		Devices []share.Device `json:"devices"`
	}](t, body).Devices; code != 200 || len(devs) != 1 || devs[0].ID != oldID {
		t.Errorf("接管后设备列表 = %d %+v，want 只剩 %s", code, devs, oldID)
	}
	if code, body = similar(newToken, "pc-1", "windows"); code != 200 ||
		decode[struct{ Device *share.Device }](t, body).Device != nil {
		t.Errorf("接管后再探测 = %d %s，want device null", code, body)
	}
}

func TestDeviceRegister(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")

	// 同一个 token 两次登记是同一台设备。
	t1 := loginAs(t, ts, alice)
	first := registerDevice(t, ts, t1, "pc-1")
	if registerDevice(t, ts, t1, "pc-1-renamed") != first {
		t.Error("同一个 token 登记出了两台设备")
	}
	// 同一个用户再来一个 token 是另一台设备。
	if second := registerDevice(t, ts, loginAs(t, ts, alice), "pc-2"); second == first {
		t.Error("不同的 token 应当是不同的设备")
	}

	// 登记信息不合格：400。
	bad := []share.DeviceInfo{
		{Name: "", Platform: "windows"},
		{Name: strings.Repeat("x", 101), Platform: "windows"},
		{Name: "pc", Platform: ""},
		{Name: "pc", Platform: "windows", Agents: []string{"nope"}},
		{Name: "pc", Platform: "windows", Version: strings.Repeat("x", 65)},
	}
	for _, in := range bad {
		if code, _ := jsonRequest(t, ts, http.MethodPost, "Bearer "+t1, "/api/device/register", in); code != 400 {
			t.Errorf("登记 %+v = %d，want 400", in, code)
		}
	}
	// 再登记时刷新平台/版本/agents 等字段；名字不被覆盖——名字只在首登记写入，
	// 网页改名是粘性的，客户端再带别的名字来登记也不改。
	code, body := jsonRequest(t, ts, http.MethodPost, "Bearer "+t1, "/api/device/register",
		share.DeviceInfo{Name: "pc-1-renamed", Platform: "darwin", Version: "2.0", Agents: []string{share.AgentClaude}})
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	if dev := decode[struct {
		Device share.Device `json:"device"`
	}](t, body).Device; dev.ID != first || dev.Name != "pc-1" || dev.Platform != "darwin" ||
		dev.Version != "2.0" || len(dev.Agents) != 1 {
		t.Errorf("再次登记 = %+v", dev)
	}
}

func TestDeviceJobsAndCatalogNeedRegistration(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	if code, _ := jsonRequest(t, ts, http.MethodGet, "Bearer "+token, "/api/device/jobs", nil); code != 404 {
		t.Errorf("没登记就取指令 = %d，want 404", code)
	}
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+token, "/api/device/catalog", share.CatalogReport{}); code != 404 {
		t.Errorf("没登记就上报清单 = %d，want 404", code)
	}

	registerDevice(t, ts, token, "pc-1")
	code, body := jsonRequest(t, ts, http.MethodGet, "Bearer "+token, "/api/device/jobs", nil)
	if code != 200 {
		t.Fatalf("jobs: %d %s", code, body)
	}
	// 这个里程碑里服务端没有指令可发，但三个列表都要是 [] 而不是 null。
	res := decode[share.JobsResponse](t, body)
	if res.Jobs == nil || res.Revoked == nil || res.Updates == nil ||
		len(res.Jobs)+len(res.Revoked)+len(res.Updates) != 0 {
		t.Errorf("jobs 响应 = %+v", res)
	}
}

func TestDeviceCatalogAndShareCatalog(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")
	aliceTok := loginAs(t, ts, alice)
	bobTok := loginAs(t, ts, bob)

	pc1 := registerDevice(t, ts, aliceTok, "pc-1")
	pc2Tok := loginAs(t, ts, alice)
	pc2 := registerDevice(t, ts, pc2Tok, "pc-2")
	pcBob := registerDevice(t, ts, bobTok, "bob-pc")

	report := share.CatalogReport{
		Skills: []share.CatalogItem{
			{Key: "/home/alice/.agents/skills/demo", Name: "demo", ContentSHA: "sha-demo", Agents: bothAgents(),
				Description: "演示", Size: 120, FileCount: 2},
			{Key: "/home/alice/.agents/skills/中文 名", Name: "中文 名", ContentSHA: "sha-bad", Agents: bothAgents()},
		},
	}
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog", report); code != 200 {
		t.Fatalf("put catalog: %d %s", code, body)
	}
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+pc2Tok, "/api/device/catalog",
		share.CatalogReport{
			Skills: []share.CatalogItem{{Key: "/pc2/demo", Name: "demo", ContentSHA: "sha-demo", Agents: bothAgents()},
				{Key: "/pc2/only-here", Name: "only-here", ContentSHA: "sha-only", Agents: bothAgents()}},
		}); code != 200 {
		t.Fatalf("put catalog pc2: %d %s", code, body)
	}
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+bobTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Key: "/bob/secret", Name: "secret", ContentSHA: "sha-bob", Agents: bothAgents()}}}); code != 200 {
		t.Fatalf("put catalog bob: %d %s", code, body)
	}

	view := decode[catalogView](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/shares/catalog"))
	if len(view.Devices) != 2 || len(view.Skills) != 3 {
		t.Fatalf("视图 = %+v", view)
	}
	for _, dev := range view.Devices {
		if dev.ID == pcBob {
			t.Error("alice 的清单里出现了 bob 的设备")
		}
	}
	skills := byName(t, view.Skills)
	// 同一个 demo 在两台设备上：一个条目。pc2 报的条目没有描述与大小，用 pc1 的
	// 补上；Devices 按最近在线在前排（pc2 后登记）。
	demo := skills["demo"]
	if !demo.ValidName || demo.NameClash || demo.Description != "演示" || demo.Size != 120 || demo.FileCount != 2 ||
		len(demo.Devices) != 2 || demo.Devices[0].DeviceID != pc2 || demo.Devices[1].DeviceID != pc1 {
		t.Errorf("demo = %+v", demo)
	}
	if bad := skills["中文 名"]; bad.ValidName || len(bad.Devices) != 1 || bad.Devices[0].DeviceID != pc1 {
		t.Errorf("名字不合格的条目 = %+v", bad)
	}
	// bob 只看得到自己的。
	bobView := decode[catalogView](t, mustGet(t, ts, "Bearer "+bobTok, "/api/shares/catalog"))
	if len(bobView.Devices) != 1 || bobView.Devices[0].ID != pcBob || len(bobView.Skills) != 1 || bobView.Skills[0].Name != "secret" {
		t.Errorf("bob 的视图 = %+v", bobView)
	}

	// 不合格的清单：400。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Name: "no-key", ContentSHA: "x"}}}); code != 400 {
		t.Errorf("缺 key 的条目 = %d，want 400", code)
	}
	// 超长的 Key 与 Name：400。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Key: strings.Repeat("x", 513), Name: "ok", ContentSHA: "x"}}}); code != 400 {
		t.Errorf("超长 Key = %d，want 400", code)
	}
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Key: "/ok", Name: strings.Repeat("x", share.MaxNameLen+1), ContentSHA: "x"}}}); code != 400 {
		t.Errorf("超长 Name = %d，want 400", code)
	}
	// 同一份报告里两个相同 Key 的条目：400，整份被拒，旧清单完好。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{
			{Key: "/dup", Name: "dup", ContentSHA: "sha-a"},
			{Key: "/dup", Name: "dup", ContentSHA: "sha-b"},
		}}); code != 400 {
		t.Errorf("重复 Key = %d，want 400", code)
	}
	if view := decode[catalogView](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/shares/catalog")); len(view.Skills) != 3 {
		t.Errorf("被拒的报告改动了对侧清单：skills=%d", len(view.Skills))
	}

	// 再次上报是整体替换：pc1 的清单清空，剩下的都只在 pc2 上。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog", share.CatalogReport{}); code != 200 {
		t.Fatal("put empty catalog failed")
	}
	view = decode[catalogView](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/shares/catalog"))
	if len(view.Skills) != 2 {
		t.Fatalf("整体替换后 = %+v", view)
	}
	for _, e := range view.Skills {
		if len(e.Devices) != 1 || e.Devices[0].DeviceID != pc2 {
			t.Errorf("%s 整体替换后还在别的设备上：%+v", e.Name, e.Devices)
		}
	}
}

// byName 把清单变成按名字索引的表，顺带断言没有重名。仅适用于断言无重名的
// 清单；nameClash 场景（合法地同名而不同指纹）不要用它。
func byName(t *testing.T, entries []catalogEntry) map[string]catalogEntry {
	t.Helper()
	out := map[string]catalogEntry{}
	for _, e := range entries {
		if _, dup := out[e.Name]; dup {
			t.Errorf("清单里出现了两个同名的 %+v", e)
		}
		out[e.Name] = e
	}
	return out
}

func TestDeviceSettingsAndOwnership(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")
	aliceTok := loginAs(t, ts, alice)
	bobTok := loginAs(t, ts, bob)

	pc1 := registerDevice(t, ts, aliceTok, "pc-1")
	registerDevice(t, ts, bobTok, "bob-pc")

	// db.Device.UserID 靠 json:"-" 藏住（用户的内部 ID 不出服务端）：设备响应里
	// 不许出现它的任何序列化形态。删掉 tag 时 Go 默认序列化成 "UserID"（首字母
	// 大写），改成别的 tag 名则可能是 userID/user_id——按小写匹配一网打尽。
	raw := mustGet(t, ts, "Bearer "+aliceTok, "/api/devices")
	for _, leak := range []string{"userid", "user_id"} {
		if strings.Contains(strings.ToLower(string(raw)), leak) {
			t.Errorf("设备响应泄漏了 %q：%s", leak, raw)
		}
	}
	devs := decode[struct {
		Devices []db.Device `json:"devices"`
	}](t, raw).Devices
	if len(devs) != 1 || devs[0].ID != pc1 || devs[0].Name != "pc-1" || devs[0].AutoSyncOwn {
		t.Errorf("设备列表 = %+v", devs)
	}

	// 只带 autoSyncOwn：名字不动。
	code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/devices/"+pc1, map[string]any{"autoSyncOwn": true})
	if code != 200 {
		t.Fatalf("update: %d %s", code, body)
	}
	if dev := decode[struct {
		Device share.Device `json:"device"`
	}](t, body).Device; dev.Name != "pc-1" || !dev.AutoSyncOwn {
		t.Errorf("更新后 = %+v", dev)
	}
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/devices/"+pc1, map[string]any{"name": "  "}); code != 400 {
		t.Errorf("空名字 = %d，want 400", code)
	}

	// bob 动不了 alice 的设备，也看不出它在不在：一律 404。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+bobTok, "/api/devices/"+pc1, map[string]any{"name": "hijack"}); code != 404 {
		t.Errorf("别人改我的设备 = %d，want 404", code)
	}
	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+bobTok, "/api/devices/"+pc1, nil); code != 404 {
		t.Errorf("别人删我的设备 = %d，want 404", code)
	}
	if dev, _ := s.DB.GetDevice(pc1); dev == nil || dev.Name != "pc-1" {
		t.Errorf("设备被别人改了：%+v", dev)
	}

	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+aliceTok, "/api/devices/"+pc1, nil); code != 200 {
		t.Error("删除自己的设备失败")
	}
	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+aliceTok, "/api/devices/"+pc1, nil); code != 404 {
		t.Errorf("重复删除 = %d，want 404", code)
	}
	// 设备没了，它的 token 再来取指令就是"没登记"。
	if code, _ := jsonRequest(t, ts, http.MethodGet, "Bearer "+aliceTok, "/api/device/jobs", nil); code != 404 {
		t.Errorf("删除后取指令 = %d，want 404", code)
	}
}

func mustGet(t *testing.T, ts *httptest.Server, auth, path string) []byte {
	t.Helper()
	code, body := jsonRequest(t, ts, http.MethodGet, auth, path, nil)
	if code != 200 {
		t.Fatalf("GET %s: %d %s", path, code, body)
	}
	return body
}
