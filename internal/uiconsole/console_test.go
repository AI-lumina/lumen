package uiconsole

// 本机界面服务的测试（设计 2026-12-05-lumen-desktop-shell-design.md §8）：门卫
// （Host / 凭据 / 来源的 404 掩蔽、入口换 Cookie）、页面（同一份 React 界面 +
// 壳标记、未构建时回退）、代理契约、壳内登录 / 注销，以及原控制台的 T2–T5（状态
// JSON 形状、对账动作、hooks 动作）。全部注入路径：家目录 / 状态目录 / settings
// 目录都在 t.TempDir，登录态、凭据存储、watcher 探测是内存假件，假服务器是
// httptest——绝不碰真实 HOME / keyring / 真实 49731。

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/reconcile"
	"lumen/internal/webdist"
)

// fixture 是一台隔离的"设备"：临时家目录 + 临时状态目录 + 临时 settings 目录，
// 本机界面服务跑在 127.0.0.1:0、以随机 *.localhost 主机名对外。authErr/user 控
// 制登录态假件，serverURL 是假件里"服务器"的地址（代理与登录都指向它）；
// watcherPort 控制单例锁探测假件（空 = 探测一个必然拒绝的端口）。
type fixture struct {
	home     string
	stateDir string
	cfgDir   string
	ledger   *library.Ledger
	agents   agentcfg.Config

	authErr     error
	user        string
	serverURL   string
	watcherPort string

	console *Console
	base    string // http://lumen-<hex>.localhost:<port>
	token   string
	client  *http.Client // 把随机主机名拨到 127.0.0.1；带 Cookie jar
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		home:      t.TempDir(),
		stateDir:  t.TempDir(),
		cfgDir:    t.TempDir(),
		authErr:   client.ErrNoToken,
		serverURL: "http://team.example.com:3000", // 只当字符串用、不打过去的状态类测试沿用这个假地址
	}
	// watcher 探测假件默认指向一个刚关闭的端口——绝不 dial 真实的 49731
	//（本机可能跑着真 watcher，会让"未运行"断言随机翻车）。
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	} else {
		f.watcherPort = fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
		ln.Close()
	}
	// settings 读写走生产实现（client.LoadSettings/SaveSettings），目录经
	// LUMEN_CONFIG_DIR 隔离——与真实链路完全一致。
	t.Setenv("LUMEN_CONFIG_DIR", f.cfgDir)

	var err error
	if f.ledger, err = library.OpenLedger(filepath.Join(f.stateDir, "state.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.ledger.Close() })

	f.agents = agentcfg.Config{
		ClaudeDir:  filepath.Join(f.home, ".claude"),
		ClaudeJSON: filepath.Join(f.home, ".claude.json"),
		CodexDir:   filepath.Join(f.home, ".codex"),
		AgentsDir:  filepath.Join(f.home, ".agents", "skills"),
	}
	// 目录存在即 detected（agentcfg 语义）；绝不碰真实家目录。
	for _, d := range []string{f.agents.ClaudeDir, f.agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) opts(t *testing.T, mutate func(*Opts)) Opts {
	t.Helper()
	opts := Opts{
		Addr:      "127.0.0.1:0",
		UserHome:  f.home,
		StateDir:  f.stateDir,
		LumenPath: filepath.Join(f.home, "bin", "lumen.exe"),
		Agents:    f.agents,
		Ledger:    f.ledger,
		LookupEnv: func(key string) string {
			if key == "LUMEN_SINGLETON_PORT" {
				return f.watcherPort // 测试注入；生产是 os.Getenv
			}
			return os.Getenv(key)
		},
		LoadSettings: client.LoadSettings,
		SaveSettings: func(s *client.Settings) error { return s.Save() },
		LoadAuth: func() (string, string, error) {
			if f.authErr != nil {
				return "", "", f.authErr
			}
			return f.serverURL, "tok-xxxxxxxx", nil
		},
		Me: func(ctx context.Context, host, token string) (*client.UserInfo, error) {
			if f.user == "" {
				return nil, client.ErrNoToken
			}
			return &client.UserInfo{Username: f.user}, nil
		},
	}
	if mutate != nil {
		mutate(&opts)
	}
	return opts
}

// start 起服务并等它就绪；入口 URL 经注入的 OnReady 捕获（生产里 cmd 层就是在这
// 只钩子里开浏览器 / 让窗口导航）。
func (f *fixture) start(t *testing.T, mutate func(*Opts)) {
	t.Helper()
	f.startWith(t, mutate, nil)
}

// startWith 多一个 prepare：实例建好、监听开始之前对它做最后的改动（测试换掉嵌入的
// 页面来源时用，避免与服务 goroutine 抢字段）。
func (f *fixture) startWith(t *testing.T, mutate func(*Opts), prepare func(*Console)) {
	t.Helper()
	urlCh := make(chan string, 1)
	opts := f.opts(t, mutate)
	opts.OnReady = func(u string) { urlCh <- u }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.console = New(opts)
	if prepare != nil {
		prepare(f.console)
	}
	go func() {
		if _, err := f.console.Run(ctx); err != nil {
			t.Errorf("console run: %v", err)
		}
	}()
	var entry string
	select {
	case entry = <-urlCh:
	case <-time.After(5 * time.Second):
		t.Fatal("本机界面服务 5 秒内没有就绪")
	}
	parsed, err := url.Parse(entry)
	if err != nil {
		t.Fatalf("解析入口 URL %q: %v", entry, err)
	}
	f.base = "http://" + parsed.Host
	f.token = parsed.Query().Get("token")
	if len(f.token) != 32 { // 16 字节 hex
		t.Fatalf("令牌应为 32 位 hex，得到 %q", f.token)
	}
	// 主机名必须是随机 *.localhost：Cookie 不按端口隔离，随机主机名是隔离的根基。
	if !strings.HasPrefix(parsed.Hostname(), "lumen-") || !strings.HasSuffix(parsed.Hostname(), ".localhost") {
		t.Fatalf("入口 URL 应落在随机的 lumen-*.localhost 上，得到 %q", parsed.Host)
	}
	// 测试的 HTTP 客户端：随机主机名解析不了，拨号一律落到 127.0.0.1:<同一个端口>；
	// 请求行与 Host 头用的仍是主机名（生产里浏览器就是这么发的）。
	_, port, _ := net.SplitHostPort(parsed.Host)
	jar, _ := cookiejar.New(nil)
	f.client = &http.Client{
		Jar: jar,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+port)
			},
		},
	}
	// Serve 在 goroutine 里刚起步，轮询到能应答为止。
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, _, _ := f.do(t, http.MethodGet, "/api/status", nil, true)
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("本机界面服务没有应答（status=%d）", code)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type request struct {
	method, path string
	body         any
	authed       bool // true = 带 X-Lumen-Token 头（脚本 / 测试的形态）
	header       map[string]string
	host         string // 覆盖 Host 头（测 Host 校验用）
	noRedirect   bool   // 不跟随重定向（看入口的 302）
	noDecompress bool   // 关掉自动解压（看代理转发的 gzip 原样）
}

// do 发一个请求，返回状态码、响应体与（跟随后的）最终查询串。
func (f *fixture) do(t *testing.T, method, path string, body any, authed bool) (int, []byte, url.Values) {
	t.Helper()
	code, data, _, finalURL := f.send(t, request{method: method, path: path, body: body, authed: authed})
	return code, data, finalURL.Query()
}

// send 是 do 的全参版：额外回响应头与最终 URL。
func (f *fixture) send(t *testing.T, rq request) (int, []byte, http.Header, *url.URL) {
	t.Helper()
	var reader io.Reader
	if rq.body != nil {
		b, err := json.Marshal(rq.body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(rq.method, f.base+rq.path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if rq.host != "" {
		req.Host = rq.host
	}
	if rq.authed {
		req.Header.Set("X-Lumen-Token", f.token)
	}
	for k, v := range rq.header {
		req.Header.Set(k, v)
	}
	if rq.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := f.client
	if rq.noRedirect || rq.noDecompress {
		c := *f.client
		if rq.noRedirect {
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		if rq.noDecompress {
			c.Transport = &http.Transport{
				DialContext:        f.client.Transport.(*http.Transport).DialContext,
				DisableCompression: true,
			}
		}
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", rq.method, rq.path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		t.Fatalf("%s %s: 读响应：%v", rq.method, rq.path, err)
	}
	return resp.StatusCode, data, resp.Header, resp.Request.URL
}

// getAuthed GET + JSON 解码。
func getAuthed(t *testing.T, f *fixture, path string) (int, map[string]any) {
	t.Helper()
	code, data, _ := f.do(t, http.MethodGet, path, nil, true)
	if code != http.StatusOK {
		return code, nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s 响应不是 JSON：%v（%s）", path, err, data)
	}
	return code, m
}

// postAuthed POST + JSON 解码。
func postAuthed(t *testing.T, f *fixture, path string, body any) (int, map[string]any) {
	t.Helper()
	code, data, _ := f.do(t, http.MethodPost, path, body, true)
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s 响应不是 JSON：%v（%s）", path, err, data)
	}
	return code, m
}

// ─── 门卫：404 掩蔽 ─────────────────────────────────────────────────────────

// 没凭据的接口请求、错令牌、错 Host、接口地址里的 ?token= —— 一律 404，且响应里
// 不泄露任何东西。页面与静态资源是公开的（它们在服务器上本来就公开）。
func TestGuardMasks(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	code, page, _ := f.do(t, http.MethodGet, "/", nil, false)
	if code != http.StatusOK || !strings.Contains(string(page), "<html") {
		t.Fatalf("页面应公开可取：%d %s", code, page)
	}
	for _, tc := range []struct {
		name, method, path string
		api                bool // 接口请求的掩蔽 404 要带「壳会话失效」标记，页面不带
	}{
		{"错令牌的入口", http.MethodGet, "/?token=00000000000000000000000000000000", false},
		{"读接口无凭据", http.MethodGet, "/api/status", true},
		{"写接口无凭据", http.MethodPost, "/api/sync/run", true},
		{"登录无凭据", http.MethodPost, "/api/shell/login", true},
		{"接口地址带 ?token=", http.MethodGet, "/api/status?token=" + f.token, true},
		{"接口地址带错 token", http.MethodGet, "/api/status?token=ffffffffffffffffffffffffffffffff", true},
	} {
		code, data, h, _ := f.send(t, request{method: tc.method, path: tc.path, body: map[string]string{}})
		if code != http.StatusNotFound {
			t.Fatalf("%s 应 404，得到 %d", tc.name, code)
		}
		if strings.Contains(strings.ToLower(string(data)), "lumen") {
			t.Fatalf("%s 的 404 不应泄露任何内容：%s", tc.name, data)
		}
		// 接口的掩蔽 404 带标记（前端只据此跳「会话已失效」页），页面不带。
		if got := h.Get(shellSessionHeader); tc.api && got != "expired" {
			t.Fatalf("%s 应带 %s=expired，得到 %q", tc.name, shellSessionHeader, got)
		} else if !tc.api && got != "" {
			t.Fatalf("%s 是页面请求，不该带 %s：%q", tc.name, shellSessionHeader, got)
		}
	}
	// 头里的令牌错了也是 404；本机端点的方法不对应也是 404（掩蔽不豁免路由表）。
	if code, _, _, _ := f.send(t, request{method: http.MethodGet, path: "/api/status", header: map[string]string{"X-Lumen-Token": "nope"}}); code != http.StatusNotFound {
		t.Fatalf("错令牌头应 404，得到 %d", code)
	}
	if code, _, _ := f.do(t, http.MethodPost, "/api/status", map[string]string{}, true); code != http.StatusNotFound {
		t.Fatalf("本机端点的方法不对应 404，得到 %d", code)
	}
	// 不在本机表里的接口一律要被代理：令牌对了但没登录 → 401 not_logged_in（界面的
	// 请求层据此去登录页）。壳分不清「服务器的端点」与「谁也不知道的路径」，那是对面
	// 的事——代理过去登录后由服务器回它的 404。
	if code, body, _ := f.do(t, http.MethodGet, "/api/nope", nil, true); code != http.StatusUnauthorized || !strings.Contains(string(body), "not_logged_in") {
		t.Fatalf("未知接口未登录应 401 not_logged_in，得到 %d %s", code, body)
	}

	// Host 校验：令牌对了，Host 不是本次的随机主机名（扫端口的 127.0.0.1、DNS 重
	// 绑定的外域名）也进不来——页面与接口都一样。
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(f.base, "http://"))
	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port, "evil.example.com"} {
		for _, path := range []string{"/", "/api/status"} {
			if code, _, _, _ := f.send(t, request{method: http.MethodGet, path: path, authed: true, host: host}); code != http.StatusNotFound {
				t.Fatalf("Host=%s 的 %s 应 404，得到 %d", host, path, code)
			}
		}
	}
}

// 入口：?token= 对了 → 种 HttpOnly + SameSite=Strict 的 host-only Cookie → 302 到干净
// 的 /；之后只凭 Cookie 就能走页面与接口（导航型的图片 / 下载就是这么工作的）。
func TestEntryTokenExchange(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	code, _, h, _ := f.send(t, request{method: http.MethodGet, path: "/?token=" + f.token, noRedirect: true})
	if code != http.StatusFound || h.Get("Location") != "/" {
		t.Fatalf("入口应 302 到 /，得到 %d %q", code, h.Get("Location"))
	}
	ck := h.Get("Set-Cookie")
	for _, want := range []string{"lumen_ui=" + f.token, "Path=/", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(ck, want) {
			t.Fatalf("Set-Cookie 应含 %q：%q", want, ck)
		}
	}
	if strings.Contains(ck, "Domain=") {
		t.Fatalf("Cookie 必须是 host-only（带 Domain 会被同站其它端口读到）：%q", ck)
	}
	// 错令牌的入口不种 Cookie。
	if _, _, h, _ = f.send(t, request{method: http.MethodGet, path: "/?token=deadbeef", noRedirect: true}); h.Get("Set-Cookie") != "" {
		t.Fatal("错令牌不应种 Cookie")
	}
	if code, _, _ := f.do(t, http.MethodPost, "/?token="+f.token, map[string]string{}, false); code != http.StatusNotFound {
		t.Fatalf("入口只认 GET，得到 %d", code)
	}

	// 真走一遍入口（跟随重定向，jar 记下 Cookie）：之后不带任何头的请求全通。
	code, page, _ := f.do(t, http.MethodGet, "/?token="+f.token, nil, false)
	if code != http.StatusOK || !strings.Contains(string(page), "<html") {
		t.Fatalf("入口跳转后应出页面：%d", code)
	}
	if code, _, _ := f.do(t, http.MethodGet, "/api/status", nil, false); code != http.StatusOK {
		t.Fatalf("只凭 Cookie 的接口请求应 200，得到 %d", code)
	}

	// 来源校验：写操作带了别的 Origin → 404（Cookie 是 Strict，这是第二道）；自己的
	// 来源与不带 Origin（脚本）都放行。
	origin := f.base
	if code, _, _, _ := f.send(t, request{method: http.MethodPost, path: "/api/sync/run", body: map[string]string{}, header: map[string]string{"Origin": "http://evil.example"}}); code != http.StatusNotFound {
		t.Fatalf("跨站 Origin 的写请求应 404，得到 %d", code)
	}
	for _, o := range []string{origin, ""} {
		hdr := map[string]string{}
		if o != "" {
			hdr["Origin"] = o
		}
		if code, m := postWithHeader(t, f, "/api/sync/run", hdr); code == http.StatusNotFound {
			t.Fatalf("Origin=%q 的写请求不应 404：%d %v", o, code, m)
		}
	}
}

func postWithHeader(t *testing.T, f *fixture, path string, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	code, data, _, _ := f.send(t, request{method: http.MethodPost, path: path, body: map[string]string{}, header: hdr})
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	return code, m
}

// ─── 页面 ───────────────────────────────────────────────────────────────────

// 同一份 React 界面：嵌入真实构建产物时，页面带壳标记、静态资源长缓存、前端路由
// 回退 index.html；/api/ 与 .. 不回退。前端没构建时这条测试只验证回退页能出。
func TestServesEmbeddedUI(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	code, page, h, _ := f.send(t, request{method: http.MethodGet, path: "/"})
	if code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(string(page)), "<!doctype html") {
		t.Fatalf("页面：%d %s", code, page)
	}
	if cc := h.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index 的 Cache-Control = %q，要 no-cache", cc)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("页面缺 nosniff")
	}
	// 页面侧的防线：严格 CSP（脚本只许同源外链文件、不许被嵌进别的页面）。
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"script-src 'self'", "object-src 'none'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("页面的 CSP 应含 %q：%q", want, csp)
		}
	}
	// 脚本这条必须恰好是 'self'：不放开内联，也不放开 eval（样式放开内联是 Tailwind
	// 的行内 style 需要）。
	if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("脚本不许放开内联 / eval：%q", csp)
	}
	if h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("页面应带 no-referrer（随机主机名不该外泄），得到 %q", h.Get("Referrer-Policy"))
	}
	if !webdist.Built() {
		if !strings.Contains(string(page), "精简控制台") {
			t.Fatalf("前端未构建时应出回退页：%s", page)
		}
		t.Skip("前端未构建（只有占位 index.html）——完整覆盖要先 cd web && bun run build")
	}
	if !strings.Contains(string(page), `data-lumen-shell="1"`) {
		t.Fatalf("页面应带壳标记：%s", page)
	}
	if !strings.Contains(string(page), `data-lumen-host=""`) {
		t.Fatalf("未登录时 data-lumen-host 应为空：%s", page)
	}
	// 登录后 host 写进标记（登录页据此预填服务器地址）；特殊字符要转义。
	f.authErr = nil
	f.serverURL = `https://team.example.com/"><x>`
	_, page, _, _ = f.send(t, request{method: http.MethodGet, path: "/login"})
	if !strings.Contains(string(page), `data-lumen-host="https://team.example.com/&#34;&gt;&lt;x&gt;"`) {
		t.Fatalf("壳标记里的 host 应转义：%s", page)
	}

	// 前端路由回退 index.html（同样带标记）。
	for _, p := range []string{"/projects", "/t/some-id", "/local"} {
		if code, page, _, _ = f.send(t, request{method: http.MethodGet, path: p}); code != http.StatusOK || !strings.Contains(string(page), `data-lumen-shell="1"`) {
			t.Fatalf("%s 应回退 index.html：%d %s", p, code, page)
		}
	}
	// 带 hash 的资源长缓存；图标与 manifest 直出。
	entries, err := fs.ReadDir(webdist.FS(), "assets")
	if err != nil || len(entries) == 0 {
		t.Fatal("构建产物里没有 assets/")
	}
	asset := "/assets/" + entries[0].Name()
	if code, body, h, _ := f.send(t, request{method: http.MethodGet, path: asset}); code != http.StatusOK || len(body) == 0 || !strings.Contains(h.Get("Cache-Control"), "immutable") {
		t.Fatalf("资源 %s：%d %q", asset, code, h.Get("Cache-Control"))
	}
	for _, p := range []string{"/icon-192.png", "/manifest.webmanifest"} {
		if code, _, _, _ = f.send(t, request{method: http.MethodGet, path: p}); code != http.StatusOK {
			t.Fatalf("%s 应 200，得到 %d", p, code)
		}
	}
	// /api/ 下不是页面：未登录 → 401 not_logged_in（不会落到前端路由的 index）；
	// 已登录 → 原样交给服务器，由它回自己的 404 JSON。
	f.authErr = client.ErrNoToken
	if code, body, _ := f.do(t, http.MethodGet, "/api/whatever", nil, true); code != http.StatusUnauthorized || !strings.Contains(string(body), "not_logged_in") {
		t.Fatalf("未登录的 /api/ 未知路径应 401 not_logged_in：%d %s", code, body)
	}
	up := newFakeServer(t)
	f.serverURL = up.URL
	f.authErr = nil
	if code, body, h, _ := f.send(t, request{method: http.MethodGet, path: "/api/whatever", authed: true}); code != http.StatusNotFound || !strings.Contains(string(body), "not_found") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("已登录的 /api/ 未知路径应由服务器回 404 JSON：%d %q", code, body)
	}
	// 路径里带 .. 一律 404，不回 index（与服务器网页同一口径）；大小写变体与中间的
	// api 段则是普通页面路径。
	if code, _, _ := f.do(t, http.MethodGet, "/assets/..%2findex.html", nil, false); code != http.StatusNotFound {
		t.Fatalf("带 .. 的路径应 404，得到 %d", code)
	}
	for _, p := range []string{"/API/x", "/x/api/y"} {
		if code, page, _, _ := f.send(t, request{method: http.MethodGet, path: p}); code != http.StatusOK || !strings.Contains(string(page), `data-lumen-shell="1"`) {
			t.Fatalf("%s 是页面路径（与 /api/ 前缀分流不同），应回 index：%d", p, code)
		}
	}
}

// 前端没构建进二进制（全新克隆直接 go build）：回退精简控制台，页面顶部说明原因，
// 不出白屏；它的脚本照常可取。
func TestLegacyFallbackWhenNotBuilt(t *testing.T) {
	f := newFixture(t)
	f.startWith(t, nil, func(c *Console) {
		c.static = staticAssets{fsys: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>lumen</title>lumen dev placeholder")}}, built: false}
	})

	code, page, _, _ := f.send(t, request{method: http.MethodGet, path: "/"})
	if code != http.StatusOK || !strings.Contains(string(page), "精简控制台") || !strings.Contains(string(page), "没有打包完整界面") {
		t.Fatalf("回退页：%d %s", code, page)
	}
	if strings.Contains(string(page), "__LUMEN_TOKEN__") {
		t.Fatal("回退页不该再往脚本里注令牌（凭据是 Cookie）")
	}
	if code, js, _, _ := f.send(t, request{method: http.MethodGet, path: "/assets/app.js"}); code != http.StatusOK || !strings.Contains(string(js), "credentials: 'same-origin'") {
		t.Fatalf("回退页脚本：%d", code)
	}
	if code, _, _ := f.do(t, http.MethodGet, "/projects", nil, false); code != http.StatusNotFound {
		t.Fatalf("回退形态没有前端路由，应 404，得到 %d", code)
	}
}

// injectShell 是纯函数式的：标记写进 <html>，host 转义；模板里找不到根标签时原样
// 返回（TestServesEmbeddedUI 在前端构建出来时会抓到这种漂移）。
func TestInjectShell(t *testing.T) {
	f := newFixture(t)
	c := New(f.opts(t, nil))
	f.authErr = nil
	f.serverURL = "https://team.example.com"
	out := c.injectShell([]byte("<!doctype html>\n<html lang=\"zh-CN\">\n<head></head></html>"))
	if !strings.Contains(string(out), `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="https://team.example.com">`+"\n") {
		t.Fatalf("injectShell = %s", out)
	}
	// 未登录：host 留空（登录页据此知道还没有可沿用的地址）。
	f.authErr = client.ErrNoToken
	if out = c.injectShell([]byte(htmlTag)); string(out) != `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="">` {
		t.Fatalf("未登录的标记 = %s", out)
	}
	// 已保存的主题是亮色：顺带挂 class="light"（页面第一帧就是对的配色，不闪）。
	if err := (&client.Settings{Theme: client.ThemeLight}).Save(); err != nil {
		t.Fatal(err)
	}
	if out = c.injectShell([]byte(htmlTag)); string(out) != `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="" class="light">` {
		t.Fatalf("亮色主题应预挂 .light：%s", out)
	}
	orig := []byte("<!doctype html><html lang=\"en\"></html>")
	if got := c.injectShell(orig); !bytes.Equal(got, orig) {
		t.Fatalf("找不到根标签应原样返回：%s", got)
	}
}

// /expired：界面会话失效时的落点页，不依赖凭据。
func TestExpiredPage(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)
	code, page, _, _ := f.send(t, request{method: http.MethodGet, path: "/expired"})
	if code != http.StatusOK || !strings.Contains(string(page), "界面会话已失效") {
		t.Fatalf("/expired：%d %s", code, page)
	}
}

// ─── 代理（契约）───────────────────────────────────────────────────────────

// fakeServer 是一台"服务器"：按路径应答，并记下每个请求看到的关键头。
type fakeServer struct {
	*httptest.Server
	mu      sync.Mutex
	seen    map[string]http.Header // path → 请求头
	hits    map[string]int
	bigBody []byte
	gzBody  []byte
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	s := &fakeServer{seen: map[string]http.Header{}, hits: map[string]int{}}
	s.bigBody = make([]byte, 300<<10+137) // 9 块以上，且不是块大小的整数倍
	for i := range s.bigBody {
		s.bigBody[i] = byte('a' + i%26)
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = gz.Write(s.bigBody[:100<<10])
	_ = gz.Close()
	s.gzBody = buf.Bytes()
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen[r.URL.Path] = r.Header.Clone()
		s.hits[r.URL.Path]++
		s.mu.Unlock()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch r.URL.Path {
		case "/api/list":
			w.Header().Set("Set-Cookie", "lumen_session=server-side; Path=/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"transcripts":[{"id":"t1"}],"nextCursor":""}`))
		case "/api/teapot":
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte(`{"error":"teapot"}`))
		case "/api/big":
			// 分块刷出：每 32KB 一个 chunk——代理必须边收边转，且一字不少
			for off := 0; off < len(s.bigBody); off += 32 << 10 {
				end := min(off+32<<10, len(s.bigBody))
				_, _ = w.Write(s.bigBody[off:end])
				w.(http.Flusher).Flush()
			}
		case "/api/bigcl":
			w.Header().Set("Content-Length", fmt.Sprint(len(s.bigBody)))
			_, _ = w.Write(s.bigBody)
		case "/api/gz":
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(s.gzBody)
				return
			}
			_, _ = w.Write(s.bigBody[:100<<10])
		case "/api/echo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`)) // 请求头记在 seen 里，由测试断言
		case "/api/plain-404":
			// 服务端（chi）对未知路由的默认应答：纯文本 404。它不带壳的会话标记。
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *fakeServer) header(path, key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[path].Get(key)
}

func (s *fakeServer) hitCount(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

// 代理的契约：带上 Bearer、不带本机的任何东西（Cookie / 本机令牌头 / Referer /
// Origin）；响应的状态码与头原样、只剥 Set-Cookie；大响应分多块也一字不少（gzip
// 也原样转发）；连不上是 502；未登录是 401 且不碰服务器；本机端点不被代理。
func TestProxyContract(t *testing.T) {
	f := newFixture(t)
	up := newFakeServer(t)
	f.authErr = nil
	f.serverURL = up.URL
	f.start(t, nil)

	// 真走一遍入口：jar 记下 Cookie，之后的请求与 WebView 里发出的一样只带 Cookie。
	if code, _, _ := f.do(t, http.MethodGet, "/?token="+f.token, nil, false); code != http.StatusOK {
		t.Fatalf("入口：%d", code)
	}

	// ── 请求侧：服务器看到 Bearer，看不到本机的痕迹 ──
	code, body, h, _ := f.send(t, request{
		method: http.MethodGet, path: "/api/echo", authed: true,
		header: map[string]string{"Referer": f.base + "/t/abc", "Origin": f.base, "X-Notion": "keep-me"},
	})
	if code != http.StatusOK {
		t.Fatalf("echo: %d %s", code, body)
	}
	if got := up.header("/api/echo", "Authorization"); got != "Bearer tok-xxxxxxxx" {
		t.Fatalf("服务器应看到本机的 Bearer，得到 %q", got)
	}
	for _, k := range []string{"Cookie", "Referer", "Origin", "X-Lumen-Token"} {
		if got := up.header("/api/echo", k); got != "" {
			t.Fatalf("%s 不该转发给服务器，得到 %q", k, got)
		}
	}
	if up.header("/api/echo", "X-Notion") != "keep-me" {
		t.Fatal("其余请求头应原样转发")
	}

	// ── 响应侧：状态与头原样，Set-Cookie 被剥 ──
	code, body, h, _ = f.send(t, request{method: http.MethodGet, path: "/api/list"})
	if code != http.StatusOK || !strings.Contains(string(body), `"transcripts"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if h.Get("Set-Cookie") != "" {
		t.Fatalf("服务器种的 Cookie 不该进本机界面：%v", h.Values("Set-Cookie"))
	}
	if h.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type 应原样：%q", h.Get("Content-Type"))
	}
	// 壳的页面 CSP 只加在壳出的响应上；代理来的是服务器的头，不掺壳的页面策略。
	if h.Get("Content-Security-Policy") != "" {
		t.Fatalf("代理响应不该带壳的页面 CSP：%q", h.Get("Content-Security-Policy"))
	}
	if code, body, _, _ = f.send(t, request{method: http.MethodGet, path: "/api/teapot"}); code != http.StatusTeapot || !strings.Contains(string(body), "teapot") {
		t.Fatalf("服务器的状态码应原样透传：%d %s", code, body)
	}
	// 上游自己的纯文本 404（服务端缺接口 / 版本不一致）绝不能带壳的会话标记，
	// 否则界面会把「服务端版本旧」误判成「壳重启过」而跳「会话已失效」页。
	if code, body, h, _ = f.send(t, request{method: http.MethodGet, path: "/api/plain-404"}); code != http.StatusNotFound {
		t.Fatalf("上游 404 应原样透传：%d %s", code, body)
	} else if got := h.Get(shellSessionHeader); got != "" {
		t.Fatalf("上游 404 不该带 %s（会误判成壳会话失效）：%q", shellSessionHeader, got)
	}

	// ── 大响应：分块与定长两种，逐字节一致 ──
	for _, p := range []string{"/api/big", "/api/bigcl"} {
		code, body, _, _ := f.send(t, request{method: http.MethodGet, path: p})
		if code != http.StatusOK || !bytes.Equal(body, up.bigBody) {
			t.Fatalf("%s 经代理后不一致：status=%d got=%d bytes want=%d", p, code, len(body), len(up.bigBody))
		}
	}

	// ── gzip 原样转发（Content-Encoding 与字节都不动，由 WebView 去解）──
	code, body, h, _ = f.send(t, request{method: http.MethodGet, path: "/api/gz", header: map[string]string{"Accept-Encoding": "gzip"}, noDecompress: true})
	if code != http.StatusOK || h.Get("Content-Encoding") != "gzip" || !bytes.Equal(body, up.gzBody) {
		t.Fatalf("gzip 应原样转发：status=%d enc=%q bytes=%d want=%d", code, h.Get("Content-Encoding"), len(body), len(up.gzBody))
	}

	// ── 本机端点不代理；服务端的 404（JSON）与本机的 404（掩蔽）分得清 ──
	if code, m := getAuthed(t, f, "/api/status"); code != http.StatusOK || m["shell"] != nil {
		t.Fatalf("本机端点应由本机处理：%d %v", code, m)
	}
	if up.hitCount("/api/status") != 0 {
		t.Fatal("/api/status 是本机端点，不该到达服务器")
	}
	code, body, _, _ = f.send(t, request{method: http.MethodGet, path: "/api/unknown-on-server"})
	if code != http.StatusNotFound || !strings.Contains(string(body), "not_found") {
		t.Fatalf("服务端的 404 应原样透传（JSON），与本机掩蔽的 404 不同：%d %s", code, body)
	}
}

// 未登录：代理不启动，回 401 not_logged_in（界面据此跳登录页），服务器一次都没被碰。
// 连不上服务器：502 server_unreachable。
func TestProxyWithoutAuthAndUnreachable(t *testing.T) {
	f := newFixture(t)
	up := newFakeServer(t)
	f.serverURL = up.URL // 地址有了，但没有 token
	f.start(t, nil)

	code, body, _, _ := f.send(t, request{method: http.MethodGet, path: "/api/transcripts", authed: true})
	if code != http.StatusUnauthorized || !strings.Contains(string(body), "not_logged_in") {
		t.Fatalf("未登录应 401 not_logged_in：%d %s", code, body)
	}
	if up.hitCount("/api/transcripts") != 0 {
		t.Fatal("未登录不该碰服务器")
	}

	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.authErr = nil
	f.serverURL = "http://" + dead.Addr().String()
	dead.Close() // 立刻关掉：地址合法但没人听
	code, body, _, _ = f.send(t, request{method: http.MethodGet, path: "/api/transcripts", authed: true})
	if code != http.StatusBadGateway || !strings.Contains(string(body), "server_unreachable") {
		t.Fatalf("连不上应 502 server_unreachable：%d %s", code, body)
	}
	// server.json 里的地址形态坏了：也是 502，而不是把请求发到意外的地方。
	f.serverURL = "ftp://weird host/"
	code, body, _, _ = f.send(t, request{method: http.MethodGet, path: "/api/transcripts", authed: true})
	if code != http.StatusBadGateway || !strings.Contains(string(body), "server_unreachable") {
		t.Fatalf("坏地址应 502：%d %s", code, body)
	}
}

// ─── 壳内登录 / 注销 ─────────────────────────────────────────────────────────

// authFakes 记下登录 / 注销碰过的每一步；Login 走生产的 client.PasswordLogin，打到
// 壳交给它的那个地址（与生产只差「地址是谁的」）。服务在别的 goroutine 里跑，字段
// 一律经方法读写。
type loginFunc = func(ctx context.Context, host, username, password string) (string, *client.UserInfo, error)

type authFakes struct {
	mu      sync.Mutex
	host    string // SaveAuth 收到的 (host, token)
	token   string
	steps   []string
	logged  bool // 当前是否"已登录"（给 LoadAuth 假件用）
	server  *httptest.Server
	badPass bool

	pingAuth string    // 最近一次 /api/ping 看到的 Authorization
	hosts    []string  // Login 被调用时收到的地址（按序）
	override loginFunc // 非空时 Login 走它：测「该用哪个地址」这种不该真发网络的步骤
}

func (a *authFakes) record(step string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steps = append(a.steps, step)
}

// stepsSoFar 返回到目前为止记下的步骤（按序）。
func (a *authFakes) stepsSoFar() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.steps...)
}

// saved 返回 SaveAuth 落下的 (host, token)。
func (a *authFakes) saved() (string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host, a.token
}

func (a *authFakes) setLogged(v bool) { a.setBool(&a.logged, v) }
func (a *authFakes) isLogged() bool   { b, _ := a.loggedPair(); return b }

func (a *authFakes) loggedPair() (bool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.logged, a.badPass
}

func (a *authFakes) setBadPass(v bool) { a.setBool(&a.badPass, v) }

func (a *authFakes) setBool(dst *bool, v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	*dst = v
}

// loginHosts 返回 Login 收到过的地址（按序）。
func (a *authFakes) loginHosts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.hosts...)
}

// setOverride 换上 / 还原（nil）只记账的 Login 假件。
func (a *authFakes) setOverride(fn loginFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.override = fn
}

// pingAuthSeen 返回最近一次 /api/ping 带到服务器的 Authorization。
func (a *authFakes) pingAuthSeen() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pingAuth
}

func newAuthFakes(t *testing.T) *authFakes {
	t.Helper()
	a := &authFakes{}
	a.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ping" {
			a.mu.Lock()
			a.pingAuth = r.Header.Get("Authorization")
			a.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.URL.Path != "/api/auth/password/login" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, badPass := a.loggedPair()
		if req.Username == "alice" && req.Password == "S3cret!" && !badPass {
			// 与真服务端同形：token + user，外加一枚 Cookie（壳不该让它落地）
			http.SetCookie(w, &http.Cookie{Name: "lumen_session", Value: "server-session", Path: "/"})
			_, _ = w.Write([]byte(`{"token":"tok-from-server","user":{"id":"u1","username":"alice","role":"admin"}}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_credentials"}`))
	}))
	t.Cleanup(a.server.Close)
	return a
}

// install 把假件接进 Opts：登录态由 a.logged 驱动，地址就是假服务器。
func (a *authFakes) install(o *Opts) {
	o.LoadAuth = func() (string, string, error) {
		if !a.isLogged() {
			return "", "", client.ErrNoToken
		}
		return a.server.URL, "tok-from-server", nil
	}
	o.Login = func(ctx context.Context, host, username, password string) (string, *client.UserInfo, error) {
		a.mu.Lock()
		a.hosts = append(a.hosts, host)
		override := a.override
		a.mu.Unlock()
		if override != nil {
			return override(ctx, host, username, password)
		}
		return client.PasswordLogin(ctx, host, username, password)
	}
	o.SaveAuth = func(host, token string) error {
		a.mu.Lock()
		a.host, a.token, a.logged = host, token, true
		a.mu.Unlock()
		a.record("save")
		return nil
	}
	o.Logout = func(ctx context.Context, host, token string) error {
		a.record("logout:" + host + ":" + token)
		return nil
	}
	o.ClearAuth = func(host string) error {
		a.setLogged(false)
		a.record("clear:" + host)
		return nil
	}
	o.ClearLocalState = func() error {
		a.record("clearlocal")
		return nil
	}
	o.DefaultHost = func() string { return "https://default.example.com" }
}

// cannedLogin 是一枚只记账的 Login 假件：回一枚定值 token，不发任何网络。
func cannedLogin() loginFunc {
	return func(context.Context, string, string, string) (string, *client.UserInfo, error) {
		return "tok-canned", &client.UserInfo{Username: "alice"}, nil
	}
}

// 登录：向服务器换 token → 存成本机凭据（与 lumen login 同一份）；地址归一化；
// 省略地址时沿用当前配置、再用默认配置地址；四种失败各有各的状态码；响应里绝不回显
// token。只有假服务器的地址走真网络——默认地址那一步换成只记账的假件。
func TestShellLogin(t *testing.T) {
	f := newFixture(t)
	a := newAuthFakes(t)
	var startCalls atomic.Int32
	f.start(t, func(o *Opts) {
		a.install(o)
		o.StartWatcher = func() error {
			startCalls.Add(1)
			return nil
		}
	})

	post := func(body map[string]string) (int, map[string]any, string) {
		t.Helper()
		code, raw, _, _ := f.send(t, request{method: http.MethodPost, path: shellLoginPath, body: body, authed: true})
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return code, m, string(raw)
	}

	// 地址缺 scheme、带空白与结尾斜杠 → 归一化后再去登录；存下来的就是归一化后的
	// 地址与服务器给的 token。
	messy := " " + strings.TrimPrefix(a.server.URL, "http://") + "/ "
	code, m, raw := post(map[string]string{"host": messy, "username": "alice", "password": "S3cret!"})
	if code != http.StatusOK || m["ok"] != true || m["user"].(map[string]any)["username"] != "alice" {
		t.Fatalf("login: %d %s", code, raw)
	}
	if strings.Contains(raw, "tok-from-server") {
		t.Fatalf("登录响应不该回显 token：%s", raw)
	}
	host, token := a.saved()
	if host != a.server.URL || token != "tok-from-server" {
		t.Fatalf("凭据应落成 (host, token) = (%q, %q)", host, token)
	}
	if hosts := a.loginHosts(); !slices.Equal(hosts, []string{a.server.URL}) {
		t.Fatalf("Login 应收到归一化后的地址，得到 %v", hosts)
	}
	if startCalls.Load() != 1 {
		t.Fatalf("登录成功后应拉起后台采集，调用次数 = %d", startCalls.Load())
	}
	// 登录后下一次代理请求就带新凭据（现取，不用重启）。
	if code, _, _ := f.do(t, http.MethodGet, "/api/ping", nil, true); code != http.StatusOK {
		t.Fatalf("登录后代理应通：%d", code)
	}
	if got := a.pingAuthSeen(); got != "Bearer tok-from-server" {
		t.Fatalf("代理应带上刚登录拿到的 token，服务器看到 %q", got)
	}

	// 省略地址 + 已有配置 → 沿用当前地址（换账号不用重填）。
	a.setOverride(cannedLogin())
	code, _, _ = post(map[string]string{"username": "alice", "password": "S3cret!"})
	if host, token = a.saved(); code != http.StatusOK || host != a.server.URL || token != "tok-canned" {
		t.Fatalf("沿用当前地址：status=%d host=%q token=%q", code, host, token)
	}
	// 省略地址 + 没配过服务器 → 用默认配置地址。
	a.setLogged(false)
	code, _, _ = post(map[string]string{"username": "alice", "password": "S3cret!"})
	if host, _ = a.saved(); code != http.StatusOK || host != "https://default.example.com" {
		t.Fatalf("默认地址：status=%d host=%q", code, host)
	}
	a.setOverride(nil)

	// 失败口径。
	a.setBadPass(true)
	if code, m, _ = post(map[string]string{"host": a.server.URL, "username": "alice", "password": "nope"}); code != http.StatusUnauthorized || m["error"] != "invalid_credentials" {
		t.Fatalf("凭据错误应原样 401 invalid_credentials：%d %v", code, m)
	}
	a.setBadPass(false)
	if code, m, _ = post(map[string]string{"host": "ftp://x", "username": "alice", "password": "S3cret!"}); code != http.StatusBadRequest || m["error"] != "bad_server_address" || m["message"] == "" {
		t.Fatalf("坏地址应 400 bad_server_address：%d %v", code, m)
	}
	// 三次成功登录各拉起一次；失败不动（仍是 3）。
	if startCalls.Load() != 3 {
		t.Fatalf("只有成功登录才拉起后台采集，调用次数 = %d", startCalls.Load())
	}
	if code, m, _ = post(map[string]string{"host": a.server.URL, "username": "  ", "password": "S3cret!"}); code != http.StatusBadRequest {
		t.Fatalf("缺用户名应 400：%d %v", code, m)
	}
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadAddr := dead.Addr().String()
	dead.Close() // 立刻关掉：地址合法但没人听
	if code, m, _ = post(map[string]string{"host": deadAddr, "username": "alice", "password": "S3cret!"}); code != http.StatusBadGateway || m["error"] != "server_unreachable" || !strings.Contains(m["message"].(string), "连不上") {
		t.Fatalf("连不上应 502 server_unreachable：%d %v", code, m)
	}

	// 界面在非壳形态下发的那条路径是同一个端点。
	code, m, _ = post(map[string]string{"host": a.server.URL, "username": "alice", "password": "S3cret!"})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("/api/auth/password/login 应是壳内登录的别名：%d %v", code, m)
	}
	if code, _, _ := f.do(t, http.MethodGet, shellLoginPath, nil, true); code != http.StatusNotFound {
		t.Fatalf("登录端点只认 POST，得到 %d", code)
	}
}

// 没接登录函数（测试夹具缺省）：500 not_configured，绝不会落到真实 keyring 上。
func TestShellLoginNotConfigured(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)
	code, m := postAuthed(t, f, shellLoginPath, map[string]string{"username": "alice", "password": "x"})
	if code != http.StatusInternalServerError || m["error"] != "not_configured" {
		t.Fatalf("应 500 not_configured：%d %v", code, m)
	}
}

// 注销 = lumen logout：吊销 → 清凭据 → 清采集指纹。watcher 在运行时拒绝，且一步
// 都不碰；本来就没登录时什么都不做。
func TestShellLogout(t *testing.T) {
	// 没有停止通道（测试 / 极老版本）：保持 409，不动凭据。
	t.Run("没有停止通道时拒绝", func(t *testing.T) {
		f := newFixture(t)
		a := newAuthFakes(t)
		var watching atomic.Bool
		f.start(t, func(o *Opts) {
			a.install(o)
			o.WatcherRunning = watching.Load
		})
		a.setLogged(true)
		watching.Store(true)
		code, m := postAuthed(t, f, shellLogoutPath, map[string]string{})
		if code != http.StatusConflict || m["error"] != "watcher_running" || !strings.Contains(m["message"].(string), "watcher") {
			t.Fatalf("watcher 运行中应 409：%d %v", code, m)
		}
		if got := a.stepsSoFar(); len(got) != 0 {
			t.Fatalf("被拒绝时不该动任何东西：%v", got)
		}
	})

	// 停止通道失败：仍是 409，原因带上停止失败的信息。
	t.Run("停止失败时拒绝", func(t *testing.T) {
		f := newFixture(t)
		a := newAuthFakes(t)
		var watching atomic.Bool
		f.start(t, func(o *Opts) {
			a.install(o)
			o.WatcherRunning = watching.Load
			o.StopWatcher = func() error { return fmt.Errorf("boom") }
		})
		a.setLogged(true)
		watching.Store(true)
		code, m := postAuthed(t, f, shellLogoutPath, map[string]string{})
		if code != http.StatusConflict || m["error"] != "watcher_running" || !strings.Contains(m["message"].(string), "boom") {
			t.Fatalf("停止失败应 409 并带原因：%d %v", code, m)
		}
		if got := a.stepsSoFar(); len(got) != 0 {
			t.Fatalf("停止失败时不该动任何东西：%v", got)
		}
	})

	// 有停止通道：先停采集（注入的 StopWatcher 把 watcher 标记为停），再按序注销。
	t.Run("先停采集再注销", func(t *testing.T) {
		f := newFixture(t)
		a := newAuthFakes(t)
		var watching atomic.Bool
		var stopCalls atomic.Int32
		f.start(t, func(o *Opts) {
			a.install(o)
			o.WatcherRunning = watching.Load
			o.StopWatcher = func() error {
				stopCalls.Add(1)
				watching.Store(false)
				return nil
			}
		})
		a.setLogged(true)
		watching.Store(true)
		code, m := postAuthed(t, f, shellLogoutPath, map[string]string{})
		if code != http.StatusOK || m["ok"] != true {
			t.Fatalf("logout: %d %v", code, m)
		}
		if stopCalls.Load() != 1 {
			t.Fatalf("注销前应调用一次 StopWatcher，得到 %d", stopCalls.Load())
		}
		want := []string{"logout:" + a.server.URL + ":tok-from-server", "clear:" + a.server.URL, "clearlocal"}
		if got := a.stepsSoFar(); !slices.Equal(got, want) || a.isLogged() {
			t.Fatalf("注销步骤 = %v（要 %v），logged=%v", got, want, a.isLogged())
		}

		// 别名路径 + 未登录时幂等。
		if code, _ = postAuthed(t, f, authLogoutPath, map[string]string{}); code != http.StatusOK {
			t.Fatalf("/api/auth/logout 应是别名：%d", code)
		}
		if got := a.stepsSoFar(); !slices.Equal(got, want) {
			t.Fatalf("未登录时注销不该再动任何东西：%v", got)
		}
	})
}

// GET /api/shell：壳信息。
func TestShellInfo(t *testing.T) {
	f := newFixture(t)
	a := newAuthFakes(t)
	f.start(t, func(o *Opts) { a.install(o) })

	code, m := getAuthed(t, f, shellInfoPath)
	if code != http.StatusOK || m["shell"] != true || m["loggedIn"] != false || m["defaultHost"] != "https://default.example.com" || m["watchRunning"] != false {
		t.Fatalf("shell info（未登录）：%d %v", code, m)
	}
	a.setLogged(true)
	_, m = getAuthed(t, f, shellInfoPath)
	if m["loggedIn"] != true || m["host"] != a.server.URL {
		t.Fatalf("shell info（已登录）：%v", m)
	}
}

// /api/ui-theme：GET 读 settings.json 的界面主题（默认 dark），POST 写回并落盘；
// 非法主题 400；GET/POST 之外 404。主题跨启动有效——断言真的写进了 settings.json。
func TestUITheme(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	if code, m := getAuthed(t, f, "/api/ui-theme"); code != http.StatusOK || m["theme"] != "dark" {
		t.Fatalf("默认主题应 dark：%d %v", code, m)
	}
	if code, m := postAuthed(t, f, "/api/ui-theme", map[string]string{"theme": "light"}); code != http.StatusOK || m["theme"] != "light" {
		t.Fatalf("切换 light：%d %v", code, m)
	}
	if code, m := getAuthed(t, f, "/api/ui-theme"); code != http.StatusOK || m["theme"] != "light" {
		t.Fatalf("写回后读应 light：%d %v", code, m)
	}
	// 跨启动：settings.json 里真的是 light（人类可直接编辑）。
	raw, err := os.ReadFile(filepath.Join(f.cfgDir, "settings.json"))
	if err != nil || !strings.Contains(string(raw), `"theme": "light"`) {
		t.Fatalf("settings.json 应记录 theme light（%v）：%s", err, raw)
	}
	// 壳出页面时按 settings.json 给 <html> 预挂 .light：亮色用户启动第一帧就是
	// 对的配色（前端 theme.ts 以 <html> 上已生效的主题为准）。
	if out := string(f.console.injectShell([]byte(htmlTag))); !strings.Contains(out, ` class="light">`) {
		t.Fatalf("亮色下页面应预挂 .light：%s", out)
	}
	if code, m := postAuthed(t, f, "/api/ui-theme", map[string]string{"theme": "sepia"}); code != http.StatusBadRequest || m["error"] != "bad_theme" {
		t.Fatalf("非法主题应 400 bad_theme：%d %v", code, m)
	}
	if code, _, _, _ := f.send(t, request{method: http.MethodPut, path: "/api/ui-theme", authed: true}); code != http.StatusNotFound {
		t.Fatalf("PUT 应 404（只认 GET/POST），得到 %d", code)
	}
	if code, m := postAuthed(t, f, "/api/ui-theme", map[string]string{"theme": "dark"}); code != http.StatusOK || m["theme"] != "dark" {
		t.Fatalf("切回 dark：%d %v", code, m)
	}
	if out := string(f.console.injectShell([]byte(htmlTag))); strings.Contains(out, "light") {
		t.Fatalf("切回 dark 后页面不应再预挂 .light：%s", out)
	}
}

// ─── T2：状态 JSON 形状锁定 ────────────────────────────────────────────────

func TestStatusShape(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	code, m := getAuthed(t, f, "/api/status")
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	for _, key := range []string{"login", "watch", "sync", "hooks", "teamWebURL"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("status 缺 %s：%v", key, m)
		}
	}
	sync := m["sync"].(map[string]any)
	for _, key := range []string{"configured", "lastResult", "ledgerOK"} {
		if _, ok := sync[key]; !ok {
			t.Fatalf("sync 缺 %s：%v", key, sync)
		}
	}
	if _, ok := m["hooks"].(map[string]any)["installedCount"]; !ok {
		t.Fatalf("hooks 缺 installedCount：%v", m["hooks"])
	}
	// 未登录 + watcher 未运行：四组字段的关态取值。
	if m["login"].(map[string]any)["loggedIn"] != false {
		t.Fatalf("未登录应 loggedIn=false：%v", m["login"])
	}
	if m["watch"].(map[string]any)["running"] != false {
		t.Fatalf("未运行应 running=false：%v", m["watch"])
	}
	if sync["configured"] != false || sync["ledgerOK"] != true {
		t.Fatalf("sync 关态 = %v", sync)
	}
	if m["teamWebURL"] != "" {
		t.Fatalf("未登录 teamWebURL 应为空：%v", m["teamWebURL"])
	}

	// 登录 + watcher 端口探测命中：状态翻正。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	f.authErr = nil
	f.user = "alice"
	f.watcherPort = fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
	_, m = getAuthed(t, f, "/api/status")
	login := m["login"].(map[string]any)
	if login["loggedIn"] != true || login["username"] != "alice" {
		t.Fatalf("登录态 = %v", login)
	}
	if login["host"] != "http://team.example.com:3000" {
		t.Fatalf("host = %v", login)
	}
	if m["watch"].(map[string]any)["running"] != true {
		t.Fatal("探测端口在听应 running=true")
	}
	if m["teamWebURL"] != "http://team.example.com:3000" {
		t.Fatalf("teamWebURL = %v", m["teamWebURL"])
	}

	// Me 失败 → 按未登录显示（host 仍在 teamWebURL）。
	f.user = ""
	_, m = getAuthed(t, f, "/api/status")
	if m["login"].(map[string]any)["loggedIn"] != false {
		t.Fatalf("Me 失败应按未登录：%v", m["login"])
	}
	if m["teamWebURL"] == "" {
		t.Fatal("Me 失败不应清掉 teamWebURL")
	}
}

// ─── git 夹具（与 reconcile_test 同款隔离）────────────────────────────────

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	emptyCfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyCfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+emptyCfg,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=smoke",
		"GIT_AUTHOR_EMAIL=smoke@example.com",
		"GIT_COMMITTER_NAME=smoke", "GIT_COMMITTER_EMAIL=smoke@example.com",
		"HOME="+t.TempDir(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// seedOrigin 建一个带 skills/greet 的本地仓库（非 bare，对账支持本地路径）。
func seedOrigin(t *testing.T) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, origin, "init", "-b", "main")
	skill := filepath.Join(origin, "skills", "greet", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\nname: greet\ndescription: 打招呼\n---\n# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, origin, "add", "-A")
	gitRun(t, origin, "commit", "-m", "seed")
	return origin
}

// ─── T3：对账动作 + T5：settings 写入 ──────────────────────────────────────

func TestSyncActions(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)
	origin := seedOrigin(t)
	wantID := reconcile.ShareID(reconcile.RepoSlug(origin), "greet")
	junction := filepath.Join(f.home, ".claude", "skills", "greet")

	// 未配置就 run → 400 且提示先配置。
	code, m := postAuthed(t, f, "/api/sync/run", map[string]any{})
	if code != http.StatusBadRequest || !strings.Contains(m["error"].(string), "未配置") {
		t.Fatalf("未配置 run = %d %v", code, m)
	}

	// config：保存 + 立即跑一轮 → greet 落地。
	code, m = postAuthed(t, f, "/api/sync/config", map[string]any{"repo": origin, "ref": ""})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("config = %d %v", code, m)
	}
	res := m["result"].(map[string]any)
	installed := res["installed"].([]any)
	if len(installed) != 1 || installed[0] != "greet" {
		t.Fatalf("result = %v", res)
	}
	if _, err := os.Lstat(junction); err != nil {
		t.Fatalf("junction 没落地：%v", err)
	}
	entity := filepath.Join(f.stateDir, "library", "skills", wantID, "1")
	if b, err := os.ReadFile(filepath.Join(entity, "SKILL.md")); err != nil || !strings.Contains(string(b), "# hi") {
		t.Fatalf("实体不对：%v", err)
	}

	// T5：settings.json 里有了 sync 配置（ref 空串归一成 main）。
	settings, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.SyncEnabled() || settings.Sync.Repo != origin || settings.Sync.Ref != "main" {
		t.Fatalf("settings = %+v", settings.Sync)
	}
	raw, err := os.ReadFile(filepath.Join(f.cfgDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	encOrigin, _ := json.Marshal(origin) // JSON 里的 Windows 路径反斜杠是转义的
	if !strings.Contains(string(raw), string(encOrigin)) {
		t.Fatalf("settings.json = %s", raw)
	}

	// GET /api/sync：配置 + 最近一轮 + git 条目。
	code, m = getAuthed(t, f, "/api/sync")
	if code != http.StatusOK {
		t.Fatalf("sync info = %d", code)
	}
	if m["configured"] != true || m["repo"] != origin {
		t.Fatalf("sync info = %v", m)
	}
	if m["lastResult"] == nil {
		t.Fatal("lastResult 应有记录")
	}
	entries := m["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["name"] != "greet" {
		t.Fatalf("entries = %v", entries)
	}

	// 再 run 一轮：同内容 no-op（Result 全 omitempty，没有桶就是没有键）。
	_, m = postAuthed(t, f, "/api/sync/run", map[string]any{})
	res = m["result"].(map[string]any)
	bucketed := 0
	for _, k := range []string{"installed", "updated", "removed", "blocked", "failed"} {
		if v, ok := res[k].([]any); ok {
			bucketed += len(v)
		}
	}
	if bucketed != 0 || res["skipped"] != nil {
		t.Fatalf("第二轮应 no-op：%v", res)
	}

	// off：卸载 + 清配置 + 清检出。
	code, m = postAuthed(t, f, "/api/sync/off", map[string]any{})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("off = %d %v", code, m)
	}
	removed := m["removed"].([]any)
	if len(removed) != 1 || removed[0] != "greet" {
		t.Fatalf("removed = %v", m)
	}
	if _, err := os.Lstat(junction); !os.IsNotExist(err) {
		t.Fatal("off 后 junction 应消失")
	}
	if _, err := os.Stat(filepath.Join(f.stateDir, "sync", "checkout")); !os.IsNotExist(err) {
		t.Fatal("off 后检出应清理")
	}
	settings, _ = client.LoadSettings()
	if settings.SyncEnabled() {
		t.Fatalf("off 后 settings 应清： %+v", settings.Sync)
	}
	_, m = getAuthed(t, f, "/api/sync")
	if len(m["entries"].([]any)) != 0 {
		t.Fatalf("off 后 entries 应空：%v", m["entries"])
	}

	// 空仓库地址的 config → 400。
	if code, m = postAuthed(t, f, "/api/sync/config", map[string]any{"repo": "  "}); code != http.StatusBadRequest {
		t.Fatalf("空 repo = %d %v", code, m)
	}
}

// ─── T4：hook 动作 ─────────────────────────────────────────────────────────

func TestHookActions(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	// 25 行都在；trae 无 hook 面。
	code, m := getAuthed(t, f, "/api/hooks")
	if code != http.StatusOK {
		t.Fatalf("hooks = %d", code)
	}
	rows := m["tools"].([]any)
	if len(rows) != 25 {
		t.Fatalf("应有 25 行，得到 %d", len(rows))
	}
	var trae map[string]any
	for _, r := range rows {
		if r.(map[string]any)["id"] == "trae" {
			trae = r.(map[string]any)
		}
	}
	if trae == nil || trae["state"] != "no-surface" || trae["detected"] != false {
		t.Fatalf("trae 行 = %v", trae)
	}

	// 未检测的工具：install 拒绝且绝不创建目录。
	code, m = postAuthed(t, f, "/api/hooks/install", map[string]any{"tool": "pi"})
	if code != http.StatusBadRequest || !strings.Contains(m["error"].(string), "未检测到") {
		t.Fatalf("未检测安装 = %d %v", code, m)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("lumen 不得替未装的工具创建目录")
	}
	// 无 hook 面：同样拒绝。
	if code, m = postAuthed(t, f, "/api/hooks/install", map[string]any{"tool": "trae"}); code != http.StatusBadRequest {
		t.Fatalf("trae = %d %v", code, m)
	}
	// 未知工具：400。
	if code, _ = postAuthed(t, f, "/api/hooks/install", map[string]any{"tool": "nope"}); code != http.StatusBadRequest {
		t.Fatal("未知工具应 400")
	}

	// 装 cursor：黄金断言（配置里有 lumen 条目 + manifest 记账）。
	if err := os.MkdirAll(filepath.Join(f.home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, m = postAuthed(t, f, "/api/hooks/install", map[string]any{"tool": "cursor"})
	if code != http.StatusOK || m["ok"] != true {
		t.Fatalf("cursor install = %d %v", code, m)
	}
	hooksJSON, err := os.ReadFile(filepath.Join(f.home, ".cursor", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hooksJSON), "hook SessionStart --tool cursor") {
		t.Fatalf("hooks.json 缺 lumen 条目：\n%s", hooksJSON)
	}
	manifest, err := os.ReadFile(filepath.Join(f.stateDir, "hooks", "managed.json"))
	if err != nil || !strings.Contains(string(manifest), "cursor") {
		t.Fatalf("manifest = %s err=%v", manifest, err)
	}

	// 列表：cursor 已检测、已装、带记账时间；状态总览计数 +1。
	_, m = getAuthed(t, f, "/api/hooks")
	var cursor map[string]any
	for _, r := range m["tools"].([]any) {
		if r.(map[string]any)["id"] == "cursor" {
			cursor = r.(map[string]any)
		}
	}
	if cursor == nil || cursor["detected"] != true || cursor["state"] != "installed" {
		t.Fatalf("cursor 行 = %v", cursor)
	}
	if cursor["installedAt"].(float64) <= 0 {
		t.Fatalf("cursor 应有 installedAt：%v", cursor)
	}
	_, m = getAuthed(t, f, "/api/status")
	if n := m["hooks"].(map[string]any)["installedCount"]; n != float64(1) {
		t.Fatalf("installedCount = %v", n)
	}

	// 卸载：条目删净（文件整删或无 lumen 标记），manifest 清行，计数归零。
	code, m = postAuthed(t, f, "/api/hooks/remove", map[string]any{"tool": "cursor"})
	if code != http.StatusOK || m["removed"] != true {
		t.Fatalf("cursor remove = %d %v", code, m)
	}
	hooksJSON, err = os.ReadFile(filepath.Join(f.home, ".cursor", "hooks.json"))
	if err == nil && strings.Contains(string(hooksJSON), "lumen hook") {
		t.Fatalf("卸载后仍有 lumen 条目：\n%s", hooksJSON)
	}
	manifest, err = os.ReadFile(filepath.Join(f.stateDir, "hooks", "managed.json"))
	if err == nil && strings.Contains(string(manifest), "cursor") {
		t.Fatalf("manifest 未清 cursor：%s", manifest)
	}
	_, m = getAuthed(t, f, "/api/status")
	if n := m["hooks"].(map[string]any)["installedCount"]; n != float64(0) {
		t.Fatalf("卸载后 installedCount = %v", n)
	}
	// 幂等：再卸一次无事发生。
	if code, m = postAuthed(t, f, "/api/hooks/remove", map[string]any{"tool": "cursor"}); code != http.StatusOK || m["removed"] != false {
		t.Fatalf("重复卸载 = %d %v", code, m)
	}
}

// ─── 团队网页直达 ──────────────────────────────────────────────────────────

func TestOpenTeamWeb(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)
	// 未登录 → 400。
	code, data, _ := f.do(t, http.MethodGet, "/api/open-team-web", nil, true)
	if code != http.StatusBadRequest {
		t.Fatalf("未登录 open-team-web = %d（%s）", code, data)
	}
	// 登录 → 返回 host。
	f.authErr = nil
	f.user = "alice"
	code, m := getAuthed(t, f, "/api/open-team-web")
	if code != http.StatusOK || m["url"] != "http://team.example.com:3000" {
		t.Fatalf("open-team-web = %d %v", code, m)
	}
}

// ─── 非回环地址拒绝 ────────────────────────────────────────────────────────

func TestRejectNonLoopback(t *testing.T) {
	c := New(Opts{Addr: "0.0.0.0:0"})
	if _, err := c.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "回环") {
		t.Fatalf("0.0.0.0 应拒绝：%v", err)
	}
}
