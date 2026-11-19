package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"lumen/internal/auth"
)

// postDeviceAction 调 POST /api/device/{approve,deny}；token 为空表示未认证。
func postDeviceAction(t *testing.T, tsURL, path, token, userCode string) *http.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"user_code": userCode})
	req, err := http.NewRequest("POST", tsURL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestDeviceApproveFlow(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, ts, "alice", "pw123456")

	// 未认证 → 401
	if resp := postDeviceAction(t, ts.URL, "/api/device/approve", "", "ABCDEFGH"); resp.StatusCode != 401 {
		t.Fatalf("unauthenticated approve: want 401, got %d", resp.StatusCode)
	}

	// CLI 侧签发设备码（模拟 POST /api/device/code 的产物）
	dk, err := auth.IssueDeviceCode(s.DB, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// 已登录用户批准；小写输入应被规范化命中
	resp := postDeviceAction(t, ts.URL, "/api/device/approve", token, strings.ToLower(dk.UserCode))
	if resp.StatusCode != 200 {
		t.Fatalf("approve: want 200, got %d", resp.StatusCode)
	}

	// CLI 轮询应拿到 session token
	cliToken, err := auth.PollDeviceToken(s.DB, dk.DeviceCode)
	if err != nil || cliToken == "" {
		t.Fatalf("poll after approve: token=%q err=%v", cliToken, err)
	}
}

func TestDeviceDenyFlow(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, ts, "alice", "pw123456")

	if resp := postDeviceAction(t, ts.URL, "/api/device/deny", "", "ABCDEFGH"); resp.StatusCode != 401 {
		t.Fatalf("unauthenticated deny: want 401, got %d", resp.StatusCode)
	}

	dk, err := auth.IssueDeviceCode(s.DB, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if resp := postDeviceAction(t, ts.URL, "/api/device/deny", token, dk.UserCode); resp.StatusCode != 200 {
		t.Fatalf("deny: want 200, got %d", resp.StatusCode)
	}
	if _, err := auth.PollDeviceToken(s.DB, dk.DeviceCode); err != auth.ErrDeviceDenied {
		t.Fatalf("poll after deny: want ErrDeviceDenied, got %v", err)
	}
}

func TestDeviceApproveUnknownOrExpired(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, ts, "alice", "pw123456")

	for _, code := range []string{"ZZZZZZZZ", ""} {
		resp := postDeviceAction(t, ts.URL, "/api/device/approve", token, code)
		if resp.StatusCode != 400 {
			t.Fatalf("approve bad code %q: want 400, got %d", code, resp.StatusCode)
		}
		var out struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if code == "ZZZZZZZZ" && out.Error != "expired_token" {
			t.Fatalf("unknown code: want expired_token, got %q", out.Error)
		}
	}
}
