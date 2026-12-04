package uiconsole

// 控制台的 T1–T5（设计 §5）：令牌 404 掩蔽、状态 JSON 形状锁定、对账动作
// （本地 bare 仓库 → junction 落地 → off 卸载）、hooks 动作（临时家目录黄金
// 断言 + 回滚）、settings 写入。全部注入路径：家目录/状态目录/settings 目录
// 都在 t.TempDir，登录态与 watcher 探测是内存假件——绝不碰真实 HOME/keyring/
// 真实 49731。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/reconcile"
)

// fixture 是一台隔离的"设备"：临时家目录 + 临时状态目录 + 临时 settings 目录，
// 控制台跑在 127.0.0.1:0。authErr/user 控制登录态假件；watcherPort 控制
// 单例锁探测假件（空 = 探测一个必然拒绝的端口）。
type fixture struct {
	home     string
	stateDir string
	cfgDir   string
	ledger   *library.Ledger
	agents   agentcfg.Config

	authErr     error
	user        string
	watcherPort string

	base  string
	token string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		home:     t.TempDir(),
		stateDir: t.TempDir(),
		cfgDir:   t.TempDir(),
		authErr:  client.ErrNoToken,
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
			return "http://team.example.com:3000", "tok-xxxxxxxx", nil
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

// start 起控制台并等它就绪；URL 与令牌经注入的 OpenBrowser 捕获（这正是生产里
// 打开浏览器的那只钩子）。
func (f *fixture) start(t *testing.T, mutate func(*Opts)) {
	t.Helper()
	urlCh := make(chan string, 1)
	opts := f.opts(t, mutate)
	opts.OpenBrowser = func(u string) { urlCh <- u }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		if _, err := New(opts).Run(ctx); err != nil {
			t.Errorf("console run: %v", err)
		}
	}()
	select {
	case u := <-urlCh:
		parsed, err := url.Parse(u)
		if err != nil {
			t.Fatalf("解析 URL %q: %v", u, err)
		}
		f.base = "http://" + parsed.Host
		f.token = parsed.Query().Get("token")
		if len(f.token) != 32 { // 16 字节 hex
			t.Fatalf("令牌应为 32 位 hex，得到 %q", f.token)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("控制台 5 秒内没有就绪")
	}
	// Serve 在 goroutine 里刚起步，轮询到能应答为止。
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, _, _ := f.do(t, http.MethodGet, "/api/status", nil, true)
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("控制台没有应答（status=%d）", code)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// do 发一个请求；authed=false 时不带令牌（T1 用）。
func (f *fixture) do(t *testing.T, method, path string, body any, authed bool) (int, []byte, url.Values) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if authed {
		req.URL.RawQuery = "token=" + f.token
		req.Header.Set("X-Lumen-Token", f.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data, resp.Request.URL.Query()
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

// ─── T1：令牌 404 掩蔽 ─────────────────────────────────────────────────────

func TestTokenMasking(t *testing.T) {
	f := newFixture(t)
	f.start(t, nil)

	// 页面：无令牌 / 错令牌 → 404；正确令牌 → 200 且注入了脚本令牌。
	for _, tc := range []struct{ name, suffix string }{
		{"无令牌", "/"},
		{"错令牌", "/?token=00000000000000000000000000000000"},
	} {
		code, data, _ := f.do(t, http.MethodGet, tc.suffix, nil, false)
		if code != http.StatusNotFound {
			t.Fatalf("页面 %s 应 404，得到 %d", tc.name, code)
		}
		if strings.Contains(string(data), "lumen") {
			t.Fatalf("404 页不应泄露任何内容：%s", data)
		}
	}
	code, page, _ := f.do(t, http.MethodGet, "/", nil, true)
	if code != http.StatusOK || !strings.Contains(string(page), "lumen 本机控制台") {
		t.Fatalf("页面应 200 且含标题：%d %s", code, page)
	}
	if !strings.Contains(string(page), "token="+f.token) {
		t.Fatal("页面应把令牌注入 script src")
	}

	// 静态脚本：无令牌 → 404；带令牌 → 200。
	if code, _, _ = f.do(t, http.MethodGet, "/assets/app.js", nil, false); code != http.StatusNotFound {
		t.Fatalf("脚本无令牌应 404，得到 %d", code)
	}
	req, _ := http.NewRequest(http.MethodGet, f.base+"/assets/app.js", nil)
	req.Header.Set("X-Lumen-Token", f.token) // 头形态也要能过
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "X-Lumen-Token") {
		t.Fatalf("脚本应 200 且含源码：%d", resp.StatusCode)
	}

	// API：无令牌全 404（读与写都要）；错误令牌同样 404。
	for _, p := range []string{"/api/status", "/api/hooks", "/api/sync"} {
		if code, _, _ = f.do(t, http.MethodGet, p, nil, false); code != http.StatusNotFound {
			t.Fatalf("GET %s 无令牌应 404，得到 %d", p, code)
		}
	}
	for _, p := range []string{"/api/sync/run", "/api/sync/config", "/api/sync/off", "/api/hooks/install", "/api/hooks/remove"} {
		if code, _, _ = f.do(t, http.MethodPost, p, map[string]string{"tool": "x"}, false); code != http.StatusNotFound {
			t.Fatalf("POST %s 无令牌应 404，得到 %d", p, code)
		}
	}
	if code, _, _ = f.do(t, http.MethodGet, "/api/status?token=ffffffffffffffffffffffffffffffff", nil, false); code != http.StatusNotFound {
		t.Fatalf("错令牌应 404，得到 %d", code)
	}
	// 未知端点：带令牌也 404（掩蔽不豁免路由表）。
	if code, _, _ = f.do(t, http.MethodGet, "/api/nope", nil, true); code != http.StatusNotFound {
		t.Fatalf("未知端点应 404，得到 %d", code)
	}
	// 非根路径的页面请求同样 404（不给目录穿越与静态探测留口）。
	if code, _, _ = f.do(t, http.MethodGet, "/whatever?token="+f.token, nil, false); code != http.StatusNotFound {
		t.Fatalf("非根路径应 404，得到 %d", code)
	}
}

// ─── Handler（桌面窗口模式）：AllowNoToken 两分支 ──────────────────────────

// TestHandlerAllowNoToken 锁 Handler() 的两种令牌语义（桌面窗口模式的接缝）：
// true 时无令牌全通（页面、资产、读与写的 API）；false 时空令牌不匹配空令牌
// ——没有 Run 生成的随机令牌，任何人都是 404。
func TestHandlerAllowNoToken(t *testing.T) {
	f := newFixture(t)
	opts := f.opts(t, nil)
	opts.AllowNoToken = true

	c := New(opts)
	h := c.Handler()
	srv := httptest.NewServer(h)
	defer srv.Close()

	get := func(path string) int {
		t.Helper()
		resp, err := http.Get(srv.URL + path) // 不带任何令牌
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusOK && len(b) == 0 {
			t.Fatalf("%s 应有响应体", path)
		}
		return resp.StatusCode
	}
	for _, tc := range []struct{ path, what string }{
		{"/", "页面"},
		{"/assets/app.js", "资产"},
		{"/api/status", "读 API"},
	} {
		if code := get(tc.path); code != http.StatusOK {
			t.Fatalf("AllowNoToken 下 %s（%s）应 200，得到 %d", tc.path, tc.what, code)
		}
	}
	resp, err := http.Post(srv.URL+"/api/sync/run", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Fatal("AllowNoToken 下写 API 不应被令牌挡成 404（未配置的业务 400 也算通到端点）")
	}
	// 页面里的令牌占位符在窗口模式替换为空串（脚本拿空令牌，服务端不校验）。
	resp, err = http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), `src="/assets/app.js?token="`) {
		t.Fatalf("窗口模式页面应注入空令牌：%s", page)
	}
}

// TestHandlerWithTokenLocked 锁反向分支：AllowNoToken=false（零值）的 Handler
// 直用（没走 Run）时，令牌是空串——空串对空串的比较会相等，所以 authorized
// 必须把空令牌请求挡在 404 后面；带随机串同样 404。这是 Handler 不生成令牌的
// 安全网。
func TestHandlerWithTokenLocked(t *testing.T) {
	f := newFixture(t)
	opts := f.opts(t, nil) // AllowNoToken 不设，零值 false
	srv := httptest.NewServer(New(opts).Handler())
	defer srv.Close()

	for _, suffix := range []string{"", "?token=", "?token=00000000000000000000000000000000"} {
		resp, err := http.Get(srv.URL + "/" + suffix)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("无 Run 令牌时页面 %q 应 404，得到 %d", suffix, resp.StatusCode)
		}
	}
	resp, err := http.Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("无 Run 令牌时 API 应 404，得到 %d", resp.StatusCode)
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
