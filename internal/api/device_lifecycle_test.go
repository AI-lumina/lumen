package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/auth"
	"lumen/internal/db"
)

func doJSONReq(t *testing.T, method, url, bearer string, cookie *http.Cookie, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func decodeErrCode(t *testing.T, raw []byte) string {
	t.Helper()
	var out struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode error json %q: %v", string(raw), err)
	}
	return out.Error
}

func enrollTestDevice(t *testing.T, tsURL, deviceKey, name string) (deviceID, deviceToken string) {
	t.Helper()
	code, raw := doJSONReq(t, http.MethodPost, tsURL+"/api/device/enroll", "", nil, map[string]any{
		"deviceKey":      deviceKey,
		"name":           name,
		"platform":       "darwin-arm64",
		"version":        "1.0.0",
		"agents":         []string{"claude"},
		"catalogEnabled": true,
	})
	if code != 200 {
		t.Fatalf("enroll failed: status=%d body=%s", code, string(raw))
	}
	var out struct {
		Device      db.Device `json:"device"`
		DeviceToken string    `json:"deviceToken"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode enroll resp: %v", err)
	}
	if out.Device.ID == "" || out.DeviceToken == "" {
		t.Fatalf("enroll returned incomplete payload: %+v", out)
	}
	return out.Device.ID, out.DeviceToken
}

func TestDeviceLifecycleEnroll(t *testing.T) {
	_, ts := newTestServer(t)

	// 1. 非法 deviceKey 应返回 400 bad_request
	badKeys := []string{
		"",
		strings.Repeat("a", 31),
		strings.Repeat("a", 129),
		strings.Repeat("a", 30) + " !",
		strings.Repeat("a", 31) + "/",
		strings.Repeat("a", 31) + "中",
	}
	for _, k := range badKeys {
		code, raw := doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", "", nil, map[string]any{
			"deviceKey":      k,
			"name":           "MacBook",
			"platform":       "darwin-arm64",
			"version":        "1.0.0",
			"agents":         []string{"claude"},
			"catalogEnabled": true,
		})
		if code != 400 || decodeErrCode(t, raw) != "bad_request" {
			t.Fatalf("bad deviceKey %q: want 400 bad_request, got %d %s", k, code, string(raw))
		}
	}

	// 非法 DeviceInfo（空 name / 不支持的 agent）应返回 400
	validKey := "dev_key-not-a-real-credential-just-a-test-value"
	code, raw := doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", "", nil, map[string]any{
		"deviceKey": validKey,
		"name":      "",
		"platform":  "darwin-arm64",
		"version":   "1.0.0",
		"agents":    []string{"claude"},
	})
	if code != 400 || decodeErrCode(t, raw) != "bad_request" {
		t.Fatalf("empty name: want 400 bad_request, got %d %s", code, string(raw))
	}

	// 2. 首次合法 enroll（允许首尾空白 trim）返回 device + 64 位 hex deviceToken
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", "", nil, map[string]any{
		"deviceKey":      "  " + validKey + "  ",
		"name":           "Alice MacBook",
		"platform":       "darwin-arm64",
		"version":        "1.0.0",
		"agents":         []string{"claude"},
		"catalogEnabled": true,
	})
	if code != 200 {
		t.Fatalf("first enroll: want 200, got %d %s", code, string(raw))
	}
	var first struct {
		Device      db.Device `json:"device"`
		DeviceToken string    `json:"deviceToken"`
	}
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatal(err)
	}
	if first.Device.ID == "" || first.Device.Name != "Alice MacBook" || len(first.DeviceToken) != 64 {
		t.Fatalf("unexpected first enroll result: %+v", first)
	}

	// 3. 同一 deviceKey 不带 Bearer → 409 device_already_enrolled
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", "", nil, map[string]any{
		"deviceKey": validKey,
		"name":      "Attacker",
		"platform":  "darwin-arm64",
		"version":   "1.0.1",
		"agents":    []string{"claude"},
	})
	if code != 409 || decodeErrCode(t, raw) != "device_already_enrolled" {
		t.Fatalf("re-enroll without bearer: want 409 device_already_enrolled, got %d %s", code, string(raw))
	}

	// 4. 同一 deviceKey 带错误 Bearer → 409 device_already_enrolled
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", strings.Repeat("0", 64), nil, map[string]any{
		"deviceKey": validKey,
		"name":      "Attacker",
		"platform":  "darwin-arm64",
		"version":   "1.0.1",
		"agents":    []string{"claude"},
	})
	if code != 409 || decodeErrCode(t, raw) != "device_already_enrolled" {
		t.Fatalf("re-enroll wrong bearer: want 409 device_already_enrolled, got %d %s", code, string(raw))
	}

	// 5. 同一 deviceKey 带匹配 Bearer → 200 刷新元数据且不回显/不轮换 deviceToken
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/enroll", first.DeviceToken, nil, map[string]any{
		"deviceKey":      validKey,
		"name":           "RenamedIgnored",
		"platform":       "darwin-arm64",
		"version":        "2.0.0",
		"agents":         []string{"claude", "codex"},
		"catalogEnabled": false,
	})
	if code != 200 {
		t.Fatalf("re-enroll matching bearer: want 200, got %d %s", code, string(raw))
	}
	var refreshed map[string]json.RawMessage
	if err := json.Unmarshal(raw, &refreshed); err != nil {
		t.Fatal(err)
	}
	if _, hasToken := refreshed["deviceToken"]; hasToken {
		t.Fatalf("re-enroll must not echo or rotate deviceToken, got %s", string(raw))
	}
	var dev db.Device
	if err := json.Unmarshal(refreshed["device"], &dev); err != nil {
		t.Fatal(err)
	}
	if dev.ID != first.Device.ID || dev.Version != "2.0.0" || dev.Name != "Alice MacBook" || dev.CatalogEnabled {
		t.Fatalf("refreshed device mismatch: %+v", dev)
	}
}

func TestDeviceLifecyclePingAndAuthIsolation(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	userTok := login(t, ts, "alice", "pw123456")

	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("b", 40), "DevBox")

	// 1. 无凭据访问 /api/device/ping → 401 unauthorized
	code, raw := doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", "", nil, nil)
	if code != 401 || decodeErrCode(t, raw) != "unauthorized" {
		t.Fatalf("ping no auth: want 401 unauthorized, got %d %s", code, string(raw))
	}

	// 2. 设备令牌放在 Cookie 中严禁被接受 → 401 unauthorized
	code, raw = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", "", &http.Cookie{
		Name:  "lumen_session",
		Value: devTok,
	}, nil)
	if code != 401 || decodeErrCode(t, raw) != "unauthorized" {
		t.Fatalf("ping device token via cookie: want 401 unauthorized, got %d %s", code, string(raw))
	}

	// 3. 未绑定设备态 ping → mode=device, bound=false, deviceId=devID
	code, raw = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("ping unbound device: want 200, got %d %s", code, string(raw))
	}
	var pingDev struct {
		OK       bool   `json:"ok"`
		Mode     string `json:"mode"`
		Bound    bool   `json:"bound"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(raw, &pingDev); err != nil {
		t.Fatal(err)
	}
	if !pingDev.OK || pingDev.Mode != "device" || pingDev.Bound || pingDev.DeviceID != devID {
		t.Fatalf("unexpected unbound device ping: %+v", pingDev)
	}

	// 4. 用户态 Bearer / Cookie ping → mode=user, bound=true
	for _, tc := range []struct {
		name   string
		bearer string
		cookie *http.Cookie
	}{
		{"bearer", userTok, nil},
		{"cookie", "", &http.Cookie{Name: "lumen_session", Value: userTok}},
	} {
		code, raw = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", tc.bearer, tc.cookie, nil)
		if code != 200 {
			t.Fatalf("ping user (%s): want 200, got %d %s", tc.name, code, string(raw))
		}
		var pingUser struct {
			OK    bool   `json:"ok"`
			Mode  string `json:"mode"`
			Bound bool   `json:"bound"`
		}
		if err := json.Unmarshal(raw, &pingUser); err != nil {
			t.Fatal(err)
		}
		if !pingUser.OK || pingUser.Mode != "user" || !pingUser.Bound {
			t.Fatalf("unexpected user ping (%s): %+v", tc.name, pingUser)
		}
	}

	// 5. 设备态访问纯用户接口 → 401 user_login_required
	for _, p := range []string{"/api/me", "/api/projects", "/api/admin/devices"} {
		code, raw = doJSONReq(t, http.MethodGet, ts.URL+p, devTok, nil, nil)
		if code != 401 || decodeErrCode(t, raw) != "user_login_required" {
			t.Fatalf("device accessing %s: want 401 user_login_required, got %d %s", p, code, string(raw))
		}
	}

	// 6. 无效 Bearer 访问纯用户接口 → 401 unauthorized（非 user_login_required）
	code, raw = doJSONReq(t, http.MethodGet, ts.URL+"/api/me", "invalid-token", nil, nil)
	if code != 401 || decodeErrCode(t, raw) != "unauthorized" {
		t.Fatalf("invalid bearer accessing /api/me: want 401 unauthorized, got %d %s", code, string(raw))
	}
}

func TestDeviceLifecycleBindAndConflictBodyReplace(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	alice, err := s.DB.GetUserByLogin("alice")
	if err != nil {
		t.Fatal(err)
	}
	userTok := login(t, ts, "alice", "pw123456")
	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("c", 40), "Workstation")

	// 1. 未登录 → 401 unauthorized
	code, raw := doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", "", nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 401 || decodeErrCode(t, raw) != "unauthorized" {
		t.Fatalf("bind unauth: want 401 unauthorized, got %d %s", code, string(raw))
	}

	// 2. 设备态 → 401 user_login_required
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", devTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 401 || decodeErrCode(t, raw) != "user_login_required" {
		t.Fatalf("bind with device token: want 401 user_login_required, got %d %s", code, string(raw))
	}

	// 3. 空 deviceToken → 400 bad_request；未知 deviceToken → 404 device_not_found
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", userTok, nil, map[string]string{
		"deviceToken": "",
	})
	if code != 400 || decodeErrCode(t, raw) != "bad_request" {
		t.Fatalf("bind empty token: want 400 bad_request, got %d %s", code, string(raw))
	}
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", userTok, nil, map[string]string{
		"deviceToken": strings.Repeat("f", 64),
	})
	if code != 404 || decodeErrCode(t, raw) != "device_not_found" {
		t.Fatalf("bind unknown token: want 404 device_not_found, got %d %s", code, string(raw))
	}

	// 4. 构造未归属会话 + 冲突会话（新覆盖旧 & 旧不覆盖新）
	insertRow := func(id string, userID, deviceID *string, tid, sha string, updatedAt int64, body string) {
		t.Helper()
		if _, err := s.DB.Exec(`INSERT INTO transcripts
			(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			id, userID, deviceID, tid, "claude-code", sha, updatedAt-100, updatedAt); err != nil {
			t.Fatal(err)
		}
		if err := s.storeTranscriptJSONByID(id, body); err != nil {
			t.Fatal(err)
		}
	}
	uid := alice.ID
	did := devID

	// 独立未归属会话：将被直接认领
	insertRow("tr-claim", nil, &did, "sess-claim", "sha-claim", 1000, `{"id":"sess-claim"}`)
	// 冲突 1：未归属行更新（updated_at=2000 > 1000），需原子替换正文到旧行 ID
	insertRow("tr-old-win-loser", &uid, nil, "sess-conflict-1", "sha-old-1", 1000, `{"v":"old-1"}`)
	insertRow("tr-new-winner", nil, &did, "sess-conflict-1", "sha-new-1", 2000, `{"v":"new-1"}`)
	// 冲突 2：已有行更新（updated_at=3000 >= 1500），保留已有正文，删除冗余行文件
	insertRow("tr-old-keep", &uid, nil, "sess-conflict-2", "sha-old-2", 3000, `{"v":"keep-2"}`)
	insertRow("tr-new-stale", nil, &did, "sess-conflict-2", "sha-new-2", 1500, `{"v":"stale-2"}`)

	// 5. 用户态绑定
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", userTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 200 {
		t.Fatalf("bind success: want 200, got %d %s", code, string(raw))
	}
	var bindResp struct {
		Device             db.Device `json:"device"`
		ClaimedTranscripts int       `json:"claimedTranscripts"`
	}
	if err := json.Unmarshal(raw, &bindResp); err != nil {
		t.Fatal(err)
	}
	if bindResp.Device.ID != devID || bindResp.ClaimedTranscripts != 3 {
		t.Fatalf("unexpected bind resp: %+v", bindResp)
	}

	// 验证磁盘 _by_id 文件替换与清理
	gotConflict1, err := os.ReadFile(s.transcriptByIDPath("tr-old-win-loser"))
	if err != nil || string(gotConflict1) != `{"v":"new-1"}` {
		t.Fatalf("conflict-1 body = %q err=%v, want new-1", string(gotConflict1), err)
	}
	if _, err := os.Stat(s.transcriptByIDPath("tr-new-winner")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tr-new-winner file should be removed, got err=%v", err)
	}
	gotConflict2, err := os.ReadFile(s.transcriptByIDPath("tr-old-keep"))
	if err != nil || string(gotConflict2) != `{"v":"keep-2"}` {
		t.Fatalf("conflict-2 body = %q err=%v, want keep-2", string(gotConflict2), err)
	}
	if _, err := os.Stat(s.transcriptByIDPath("tr-new-stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tr-new-stale file should be removed, got err=%v", err)
	}
	gotClaim, err := os.ReadFile(s.transcriptByIDPath("tr-claim"))
	if err != nil || string(gotClaim) != `{"id":"sess-claim"}` {
		t.Fatalf("tr-claim body = %q err=%v", string(gotClaim), err)
	}

	// 6. 绑定后设备态 ping 变为 bound: true
	code, raw = doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("ping after bind: want 200, got %d %s", code, string(raw))
	}
	var pingAfter struct {
		OK       bool   `json:"ok"`
		Mode     string `json:"mode"`
		Bound    bool   `json:"bound"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(raw, &pingAfter); err != nil {
		t.Fatal(err)
	}
	if !pingAfter.OK || pingAfter.Mode != "device" || !pingAfter.Bound || pingAfter.DeviceID != devID {
		t.Fatalf("ping after bind mismatch: %+v", pingAfter)
	}
}

func TestDeviceLifecycleUnbind(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	createPasswordUser(t, s, "bob", "pw123456")
	aliceTok := login(t, ts, "alice", "pw123456")
	bobTok := login(t, ts, "bob", "pw123456")

	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("d", 40), "Laptop")

	// 未登录 → 401
	code, raw := doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", "", nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 401 || decodeErrCode(t, raw) != "unauthorized" {
		t.Fatalf("unbind unauth: want 401 unauthorized, got %d %s", code, string(raw))
	}

	// 先绑定给 alice
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", aliceTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 200 {
		t.Fatalf("bind alice: want 200, got %d %s", code, string(raw))
	}

	// 1. 非所有者 bob 尝试解绑 → 403 forbidden
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", bobTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 403 || decodeErrCode(t, raw) != "forbidden" {
		t.Fatalf("bob unbind alice device: want 403 forbidden, got %d %s", code, string(raw))
	}

	// 用户态缺少/未知 deviceToken
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", aliceTok, nil, map[string]string{
		"deviceToken": "",
	})
	if code != 400 || decodeErrCode(t, raw) != "bad_request" {
		t.Fatalf("unbind empty token: want 400 bad_request, got %d %s", code, string(raw))
	}
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", aliceTok, nil, map[string]string{
		"deviceToken": strings.Repeat("9", 64),
	})
	if code != 404 || decodeErrCode(t, raw) != "device_not_found" {
		t.Fatalf("unbind unknown token: want 404 device_not_found, got %d %s", code, string(raw))
	}

	// 2. 所有者 alice 解绑 → 200 ok
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", aliceTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 200 {
		t.Fatalf("alice unbind: want 200, got %d %s", code, string(raw))
	}

	// 解绑后 ping 变为 bound: false
	assertBound := func(want bool) {
		t.Helper()
		c, r := doJSONReq(t, http.MethodGet, ts.URL+"/api/device/ping", devTok, nil, nil)
		if c != 200 {
			t.Fatalf("ping status=%d body=%s", c, string(r))
		}
		var out struct {
			Bound    bool   `json:"bound"`
			DeviceID string `json:"deviceId"`
		}
		if err := json.Unmarshal(r, &out); err != nil {
			t.Fatal(err)
		}
		if out.Bound != want || out.DeviceID != devID {
			t.Fatalf("ping bound=%v deviceId=%q, want bound=%v deviceId=%q", out.Bound, out.DeviceID, want, devID)
		}
	}
	assertBound(false)

	// 3. 重新绑定后，用设备态直接解绑自身（无需传 deviceToken）
	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", aliceTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 200 {
		t.Fatalf("rebind alice: want 200, got %d %s", code, string(raw))
	}
	assertBound(true)

	code, raw = doJSONReq(t, http.MethodPost, ts.URL+"/api/device/unbind", devTok, nil, nil)
	if code != 200 {
		t.Fatalf("device self-unbind: want 200, got %d %s", code, string(raw))
	}
	assertBound(false)
}

func TestDeviceLifecycleTranscriptStoreAndMiddlewareHelpers(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	userTok := login(t, ts, "alice", "pw123456")
	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("e", 40), "HelperBox")

	// 1. storeTranscriptJSONByID & openTranscriptJSON 优先 _by_id
	if err := s.storeTranscriptJSONByID("row1", `{"src":"by_id"}`); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Dir(s.transcriptLegacyPath("u1", "row1"))
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.transcriptLegacyPath("u1", "row1"), []byte(`{"src":"legacy"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := s.openTranscriptJSON("row1", "u1")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	f.Close()
	if string(data) != `{"src":"by_id"}` {
		t.Fatalf("openTranscriptJSON prefer _by_id: got %q", string(data))
	}

	// 2. _by_id 不存在时回退 legacy 路径；userID 为空时不回退
	if err := os.WriteFile(s.transcriptLegacyPath("u1", "row-legacy-only"), []byte(`{"src":"legacy-only"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f2, err := s.openTranscriptJSON("row-legacy-only", "u1")
	if err != nil {
		t.Fatal(err)
	}
	data2, _ := io.ReadAll(f2)
	f2.Close()
	if string(data2) != `{"src":"legacy-only"}` {
		t.Fatalf("openTranscriptJSON fallback legacy: got %q", string(data2))
	}
	if _, err := s.openTranscriptJSON("row-legacy-only", ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("openTranscriptJSON empty userID should not fallback, got err=%v", err)
	}

	// 3. removeTranscriptJSON 同时静默清理两处
	s.removeTranscriptJSON("row1", "u1")
	if _, err := os.Stat(s.transcriptByIDPath("row1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("_by_id should be removed, err=%v", err)
	}
	if _, err := os.Stat(s.transcriptLegacyPath("u1", "row1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy should be removed, err=%v", err)
	}

	// 4. Context accessor 在空 context 下不 panic
	emptyReq := httptest.NewRequest(http.MethodGet, "/", nil)
	if UserFrom(emptyReq) != nil || DeviceFrom(emptyReq) != nil || SessionHashFrom(emptyReq) != "" {
		t.Fatalf("empty context accessors should return zero values")
	}

	// 5. requireAuthOrDevice + requireBearer 组合行为
	h := s.requireAuthOrDevice(s.requireBearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"hasDevice": DeviceFrom(r) != nil,
			"deviceId": func() string {
				if d := DeviceFrom(r); d != nil {
					return d.ID
				}
				return ""
			}(),
			"hasUser":     UserFrom(r) != nil,
			"sessionHash": SessionHashFrom(r),
		})
	})))

	// 5a. 设备态 Bearer 放行（不注入 sessionHash）
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+devTok)
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("dual+bearer device: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	var resDev struct {
		HasDevice   bool   `json:"hasDevice"`
		DeviceID    string `json:"deviceId"`
		HasUser     bool   `json:"hasUser"`
		SessionHash string `json:"sessionHash"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resDev); err != nil {
		t.Fatal(err)
	}
	if !resDev.HasDevice || resDev.DeviceID != devID || resDev.HasUser || resDev.SessionHash != "" {
		t.Fatalf("dual+bearer device payload: %+v", resDev)
	}

	// 5b. 用户态 Bearer 放行并注入 sessionHash
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+userTok)
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("dual+bearer user: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	var resUser struct {
		HasDevice   bool   `json:"hasDevice"`
		HasUser     bool   `json:"hasUser"`
		SessionHash string `json:"sessionHash"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resUser); err != nil {
		t.Fatal(err)
	}
	if resUser.HasDevice || !resUser.HasUser || resUser.SessionHash != auth.TokenHash(userTok) {
		t.Fatalf("dual+bearer user payload: %+v", resUser)
	}

	// 5c. 用户态 Cookie 被 requireBearer 拒绝 → 401
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.AddCookie(&http.Cookie{Name: "lumen_session", Value: userTok})
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("dual+bearer user cookie: want 401, got %d", rec.Code)
	}
}

func TestDeviceLifecycleBindPreservesSourceOnReplaceFailure(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	alice, err := s.DB.GetUserByLogin("alice")
	if err != nil {
		t.Fatal(err)
	}
	userTok := login(t, ts, "alice", "pw123456")
	devID, devTok := enrollTestDevice(t, ts.URL, strings.Repeat("f", 40), "PreserveBox")

	// 插入冲突行：未归属行更新（updated_at=2000 > 1000）
	if _, err := s.DB.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, created_at, updated_at)
		VALUES ('tr-dst', ?, NULL, 'sess-fail', 'claude', 'sha-old', 900, 1000),
		       ('tr-src', NULL, ?, 'sess-fail', 'claude', 'sha-new', 900, 2000)`,
		alice.ID, devID); err != nil {
		t.Fatal(err)
	}
	if err := s.storeTranscriptJSONByID("tr-src", `{"v":"must-not-lose"}`); err != nil {
		t.Fatal(err)
	}
	// 用同名目录占据目标文件位置，使 os.Rename 必然失败
	if err := os.MkdirAll(s.transcriptByIDPath("tr-dst"), 0o755); err != nil {
		t.Fatal(err)
	}

	code, raw := doJSONReq(t, http.MethodPost, ts.URL+"/api/device/bind", userTok, nil, map[string]string{
		"deviceToken": devTok,
	})
	if code != 200 {
		t.Fatalf("bind with replace failure should still succeed: want 200, got %d %s", code, string(raw))
	}

	// 源文件 tr-src 不得被删除，以免新正文永久丢失
	got, err := os.ReadFile(s.transcriptByIDPath("tr-src"))
	if err != nil || string(got) != `{"v":"must-not-lose"}` {
		t.Fatalf("source file should be preserved when replace fails: got=%q err=%v", string(got), err)
	}

	// _by_id 目录不得残留 *.tmp 临时文件
	entries, err := os.ReadDir(filepath.Dir(s.transcriptByIDPath("tr-src")))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("stale temp file left behind: %s", e.Name())
		}
	}
}
