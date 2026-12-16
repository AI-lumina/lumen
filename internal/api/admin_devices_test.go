package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"lumen/internal/db"
)

func TestAdminDevicesAuthAndValidation(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "AdminPass1")
	adminUser, err := s.DB.GetUserByLogin("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE users SET role='admin' WHERE id=?`, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	createPasswordUser(t, s, "member", "MemberPass1")

	adminTok := login(t, ts, "admin", "AdminPass1")
	memberTok := login(t, ts, "member", "MemberPass1")

	// 普通成员无权访问 → 403
	authedSend(t, ts, http.MethodGet, memberTok, "/api/admin/devices", "", http.StatusForbidden)
	authedSend(t, ts, http.MethodGet, memberTok, "/api/admin/devices/any/online", "", http.StatusForbidden)

	// 非法参数 → 400
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=0", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=999", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=abc", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/any/online?limit=0", "", http.StatusBadRequest)
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/any/online?limit=501", "", http.StatusBadRequest)

	// 设备不存在 → 404
	authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/nonexistent/online?days=7", "", http.StatusNotFound)
}

func TestAdminDevicesHeartbeatEndToEnd(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "AdminPass1")
	adminUser, _ := s.DB.GetUserByLogin("admin")
	_, _ = s.DB.Exec(`UPDATE users SET role='admin' WHERE id=?`, adminUser.ID)
	createPasswordUser(t, s, "alice", "AlicePass1")

	adminTok := login(t, ts, "admin", "AdminPass1")
	aliceTok := login(t, ts, "alice", "AlicePass1")

	// 客户端登记设备 + 拉取指令心跳
	regBody := authedPost(t, ts, aliceTok, "/api/device/register",
		`{"name":"alice-laptop","platform":"windows/amd64","version":"0.14.0","agents":["claude"],"catalogEnabled":true}`,
		http.StatusOK)
	var regResp struct {
		Device struct {
			ID string `json:"id"`
		} `json:"device"`
	}
	if err := json.Unmarshal([]byte(regBody), &regResp); err != nil || regResp.Device.ID == "" {
		t.Fatalf("bad register resp: %s (%v)", regBody, err)
	}
	authedSend(t, ts, http.MethodGet, aliceTok, "/api/device/jobs", "", http.StatusOK)

	// 管理员查询全量客户端
	listBody := authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices?days=7", "", http.StatusOK)
	var listResp db.AdminDevicesOverview
	if err := json.Unmarshal([]byte(listBody), &listResp); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if listResp.Summary.TotalDevices != 1 || listResp.Summary.OnlineDevices != 1 || listResp.Summary.OnlineMembers != 1 {
		t.Fatalf("unexpected summary: %+v", listResp.Summary)
	}
	if len(listResp.Devices) != 1 || listResp.Devices[0].Name != "alice-laptop" || !listResp.Devices[0].Online {
		t.Fatalf("unexpected devices: %+v", listResp.Devices)
	}

	// 管理员查询单台设备在线明细
	detailBody := authedSend(t, ts, http.MethodGet, adminTok, "/api/admin/devices/"+regResp.Device.ID+"/online?days=7", "", http.StatusOK)
	var detailResp db.AdminDeviceOnlineDetail
	if err := json.Unmarshal([]byte(detailBody), &detailResp); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if len(detailResp.Daily) != 7 {
		t.Fatalf("daily len = %d, want 7", len(detailResp.Daily))
	}
	if len(detailResp.Sessions) != 1 || !detailResp.Sessions[0].Active {
		t.Fatalf("unexpected sessions: %+v", detailResp.Sessions)
	}
}
