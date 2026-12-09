package watcher

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/transcript"
	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
	"lumen/internal/transcript/zcode"
)

// 单例锁端口（status 命令也用它探测 watcher 是否在跑）。
const SingletonAddr = "127.0.0.1:49731"

// SingletonProbeAddr 返回单例锁的地址：LUMEN_SINGLETON_PORT 覆盖（127.0.0.1:<端口>），
// 未设时是默认地址。锁的监听与「watcher 是否在跑」的探测必须用同一个函数——两侧
// 各写一遍就会出现「锁换了端口、探测还在拨默认端口」的错位（2026-12-05 全链路
// 冒烟抓到过：status 探测到了机器上真实 watcher 的 49731）。
func SingletonProbeAddr() string {
	if p := strings.TrimSpace(os.Getenv("LUMEN_SINGLETON_PORT")); p != "" {
		return "127.0.0.1:" + p
	}
	return SingletonAddr
}

const (
	defaultInterval = 10 * time.Second // 主循环轮询间隔（spec §5.1）
	discoverLimit   = 200              // 每来源 mtime 倒序截断；--backfill 时不限
	oncePasses      = 3                // --once：3 轮快速扫描（record→wait→ready 需 3 轮才能出手）
	onceGap         = 1500 * time.Millisecond
	backoffBase     = 10 * time.Second // 连续失败退避起点
	backoffCap      = 60 * time.Second
	stateDBName     = "state.db" // 指纹 + commit sha 本地状态库
	// stopFileName 是「停止采集」的请求文件（放在状态目录）：注销登录前写入，
	// watcher 的看门狗每 200ms 检查一次。用文件而不是信号 / 进程名：watcher 与
	// 界面进程同名（都是 lumen.exe），Windows 上没法只杀它。
	stopFileName = "watch.stop"
)

// Config 是 watcher 主循环的运行配置。Token 为空时拒绝启动（登录由 CLI 层保证）。
type Config struct {
	ServerURL string
	Token     string
	CodexDir  string // ~/.codex；空则按家目录推导
	ClaudeDir string // ~/.claude；空则按家目录推导
	ZcodeDir  string // ~/.zcode；空则按家目录推导
	Interval  time.Duration
	Once      bool // 三轮快速扫描后退出
	Backfill  bool // 全量发现（忽略每来源 limit）
	Quiet     bool // 静默进度输出（后台自启模式；错误仍输出到 stderr）

	// ShareLoop 是 skill / MCP 的分享循环，由 CLI 层注入（library.Run）。nil 表示
	// 不跑。watcher 不认识 library 包，两个包互不依赖。
	ShareLoop func(ctx context.Context)

	// DrainLoop 是 hook 事件的 drain 循环（hook-capture 设计 §9，hookcap.DrainLoop），
	// 由 CLI 层注入。nil 表示不跑。与 ShareLoop 同款纪律：独立 goroutine、失败只写
	// 日志、不碰采集的进程内状态（hookcap 不认识 watcher 的采集状态，watcher 也
	// 不认识 hookcap——依赖方向经这个函数字段在编译期钉死）。与 ShareLoop 不同，
	// --once 也启动：冒烟（设计 §12）靠 watch --once 驱动 drain 完成合成上传，
	// 且 drain 的事件消费只在上传成功后发生，进程中途退出不会丢事件。
	DrainLoop func(ctx context.Context)

	// ReconcileLoop 是团队仓库对账循环（stage-2 设计 §4，reconcile.Run），由 CLI
	// 层注入。nil 表示不跑（settings 里没配 sync 仓库）。纪律与 ShareLoop 完全
	// 一致：独立 goroutine、panic recover、失败只写日志、不碰采集的进程内状态；
	// --once 不启动（对账是常驻功能，单轮走 `lumen sync <url>`）。
	ReconcileLoop func(ctx context.Context)
}

// Run 是 watcher 主循环：单例锁 → 反复「发现 → 去抖决策 → 转换/脱敏/上传 →
// commit 回读」。连续失败整轮指数退避 10s→2^n→60s 封顶；ctx 取消即干净退出。
// 端口被占（已有实例）时打印提示并返回 nil。
func Run(ctx context.Context, cfg Config) error {
	if cfg.Token == "" {
		return errors.New("watcher: not logged in (token required)")
	}
	if cfg.ServerURL == "" {
		return errors.New("watcher: server URL required")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if err := fillHomeDirs(&cfg); err != nil {
		return err
	}

	// 停止请求：状态目录里的一个小文件（见 stopFileName）。先清掉上一轮可能留下的
	// 陈旧请求；拿到单例锁之后再启动看门狗——「探测到 watcher 在跑」与「能写停止
	// 请求」于是处在同一个时刻之后，不会互相错过。
	dir, err := stateDir()
	if err != nil {
		return err
	}
	stopPath := filepath.Join(dir, stopFileName)
	_ = os.Remove(stopPath)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 单例锁：同一台机器只允许一个 watcher。LUMEN_SINGLETON_PORT 可换端口——
	// 冒烟与多实例测试的隔离手段（与 LUMEN_CONFIG_DIR 同一风格），生产不该设。
	singletonAddr := SingletonProbeAddr()
	listener, err := net.Listen("tcp", singletonAddr)
	if err != nil {
		cfg.logf("lumen watcher already running (port %s busy), exiting", singletonAddr)
		return nil
	}
	defer func() {
		_ = os.Remove(stopPath)
		_ = listener.Close()
	}()
	go watchStopRequest(ctx, cancel, stopPath)

	store, err := openStateStore()
	if err != nil {
		return fmt.Errorf("open local state store: %w", err)
	}
	defer store.Close()

	cfg.logf("watching codex=%s claude=%s zcode=%s server=%s interval=%s (once=%v backfill=%v)",
		cfg.CodexDir, cfg.ClaudeDir, cfg.ZcodeDir, cfg.ServerURL, cfg.Interval, cfg.Once, cfg.Backfill)
	startShareLoop(ctx, cfg)
	startDrainLoop(ctx, cfg)
	startReconcileLoop(ctx, cfg)

	states := make(map[string]FileState)
	deniedSeen := make(map[string]bool) // deny 跳过只记一次日志
	failStreak := 0                     // 连续含失败轮数 → 退避指数
	srcErrSeen := ""                    // 来源级错误按消息去重，只告警一次

	for pass := 0; ; pass++ {
		if ctx.Err() != nil {
			return nil
		}
		errCount := runPass(ctx, cfg, store, states, deniedSeen, &srcErrSeen)
		if errCount > 0 {
			failStreak++
			cfg.logErrf("round %d finished with %d failure(s) (streak %d)", pass+1, errCount, failStreak)
		} else {
			failStreak = 0
		}

		if cfg.Once && pass+1 >= oncePasses {
			cfg.logf("--once: %d passes done, exiting", oncePasses)
			return nil
		}

		sleep := cfg.Interval
		if cfg.Once {
			sleep = onceGap
		} else if failStreak > 0 {
			sleep = backoffBase << (failStreak - 1) // 10s, 20s, 40s, ... 封顶 60s
			if sleep <= 0 || sleep > backoffCap {
				sleep = backoffCap
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(sleep):
		}
	}
}

// watchStopRequest 是停止请求的看门狗：文件出现即取消 watcher 的上下文。
// 200ms 一次——注销登录最多等这么久，比主循环 10s 的轮询间隔快得多；代价只是
// 一个很小的 stat。文件由 watcher 自己删（退出时 defer 再删一次，覆盖普通退出）。
func watchStopRequest(ctx context.Context, cancel context.CancelFunc, path string) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := os.Stat(path); err == nil {
				_ = os.Remove(path)
				cancel()
				return
			}
		}
	}
}

// Running 报告是否有 watcher 在跑：单例锁端口能连上即是。与 probe 用同一个
// SingletonProbeAddr（LUMEN_SINGLETON_PORT 可换，测试 / 多实例隔离）。
func Running() bool {
	conn, err := net.DialTimeout("tcp", SingletonProbeAddr(), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// RequestStop 请正在运行的 watcher 尽快退出：在状态目录写停止请求文件。
// 不在运行时调用会留下一个文件，watcher 下次启动时在拿单例锁之前清掉，不会
// 误停新进程；因此调用方应先确认 Running()（Stop 已做这个检查）。
func RequestStop() error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, stopFileName), []byte("stop\n"), 0o644)
}

// Stop 在 timeout 内停止正在运行的 watcher（先写请求文件，再轮询单例锁端口）。
// 没有 watcher 在跑时立即返回 nil。超时说明对面是不认停止文件的旧版本——
// 这种情况只能重装 / 重启客户端进程后重试。
func Stop(timeout time.Duration) error {
	if !Running() {
		return nil
	}
	if err := RequestStop(); err != nil {
		return fmt.Errorf("请求停止后台采集失败：%w", err)
	}
	deadline := time.Now().Add(timeout)
	for Running() {
		if time.Now().After(deadline) {
			return errors.New("后台采集未在限定时间内停止（可能是旧版 watcher；重启客户端后再试）")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

// startShareLoop 在需要时启动分享循环。它跑在独立的 goroutine 里，只走 SQL 与
// 网络，不碰采集的进程内状态；失败只写日志，采集不受它影响（设计文档
// 2026-11-27-lumen-share-design.md §7.1）。--once 是调试用的一次性采集，不启动。
//
// goroutine 外面再包一层 recover（设计文档 §15.1 F8）：分享循环若 panic 会带走
// 整个 watcher 进程——包括会话采集这个主功能——而 library「任何失败只写日志不
// 冒泡」的承诺对 panic 不成立。这不是吞错误：panic 连同堆栈打日志、goroutine
// 结束、采集主循环照常继续。
//
// 日志写明后果：分享功能就此静默停摆，直到 watcher 进程重启（无人值守 + quiet
// 模式下日志是唯一线索）。没有带退避的自动重启——那会把 library 的真 bug 掩盖
// 成偶发噪音，停摆到重启是核准偏离下的合理取舍；诊断靠堆栈定位根因。
func startShareLoop(ctx context.Context, cfg Config) {
	if cfg.ShareLoop != nil && !cfg.Once {
		go func(ctx context.Context) {
			defer func() {
				if r := recover(); r != nil {
					cfg.logErrf("share loop panicked, it stays down until the watcher restarts: %v\n%s",
						r, debug.Stack())
				}
			}()
			cfg.ShareLoop(ctx)
		}(ctx)
	}
}

// startDrainLoop 在注入了 DrainLoop 时启动 hook 采集的 drain 循环（hook-capture
// 设计 §9）。纪律与 startShareLoop 完全一致（含 panic recover 与「停摆到重启」
// 的取舍，理由见 startShareLoop 注释），唯一差别是 --once 也启动：drain 的首轮
// 是立即执行的，--once 的几秒窗口足够把已在 spool 里的事件合成上传，这正是
// 冒烟脚本（设计 §12）驱动全流程的方式。
func startDrainLoop(ctx context.Context, cfg Config) {
	if cfg.DrainLoop != nil {
		go func(ctx context.Context) {
			defer func() {
				if r := recover(); r != nil {
					cfg.logErrf("hook drain loop panicked, it stays down until the watcher restarts: %v\n%s",
						r, debug.Stack())
				}
			}()
			cfg.DrainLoop(ctx)
		}(ctx)
	}
}

// startReconcileLoop 在注入了 ReconcileLoop 时启动团队仓库对账循环（stage-2
// 设计 §4）。纪律与 startShareLoop 完全一致（panic recover、「停摆到重启」、
// --once 不启动）：对账的失败语义（拉取失败整轮跳过、条目失败保留旧版）全部
// 收在 reconcile 包内，这里只管 goroutine 生命周期。
func startReconcileLoop(ctx context.Context, cfg Config) {
	if cfg.ReconcileLoop != nil && !cfg.Once {
		go func(ctx context.Context) {
			defer func() {
				if r := recover(); r != nil {
					cfg.logErrf("reconcile loop panicked, it stays down until the watcher restarts: %v\n%s",
						r, debug.Stack())
				}
			}()
			cfg.ReconcileLoop(ctx)
		}(ctx)
	}
}

// runPass 跑一轮：发现 → 逐文件 processFile，返回本轮失败数。
// 来源级错误（目前只有 zcode：库打不开、结构不符）不计入失败——否则 ZCode 库
// 一旦长期不可用，整个 watcher 会被拖进退避，codex/claude 跟着变慢。
func runPass(ctx context.Context, cfg Config, store *LocalStore, states map[string]FileState, deniedSeen map[string]bool, srcErrSeen *string) int {
	files, srcErr := Discover(DiscoverConfig{
		CodexDir:  cfg.CodexDir,
		ClaudeDir: cfg.ClaudeDir,
		ZcodeDir:  cfg.ZcodeDir,
		Limit:     discoverLimit,
		All:       cfg.Backfill,
	})
	if srcErr != nil {
		if msg := srcErr.Error(); msg != *srcErrSeen {
			*srcErrSeen = msg
			cfg.logErrf("zcode source unavailable, will keep retrying (codex/claude unaffected): %v", srcErr)
		}
	} else {
		*srcErrSeen = "" // 恢复后清零，复发重新告警
	}
	failures := 0
	for _, f := range files {
		if ctx.Err() != nil {
			return failures
		}
		if err := processFile(ctx, cfg, store, states, f, deniedSeen); err != nil {
			failures++
			cfg.logErrf("%v", err)
		}
	}
	return failures
}

// processFile 对单个来源条目执行去抖决策与（就绪时的）上传管线。
// 指纹只在成功上传后记录；失败时保持未标记，下一轮重试（退避保护）。
// 状态键按来源区分：文件用路径，zcode 用会话 id（见 DiscoveredFile.Key）。
func processFile(ctx context.Context, cfg Config, store *LocalStore, states map[string]FileState, f DiscoveredFile, deniedSeen map[string]bool) error {
	cur, err := f.currentState()
	if err != nil {
		return fmt.Errorf("stat %s: %w", f.Key(), err)
	}
	key := f.Key()

	var prev *FileState
	if st, ok := states[key]; ok {
		prev = &st
	}
	persistedFp, err := store.GetFingerprint(key)
	if err != nil {
		return fmt.Errorf("read fingerprint %s: %w", key, err)
	}
	d := DecideFileAction(prev, cur, persistedFp)
	states[key] = d.State

	switch d.Action {
	case Record, Wait, Reset, SkipUploaded:
		return nil
	case Ready:
		// deny 跳过不记指纹：之后 lumen allow 无需等文件变动即可恢复上传。
		if skippedBySettings(cfg, f, deniedSeen) {
			return nil
		}
		if err := processReady(ctx, cfg, store, f); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return store.SetFingerprint(key, Fingerprint(d.State))
	default:
		return nil
	}
}

// processReady 是 Ready 文件的完整管线：按来源转换 → 脱敏 → 上传 →
// commit 回读。返回错误时调用方不记录指纹（下轮重试）。
func processReady(ctx context.Context, cfg Config, store *LocalStore, f DiscoveredFile) error {
	converted, err := convert(cfg, f)
	if err != nil {
		// 尚无可转换内容（新会话文件只有 meta 等）不算失败：下轮内容增长后自然重评。
		if errors.Is(err, claudecode.ErrNoRecords) || errors.Is(err, codex.ErrNoRecords) || errors.Is(err, zcode.ErrNoRecords) {
			cfg.logf("no records yet in %s, skipping", f.Label())
			return nil
		}
		// 发现之后会话在 ZCode 里被删了：它不会再出现，无需重试。
		if errors.Is(err, zcode.ErrNotFound) {
			cfg.logf("session %s no longer exists, skipping", f.Label())
			return nil
		}
		return fmt.Errorf("convert: %w", err)
	}
	tr := converted.Transcript
	if tr.ID == "" {
		tr.ID = f.SessionID // 解析器缺 id 时兜底用 discovery 提取的会话 id
	}
	redact.Redact(tr)

	// repo 归属：用 discovery 的原始 cwd（transcript 内是 ~ 折叠展示格式）。
	if repo := ResolveRepoID(f.Cwd); repo != nil {
		if tr.Git == nil {
			tr.Git = &transcript.GitContext{}
		}
		if tr.Git.Repo == nil || *tr.Git.Repo == "" {
			tr.Git.Repo = repo
		}
	}

	res, err := Upload(ctx, cfg.ServerURL, cfg.Token, tr, converted.Blobs) // 图片 blob 随传，HEAD 去重见 upload.go
	if err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	cfg.logf("uploaded %s [%s] id=%s status=%s (%d messages)",
		f.Label(), f.Source, res.ID, res.Status, tr.MessageCount)

	// commit 回读与上报（sha 去重幂等；失败则返回错误 → 本轮不记指纹，下轮连同重传一起重试）。
	// transcript_id 用 tr.ID（上传体里的会话 id，前面已兜底为 f.SessionID），
	// 服务端按它回链 ingest 行——文件名推断 id 与 converter 兜底 id（codex 无
	// session_meta 时 codex-<ts>）可能不同，用错会永久 404 重试。
	if err := scanAndReportCommits(ctx, cfg, store, f, tr.ID); err != nil {
		return fmt.Errorf("commit-track: %w", err)
	}
	return nil
}

// skippedBySettings 按 allow/deny 设置过滤：能从 cwd 解析出 repo id 且被设置
// 拒绝时跳过（不记指纹，允许后无需等文件变动即可恢复上传）。
func skippedBySettings(cfg Config, f DiscoveredFile, deniedSeen map[string]bool) bool {
	if f.Cwd == "" {
		return false
	}
	repo := ResolveRepoID(f.Cwd)
	if repo == nil {
		return false // 非 git / 无 origin → 私有会话，不受 repo 设置影响
	}
	settings, err := client.LoadSettings()
	if err != nil {
		cfg.logErrf("load settings: %v (allow/deny filter skipped)", err)
		return false
	}
	if settings.IsAllowed(*repo) {
		return false
	}
	if !deniedSeen[f.Key()] {
		deniedSeen[f.Key()] = true
		cfg.logf("skipping %s (repo %s denied by settings)", f.Label(), *repo)
	}
	return true
}

// convert 按来源加载并转换（含图片 blob 提取）。文件来源读文件；zcode 查库。
// Codex 读线程的全部 rollout 段（.zst 归档流式解压），按时间拼成一份再转换。
func convert(cfg Config, f DiscoveredFile) (*transcript.ConversionResult, error) {
	switch f.Source {
	case transcript.SourceClaudeCode:
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("read: %w", err)
		}
		return claudecode.Convert(data, claudecode.Options{})
	case transcript.SourceCodex:
		data, err := ReadCodexSegments(f.Paths())
		if err != nil {
			return nil, fmt.Errorf("read: %w", err)
		}
		return codex.Convert(data, codex.Options{})
	case transcript.SourceZcode:
		return zcode.Convert(zcode.DBPath(cfg.ZcodeDir), f.SessionID, zcode.Options{
			ZcodeDir: cfg.ZcodeDir,
			Logf:     cfg.logf,
		})
	default:
		return nil, fmt.Errorf("unknown source %q", f.Source)
	}
}

// scanAndReportCommits 从会话文件回读 commit 并上报（按来源分发）。
// sessionID 是上传体的会话 id（tr.ID），与服务端 ingest 行对齐。
func scanAndReportCommits(ctx context.Context, cfg Config, store *LocalStore, f DiscoveredFile, sessionID string) error {
	var commits []Commit
	var err error
	switch f.Source {
	case transcript.SourceClaudeCode:
		commits, err = ScanClaudeCommits(f.Path)
	case transcript.SourceCodex:
		commits, err = ScanCodexCommits(f.Paths()...)
	case transcript.SourceZcode:
		commits, err = scanZcodeCommits(cfg.ZcodeDir, f.SessionID)
	}
	if err != nil {
		cfg.logErrf("commit scan %s: %v (upload kept)", f.Label(), err)
		return nil // 扫描失败不回滚上传；sha 未入库，文件变动后会重扫
	}
	if len(commits) == 0 {
		return nil
	}
	return ReportCommits(ctx, cfg.ServerURL, cfg.Token, sessionID, f.Cwd, commits, store)
}

// openStateStore 打开本地状态库（指纹 + commit sha）。
// Windows 在 %LOCALAPPDATA%\lumen，其他平台 os.UserConfigDir()/lumen；
// LUMEN_CONFIG_DIR 可覆盖（测试用）。
func openStateStore() (*LocalStore, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return Open(filepath.Join(dir, stateDBName))
}

// ClearLocalState 清空本机采集状态（kv 表：文件指纹 + commit 去重）。
// 供 lumen logout 使用：登录身份变了，指纹属于旧身份，保留会让新账号
// "看不到任何上传"；清掉后下一轮按新账号重新采集（全量历史用 --backfill）。
//
// 只清 kv 表，不删文件：state.db 里还有安装账本（installed 表，skill / MCP 的
// 记账）——「本机装了什么」与登录的是谁无关，删了会让卸载找不到记录；而且
// lumen ui 自己就开着这个库（Windows 下删正在使用的文件会失败）。库不存在视为
// 成功（幂等）。
func ClearLocalState() error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, stateDBName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	store, err := Open(path)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.Clear()
}

// StateDir 返回客户端状态目录（state.db 与 library/ 的父目录）。
// Windows 在 %LOCALAPPDATA%\lumen，其他平台 os.UserConfigDir()/lumen；
// LUMEN_CONFIG_DIR 可覆盖（测试用）。CLI 的 secret/library 子命令与 watcher
// 的分享循环共用这一处推导。
func StateDir() (string, error) { return stateDir() }

func stateDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("LUMEN_CONFIG_DIR")); d != "" {
		return d, nil
	}
	if runtime.GOOS == "windows" {
		if d := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); d != "" {
			return filepath.Join(d, "lumen"), nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "lumen"), nil
}

// fillHomeDirs 为空的会话目录逐个补默认值。zcode 目录必须独立判断：
// codex 与 claude 都已显式配置时，原实现会提前返回而漏掉 zcode。
func fillHomeDirs(cfg *Config) error {
	if cfg.CodexDir != "" && cfg.ClaudeDir != "" && cfg.ZcodeDir != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		if cfg.CodexDir == "" || cfg.ClaudeDir == "" {
			return fmt.Errorf("resolve home dir: %w", err)
		}
		return nil // codex/claude 已显式配置；zcode 来源不可用但不致命
	}
	if cfg.CodexDir == "" {
		cfg.CodexDir = filepath.Join(home, ".codex")
	}
	if cfg.ClaudeDir == "" {
		cfg.ClaudeDir = filepath.Join(home, ".claude")
	}
	if cfg.ZcodeDir == "" {
		cfg.ZcodeDir = filepath.Join(home, ".zcode")
	}
	return nil
}

// logf 输出进度日志（Quiet 模式抑制）。
func (c Config) logf(format string, args ...any) {
	if c.Quiet {
		return
	}
	log.Printf("[watcher] "+format, args...)
}

// logErrf 输出错误日志（任何模式都输出——异常必须可见）。
func (c Config) logErrf(format string, args ...any) {
	log.Printf("[watcher] "+format, args...)
}
