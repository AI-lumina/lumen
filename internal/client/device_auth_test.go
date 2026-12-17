package client

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/share"
	"lumen/internal/version"
)

func TestLoadOrCreateDeviceKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)

	key1, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatalf("LoadOrCreateDeviceKey first: %v", err)
	}
	if len(key1) != 64 {
		t.Fatalf("deviceKey len = %d (%q), want 64", len(key1), key1)
	}
	if key1 != strings.ToLower(key1) {
		t.Fatalf("deviceKey = %q, want lowercase hex", key1)
	}
	if _, err := hex.DecodeString(key1); err != nil {
		t.Fatalf("deviceKey is not valid hex: %v", err)
	}

	// 验证已持久化到 <configDir>/device.json
	raw, err := os.ReadFile(filepath.Join(dir, "device.json"))
	if err != nil {
		t.Fatalf("read device.json: %v", err)
	}
	var st DeviceState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("unmarshal device.json: %v", err)
	}
	if st.DeviceKey != key1 {
		t.Fatalf("persisted deviceKey = %q, want %q", st.DeviceKey, key1)
	}

	// 二次读取保持一致
	key2, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatalf("LoadOrCreateDeviceKey second: %v", err)
	}
	if key2 != key1 {
		t.Fatalf("second key = %q, want %q", key2, key1)
	}
}

func TestResetDeviceKeyPreservesOtherHosts(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	devStore := NewMemoryStore()

	key1, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveDeviceAuthWith(devStore, "https://a.example.com", "dev-a", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := SaveDeviceAuthWith(devStore, "https://b.example.com", "dev-b", "tok-b"); err != nil {
		t.Fatal(err)
	}

	key2, err := ResetDeviceKey("https://a.example.com/")
	if err != nil {
		t.Fatalf("ResetDeviceKey: %v", err)
	}
	if len(key2) != 64 || key2 == key1 {
		t.Fatalf("reset key = %q (old=%q), want new 64-char hex", key2, key1)
	}

	// a 的 deviceId 映射已删除，b 的 deviceId 映射应保留
	devA, tokA, err := LoadDeviceAuthWith(devStore, "https://a.example.com")
	if err != nil || tokA != "tok-a" || devA != "" {
		t.Fatalf("host a = (%q, %q, %v), want (\"\", \"tok-a\", nil)", devA, tokA, err)
	}
	devB, tokB, err := LoadDeviceAuthWith(devStore, "https://b.example.com")
	if err != nil || tokB != "tok-b" || devB != "dev-b" {
		t.Fatalf("host b = (%q, %q, %v), want (\"dev-b\", \"tok-b\", nil)", devB, tokB, err)
	}
}

func TestDeviceAuthMultiHost(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	store := NewMemoryStore()

	// 空 host 返回 ErrNoToken
	if _, _, err := LoadDeviceAuthWith(store, "   "); !errors.Is(err, ErrNoToken) {
		t.Fatalf("empty host err = %v, want ErrNoToken", err)
	}
	// 未保存的 host 返回 ErrNoToken
	if _, _, err := LoadDeviceAuthWith(store, "https://one.example.com"); !errors.Is(err, ErrNoToken) {
		t.Fatalf("missing host err = %v, want ErrNoToken", err)
	}

	// 保存前先生成 deviceKey，验证 SaveDeviceAuthWith 不会覆盖已有 deviceKey
	key, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}

	if err := SaveDeviceAuthWith(store, "https://one.example.com/", "dev-1", "dtok-1"); err != nil {
		t.Fatalf("save host 1: %v", err)
	}
	if err := SaveDeviceAuthWith(store, "two.example.com:8080", "dev-2", "dtok-2"); err != nil {
		t.Fatalf("save host 2: %v", err)
	}

	// 读取归一化地址一致，且多 host 互不干扰
	id1, tok1, err := LoadDeviceAuthWith(store, "https://one.example.com")
	if err != nil || id1 != "dev-1" || tok1 != "dtok-1" {
		t.Fatalf("load host 1 = (%q, %q, %v), want (dev-1, dtok-1, nil)", id1, tok1, err)
	}
	id2, tok2, err := LoadDeviceAuthWith(store, "http://two.example.com:8080/")
	if err != nil || id2 != "dev-2" || tok2 != "dtok-2" {
		t.Fatalf("load host 2 = (%q, %q, %v), want (dev-2, dtok-2, nil)", id2, tok2, err)
	}

	// deviceKey 未被破坏
	gotKey, err := LoadOrCreateDeviceKey()
	if err != nil || gotKey != key {
		t.Fatalf("deviceKey changed: got %q, want %q (err=%v)", gotKey, key, err)
	}

	// keyring 有 token 但 device.json 没有该 host 的 deviceId 时不报错
	if err := store.Save("https://three.example.com", "dtok-3"); err != nil {
		t.Fatal(err)
	}
	id3, tok3, err := LoadDeviceAuthWith(store, "https://three.example.com")
	if err != nil || id3 != "" || tok3 != "dtok-3" {
		t.Fatalf("load host 3 = (%q, %q, %v), want (\"\", dtok-3, nil)", id3, tok3, err)
	}
}

func TestClearUserTokenWith(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	userStore := NewMemoryStore()
	devStore := NewMemoryStore()
	host := "https://lumen.example.com"

	if err := SaveServerConfig(ServerConfig{Host: host}); err != nil {
		t.Fatal(err)
	}
	if err := userStore.Save(host, "user-session-token"); err != nil {
		t.Fatal(err)
	}
	key, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveDeviceAuthWith(devStore, host, "dev-keep", "device-token-keep"); err != nil {
		t.Fatal(err)
	}

	// 仅清除用户令牌
	if err := ClearUserTokenWith(userStore, host); err != nil {
		t.Fatalf("ClearUserTokenWith: %v", err)
	}

	// 1. 用户令牌已删除
	if _, err := userStore.Load(host); !errors.Is(err, ErrNoToken) {
		t.Fatalf("user token err = %v, want ErrNoToken", err)
	}
	// 2. server.json 中的 Host 完整保留
	sc, err := LoadServerConfig()
	if err != nil || sc.Host != host {
		t.Fatalf("server.json host = %q (err=%v), want %q", sc.Host, err, host)
	}
	// 3. devStore 和 device.json 完整保留
	devID, devTok, err := LoadDeviceAuthWith(devStore, host)
	if err != nil || devID != "dev-keep" || devTok != "device-token-keep" {
		t.Fatalf("device auth = (%q, %q, %v), want (dev-keep, device-token-keep, nil)", devID, devTok, err)
	}
	gotKey, err := LoadOrCreateDeviceKey()
	if err != nil || gotKey != key {
		t.Fatalf("deviceKey = %q (err=%v), want %q", gotKey, err, key)
	}
}

func TestResolveTargetHost(t *testing.T) {
	oldExe := executablePath
	t.Cleanup(func() { executablePath = oldExe })
	exeDir := t.TempDir()
	executablePath = func() (string, error) { return filepath.Join(exeDir, "lumen.exe"), nil }

	cfgDir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", cfgDir)
	t.Setenv("LUMEN_DEFAULT_HOST", "")
	t.Setenv("LUMEN_UI_DEFAULT_HOST", "")

	// 0. 全部为空 -> 空串
	if got := ResolveTargetHost(); got != "" {
		t.Fatalf("empty env ResolveTargetHost = %q, want empty", got)
	}

	// 1. 仅 defaults.json（最低优先级）
	writeDefaults(t, filepath.Join(cfgDir, "defaults.json"), "https://from-defaults.example.com/")
	if got := ResolveTargetHost(); got != "https://from-defaults.example.com" {
		t.Fatalf("defaults.json ResolveTargetHost = %q, want https://from-defaults.example.com", got)
	}

	// 2. LUMEN_UI_DEFAULT_HOST 覆盖 defaults.json
	t.Setenv("LUMEN_UI_DEFAULT_HOST", "  https://from-ui-env.example.com/ ")
	if got := ResolveTargetHost(); got != "https://from-ui-env.example.com" {
		t.Fatalf("LUMEN_UI_DEFAULT_HOST ResolveTargetHost = %q, want https://from-ui-env.example.com", got)
	}

	// 3. server.json.Host 最优先
	if err := SaveServerConfig(ServerConfig{Host: "  https://from-server-json.example.com/ "}); err != nil {
		t.Fatal(err)
	}
	if got := ResolveTargetHost(); got != "https://from-server-json.example.com" {
		t.Fatalf("server.json ResolveTargetHost = %q, want https://from-server-json.example.com", got)
	}
}

func TestDefaultDeviceInfo(t *testing.T) {
	info := DefaultDeviceInfo([]string{"claude", "codex"}, true)
	if strings.TrimSpace(info.Name) == "" {
		t.Fatalf("Name should not be empty")
	}
	wantPlatform := runtime.GOOS + "/" + runtime.GOARCH
	if info.Platform != wantPlatform {
		t.Fatalf("Platform = %q, want %q", info.Platform, wantPlatform)
	}
	if info.Version != version.Version {
		t.Fatalf("Version = %q, want %q", info.Version, version.Version)
	}
	if len(info.Agents) != 2 || info.Agents[0] != "claude" || info.Agents[1] != "codex" {
		t.Fatalf("Agents = %v, want [claude codex]", info.Agents)
	}
	if !info.CatalogEnabled {
		t.Fatalf("CatalogEnabled = false, want true")
	}
}

func TestEnsureDeviceEnrolledWith_CacheAndPersist(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	userStore := NewMemoryStore()
	devStore := NewMemoryStore()

	var enrollCalls atomic.Int32
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/device/enroll" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		enrollCalls.Add(1)
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode enroll body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device":      map[string]any{"id": "dev_001"},
			"deviceToken": "dtok_001",
		})
	}))
	defer srv.Close()

	info := share.DeviceInfo{
		Name:           "workstation",
		Platform:       "windows/amd64",
		Version:        "1.2.3",
		Agents:         []string{"claude"},
		CatalogEnabled: true,
	}

	// 首次 enroll 请求服务端并落盘
	devID, devTok, err := EnsureDeviceEnrolledWith(context.Background(), userStore, devStore, srv.URL, info)
	if err != nil {
		t.Fatalf("first enroll: %v", err)
	}
	if devID != "dev_001" || devTok != "dtok_001" {
		t.Fatalf("first enroll = (%q, %q), want (dev_001, dtok_001)", devID, devTok)
	}
	if enrollCalls.Load() != 1 {
		t.Fatalf("enroll calls = %d, want 1", enrollCalls.Load())
	}
	if gotBody["name"] != "workstation" || gotBody["platform"] != "windows/amd64" || gotBody["version"] != "1.2.3" {
		t.Fatalf("enroll body = %+v", gotBody)
	}
	if dk, _ := gotBody["deviceKey"].(string); len(dk) != 64 {
		t.Fatalf("enroll deviceKey = %q, want 64-char hex", dk)
	}

	// 验证落盘
	savedID, savedTok, err := LoadDeviceAuthWith(devStore, srv.URL)
	if err != nil || savedID != "dev_001" || savedTok != "dtok_001" {
		t.Fatalf("persisted = (%q, %q, %v)", savedID, savedTok, err)
	}

	// 二次调用命中本地缓存，不再请求服务端
	devID2, devTok2, err := EnsureDeviceEnrolledWith(context.Background(), userStore, devStore, srv.URL+"/", info)
	if err != nil {
		t.Fatalf("second enroll: %v", err)
	}
	if devID2 != "dev_001" || devTok2 != "dtok_001" {
		t.Fatalf("second enroll = (%q, %q), want (dev_001, dtok_001)", devID2, devTok2)
	}
	if enrollCalls.Load() != 1 {
		t.Fatalf("second enroll should hit cache, got %d calls", enrollCalls.Load())
	}
}

func TestEnsureDeviceEnrolledWith_409SelfHeal(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	devStore := NewMemoryStore()

	origKey, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}

	var seenKeys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/device/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var in struct {
			DeviceKey string `json:"deviceKey"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		seenKeys = append(seenKeys, in.DeviceKey)
		if len(seenKeys) == 1 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"device_already_enrolled"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device":      map[string]any{"id": "dev_healed"},
			"deviceToken": "dtok_healed",
		})
	}))
	defer srv.Close()

	info := DefaultDeviceInfo([]string{"claude"}, true)
	devID, devTok, err := EnsureDeviceEnrolledWith(context.Background(), nil, devStore, srv.URL, info)
	if err != nil {
		t.Fatalf("409 self-heal enroll: %v", err)
	}
	if devID != "dev_healed" || devTok != "dtok_healed" {
		t.Fatalf("got (%q, %q), want (dev_healed, dtok_healed)", devID, devTok)
	}
	if len(seenKeys) != 2 {
		t.Fatalf("enroll attempts = %d, want 2", len(seenKeys))
	}
	if seenKeys[0] != origKey {
		t.Fatalf("first key = %q, want original %q", seenKeys[0], origKey)
	}
	if seenKeys[1] == origKey || len(seenKeys[1]) != 64 {
		t.Fatalf("retry key = %q (orig=%q), want rotated 64-char hex", seenKeys[1], origKey)
	}

	// 新 key 已写回 device.json
	currentKey, err := LoadOrCreateDeviceKey()
	if err != nil || currentKey != seenKeys[1] {
		t.Fatalf("persisted key = %q, want %q (err=%v)", currentKey, seenKeys[1], err)
	}
}

func TestEnsureDeviceEnrolledWith_LegacyUserBind(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	userStore := NewMemoryStore()
	devStore := NewMemoryStore()

	var bindCalls atomic.Int32
	var bindAuth, bindDevToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device/enroll":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":      map[string]any{"id": "dev_legacy"},
				"deviceToken": "dtok_legacy",
			})
		case "/api/device/bind":
			bindCalls.Add(1)
			bindAuth = r.Header.Get("Authorization")
			var in struct {
				DeviceToken string `json:"deviceToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			bindDevToken = in.DeviceToken
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":             map[string]any{"id": "dev_legacy"},
				"claimedTranscripts": 3,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 预先在 userStore 放入老用户 token
	if err := userStore.Save(srv.URL, "legacy-user-tok"); err != nil {
		t.Fatal(err)
	}

	info := DefaultDeviceInfo([]string{"codex"}, false)
	devID, devTok, err := EnsureDeviceEnrolledWith(context.Background(), userStore, devStore, srv.URL, info)
	if err != nil {
		t.Fatalf("enroll with legacy user token: %v", err)
	}
	if devID != "dev_legacy" || devTok != "dtok_legacy" {
		t.Fatalf("got (%q, %q)", devID, devTok)
	}
	if bindCalls.Load() != 1 {
		t.Fatalf("bind calls = %d, want 1", bindCalls.Load())
	}
	if bindAuth != "Bearer legacy-user-tok" {
		t.Fatalf("bind Authorization = %q, want Bearer legacy-user-tok", bindAuth)
	}
	if bindDevToken != "dtok_legacy" {
		t.Fatalf("bind deviceToken = %q, want dtok_legacy", bindDevToken)
	}
}

func TestEnsureDeviceEnrolledWith_LegacyBindFailureDoesNotBlock(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	userStore := NewMemoryStore()
	devStore := NewMemoryStore()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device/enroll":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":      map[string]any{"id": "dev_ok"},
				"deviceToken": "dtok_ok",
			})
		case "/api/device/bind":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"internal"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := userStore.Save(srv.URL, "stale-user-tok"); err != nil {
		t.Fatal(err)
	}

	devID, devTok, err := EnsureDeviceEnrolledWith(context.Background(), userStore, devStore, srv.URL, DefaultDeviceInfo(nil, true))
	if err != nil {
		t.Fatalf("bind failure should not fail enroll: %v", err)
	}
	if devID != "dev_ok" || devTok != "dtok_ok" {
		t.Fatalf("got (%q, %q)", devID, devTok)
	}
}

func TestDeviceEnrollExistingTokenFallback(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		// 刷新已注册设备时，服务端不重复下发 deviceToken
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device": map[string]any{"id": "dev_existing"},
		})
	}))
	defer srv.Close()

	devID, devTok, err := DeviceEnroll(context.Background(), srv.URL, strings.Repeat("a", 64), "existing-tok", DefaultDeviceInfo([]string{"claude"}, true))
	if err != nil {
		t.Fatalf("DeviceEnroll refresh: %v", err)
	}
	if gotAuth != "Bearer existing-tok" {
		t.Fatalf("Authorization = %q, want Bearer existing-tok", gotAuth)
	}
	if devID != "dev_existing" || devTok != "existing-tok" {
		t.Fatalf("got (%q, %q), want (dev_existing, existing-tok)", devID, devTok)
	}
}

func TestDeviceBindUnbindPing(t *testing.T) {
	var (
		bindMethod, bindPath, bindAuth, bindToken       string
		unbindMethod, unbindPath, unbindAuth, unbindTok string
		pingMethod, pingPath, pingAuth                  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device/bind":
			bindMethod, bindPath = r.Method, r.URL.Path
			bindAuth = r.Header.Get("Authorization")
			var in struct {
				DeviceToken string `json:"deviceToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			bindToken = in.DeviceToken
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device":             map[string]any{"id": "dev_1"},
				"claimedTranscripts": 7,
			})
		case "/api/device/unbind":
			unbindMethod, unbindPath = r.Method, r.URL.Path
			unbindAuth = r.Header.Get("Authorization")
			var in struct {
				DeviceToken string `json:"deviceToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			unbindTok = in.DeviceToken
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/api/device/ping":
			pingMethod, pingPath = r.Method, r.URL.Path
			pingAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":       true,
				"mode":     "device",
				"bound":    true,
				"deviceId": "dev_1",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. DeviceBind
	claimed, err := DeviceBind(context.Background(), srv.URL, "user-tok", "dev-tok")
	if err != nil {
		t.Fatalf("DeviceBind: %v", err)
	}
	if bindMethod != http.MethodPost || bindPath != "/api/device/bind" {
		t.Fatalf("bind req = %s %s", bindMethod, bindPath)
	}
	if bindAuth != "Bearer user-tok" || bindToken != "dev-tok" || claimed != 7 {
		t.Fatalf("bind = (auth=%q, token=%q, claimed=%d)", bindAuth, bindToken, claimed)
	}

	// 2. DeviceUnbind
	if err := DeviceUnbind(context.Background(), srv.URL, "auth-tok", "dev-tok"); err != nil {
		t.Fatalf("DeviceUnbind: %v", err)
	}
	if unbindMethod != http.MethodPost || unbindPath != "/api/device/unbind" {
		t.Fatalf("unbind req = %s %s", unbindMethod, unbindPath)
	}
	if unbindAuth != "Bearer auth-tok" || unbindTok != "dev-tok" {
		t.Fatalf("unbind = (auth=%q, token=%q)", unbindAuth, unbindTok)
	}

	// 3. DevicePing
	mode, bound, err := DevicePing(context.Background(), srv.URL, "dev-tok")
	if err != nil {
		t.Fatalf("DevicePing: %v", err)
	}
	if pingMethod != http.MethodGet || pingPath != "/api/device/ping" {
		t.Fatalf("ping req = %s %s", pingMethod, pingPath)
	}
	if pingAuth != "Bearer dev-tok" || mode != "device" || !bound {
		t.Fatalf("ping = (auth=%q, mode=%q, bound=%v)", pingAuth, mode, bound)
	}
}

func TestEnsureDeviceEnrolledWith_ConcurrentSameHost(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	devStore := NewMemoryStore()

	var enrollCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/device/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		n := enrollCalls.Add(1)
		time.Sleep(30 * time.Millisecond)
		if n > 1 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"device_already_enrolled"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device":      map[string]any{"id": "dev_single"},
			"deviceToken": "dtok_single",
		})
	}))
	defer srv.Close()

	const workers = 5
	start := make(chan struct{})
	var wg sync.WaitGroup
	ids := make([]string, workers)
	toks := make([]string, workers)
	errs := make([]error, workers)

	info := DefaultDeviceInfo([]string{"claude"}, true)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			ids[idx], toks[idx], errs[idx] = EnsureDeviceEnrolledWith(context.Background(), nil, devStore, srv.URL, info)
		}(i)
	}
	close(start)
	wg.Wait()

	if enrollCalls.Load() != 1 {
		t.Fatalf("enroll calls = %d, want 1", enrollCalls.Load())
	}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err = %v", i, errs[i])
		}
		if ids[i] != "dev_single" || toks[i] != "dtok_single" {
			t.Fatalf("worker %d = (%q, %q), want (dev_single, dtok_single)", i, ids[i], toks[i])
		}
	}
}

func TestEnsureDeviceEnrolledWith_409CrossProcessReuse(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	devStore := NewMemoryStore()

	origKey, err := LoadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}

	var enrollCalls atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/device/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		enrollCalls.Add(1)
		// 模拟并发进程（如 watcher）抢先完成注册并将设备令牌落盘
		if err := SaveDeviceAuthWith(devStore, srvURL, "dev_peer", "dtok_peer"); err != nil {
			t.Errorf("simulate peer save: %v", err)
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"device_already_enrolled"}`))
	}))
	defer srv.Close()
	srvURL = srv.URL

	devID, devTok, err := EnsureDeviceEnrolledWith(context.Background(), nil, devStore, srv.URL, DefaultDeviceInfo([]string{"claude"}, true))
	if err != nil {
		t.Fatalf("cross-process 409 reuse err = %v", err)
	}
	if devID != "dev_peer" || devTok != "dtok_peer" {
		t.Fatalf("got (%q, %q), want (dev_peer, dtok_peer)", devID, devTok)
	}
	if enrollCalls.Load() != 1 {
		t.Fatalf("enroll calls = %d, want 1 (should not retry after finding peer token)", enrollCalls.Load())
	}
	// 严禁调用 ResetDeviceKey：原 deviceKey 必须保持不变
	curKey, err := LoadOrCreateDeviceKey()
	if err != nil || curKey != origKey {
		t.Fatalf("deviceKey = %q (err=%v), want original %q unchanged", curKey, err, origKey)
	}
}

func TestEnsureDeviceEnrolledWith_Double409StopsAfterOneRetry(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	devStore := NewMemoryStore()

	var enrollCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/device/enroll" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		enrollCalls.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"device_already_enrolled"}`))
	}))
	defer srv.Close()

	_, _, err := EnsureDeviceEnrolledWith(context.Background(), nil, devStore, srv.URL, DefaultDeviceInfo(nil, true))
	if err == nil {
		t.Fatalf("expected error on double 409, got nil")
	}
	status, code, ok := APIErrorStatus(err)
	if !ok || status != http.StatusConflict || code != "device_already_enrolled" {
		t.Fatalf("err = %v (status=%d code=%q ok=%v), want 409 device_already_enrolled", err, status, code, ok)
	}
	if enrollCalls.Load() != 2 {
		t.Fatalf("enroll calls = %d, want 2 (1 initial + 1 retry)", enrollCalls.Load())
	}
}

func TestLoadLegacyUserToken_EmptyNormalizedFallsBackToRawHost(t *testing.T) {
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	userStore := NewMemoryStore()

	// normalized host 返回 ("", nil)，而未归一化 raw host 存有真实老令牌
	if err := userStore.Save("http://legacy.example.com", ""); err != nil {
		t.Fatal(err)
	}
	if err := userStore.Save("legacy.example.com", "legacy-raw-tok"); err != nil {
		t.Fatal(err)
	}
	if err := SaveServerConfig(ServerConfig{Host: "legacy.example.com"}); err != nil {
		t.Fatal(err)
	}

	got, err := loadLegacyUserToken(userStore, "http://legacy.example.com")
	if err != nil || got != "legacy-raw-tok" {
		t.Fatalf("loadLegacyUserToken = (%q, %v), want (legacy-raw-tok, nil)", got, err)
	}
}
