package api

import (
	"net/http"
	"testing"

	"lumen/internal/share"
)

type catalogViewSkills struct {
	Skills []struct {
		Name    string `json:"name"`
		Devices []struct {
			DeviceID string `json:"deviceId"`
			ItemKey  string `json:"itemKey"`
		} `json:"devices"`
	} `json:"skills"`
}

// 关掉清单上报的设备：库里还留着它上次的清单行，但归并视图里不能再有——否则
// 网页上还能对着这些行点「开启分享」，而那台设备已经不再上报清单（F9）。
func TestCatalogViewHidesCatalogDisabledDevice(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	names := func() []string {
		code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken, "/api/shares/catalog", nil)
		if code != 200 {
			t.Fatalf("catalog = %d %s", code, raw)
		}
		view := decode[catalogViewSkills](t, raw)
		out := make([]string, 0, len(view.Skills))
		for _, s := range view.Skills {
			out = append(out, s.Name)
		}
		return out
	}
	if got := names(); len(got) != 1 || got[0] != "demo" {
		t.Fatalf("开着清单上报时应只有 demo：%v", got)
	}

	// 设备关掉清单上报：下一轮登记把开关带上来，清单行留在库里。
	code, body := jsonRequest(t, tsrv, http.MethodPost, "Bearer "+env.userToken, "/api/device/register",
		share.DeviceInfo{Name: "dev1", Platform: "windows", Version: "test", Agents: bothAgents(), CatalogEnabled: false})
	if code != 200 {
		t.Fatalf("re-register: %d %s", code, body)
	}
	if got := names(); len(got) != 0 {
		t.Errorf("关掉清单上报后归并视图里还有条目：%v", got)
	}
}

// 同一台设备上两份名字、内容都相同的条目（两个不同的目录）归并成一条，
// Devices 的先后必须确定（按设备上的位置），不能取决于上报顺序——网页上
// 「这里分享的是哪一份」和发布时的来源都取第一台（G6）。
//
// 注：当前的 SQLite 即使 ORDER BY 里不带 item_key 也恰好按这个顺序返回（去掉
// 后本测试照样通过），所以这条钉的是对外的行为，钉不住排序里的那一项。
func TestCatalogViewOrdersSameDeviceByItemKey(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	if err := putCatalogBody(t, tsrv.URL, env.userToken, share.CatalogReport{
		Skills: []share.CatalogItem{
			{Key: "C:\\u\\skills\\b-demo", Name: "demo", ContentSHA: demoContentSHA(), Agents: bothAgents()},
			{Key: "C:\\u\\skills\\a-demo", Name: "demo", ContentSHA: demoContentSHA(), Agents: bothAgents()},
		},
	}); err != nil {
		t.Fatal(err)
	}

	code, raw := jsonRequest(t, tsrv, http.MethodGet, "Bearer "+env.userToken, "/api/shares/catalog", nil)
	if code != 200 {
		t.Fatalf("catalog = %d %s", code, raw)
	}
	view := decode[catalogViewSkills](t, raw)
	if len(view.Skills) != 1 || len(view.Skills[0].Devices) != 2 {
		t.Fatalf("应归并成一条、带两台来源：%s", raw)
	}
	devs := view.Skills[0].Devices
	if devs[0].ItemKey != "C:\\u\\skills\\a-demo" || devs[1].ItemKey != "C:\\u\\skills\\b-demo" {
		t.Errorf("同一台设备上的先后 = %s, %s；want a-demo, b-demo（与上报顺序无关）", devs[0].ItemKey, devs[1].ItemKey)
	}
}
