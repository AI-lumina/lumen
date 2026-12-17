// Package uiconsole 是 `lumen ui` 背后的本机界面服务（设计
// docs/superpowers/specs/2026-12-05-lumen-desktop-shell-design.md）：登录与登录后
// 的全部业务都在桌面壳里完成，用户不需要打开服务器网页。
//
//   - 页面：**同一份 React 界面**（internal/webdist，与服务端共用）；前端没构建进
//     二进制时回退到包内的精简控制台（console.html / console.js）；
//   - 本机端点：状态总览、团队仓库对账、hook 采集、会话同步到本地——与 CLI 同一条实现链；
//   - 壳内登录 / 注销：与 `lumen login` / `lumen logout` 落到同一份凭据；
//   - 其余 /api/…：代理到服务器，带上本机凭据——图片、附件下载这类「导航型」请求
//     因此天然可用，React 的请求层不用改。
//
// 安全模型（设计 §4）：只绑回环；每次启动生成 128-bit 随机令牌与随机主机名
// lumen-<hex>.localhost；入口 URL 带一次令牌，换成 HttpOnly + SameSite=Strict 的
// Cookie；请求的 Host 必须恰好是本次的主机名；接口请求缺凭据一律 404。页面与静态
// 资源不校验（它们本来就是在服务器上公开的东西，不含秘密）。随机主机名不是花活：
// Cookie 不按端口隔离，绑在 127.0.0.1 上时本机任何端口上的网页都读得到这枚 Cookie。
//
// 控制台不新增写入口：hook 动作走 hookcap.Install/Remove（与 `lumen hooks`
// 同一实现），sync 动作走 client.Settings 与 reconcile.Reconciler（与
// `lumen sync` 同一实现），会话同步走 internal/pull（与 `lumen pull` 同一实现），
// 登录 / 注销走 client 的同一组函数，全部依赖经 Opts 注入，测试不碰真实环境。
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
	"lumen/internal/pull"
	"lumen/internal/reconcile"
	"lumen/internal/update"
	"lumen/internal/version"
	"lumen/internal/watcher"
	"lumen/internal/webdist"
)

//go:embed console.html
var consoleHTML string

//go:embed console.js
var consoleJS string

// cookieName 是入口令牌换来的 Cookie（HttpOnly，JS 读不到）。
const cookieName = "lumen_ui"

// shellSessionHeader 标记「这是壳的门卫掩蔽 404」：壳重启换令牌 / 主机名后，旧
// 页面的接口请求会被掩蔽成 404，界面据此跳 /expired。上游（服务端）自己的 404
// 不带这个头——否则「服务端缺接口（客户端与服务端版本不一致）」会被误判成壳会话
// 失效（2026-12-08 真实踩过：旧服务端没有 /api/projects、/api/agents）。
const shellSessionHeader = "X-Lumen-Shell-Session"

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

	// LoadAuth 读登录态（代理与本机端点都用它）；错误（含 ErrNoToken）按未登录处理。
	LoadAuth func() (host, token string, err error)
	// Me 用 token 查用户；失败按未登录显示（不阻塞状态页的其他区块）。
	Me func(ctx context.Context, host, token string) (*client.UserInfo, error)

	// ── 壳内登录 / 注销（与 `lumen login` / `lumen logout` 同一组函数）──
	// 这几项没有缺省值：碰凭据的路径必须由 cmd 层显式接上，测试里漏注入只会得到
	// 「未配置」，绝不会落到真实 keyring 上。

	// DefaultHost 是登录页「服务器地址」的预填值（全新机器还没配过服务器时用它）。
	DefaultHost func() string
	// Login 用用户名密码向服务器换 token（client.PasswordLogin）。
	Login func(ctx context.Context, host, username, password string) (string, *client.UserInfo, error)
	// SaveAuth 落盘登录态（client.SaveToken：token 进 keyring，地址进 server.json）。
	SaveAuth func(host, token string) error
	// Logout 吊销服务端会话（client.Logout）；尽力而为，失败不阻塞后续清理。
	Logout func(ctx context.Context, host, token string) error
	// ClearAuth 清本机凭据（client.ClearAuth）。
	ClearAuth func(host string) error
	// ClearLocalState 清采集指纹（watcher.ClearLocalState）。
	ClearLocalState func() error
	// WatcherRunning 报告后台 watcher 是否在跑（注销前据此决定是否先停采集）；
	// nil 用单例锁端口探测。
	WatcherRunning func() bool
	// StopWatcher 请后台采集退出并等它停稳（注销前调用）；nil 表示没有停止通道，
	// 此时 API 保持旧的「409 watcher_running」口径。
	StopWatcher func() error
	// StartWatcher 在壳内登录成功后拉起后台采集（已登录打开界面时 cmd 层也会调，
	// 见 cmd/lumen 的 ensureWatcher）；失败只记日志，不影响登录本身。nil 表示不拉起。
	StartWatcher func() error

	// ── 设备优先采集（设计 2026-12-17 §4.3）──
	// ResolveHost 返回本机当前应连接的服务器地址（server.json → LUMEN_UI_DEFAULT_HOST → defaults.json）。
	ResolveHost func() string
	// LoadDeviceAuth 读取指定 host 的持久设备 ID 与设备令牌；未注册返回 ErrNoToken。
	LoadDeviceAuth func(host string) (deviceID, deviceToken string, err error)
	// EnsureEnrolled 确保本机在该 host 完成免登录设备注册并返回 (deviceID, deviceToken)。
	EnsureEnrolled func(ctx context.Context, host string) (deviceID, deviceToken string, err error)
	// BindDevice 用 userToken + deviceToken 将本机设备绑定到登录用户并返回认领的历史会话数。
	BindDevice func(ctx context.Context, host, userToken, deviceToken string) (claimed int, err error)
	// UnbindDevice 将本机设备解绑回未绑定设备态。
	UnbindDevice func(ctx context.Context, host, authToken, deviceToken string) error
	// ClearUserToken 仅清除本机用户登录 token，保留 server.json 中的 host 与设备凭据。
	ClearUserToken func(host string) error
	// SaveServerHost 仅持久化 server.json 中的 host（未登录时修改服务器地址用）。
	SaveServerHost func(host string) error

	// ── 会话同步到本地（与 `lumen pull` 同一条实现链）──
	// PullPreview 给目录建议与同步状态，PullCodex 执行同步；nil 时端点答
	// 500 not_configured（cmd 层接 internal/pull，测试注入假件）。
	PullPreview func(ctx context.Context, host, token, transcriptID string) (*pull.Preview, error)
	PullCodex   func(ctx context.Context, host, token, transcriptID, cwd string) (*pull.Result, error)

	// OnReady 在监听就绪后被调一次，参数是带一次性令牌的入口 URL。cmd 层在此打印
	// URL、拉起浏览器，或让桌面窗口导航过去；nil 表示什么都不做（测试）。
	OnReady func(url string)

	// ── 客户端自更新（桌面壳后台状态机与 /api/update* 端点）──
	Version        string
	Commit         string
	DisableAutoBg  bool
	UpdateLatest   func(context.Context) (*update.Release, error)
	UpdateStage    func(context.Context, *update.Release) (string, error)
	UpdateInstall  func(staged, exe string) (string, error)
	UpdateRelaunch func(exe, old string) error
	QuitForUpdate  func()
	OnUpdateReady  func(version string)

	// Now 当前时间；nil 用 time.Now（预留：结果展示的时间戳经 Result.At 落盘，
	// 这里留给将来页面要的服务端时间）。
	Now func() time.Time
}

// Console 是本机界面服务的实例。Start 一次；syncMu 串行化对账类动作（双击防抖，
// 也让「立即对账」与「关闭并卸载」互斥）。
type Console struct {
	opts     Opts
	token    string
	hostPort string // lumen-<hex>.localhost:<port>：请求的 Host 必须与它相等
	local    map[string]localEndpoint
	proxy    http.Handler
	static   staticAssets
	syncMu   sync.Mutex
	pullMu   sync.Mutex // 串行化同步请求（账本整读整写）
	updater  *shellUpdater
	bgCtx    context.Context
	bgCancel context.CancelFunc
	stopOnce sync.Once

	srv  *http.Server
	done chan error
}

// New 建实例并补默认值（不绑定端口；绑定在 Start）。
func New(opts Opts) *Console {
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Version == "" {
		opts.Version = version.Version
	}
	if opts.Commit == "" {
		opts.Commit = version.Commit
	}
	if opts.UpdateLatest == nil {
		opts.UpdateLatest = update.Latest
	}
	if opts.UpdateStage == nil {
		opts.UpdateStage = update.StageBinary
	}
	if opts.UpdateInstall == nil {
		opts.UpdateInstall = update.InstallBinaryAside
	}
	if opts.UpdateRelaunch == nil {
		opts.UpdateRelaunch = func(exe, old string) error {
			return update.RelaunchBinary(exe, old, []string{"ui", "--detach-child"})
		}
	}
	c := &Console{opts: opts, done: make(chan error, 1)}
	c.updater = newShellUpdater(c)
	c.local = map[string]localEndpoint{
		"/api/status":        {http.MethodGet, c.handleStatus},
		"/api/hooks":         {http.MethodGet, c.handleHooks},
		"/api/hooks/install": {http.MethodPost, c.handleHookInstall},
		"/api/hooks/remove":  {http.MethodPost, c.handleHookRemove},
		"/api/sync":          {http.MethodGet, c.handleSyncInfo},
		"/api/sync/run":      {http.MethodPost, c.handleSyncRun},
		"/api/sync/config":   {http.MethodPost, c.handleSyncConfig},
		"/api/sync/off":      {http.MethodPost, c.handleSyncOff},
		"/api/open-team-web": {http.MethodGet, c.handleOpenTeamWeb},
		// 界面主题：GET 读，POST 写（同一端点按方法分流，见 handleUITheme）。
		"/api/ui-theme": {"", c.handleUITheme},
		// 会话同步到本地：预览（目录建议 / 同步状态）与执行（设计
		// 2026-12-10-session-pull-design.md §6）。
		"/api/pull/preview": {http.MethodGet, c.handlePullPreview},
		"/api/pull":         {http.MethodPost, c.handlePull},
		// 本机隔离专家库（专家与专属技能均安装在 <StateDir>/experts/<slug>/，不混入全局 skills）
		"/api/local/experts":           {http.MethodGet, c.handleLocalExpertsList},
		"/api/local/experts/import":    {http.MethodPost, c.handleLocalExpertImport},
		"/api/local/experts/install":   {http.MethodPost, c.handleLocalExpertInstall},
		"/api/local/experts/uninstall": {http.MethodPost, c.handleLocalExpertUninstall},
		// 客户端自更新（未登录也可访问，见 2026-12-17-lumen-self-update-design.md §5.2）
		"/api/update":          {http.MethodGet, c.handleUpdateStatus},
		"/api/update/check":    {http.MethodPost, c.handleUpdateCheck},
		"/api/update/restart":  {http.MethodPost, c.handleUpdateRestart},
		"/api/update/dismiss":  {http.MethodPost, c.handleUpdateDismiss},
		"/api/update/settings": {http.MethodPost, c.handleUpdateSettings},
	}
	c.proxy = newServerProxy()
	c.static = staticAssets{fsys: webdist.FS(), built: webdist.Built()}
	return c
}

// 壳的端点分三类，/api/ 下的分流顺序（设计 §2）：
//
//  1. local：本机端点表（精确路径，与 CLI 同链）；
//  2. shell：壳自己的登录 / 注销 / 信息，外加两个别名（界面在非壳形态下发的那
//     两条路径）——它们是服务端路由的**有意遮盖**，不进路由守护测试；
//  3. 其余全部代理到服务器。
type localEndpoint struct {
	method string
	h      func(http.ResponseWriter, *http.Request)
}

const (
	shellInfoPath   = "/api/shell"
	shellServerPath = "/api/shell/server"
	shellLoginPath  = "/api/shell/login"
	shellLogoutPath = "/api/shell/logout"
	authLoginPath   = "/api/auth/password/login"
	authLogoutPath  = "/api/auth/logout"
)

// LocalAPIPaths 是壳在本机处理、不代理的全部路径（含有意遮盖的两个别名）。internal/api
// 有一条守护测试拿它对照服务端路由表：除别名外撞名意味着壳里那个服务端功能被本机
// 端点遮住了。
func LocalAPIPaths() []string {
	return append([]string{
		"/api/status", "/api/hooks", "/api/hooks/install", "/api/hooks/remove",
		"/api/sync", "/api/sync/run", "/api/sync/config", "/api/sync/off",
		"/api/open-team-web", shellInfoPath, shellServerPath, shellLoginPath, shellLogoutPath,
		"/api/ui-theme",
		"/api/pull/preview", "/api/pull",
		"/api/local/experts", "/api/local/experts/import",
		"/api/local/experts/install", "/api/local/experts/uninstall",
		"/api/update", "/api/update/check", "/api/update/restart",
		"/api/update/dismiss", "/api/update/settings",
	}, ShadowedServerPaths()...)
}

// ShadowedServerPaths 是壳**有意**遮盖的服务端路由：界面在非壳形态下发的那两条
// 路径（登录 / 注销），在壳里由本机的同名端点接住。守护测试只对它们放行——除此之外
// 的撞名都是事故；反过来，别名必须是真实存在的服务端路由，否则这张表就该删行。
func ShadowedServerPaths() []string {
	return []string{authLoginPath, authLogoutPath}
}

// Start 绑定回环端口、生成令牌与主机名并开始服务（不阻塞），返回入口 URL。
// ctx 取消或进程退出前调用 Stop 之后服务关停；关停结果经 Done 送出。
func (c *Console) Start(ctx context.Context) (string, error) {
	if c.srv != nil {
		return "", errors.New("uiconsole: 已经启动过")
	}
	ln, err := c.listen()
	if err != nil {
		return "", err
	}
	var secret [24]byte // 前 16 字节是令牌，后 8 字节是主机名里的随机段
	if _, err := rand.Read(secret[:]); err != nil {
		_ = ln.Close()
		return "", fmt.Errorf("生成本机界面令牌失败：%w", err)
	}
	c.token = hex.EncodeToString(secret[:16])
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		return "", err
	}
	c.hostPort = net.JoinHostPort("lumen-"+hex.EncodeToString(secret[16:])+".localhost", port)
	bgCtx, bgCancel := context.WithCancel(ctx)
	c.bgCtx = bgCtx
	c.bgCancel = bgCancel

	c.srv = &http.Server{Handler: c.mux(), BaseContext: func(net.Listener) context.Context { return bgCtx }}
	c.updater.start(bgCtx)
	go func() { <-bgCtx.Done(); c.Stop() }()
	go func() {
		err := c.srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		c.done <- err
	}()
	url := "http://" + c.hostPort + "/?token=" + c.token
	if c.opts.OnReady != nil {
		c.opts.OnReady(url)
	}
	return url, nil
}

// Stop 优雅关停（2 秒上限）；之后 Done 送出结果。
func (c *Console) Stop() {
	c.stopOnce.Do(func() {
		if c.bgCancel != nil {
			c.bgCancel()
		}
		if c.srv == nil {
			return
		}
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.srv.Shutdown(shCtx)
	})
}

// Done 在服务关停后送出错误（nil = 正常关停），只送一次。
func (c *Console) Done() <-chan error { return c.done }

// InstallUpdateOnQuit 在托盘退出或关闭壳时静默顺手替换已下载就绪的新版本（幂等，失败仅记日志不阻塞退出）。
func (c *Console) InstallUpdateOnQuit() {
	if c == nil || c.updater == nil {
		return
	}
	c.updater.installOnQuit()
}

// Run 是 Start + 阻塞到 ctx 取消（Ctrl+C），优雅关停后返回入口 URL。
func (c *Console) Run(ctx context.Context) (string, error) {
	url, err := c.Start(ctx)
	if err != nil {
		return url, err
	}
	return url, <-c.done
}

// mux 注册路由表：/api/ 要凭据，页面与静态资源不要（入口换 Cookie 在页面路径上）。
func (c *Console) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", c.guard(true, c.handleAPI))
	mux.HandleFunc("/", c.guard(false, c.handleStatic))
	return mux
}

// listen 解析并绑定监听地址：空按 127.0.0.1:0；localhost 归一成 127.0.0.1；
// 非回环地址直接拒绝（安全模型：界面服务永远不出本机）。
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

// ─── 门卫：Host、凭据、来源 ──────────────────────────────────────────────────

// pageCSP 是壳自己出的页面与静态资源的内容安全策略。壳的 origin 比服务器网页「权限
// 更大」——本机端点能写用户的 agent 配置（hook 条目、团队仓库对账）——所以页面侧多
// 一道防线：没有内联脚本、没有事件属性，将来即便哪处渲染被注入，脚本也执行不了。
// 构建产物只有一个外链模块脚本；图片放行外部地址是与服务端网页保持同一口径
// （Referer 已被 guard 的 no-referrer 挡掉）。只加在壳出的响应上，代理来的原样。
const pageCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https: http:; font-src 'self' data:; connect-src 'self'; " +
	"manifest-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; " +
	"form-action 'self'; frame-ancestors 'none'"

// guard 是每个请求的第一道：安全头、Host 校验；api=true 时再要凭据，写操作再看
// Origin。任何一项不过都是同一个 404——不给探测留 oracle。
func (c *Console) guard(api bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !api {
			w.Header().Set("Content-Security-Policy", pageCSP)
		}
		if !c.hostOK(r) || (api && !c.authorized(r)) || (api && !c.originOK(r)) {
			if api {
				w.Header().Set(shellSessionHeader, "expired")
			}
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

// hostOK：Host 必须恰好是本次启动的主机名。挡 DNS 重绑定，也挡「扫 127.0.0.1
// 端口」——两者发的 Host 都不是那串随机名字。Start 之前 hostPort 为空，一律不通过。
func (c *Console) hostOK(r *http.Request) bool {
	return c.hostPort != "" && strings.EqualFold(r.Host, c.hostPort)
}

// authorized 认凭据：入口换来的 Cookie，或 X-Lumen-Token 头（脚本与测试用）。
// 查询参数里的 ?token= 只在入口那一次有效（见 exchangeToken）——令牌不该在接口
// 地址里到处流。令牌为空（没走 Start）时永远不通过：空串对空串的常数时间比较会
// 相等，那等于对全网无令牌放行。
func (c *Console) authorized(r *http.Request) bool {
	if c.token == "" {
		return false
	}
	if ck, err := r.Cookie(cookieName); err == nil && subtle.ConstantTimeCompare([]byte(ck.Value), []byte(c.token)) == 1 {
		return true
	}
	t := r.Header.Get("X-Lumen-Token")
	return t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(c.token)) == 1
}

// originOK：写操作若带了 Origin，必须是本机界面自己的来源。Cookie 已是
// SameSite=Strict，这是第二道——跨站的页面带着（偷不走的）Cookie 也发不出写请求。
func (c *Console) originOK(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	o := r.Header.Get("Origin")
	return o == "" || o == "http://"+c.hostPort
}

// exchangeToken 是入口：GET /?token=<令牌> 校验通过后种 Cookie，302 到不带查询串
// 的 /。令牌从此只活在 HttpOnly Cookie 里。
func (c *Console) exchangeToken(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("token")
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		subtle.ConstantTimeCompare([]byte(t), []byte(c.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    c.token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusFound)
}

// ─── /api 分流 ──────────────────────────────────────────────────────────────

// deviceModeEnabled 判断是否启用了设备优先采集模式；未注入设备相关钩子（如既有单测）时
// 保持老口径：未登录直接返回 401 not_logged_in。
func (c *Console) deviceModeEnabled() bool {
	return c.opts.LoadDeviceAuth != nil || c.opts.EnsureEnrolled != nil || c.opts.ResolveHost != nil
}

// configuredHost 返回配置层解析出的目标服务器地址（ResolveHost → DefaultHost），不读取 LoadAuth。
func (c *Console) configuredHost() string {
	if c.opts.ResolveHost != nil {
		if h := strings.TrimSpace(c.opts.ResolveHost()); h != "" {
			return h
		}
	}
	return c.defaultHost()
}

// currentTargetHost 返回本机当前应连接的服务器地址：优先已登录 LoadAuth 的 host，
// 其次 configuredHost（server.json → LUMEN_UI_DEFAULT_HOST → defaults.json）。
func (c *Console) currentTargetHost() string {
	if c.opts.LoadAuth != nil {
		if h, _, err := c.opts.LoadAuth(); err == nil {
			if h = strings.TrimSpace(h); h != "" {
				return h
			}
		}
	}
	return c.configuredHost()
}

// resolveProxyTarget 解析透传到服务端的目标地址与认证令牌：
//  1. 优先使用用户登录态 (LoadAuth)；
//  2. 未启用设备优先模式时回退 401 not_logged_in（兼容既有测试）；
//  3. 否则解析目标 host（configuredHost，不重复调 LoadAuth）并读取/注册本机持久 deviceToken。
func (c *Console) resolveProxyTarget(ctx context.Context) (host, token string, statusCode int, errCode, errMsg string) {
	if c.opts.LoadAuth != nil {
		if h, tok, err := c.opts.LoadAuth(); err == nil && h != "" && tok != "" {
			return h, tok, 0, "", ""
		}
	}
	if !c.deviceModeEnabled() {
		return "", "", http.StatusUnauthorized, "not_logged_in", ""
	}
	host = c.configuredHost()
	if host == "" {
		return "", "", http.StatusBadRequest, "server_not_configured", "尚未配置服务器地址"
	}
	if c.opts.LoadDeviceAuth != nil {
		if _, devTok, err := c.opts.LoadDeviceAuth(host); err == nil && devTok != "" {
			return host, devTok, 0, "", ""
		}
	}
	if c.opts.EnsureEnrolled != nil {
		eCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, devTok, err := c.opts.EnsureEnrolled(eCtx, host)
		cancel()
		if err == nil && devTok != "" {
			return host, devTok, 0, "", ""
		}
		if err != nil {
			if status, _, ok := client.APIErrorStatus(err); ok && status == http.StatusNotFound {
				return "", "", http.StatusUnauthorized, "user_login_required", "服务端暂不支持免登录设备采集，请先登录"
			}
		}
		return "", "", http.StatusBadGateway, "server_unreachable", "无法连接到服务器 " + host
	}
	return "", "", http.StatusBadGateway, "server_unreachable", "设备尚未就绪"
}

func (c *Console) handleAPI(w http.ResponseWriter, r *http.Request) {
	if e, ok := c.local[r.URL.Path]; ok {
		// method 为空 = GET / POST 都交给 handler 自己分流（目前只有 /api/ui-theme）。
		if e.method != "" && r.Method != e.method {
			http.NotFound(w, r)
			return
		}
		e.h(w, r)
		return
	}
	switch r.URL.Path {
	case shellInfoPath:
		if r.Method == http.MethodGet {
			c.handleShellInfo(w, r)
			return
		}
	case shellServerPath:
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		c.handleShellServer(w, r)
		return
	case shellLoginPath, authLoginPath:
		if r.Method == http.MethodPost {
			c.handleShellLogin(w, r)
			return
		}
	case shellLogoutPath, authLogoutPath:
		if r.Method == http.MethodPost {
			c.handleShellLogout(w, r)
			return
		}
	}
	host, token, statusCode, errCode, errMsg := c.resolveProxyTarget(r.Context())
	if statusCode != 0 {
		writeErrDetail(w, statusCode, errCode, errMsg)
		return
	}
	c.proxy.ServeHTTP(w, r.WithContext(withProxyTarget(r.Context(), host, token)))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeErrDetail(w, code, msg, "")
}

// writeErrDetail 是 writeErr 的带话版：{"error":码,"message":人话}。
func writeErrDetail(w http.ResponseWriter, code int, msg, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	m := map[string]string{"error": msg}
	if message != "" {
		m["message"] = message
	}
	_ = json.NewEncoder(w).Encode(m)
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

type deviceStatusInfo struct {
	Ready bool   `json:"ready"`
	ID    string `json:"id,omitempty"`
	Bound bool   `json:"bound"`
	Host  string `json:"host,omitempty"`
}

type statusResponse struct {
	Login      loginInfo         `json:"login"`
	Watch      watchInfo         `json:"watch"`
	Sync       syncBrief         `json:"sync"`
	Hooks      hooksBrief        `json:"hooks"`
	TeamWebURL string            `json:"teamWebURL"`
	Device     *deviceStatusInfo `json:"device,omitempty"`
}

func (c *Console) handleStatus(w http.ResponseWriter, r *http.Request) {
	res := statusResponse{Sync: syncBrief{LastResult: nil}, Hooks: hooksBrief{}}

	// 登录态：LoadAuth 取 host/token，Me 验活并取用户名——任一步失败按未登录
	// 显示（与 `lumen status` 的 guidedSetup 同一口径）。host 仍进 teamWebURL。
	var targetHost string
	if c.opts.LoadAuth != nil {
		host, token, authErr := c.opts.LoadAuth()
		if authErr == nil && host != "" {
			targetHost = host
			res.TeamWebURL = host
			if c.opts.Me != nil {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				u, meErr := c.opts.Me(ctx, host, token)
				cancel()
				if meErr == nil && u != nil {
					res.Login = loginInfo{LoggedIn: true, Username: u.Username, Host: host}
				}
			}
		}
	}
	if targetHost == "" {
		targetHost = c.configuredHost()
	}
	if res.TeamWebURL == "" && targetHost != "" {
		res.TeamWebURL = targetHost
	}
	if c.deviceModeEnabled() {
		dev := &deviceStatusInfo{
			Host:  targetHost,
			Bound: res.Login.LoggedIn,
		}
		if targetHost != "" && c.opts.LoadDeviceAuth != nil {
			if devID, devTok, err := c.opts.LoadDeviceAuth(targetHost); err == nil && devTok != "" {
				dev.Ready = true
				dev.ID = devID
			}
		}
		res.Device = dev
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

// watcherRunning 报告后台 watcher 是否在运行：Opts.WatcherRunning 优先（测试注入），
// 否则用单例锁端口探测（与 cmd 层同款：watcher.SingletonProbeAddr，认
// LUMEN_SINGLETON_PORT 覆盖；LookupEnv 注入是给测试换端口的）。
func (c *Console) watcherRunning() bool {
	if c.opts.WatcherRunning != nil {
		return c.opts.WatcherRunning()
	}
	addr := watcher.SingletonProbeAddr()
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
