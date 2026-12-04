// Package uiconsole 是 `lumen ui` 的本机图形控制台（设计
// docs/superpowers/specs/2026-12-04-lumen-ui-console-design.md）：一个只绑
// 127.0.0.1 的本地 HTTP 控制台 + 自动打开系统浏览器，给设备侧常用功能
// （状态总览、团队仓库对账、hook 采集）一张图形表皮。
//
// 安全模型：只绑回环；启动生成 128-bit 随机令牌，页面与每个 /api/ 端点都校验
// 令牌（查询参数 ?token= 或 X-Lumen-Token 头），失败一律 404——不给本机其它
// 进程与浏览器跨源探测任何 oracle。桌面窗口模式（-tags wails，Run 换成
// Handler）例外：页面经 Wails 的 webview 内部管线直达，不经 TCP，令牌校验按
// Opts.AllowNoToken 整体跳过。
//
// 控制台不新增写入口：hook 动作走 hookcap.Install/Remove（与 `lumen hooks`
// 同一实现），sync 动作走 client.Settings 与 reconcile.Reconciler（与
// `lumen sync` 同一实现），全部依赖经 Opts 注入，测试不碰真实环境。
package uiconsole

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/hookcap"
	"lumen/internal/library"
	"lumen/internal/reconcile"
	"lumen/internal/watcher"
)

//go:embed console.html
var consoleHTML string

//go:embed console.js
var consoleJS string

// Opts 全部注入：生产由 cmd 层给真实值，测试给临时目录。
type Opts struct {
	// Addr 是监听地址；空 = 127.0.0.1:0（内核挑空闲端口）。非回环地址拒绝启动。
	Addr string
	// UserHome 是用户家目录（hookcap 的探测与落点根）。
	UserHome string
	// LookupEnv 环境变量查询（hookcap 的 GOOS/HERMES_HOME 等；单例锁端口的
	// LUMEN_SINGLETON_PORT 覆盖）。nil 用 os.Getenv。
	LookupEnv func(string) string
	// StateDir 是 lumen 状态目录：hook manifest、sync 检出与 last-result、state.db。
	StateDir string
	// LumenPath 是写进各工具配置的 lumen 可执行文件路径（须以 lumen/.exe 结尾）。
	LumenPath string

	// Agents 是各 agent 的目录配置（构造 Reconciler 与卸载用；cmd 层 Fill）。
	Agents agentcfg.Config
	// Ledger 是安装记账；nil 时对账与 git 条目列表置灰（状态与 hooks 仍可用）。
	Ledger *library.Ledger

	// LoadSettings / SaveSettings 是 settings.json 的读写（生产 = client 的实现）。
	LoadSettings func() (*client.Settings, error)
	SaveSettings func(*client.Settings) error

	// LoadAuth 读登录态；错误（含 ErrNoToken）按未登录处理。
	LoadAuth func() (host, token string, err error)
	// Me 用 token 查用户；失败按未登录显示（不阻塞状态页的其他区块）。
	Me func(ctx context.Context, host, token string) (*client.UserInfo, error)

	// OpenBrowser 在监听就绪后被调一次，参数是带令牌的完整 URL。cmd 层在此打印
	// URL 并拉起系统浏览器；nil 表示什么都不做（测试）。
	OpenBrowser func(url string)

	// URLFile 非空时，监听就绪后把带令牌的完整 URL 写到该文件（后台分离启动时
	// 父进程已退出，这是取回地址的通道）。写失败不影响服务。
	URLFile string

	// AllowNoToken 跳过令牌校验，只给桌面窗口模式用（-tags wails）：页面经
	// Wails 的 webview 内部管线直达 Handler，不经 TCP 监听，窗口外的进程没有
	// 这条通道，无跨源风险。浏览器模式必须保持 false（false 是零值，缺省即令牌
	// 校验开着）。
	AllowNoToken bool

	// Now 当前时间；nil 用 time.Now（预留：结果展示的时间戳经 Result.At 落盘，
	// 这里留给将来页面要的服务端时间）。
	Now func() time.Time
}

// Console 是控制台实例。Run 一次；syncMu 串行化对账类动作（双击防抖，也让
// 「立即对账」与「关闭并卸载」互斥）。
type Console struct {
	opts   Opts
	token  string
	syncMu sync.Mutex
}

// New 建控制台并补默认值（不绑定端口；绑定在 Run）。
func New(opts Opts) *Console {
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Console{opts: opts}
}

// Run 绑定回环地址、生成令牌、注册路由并开始服务；调一次 OpenBrowser（带令牌
// 的完整 URL），然后阻塞到 ctx 取消（Ctrl+C），优雅关停后返回 URL。
func (c *Console) Run(ctx context.Context) (string, error) {
	ln, err := c.listen()
	if err != nil {
		return "", err
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return "", fmt.Errorf("生成控制台令牌失败：%w", err)
	}
	c.token = hex.EncodeToString(token)

	mux := c.mux()

	srv := &http.Server{Handler: mux, BaseContext: func(net.Listener) context.Context { return ctx }}
	url := fmt.Sprintf("http://%s/?token=%s", ln.Addr().String(), c.token)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	// URLFile 非空时写盘：后台分离启动的父进程已退出，这是取回地址的通道。
	if c.opts.URLFile != "" {
		if dir := filepath.Dir(c.opts.URLFile); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
		_ = os.WriteFile(c.opts.URLFile, []byte(url+"\n"), 0o600)
	}
	if c.opts.OpenBrowser != nil {
		c.opts.OpenBrowser(url)
	}
	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
		return url, nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return url, nil
		}
		return url, err
	}
}

// Handler 返回与 Run 同一 mux（页面 + 资产 + /api/）的 http.Handler，给桌面
// 窗口模式当 Wails 的 AssetOptions.Handler：请求由 webview 内部管线直达，不经
// TCP。令牌语义由 AllowNoToken 决定（窗口模式 true：校验整体跳过）；false 时
// Handler 里的令牌是空串、任何人都不匹配——要带令牌的服务请走 Run。
func (c *Console) Handler() http.Handler {
	return c.mux()
}

// mux 注册路由表。Run 与 Handler 共用同一张表，两个入口不该长出两种路由。
func (c *Console) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", c.handleAPI)
	mux.HandleFunc("/assets/app.js", c.handleAsset)
	mux.HandleFunc("/", c.handlePage)
	return mux
}

// listen 解析并绑定监听地址：空按 127.0.0.1:0；localhost 归一成 127.0.0.1；
// 非回环地址直接拒绝（安全模型：控制台永远不出本机）。
func (c *Console) listen() (net.Listener, error) {
	addr := strings.TrimSpace(c.opts.Addr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("监听地址必须是 host:port 形态，得到 %q", addr)
	}
	if host == "" || strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("lumen ui 只允许绑定回环地址（127.0.0.1 / ::1），得到 %q", host)
	}
	return net.Listen("tcp", net.JoinHostPort(host, port))
}

// ─── 页面资产 ──────────────────────────────────────────────────────────────

// handlePage 出控制台页面；令牌经 __LUMEN_TOKEN__ 占位符注入 script src。
func (c *Console) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" || !c.authorized(r) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, strings.ReplaceAll(consoleHTML, "__LUMEN_TOKEN__", c.token))
}

func (c *Console) handleAsset(w http.ResponseWriter, r *http.Request) {
	if !c.authorized(r) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = io.WriteString(w, consoleJS)
}

// authorized 校验令牌：查询参数 ?token= 或 X-Lumen-Token 头，常数时间比较。
// 失败不解释（调用方一律 404）。AllowNoToken（窗口模式）整体跳过；令牌为空
// （Handler 直用、没走 Run）时永远不通过——空串对空串的常数时间比较会相等，
// 那等于对全网无令牌放行。
func (c *Console) authorized(r *http.Request) bool {
	if c.opts.AllowNoToken {
		return true
	}
	if c.token == "" {
		return false
	}
	t := r.URL.Query().Get("token")
	if t == "" {
		t = r.Header.Get("X-Lumen-Token")
	}
	return subtle.ConstantTimeCompare([]byte(t), []byte(c.token)) == 1
}

// ─── API ───────────────────────────────────────────────────────────────────

func (c *Console) handleAPI(w http.ResponseWriter, r *http.Request) {
	if !c.authorized(r) {
		http.NotFound(w, r)
		return
	}
	type endpoint struct {
		method string
		h      func(http.ResponseWriter, *http.Request)
	}
	table := map[string]endpoint{
		"/api/status":        {http.MethodGet, c.handleStatus},
		"/api/hooks":         {http.MethodGet, c.handleHooks},
		"/api/hooks/install": {http.MethodPost, c.handleHookInstall},
		"/api/hooks/remove":  {http.MethodPost, c.handleHookRemove},
		"/api/sync":          {http.MethodGet, c.handleSyncInfo},
		"/api/sync/run":      {http.MethodPost, c.handleSyncRun},
		"/api/sync/config":   {http.MethodPost, c.handleSyncConfig},
		"/api/sync/off":      {http.MethodPost, c.handleSyncOff},
		"/api/open-team-web": {http.MethodGet, c.handleOpenTeamWeb},
	}
	e, ok := table[r.URL.Path]
	if !ok || r.Method != e.method {
		http.NotFound(w, r)
		return
	}
	e.h(w, r)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// readBody 读 JSON 请求体（64KB 上限）。
func readBody(w http.ResponseWriter, r *http.Request, out any) bool {
	data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil || len(data) == 0 || json.Unmarshal(data, out) != nil {
		writeErr(w, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return false
	}
	return true
}

// ─── 状态总览 ──────────────────────────────────────────────────────────────

type loginInfo struct {
	LoggedIn bool   `json:"loggedIn"`
	Username string `json:"username,omitempty"`
	Host     string `json:"host,omitempty"`
}

type watchInfo struct {
	Running bool `json:"running"`
}

type syncBrief struct {
	Configured bool              `json:"configured"`
	Repo       string            `json:"repo,omitempty"`
	Ref        string            `json:"ref,omitempty"`
	LastResult *reconcile.Result `json:"lastResult"`
	LedgerOK   bool              `json:"ledgerOK"`
}

type hooksBrief struct {
	InstalledCount int `json:"installedCount"`
}

type statusResponse struct {
	Login      loginInfo  `json:"login"`
	Watch      watchInfo  `json:"watch"`
	Sync       syncBrief  `json:"sync"`
	Hooks      hooksBrief `json:"hooks"`
	TeamWebURL string     `json:"teamWebURL"`
}

func (c *Console) handleStatus(w http.ResponseWriter, r *http.Request) {
	res := statusResponse{Sync: syncBrief{LastResult: nil}, Hooks: hooksBrief{}}

	// 登录态：LoadAuth 取 host/token，Me 验活并取用户名——任一步失败按未登录
	// 显示（与 `lumen status` 的 guidedSetup 同一口径）。host 仍进 teamWebURL。
	host, token, authErr := c.opts.LoadAuth()
	if authErr == nil && host != "" {
		res.TeamWebURL = host
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		u, meErr := c.opts.Me(ctx, host, token)
		cancel()
		if meErr == nil && u != nil {
			res.Login = loginInfo{LoggedIn: true, Username: u.Username, Host: host}
		}
	}

	res.Watch.Running = c.watcherRunning()

	if settings, err := c.opts.LoadSettings(); err == nil {
		res.Sync.Configured = settings.SyncEnabled()
		if settings.SyncEnabled() {
			res.Sync.Repo = settings.Sync.Repo
			res.Sync.Ref = settings.Sync.Ref
		}
		res.Sync.LedgerOK = c.opts.Ledger != nil
	} else {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return
	}

	if dir, err := c.stateDir(); err == nil {
		if last, err := reconcile.LoadLastResult(filepath.Join(dir, "sync")); err == nil {
			res.Sync.LastResult = last
		} // 读失败按没有记录处理，不让状态页整体报错
	}

	res.Hooks.InstalledCount = c.installedHookCount()
	writeJSON(w, res)
}

// watcherRunning 用单例锁端口探测 watcher 是否在运行（cmd 层 watcherRunning 的
// 同款逻辑：dial 127.0.0.1:49731，LUMEN_SINGLETON_PORT 覆盖）。
func (c *Console) watcherRunning() bool {
	addr := watcher.SingletonAddr
	if p := strings.TrimSpace(c.opts.LookupEnv("LUMEN_SINGLETON_PORT")); p != "" {
		addr = "127.0.0.1:" + p
	}
	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (c *Console) stateDir() (string, error) {
	if c.opts.StateDir == "" {
		return "", errors.New("状态目录不可用")
	}
	return c.opts.StateDir, nil
}

// hookOpts 构造 hookcap 的注入面（与 cmd_hooks.hooksOpts 同一组字段）。
func (c *Console) hookOpts() hookcap.InstallOpts {
	return hookcap.InstallOpts{
		LumenPath: c.opts.LumenPath,
		UserHome:  c.opts.UserHome,
		LookupEnv: c.opts.LookupEnv,
		StateDir:  c.opts.StateDir,
	}
}

func (c *Console) installedHookCount() int {
	opts := c.hookOpts()
	n := 0
	for _, spec := range hookcap.Tools {
		if st, err := hookcap.State(spec, opts); err == nil && st == hookcap.HookInstalled {
			n++
		}
	}
	return n
}

// ─── hook 采集 ─────────────────────────────────────────────────────────────

type hookRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	HomeRel     string `json:"homeRel,omitempty"`
	Detected    bool   `json:"detected"`
	State       string `json:"state"` // installed | not-installed | no-surface | error
	Note        string `json:"note,omitempty"`
	Detail      string `json:"detail,omitempty"`
	InstalledAt int64  `json:"installedAt,omitempty"`
}

func (c *Console) handleHooks(w http.ResponseWriter, r *http.Request) {
	opts := c.hookOpts()
	installedAt := map[string]int64{}
	if m := hookcap.ReadManaged(c.opts.StateDir); m.Version == 1 {
		for _, e := range m.Entries {
			if e.InstalledAt > installedAt[e.Tool] {
				installedAt[e.Tool] = e.InstalledAt
			}
		}
	}
	rows := make([]hookRow, 0, len(hookcap.Tools))
	for _, spec := range hookcap.Tools {
		row := hookRow{ID: spec.ID, Name: spec.Name, HomeRel: spec.HomeRel, Note: spec.Note}
		if spec.HomeEnv != "" {
			row.HomeRel = spec.HomeEnv + "/" + spec.HomeRel
		}
		if spec.Format == hookcap.FormatNone {
			row.State = "no-surface"
			rows = append(rows, row)
			continue
		}
		home := spec.ResolveHome(c.opts.UserHome, c.opts.LookupEnv)
		row.Detected = spec.Detect(home)
		st, err := hookcap.State(spec, opts)
		if err != nil {
			row.State = "error"
			row.Detail = err.Error()
		} else {
			row.State = string(st)
			row.InstalledAt = installedAt[spec.ID]
		}
		rows = append(rows, row)
	}
	writeJSON(w, map[string]any{"tools": rows})
}

type toolRequest struct {
	Tool string `json:"tool"`
}

func (c *Console) handleHookInstall(w http.ResponseWriter, r *http.Request) {
	var req toolRequest
	if !readBody(w, r, &req) {
		return
	}
	spec, ok := hookcap.Get(strings.TrimSpace(req.Tool))
	if !ok {
		writeErr(w, http.StatusBadRequest, "未知工具 "+req.Tool+"（id 见 hook 列表）")
		return
	}
	res, err := hookcap.Install(spec, c.hookOpts())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "安装失败："+err.Error())
		return
	}
	switch res.Status {
	case hookcap.StatusNotInstalled:
		writeErr(w, http.StatusBadRequest, "本机未检测到 "+spec.Name+"（家目录不存在），不会替它创建目录")
		return
	case hookcap.StatusUnsupported:
		writeErr(w, http.StatusBadRequest, spec.Name+" 没有 hook 机制，无法安装")
		return
	}
	msg := "已安装"
	if res.Status == hookcap.StatusUnchanged {
		msg = "已装且条目一致，无改动"
	}
	if res.NeedsTrust {
		msg += "；注意：Codex 只运行已信任的 hook——请在 Codex 里重新信任这些条目（/hooks），否则不会触发"
	}
	writeJSON(w, map[string]any{"ok": true, "status": string(res.Status), "needsTrust": res.NeedsTrust, "files": res.Files, "message": msg})
}

func (c *Console) handleHookRemove(w http.ResponseWriter, r *http.Request) {
	var req toolRequest
	if !readBody(w, r, &req) {
		return
	}
	spec, ok := hookcap.Get(strings.TrimSpace(req.Tool))
	if !ok {
		writeErr(w, http.StatusBadRequest, "未知工具 "+req.Tool+"（id 见 hook 列表）")
		return
	}
	removed, err := hookcap.Remove(spec, c.hookOpts())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "卸载失败："+err.Error())
		return
	}
	msg := "已卸载"
	if !removed {
		msg = "本来就没有安装，无改动"
	}
	writeJSON(w, map[string]any{"ok": true, "removed": removed, "message": msg})
}

// ─── 团队仓库对账 ──────────────────────────────────────────────────────────

type installEntry struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
}

type syncResponse struct {
	Configured bool              `json:"configured"`
	Repo       string            `json:"repo,omitempty"`
	Ref        string            `json:"ref,omitempty"`
	LastResult *reconcile.Result `json:"lastResult"`
	Entries    []installEntry    `json:"entries"`
}

func (c *Console) handleSyncInfo(w http.ResponseWriter, r *http.Request) {
	settings, err := c.opts.LoadSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return
	}
	res := syncResponse{Configured: settings.SyncEnabled(), Entries: []installEntry{}}
	if settings.SyncEnabled() {
		res.Repo = settings.Sync.Repo
		res.Ref = settings.Sync.Ref
	}
	dir, err := c.stateDir()
	if err == nil {
		if last, err := reconcile.LoadLastResult(filepath.Join(dir, "sync")); err == nil {
			res.LastResult = last
		}
	}
	if c.opts.Ledger != nil {
		recs, err := c.opts.Ledger.List()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读安装账本失败："+err.Error())
			return
		}
		for _, rec := range recs {
			if !strings.HasPrefix(rec.ShareID, "git/") {
				continue
			}
			res.Entries = append(res.Entries, installEntry{
				Kind: rec.Kind, Name: rec.Name, Version: rec.Version, State: rec.State, Detail: rec.Detail,
			})
		}
	}
	writeJSON(w, res)
}

type syncConfigRequest struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
}

// handleSyncConfig 保存配置并立即对账一轮（与 `lumen sync <仓库地址>` 同链：
// client.Settings 落盘 + reconcile.Reconciler 跑一轮）。
func (c *Console) handleSyncConfig(w http.ResponseWriter, r *http.Request) {
	var req syncConfigRequest
	if !readBody(w, r, &req) {
		return
	}
	repo := strings.TrimSpace(req.Repo)
	if repo == "" {
		writeErr(w, http.StatusBadRequest, "仓库地址不能为空")
		return
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = "main"
	}
	if c.opts.Ledger == nil {
		writeErr(w, http.StatusBadRequest, "安装记账不可用（state.db 打不开），对账停用")
		return
	}
	settings, err := c.opts.LoadSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return
	}
	settings.Sync = &client.SyncSettings{Repo: repo, Ref: ref}
	if err := c.opts.SaveSettings(settings); err != nil {
		writeErr(w, http.StatusInternalServerError, "写 settings.json 失败："+err.Error())
		return
	}
	c.respondRun(w, repo, ref)
}

func (c *Console) handleSyncRun(w http.ResponseWriter, r *http.Request) {
	if c.opts.Ledger == nil {
		writeErr(w, http.StatusBadRequest, "安装记账不可用（state.db 打不开），对账停用")
		return
	}
	settings, err := c.opts.LoadSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return
	}
	if !settings.SyncEnabled() {
		writeErr(w, http.StatusBadRequest, "未配置团队仓库：先在上方填仓库地址并保存配置")
		return
	}
	ref := settings.Sync.Ref
	if ref == "" {
		ref = "main"
	}
	c.respondRun(w, settings.Sync.Repo, ref)
}

// respondRun 跑一轮对账并回 JSON。整轮失败（拉取、解析）不算 HTTP 错误：
// Result.Skipped 带人话原因，前端就地显示。
func (c *Console) respondRun(w http.ResponseWriter, repo, ref string) {
	res, err := c.runRound(repo, ref)
	if err != nil {
		writeJSON(w, map[string]any{"ok": true, "result": res, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "result": res})
}

// runRound 串行地跑一轮对账（3 分钟上限，与 CLI 同；用 Background 与请求生命周期
// 解耦——关掉页面不打断半轮安装）。
func (c *Console) runRound(repo, ref string) (reconcile.Result, error) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	rec := reconcile.FromDirs(repo, ref, c.opts.StateDir, c.opts.Agents, c.opts.Ledger, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return rec.Reconcile(ctx)
}

type syncOffResponse struct {
	OK      bool         `json:"ok"`
	Removed []string     `json:"removed"`
	Failed  []offFailure `json:"failed"`
}

type offFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

// handleSyncOff 关闭对账：清 settings.sync + 卸载全部 git/ 条目 + 清检出目录
// （与 `lumen sync off` 同链同序）。
func (c *Console) handleSyncOff(w http.ResponseWriter, r *http.Request) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	settings, err := c.opts.LoadSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 settings.json 失败："+err.Error())
		return
	}
	settings.Sync = nil
	if err := c.opts.SaveSettings(settings); err != nil {
		writeErr(w, http.StatusInternalServerError, "写 settings.json 失败："+err.Error())
		return
	}

	res := syncOffResponse{OK: true, Removed: []string{}, Failed: []offFailure{}}
	dir, err := c.stateDir()
	if err != nil || c.opts.Ledger == nil {
		writeJSON(w, res)
		return
	}
	recs, err := c.opts.Ledger.List()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读安装账本失败："+err.Error())
		return
	}
	u := library.NewLocalUninstaller(library.Config{
		Agents:     c.opts.Agents,
		LibraryDir: filepath.Join(dir, "library"),
		Ledger:     c.opts.Ledger,
	})
	for _, rec := range recs {
		if !strings.HasPrefix(rec.ShareID, "git/") {
			continue
		}
		detail, err := u.UninstallLocal(rec)
		if err != nil {
			// 记账保留：用户可修后重试（与 CLI 同一语义）。
			res.Failed = append(res.Failed, offFailure{Name: rec.Name, Error: err.Error()})
			continue
		}
		_ = detail
		res.Removed = append(res.Removed, rec.Name)
	}
	// 检出目录一并清掉（配置已关，留着只是占磁盘）。
	_ = os.RemoveAll(filepath.Join(dir, "sync", "checkout"))
	writeJSON(w, res)
}

// ─── 团队网页直达 ──────────────────────────────────────────────────────────

// handleOpenTeamWeb 只返回 URL（服务端不开浏览器；前端 window.open 新标签）。
func (c *Console) handleOpenTeamWeb(w http.ResponseWriter, r *http.Request) {
	host, _, err := c.opts.LoadAuth()
	if err != nil || host == "" {
		writeErr(w, http.StatusBadRequest, "尚未登录：没有可打开的团队网页（先 lumen login <服务器地址>）")
		return
	}
	writeJSON(w, map[string]string{"url": host})
}
