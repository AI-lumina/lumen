package uiconsole

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"lumen/internal/client"
	"lumen/internal/share"
)

// TestDeviceFirstDualProxy 验证桌面壳未登录双态代理契约（设计 2026-12-17 §4.3）：
//   - 已登录优先用用户令牌；
//   - 未登录有 deviceToken 直接带 Bearer <deviceToken> 转发；
//   - 未登录无 deviceToken 时自动触发一次 EnsureEnrolled 后转发，单次请求不重复 enroll；
//   - 上游返回 401 user_login_required 原样透传；
//   - 未配置服务器地址返回 400 server_not_configured；
//   - 老服务端 enroll 404 返回 401 user_login_required；
//   - 服务器不可达返回 502 server_unreachable。
func TestDeviceFirstDualProxy(t *testing.T) {
	t.Run("有deviceToken直接转发且已登录优先用户令牌", func(t *testing.T) {
		var mu sync.Mutex
		var gotAuths []string
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			gotAuths = append(gotAuths, r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/projects" && r.Header.Get("Authorization") == "Bearer dev-tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"user_login_required"}`))
				return
			}
			_, _ = w.Write([]byte(`{"transcripts":[{"id":"t-dev"}]}`))
		}))
		t.Cleanup(up.Close)

		f := newFixture(t)
		f.authErr = client.ErrNoToken
		f.serverURL = up.URL
		var loadDevCalls atomic.Int32

		f.start(t, func(o *Opts) {
			o.ResolveHost = func() string { return up.URL }
			o.LoadDeviceAuth = func(host string) (string, string, error) {
				loadDevCalls.Add(1)
				if host == up.URL {
					return "dev-1", "dev-tok-1", nil
				}
				return "", "", client.ErrNoToken
			}
		})

		// 未登录访问 /api/transcripts → 走 deviceToken
		code, body, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		if code != http.StatusOK || !strings.Contains(string(body), "t-dev") {
			t.Fatalf("未登录应通过设备令牌转发：%d %s", code, body)
		}
		mu.Lock()
		firstAuth := gotAuths[len(gotAuths)-1]
		mu.Unlock()
		if firstAuth != "Bearer dev-tok-1" {
			t.Fatalf("上游应收到设备令牌，得到 %q", firstAuth)
		}

		// 服务端返回 401 user_login_required 原样透传
		code, body, _ = f.do(t, http.MethodGet, "/api/projects", nil, true)
		if code != http.StatusUnauthorized || !strings.Contains(string(body), "user_login_required") {
			t.Fatalf("401 user_login_required 应原样透传：%d %s", code, body)
		}

		// 已登录后优先用用户令牌（不走设备令牌）
		beforeDevCalls := loadDevCalls.Load()
		f.authErr = nil
		code, _, _ = f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		if code != http.StatusOK {
			t.Fatalf("已登录请求应 200，得到 %d", code)
		}
		mu.Lock()
		lastAuth := gotAuths[len(gotAuths)-1]
		mu.Unlock()
		if lastAuth != "Bearer tok-xxxxxxxx" {
			t.Fatalf("已登录应优先使用用户令牌，得到 %q", lastAuth)
		}
		if loadDevCalls.Load() != beforeDevCalls {
			t.Fatalf("已登录请求不应再查询设备令牌")
		}
	})

	t.Run("无deviceToken时自动EnsureEnrolled后转发且单次请求不重复", func(t *testing.T) {
		var seenAuth atomic.Value
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"transcripts":[]}`))
		}))
		t.Cleanup(up.Close)

		f := newFixture(t)
		f.authErr = client.ErrNoToken
		var mu sync.Mutex
		var storedTok string
		var enrollCalls, loadDevCalls atomic.Int32

		f.start(t, func(o *Opts) {
			o.ResolveHost = func() string { return up.URL }
			o.LoadDeviceAuth = func(host string) (string, string, error) {
				loadDevCalls.Add(1)
				mu.Lock()
				defer mu.Unlock()
				if storedTok == "" {
					return "", "", client.ErrNoToken
				}
				return "dev-enrolled", storedTok, nil
			}
			o.EnsureEnrolled = func(ctx context.Context, host string) (string, string, error) {
				enrollCalls.Add(1)
				mu.Lock()
				storedTok = "dev-tok-fresh"
				mu.Unlock()
				return "dev-enrolled", "dev-tok-fresh", nil
			}
		})

		// start 会打一次 /api/status（不触发 EnsureEnrolled），重置计数器
		loadDevCalls.Store(0)
		enrollCalls.Store(0)

		code, _, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		if code != http.StatusOK {
			t.Fatalf("自动 enroll 后转发应 200，得到 %d", code)
		}
		if got, _ := seenAuth.Load().(string); got != "Bearer dev-tok-fresh" {
			t.Fatalf("上游应收到新注册的设备令牌，得到 %q", got)
		}
		if enrollCalls.Load() != 1 {
			t.Fatalf("单次请求 EnsureEnrolled 应只调用 1 次，得到 %d", enrollCalls.Load())
		}
		if loadDevCalls.Load() != 1 {
			t.Fatalf("单次请求 LoadDeviceAuth 应只调用 1 次，得到 %d", loadDevCalls.Load())
		}
	})

	t.Run("无host返回400 server_not_configured", func(t *testing.T) {
		f := newFixture(t)
		f.authErr = client.ErrNoToken
		f.start(t, func(o *Opts) {
			o.ResolveHost = func() string { return "" }
			o.LoadDeviceAuth = func(host string) (string, string, error) {
				return "", "", client.ErrNoToken
			}
		})

		code, body, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		if code != http.StatusBadRequest || m["error"] != "server_not_configured" {
			t.Fatalf("无服务器地址应 400 server_not_configured，得到 %d %s", code, body)
		}
	})

	t.Run("老服务端enroll 404返回401 user_login_required", func(t *testing.T) {
		oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		}))
		t.Cleanup(oldSrv.Close)

		f := newFixture(t)
		f.authErr = client.ErrNoToken
		f.start(t, func(o *Opts) {
			o.ResolveHost = func() string { return oldSrv.URL }
			o.LoadDeviceAuth = func(host string) (string, string, error) {
				return "", "", client.ErrNoToken
			}
			o.EnsureEnrolled = func(ctx context.Context, host string) (string, string, error) {
				return client.DeviceEnroll(ctx, host, strings.Repeat("a", 64), "", share.DeviceInfo{Name: "test", Platform: "windows/amd64"})
			}
		})

		code, body, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		if code != http.StatusUnauthorized || m["error"] != "user_login_required" {
			t.Fatalf("老服务端 404 应降级为 401 user_login_required，得到 %d %s", code, body)
		}
	})

	t.Run("enroll网络错误返回502 server_unreachable", func(t *testing.T) {
		f := newFixture(t)
		f.authErr = client.ErrNoToken
		f.start(t, func(o *Opts) {
			o.ResolveHost = func() string { return "http://127.0.0.1:1" }
			o.LoadDeviceAuth = func(host string) (string, string, error) {
				return "", "", client.ErrNoToken
			}
			o.EnsureEnrolled = func(ctx context.Context, host string) (string, string, error) {
				return "", "", errors.New("dial tcp: connection refused")
			}
		})

		code, body, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		if code != http.StatusBadGateway || m["error"] != "server_unreachable" {
			t.Fatalf("enroll 网络错误应 502 server_unreachable，得到 %d %s", code, body)
		}
	})
}

// TestShellLoginSameHostBindsWithoutRestartingWatcher 验证同服登录时：
// Login → EnsureEnrolled → BindDevice → SaveAuth，且绝不停止 watcher，返回 claimedTranscripts。
func TestShellLoginSameHostBindsWithoutRestartingWatcher(t *testing.T) {
	f := newFixture(t)
	host := "https://team.example.com"

	var mu sync.Mutex
	var steps []string
	record := func(s string) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	}

	var stopCalls, startCalls atomic.Int32
	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string { return host }
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			record("stop_watcher")
			return nil
		}
		o.StartWatcher = func() error {
			startCalls.Add(1)
			record("start_watcher")
			return nil
		}
		o.Login = func(ctx context.Context, h, u, p string) (string, *client.UserInfo, error) {
			record("login:" + h)
			return "user-tok-1", &client.UserInfo{ID: "u1", Username: u}, nil
		}
		o.EnsureEnrolled = func(ctx context.Context, h string) (string, string, error) {
			record("enroll:" + h)
			return "dev-1", "dev-tok-1", nil
		}
		o.BindDevice = func(ctx context.Context, h, userTok, devTok string) (int, error) {
			record("bind:" + h + ":" + userTok + ":" + devTok)
			return 7, nil
		}
		o.SaveAuth = func(h, tok string) error {
			record("save:" + h + ":" + tok)
			return nil
		}
	})

	code, m := postAuthed(t, f, shellLoginPath, map[string]string{
		"host":     host + "/", // 带尾斜杠归一化后与 host 相同
		"username": "alice",
		"password": "secret",
	})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("同服登录应 200：%d %v", code, m)
	}
	if m["claimedTranscripts"] != float64(7) {
		t.Fatalf("claimedTranscripts 应为 7，得到 %v", m["claimedTranscripts"])
	}
	if stopCalls.Load() != 0 {
		t.Fatalf("同服登录绝不应调用 StopWatcher，得到 %d", stopCalls.Load())
	}
	if startCalls.Load() != 1 {
		t.Fatalf("同服登录应调用 StartWatcher 1 次，得到 %d", startCalls.Load())
	}
	wantSteps := []string{
		"login:" + host,
		"enroll:" + host,
		"bind:" + host + ":user-tok-1:dev-tok-1",
		"save:" + host + ":user-tok-1",
		"start_watcher",
	}
	mu.Lock()
	gotSteps := append([]string(nil), steps...)
	mu.Unlock()
	if !slices.Equal(gotSteps, wantSteps) {
		t.Fatalf("执行顺序不符：\ngot:  %v\nwant: %v", gotSteps, wantSteps)
	}
}

// TestShellLoginSwitchHostRestartsWatcher 验证登录切换到不同服务器时先停旧 watcher 再启动新 watcher。
func TestShellLoginSwitchHostRestartsWatcher(t *testing.T) {
	f := newFixture(t)
	oldHost := "https://server-a.example.com"
	newHost := "https://server-b.example.com"

	var mu sync.Mutex
	var watcherOps []string
	var stopCalls, startCalls atomic.Int32

	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string { return oldHost }
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			mu.Lock()
			watcherOps = append(watcherOps, "stop")
			mu.Unlock()
			return nil
		}
		o.StartWatcher = func() error {
			startCalls.Add(1)
			mu.Lock()
			watcherOps = append(watcherOps, "start")
			mu.Unlock()
			return nil
		}
		o.Login = func(ctx context.Context, h, u, p string) (string, *client.UserInfo, error) {
			return "user-tok-b", &client.UserInfo{ID: "u1", Username: u}, nil
		}
		o.EnsureEnrolled = func(ctx context.Context, h string) (string, string, error) {
			return "dev-b", "dev-tok-b", nil
		}
		o.BindDevice = func(ctx context.Context, h, userTok, devTok string) (int, error) {
			return 2, nil
		}
		o.SaveAuth = func(h, tok string) error { return nil }
	})

	code, m := postAuthed(t, f, shellLoginPath, map[string]string{
		"host":     newHost,
		"username": "alice",
		"password": "secret",
	})
	if code != http.StatusOK || m["ok"] != true || m["host"] != newHost {
		t.Fatalf("切服登录应 200：%d %v", code, m)
	}
	if stopCalls.Load() != 1 || startCalls.Load() != 1 {
		t.Fatalf("切服应先停再启 watcher：stop=%d start=%d", stopCalls.Load(), startCalls.Load())
	}
	mu.Lock()
	gotOps := append([]string(nil), watcherOps...)
	mu.Unlock()
	if !slices.Equal(gotOps, []string{"stop", "start"}) {
		t.Fatalf("watcher 操作顺序应为 [stop start]，得到 %v", gotOps)
	}
}

// TestShellLogoutUnbindsAndKeepsWatcherRunning 验证设备优先模式下退出登录：
// 调用 UnbindDevice、Logout、ClearUserToken，绝不调用 StopWatcher 和 ClearLocalState，
// 退出后立刻请求 /api/transcripts 自动无缝切回 deviceToken 代理。
func TestShellLogoutUnbindsAndKeepsWatcherRunning(t *testing.T) {
	var seenAuth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"transcripts":[{"id":"after-logout"}]}`))
	}))
	t.Cleanup(up.Close)

	f := newFixture(t)
	var mu sync.Mutex
	loggedIn := true
	var steps []string
	record := func(s string) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	}

	var stopCalls, clearLocalCalls, clearAuthCalls atomic.Int32

	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string { return up.URL }
		o.LoadAuth = func() (string, string, error) {
			mu.Lock()
			ok := loggedIn
			mu.Unlock()
			if !ok {
				return "", "", client.ErrNoToken
			}
			return up.URL, "user-tok-1", nil
		}
		o.LoadDeviceAuth = func(host string) (string, string, error) {
			if host == up.URL {
				return "dev-1", "dev-tok-1", nil
			}
			return "", "", client.ErrNoToken
		}
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			return nil
		}
		o.ClearLocalState = func() error {
			clearLocalCalls.Add(1)
			return nil
		}
		o.ClearAuth = func(host string) error {
			clearAuthCalls.Add(1)
			return nil
		}
		o.UnbindDevice = func(ctx context.Context, host, authTok, devTok string) error {
			record("unbind:" + host + ":" + authTok + ":" + devTok)
			return nil
		}
		o.Logout = func(ctx context.Context, host, tok string) error {
			record("logout:" + host + ":" + tok)
			return nil
		}
		o.ClearUserToken = func(host string) error {
			mu.Lock()
			loggedIn = false
			mu.Unlock()
			record("clear_user:" + host)
			return nil
		}
	})

	// 退出登录
	code, m := postAuthed(t, f, shellLogoutPath, map[string]string{})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("logout 应 200：%d %v", code, m)
	}
	if stopCalls.Load() != 0 {
		t.Fatalf("设备优先模式下 logout 绝不应停止 watcher，StopWatcher 调用次数 = %d", stopCalls.Load())
	}
	if clearLocalCalls.Load() != 0 {
		t.Fatalf("设备优先模式下 logout 绝不应清空采集指纹，ClearLocalState 调用次数 = %d", clearLocalCalls.Load())
	}
	if clearAuthCalls.Load() != 0 {
		t.Fatalf("设备优先模式下应调用 ClearUserToken 而非 ClearAuth，ClearAuth 调用次数 = %d", clearAuthCalls.Load())
	}
	wantSteps := []string{
		"unbind:" + up.URL + ":user-tok-1:dev-tok-1",
		"logout:" + up.URL + ":user-tok-1",
		"clear_user:" + up.URL,
	}
	mu.Lock()
	gotSteps := append([]string(nil), steps...)
	mu.Unlock()
	if !slices.Equal(gotSteps, wantSteps) {
		t.Fatalf("logout 执行步骤不符：\ngot:  %v\nwant: %v", gotSteps, wantSteps)
	}

	// 退出后立刻请求 /api/transcripts → 自动无缝切回 deviceToken
	code, body, _ := f.do(t, http.MethodGet, "/api/transcripts", nil, true)
	if code != http.StatusOK || !strings.Contains(string(body), "after-logout") {
		t.Fatalf("退出后应立即以设备令牌代理：%d %s", code, body)
	}
	if got, _ := seenAuth.Load().(string); got != "Bearer dev-tok-1" {
		t.Fatalf("退出后上游应收到设备令牌，得到 %q", got)
	}
}

// TestShellServerAndDeviceStatus 验证 POST /api/shell/server、GET /api/shell 与 GET /api/status 的设备态字段。
func TestShellServerAndDeviceStatus(t *testing.T) {
	f := newFixture(t)
	f.authErr = client.ErrNoToken

	var mu sync.Mutex
	curHost := ""
	devMap := map[string]struct{ id, tok string }{}
	enrollFail := false
	watching := false
	var stopCalls, startCalls atomic.Int32

	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string {
			mu.Lock()
			defer mu.Unlock()
			return curHost
		}
		o.SaveServerHost = func(host string) error {
			mu.Lock()
			curHost = host
			mu.Unlock()
			return nil
		}
		o.LoadDeviceAuth = func(host string) (string, string, error) {
			mu.Lock()
			defer mu.Unlock()
			d, ok := devMap[host]
			if !ok || d.tok == "" {
				return "", "", client.ErrNoToken
			}
			return d.id, d.tok, nil
		}
		o.EnsureEnrolled = func(ctx context.Context, host string) (string, string, error) {
			mu.Lock()
			defer mu.Unlock()
			if enrollFail {
				return "", "", errors.New("server unreachable")
			}
			id := "dev-" + strings.TrimPrefix(host, "https://")
			tok := "tok-" + id
			devMap[host] = struct{ id, tok string }{id: id, tok: tok}
			return id, tok, nil
		}
		o.WatcherRunning = func() bool {
			mu.Lock()
			defer mu.Unlock()
			return watching
		}
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			mu.Lock()
			watching = false
			mu.Unlock()
			return nil
		}
		o.StartWatcher = func() error {
			startCalls.Add(1)
			mu.Lock()
			watching = true
			mu.Unlock()
			return nil
		}
	})

	// 1. 非法地址 → 400 bad_server_address
	code, m := postAuthed(t, f, shellServerPath, map[string]string{"host": "ftp://bad.host"})
	if code != http.StatusBadRequest || m["error"] != "bad_server_address" {
		t.Fatalf("非法地址应 400 bad_server_address：%d %v", code, m)
	}

	// 2. 首次配置合法服务器 → 保存 + enroll + 拉起 watcher
	code, m = postAuthed(t, f, shellServerPath, map[string]string{"host": "https://s1.example.com/"})
	if code != http.StatusOK || m["ok"] != true || m["host"] != "https://s1.example.com" || m["deviceReady"] != true || m["deviceId"] != "dev-s1.example.com" {
		t.Fatalf("首次设置服务器：%d %v", code, m)
	}
	if stopCalls.Load() != 0 || startCalls.Load() != 1 {
		t.Fatalf("首次设置应只启动不停止 watcher：stop=%d start=%d", stopCalls.Load(), startCalls.Load())
	}

	// 3. GET /api/shell 反映设备就绪态
	code, m = getAuthed(t, f, shellInfoPath)
	if code != http.StatusOK || m["host"] != "https://s1.example.com" || m["loggedIn"] != false || m["deviceReady"] != true || m["deviceId"] != "dev-s1.example.com" || m["watchRunning"] != true {
		t.Fatalf("GET /api/shell（未登录设备态）：%d %v", code, m)
	}

	// 4. GET /api/status 反映未登录时的 teamWebURL 与 device 信息
	code, m = getAuthed(t, f, "/api/status")
	if code != http.StatusOK || m["teamWebURL"] != "https://s1.example.com" {
		t.Fatalf("GET /api/status teamWebURL 应填当前 host：%d %v", code, m)
	}
	devInfo, ok := m["device"].(map[string]any)
	if !ok || devInfo["ready"] != true || devInfo["id"] != "dev-s1.example.com" || devInfo["bound"] != false || devInfo["host"] != "https://s1.example.com" {
		t.Fatalf("GET /api/status device 字段不符：%v", m["device"])
	}

	// 5. 登录后 GET /api/status 的 device.bound 为 true
	f.authErr = nil
	f.serverURL = "https://s1.example.com"
	f.user = "alice"
	_, m = getAuthed(t, f, "/api/status")
	devInfo = m["device"].(map[string]any)
	if devInfo["bound"] != true {
		t.Fatalf("登录后 device.bound 应为 true：%v", devInfo)
	}
	f.authErr = client.ErrNoToken
	f.user = ""

	// 6. 切换服务器且 enroll 失败 → 不阻断保存，返回 deviceReady: false，且先停旧 watcher 再启动
	mu.Lock()
	enrollFail = true
	mu.Unlock()
	code, m = postAuthed(t, f, shellServerPath, map[string]string{"host": "https://s2.example.com"})
	if code != http.StatusOK || m["ok"] != true || m["host"] != "https://s2.example.com" || m["deviceReady"] != false {
		t.Fatalf("enroll 失败不应阻断保存：%d %v", code, m)
	}
	if stopCalls.Load() != 1 || startCalls.Load() != 2 {
		t.Fatalf("切换服务器应重启 watcher：stop=%d start=%d", stopCalls.Load(), startCalls.Load())
	}
}

// TestHostCaseInsensitiveDoesNotRestartWatcher 验证主机名大小写差异（https://Team.Example.com/）
// 在登录和保存服务器地址时均视为同一服务器，不触发 StopWatcher。
func TestHostCaseInsensitiveDoesNotRestartWatcher(t *testing.T) {
	f := newFixture(t)
	var stopCalls, startCalls atomic.Int32
	var savedServerHost, savedAuthHost string

	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string { return "https://team.example.com" }
		o.WatcherRunning = func() bool { return true }
		o.StopWatcher = func() error {
			stopCalls.Add(1)
			return nil
		}
		o.StartWatcher = func() error {
			startCalls.Add(1)
			return nil
		}
		o.SaveServerHost = func(h string) error {
			savedServerHost = h
			return nil
		}
		o.Login = func(ctx context.Context, h, u, p string) (string, *client.UserInfo, error) {
			return "user-tok", &client.UserInfo{ID: "u1", Username: u}, nil
		}
		o.EnsureEnrolled = func(ctx context.Context, h string) (string, string, error) {
			return "dev-1", "dev-tok", nil
		}
		o.BindDevice = func(ctx context.Context, h, userTok, devTok string) (int, error) {
			return 0, nil
		}
		o.SaveAuth = func(h, tok string) error {
			savedAuthHost = h
			return nil
		}
	})

	// 1. POST /api/shell/server 传入大写主机名
	code, m := postAuthed(t, f, shellServerPath, map[string]string{"host": "https://Team.Example.com/"})
	if code != http.StatusOK || m["ok"] != true || savedServerHost != "https://team.example.com" {
		t.Fatalf("大小写同服保存应 200 且归一化小写：%d %v saved=%q", code, m, savedServerHost)
	}
	if stopCalls.Load() != 0 {
		t.Fatalf("大小写同服保存不应调用 StopWatcher，得到 %d", stopCalls.Load())
	}

	// 2. POST /api/shell/login 传入大写主机名
	code, m = postAuthed(t, f, shellLoginPath, map[string]string{
		"host":     "https://Team.Example.com/",
		"username": "alice",
		"password": "secret",
	})
	if code != http.StatusOK || m["ok"] != true || savedAuthHost != "https://team.example.com" {
		t.Fatalf("大小写同服登录应 200 且归一化小写：%d %v saved=%q", code, m, savedAuthHost)
	}
	if stopCalls.Load() != 0 || startCalls.Load() != 2 {
		t.Fatalf("大小写同服登录不应重启 watcher：stop=%d start=%d", stopCalls.Load(), startCalls.Load())
	}
}

// TestShellLoginDegradesGracefullyOnLegacy404 验证连接旧服务端（/api/device/enroll 或 /api/device/bind 返回 404）时，
// 登录本身不中断，仍正常落盘用户凭据并返回 claimedTranscripts=0。
func TestShellLoginDegradesGracefullyOnLegacy404(t *testing.T) {
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
	}))
	t.Cleanup(oldSrv.Close)

	for _, tc := range []struct {
		name      string
		enroll404 bool
	}{
		{"EnsureEnrolled返回404", true},
		{"BindDevice返回404", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var savedHost, savedTok string
			f.start(t, func(o *Opts) {
				o.Login = func(ctx context.Context, h, u, p string) (string, *client.UserInfo, error) {
					return "tok-legacy", &client.UserInfo{ID: "u1", Username: u}, nil
				}
				o.EnsureEnrolled = func(ctx context.Context, h string) (string, string, error) {
					if tc.enroll404 {
						return client.DeviceEnroll(ctx, oldSrv.URL, strings.Repeat("b", 64), "", share.DeviceInfo{Name: "test", Platform: "windows/amd64"})
					}
					return "dev-1", "dev-tok-1", nil
				}
				o.BindDevice = func(ctx context.Context, h, userTok, devTok string) (int, error) {
					return client.DeviceBind(ctx, oldSrv.URL, userTok, devTok)
				}
				o.SaveAuth = func(h, tok string) error {
					savedHost, savedTok = h, tok
					return nil
				}
			})

			code, m := postAuthed(t, f, shellLoginPath, map[string]string{
				"host":     oldSrv.URL,
				"username": "alice",
				"password": "secret",
			})
			if code != http.StatusOK || m["ok"] != true || m["claimedTranscripts"] != float64(0) {
				t.Fatalf("老服务端 404 应平滑降级登录成功：%d %v", code, m)
			}
			if savedHost != oldSrv.URL || savedTok != "tok-legacy" {
				t.Fatalf("应正常落盘用户凭据，得到 host=%q tok=%q", savedHost, savedTok)
			}
		})
	}
}

// TestShellServerRejectsSwitchWhenLoggedIn 验证已登录态下调用 POST /api/shell/server 切换不同服务器
// 会返回 409 already_logged_in 且不修改 server.json；同服大小写变体仍放行。
func TestShellServerRejectsSwitchWhenLoggedIn(t *testing.T) {
	f := newFixture(t)
	f.authErr = nil
	f.serverURL = "https://server-a.example.com"
	var saveCalls atomic.Int32

	f.start(t, func(o *Opts) {
		o.ResolveHost = func() string { return "https://server-a.example.com" }
		o.SaveServerHost = func(h string) error {
			saveCalls.Add(1)
			return nil
		}
	})

	// 切换到不同 host → 409 already_logged_in，且绝不落盘
	code, m := postAuthed(t, f, shellServerPath, map[string]string{"host": "https://server-b.example.com"})
	if code != http.StatusConflict || m["error"] != "already_logged_in" {
		t.Fatalf("已登录态切服应返回 409 already_logged_in：%d %v", code, m)
	}
	if saveCalls.Load() != 0 {
		t.Fatalf("被 409 拦截时不应调用 SaveServerHost，调用次数 = %d", saveCalls.Load())
	}

	// 同服（大小写/尾斜杠差异）允许通过
	code, m = postAuthed(t, f, shellServerPath, map[string]string{"host": "https://Server-A.Example.com/"})
	if code != http.StatusOK || m["ok"] != true || saveCalls.Load() != 1 {
		t.Fatalf("已登录态保存同一服务器应成功：%d %v saveCalls=%d", code, m, saveCalls.Load())
	}
}

// TestInjectShellUsesResolveHostWhenLoggedOut 验证未登录但有 ResolveHost 时，
// injectShell 正确将目标服务器地址注入 data-lumen-host（且 LoadAuth == nil 不 panic）。
func TestInjectShellUsesResolveHostWhenLoggedOut(t *testing.T) {
	f := newFixture(t)
	f.authErr = client.ErrNoToken
	c := New(f.opts(t, func(o *Opts) {
		o.ResolveHost = func() string { return "https://device-first.example.com" }
	}))
	out := string(c.injectShell([]byte(htmlTag)))
	want := `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="https://device-first.example.com">`
	if out != want {
		t.Fatalf("injectShell 应输出 ResolveHost：\ngot:  %s\nwant: %s", out, want)
	}

	// LoadAuth == nil 时同样安全返回 ResolveHost
	cNil := New(Opts{
		ResolveHost: func() string { return "https://only-resolve.example.com" },
	})
	outNil := string(cNil.injectShell([]byte(htmlTag)))
	wantNil := `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="https://only-resolve.example.com">`
	if outNil != wantNil {
		t.Fatalf("LoadAuth==nil 时 injectShell 输出不符：\ngot:  %s\nwant: %s", outNil, wantNil)
	}
}
