// Package library 是客户端的分享循环（设计文档 docs/superpowers/specs/
// 2026-11-27-lumen-share-design.md §7.1、§7.2、§7.5）：扫描本机的 skill，
// 把清单上报给服务端，并取回服务端的指令。
//
// 它跑在 watcher 进程的独立 goroutine 里。任何失败只写日志，不向上冒泡，
// 也不碰 watcher 的进程内状态——分享功能的失败不能影响会话采集。
package library

import (
	"context"
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
	"lumen/internal/version"
)

// Config 是分享循环的运行配置。Agents 留空的目录由家目录推导。
// LibraryDir 是 <stateDir>/library：skill 实体、tmp、backup 的根（§15#8）。
// Ledger 为 nil 时 install/uninstall 指令跳过并记日志（CLI 未接线或记账
// 打不开时采集不受影响）。
type Config struct {
	ServerURL  string
	Token      string
	// TokenFunc 动态返回当前认证令牌（优先于静态 Token）；返回空串时
	// Tick 静默跳过，待 watcher 完成首次设备 enroll 后自动恢复。
	TokenFunc  func() string
	Agents     agentcfg.Config
	Quiet      bool // 静默进度输出；错误仍然输出
	LibraryDir string
	Ledger     *Ledger
	// PollWait 是等待式取指令的时长：没有指令时让服务端把请求挂起这么久，一轮
	// 里连续等待，指令一出现就取到。0 表示不等待（每轮取一次）。
	PollWait time.Duration
}

const (
	// TickEvery 是两轮之间的间隔。
	TickEvery = 60 * time.Second
	// DefaultPollWait 是 lumen watch 默认的等待式取指令时长。服务端一次最多
	// 挂起 25 秒（api.maxJobWait），这里留出余量。
	DefaultPollWait = 20 * time.Second
	// tickTimeout 是登记、执行一批指令、收尾各自的总时限；单个请求另有
	// client 包自己的硬超时。
	tickTimeout = 30 * time.Second
	// pollMinWait 是一次等待式请求的最短挂起时长：本轮间隔只剩零头时不再发。
	pollMinWait = 100 * time.Millisecond
	// pollMinIdle 是两次空手而归的请求之间的最小间隔。服务端本该挂起到超时，
	// 万一它立刻回空（行为不符约定），靠它不至于把服务端打满。
	pollMinIdle = 500 * time.Millisecond
)

// Syncer 记着两轮之间要记住的东西：上次登记与上次上报的指纹、扫描的文件指纹
// 缓存、上次被服务端接受的安装上报指纹。都只在进程内：重启后第一轮会重新登记
// 并重新上报一次，两者都是幂等的。
type Syncer struct {
	cfg             Config
	registered      string
	reported        string
	shaCache        scanCache     // 扫描缓存：文件路径 → size+mtime+sha，没变的文件不重读
	installsDigest  string        // 上次 PUT 成功的安装上报载荷指纹；空 = 尚无被接受的版本
	pollFor         time.Duration // 一轮里等待取指令的总时长；0 = TickEvery（测试里缩短）
	primed          bool          // 开了等待式的进程已经做过「第一轮先上报清单」
	fillErr         error         // New 里 Fill 失败时非 nil：目录推不出来，每轮直接跳过
	fillErrSeen     bool          // fillErr 是永久性的，日志只报一次
	settingsErrSeen bool          // settings 读不了时只在状态变化时报日志
}

// New 建一个 Syncer。Agents 在这里 Fill 一次：不能等 Tick 里 Detected() 才发现
// 目录没解析——零值 Config 会按进程 CWD 推目录，登记出幽灵 agent，而且检测与
// 扫描（Scan 对自己的拷贝 Fill）会看到两棵不同的树。
func New(cfg Config) *Syncer {
	s := &Syncer{cfg: cfg, shaCache: scanCache{}}
	if err := s.cfg.Agents.Fill(); err != nil {
		s.fillErr = err
	}
	return s
}

// Run 是分享循环：先跑一轮，之后每 TickEvery 一轮，直到 ctx 取消。
func Run(ctx context.Context, cfg Config) {
	s := New(cfg)
	ticker := time.NewTicker(TickEvery)
	defer ticker.Stop()
	s.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick(ctx)
		}
	}
}

// token 返回当前可用的认证令牌：优先调用 TokenFunc，为空再回退静态 Token。
func (s *Syncer) token() string {
	if s.cfg.TokenFunc != nil {
		if tok := s.cfg.TokenFunc(); tok != "" {
			return tok
		}
	}
	return s.cfg.Token
}

// Tick 是一轮（设计文档 §7.1）：登记设备 → 取指令并执行 → 清单有变化才上报。
// S2 起服务端会下发 prepare 指令（网页点了分享，设备在本机打包上传草稿）；
// 指令优先于清单上报。任何一步失败就结束这一轮，写日志，下一轮重来。
//
// 取指令可以开等待式（Config.PollWait）：没有指令的一轮会连续等待到本轮间隔
// 用完——指令在任何时刻到达都几乎立刻取到，而不是等下一轮。
func (s *Syncer) Tick(ctx context.Context) {
	if s.token() == "" {
		return
	}
	if s.fillErr != nil {
		if !s.fillErrSeen {
			s.fillErrSeen = true
			s.errorf("agent 目录不可用，分享循环停用：%v", s.fillErr)
		}
		return
	}
	agents := s.cfg.Agents.Detected()
	catalogOn := s.catalogEnabled()
	mark := strings.Join(agents, ",") + "|" + strconv.FormatBool(catalogOn)
	if mark != s.registered {
		rctx, cancel := context.WithTimeout(ctx, tickTimeout)
		err := s.register(rctx, agents, catalogOn)
		cancel()
		if err != nil {
			s.errorf("register device: %v", err)
			return
		}
		s.registered = mark
	}
	// 开了等待式时，进程的第一轮先把清单报上去再开始等待：一轮要持续整个
	// 间隔，等它结束才上报的话，刚启动的设备要一分钟之后才出现在网页上。
	if s.cfg.PollWait > 0 && !s.primed {
		s.primed = true
		if !s.wrapUp(ctx, agents, nil) {
			return
		}
	}
	revoked, ok := s.pollJobs(ctx)
	if !ok {
		return
	}
	s.wrapUp(ctx, agents, revoked)
}

// wrapUp 是一轮的收尾：撤回标记 → 安装状态全量上报 → 清单有变化才上报
// （§7.1 第 2 步）。前两步不依赖清单上报，关掉清单的设备也要装与卸。
// 返回 false 表示这一轮在这里失败（清单上报被跳过，下一轮重来）。
func (s *Syncer) wrapUp(ctx context.Context, agents []string, revoked []share.ShareRef) bool {
	ctx, cancel := context.WithTimeout(ctx, tickTimeout)
	defer cancel()
	catalogOn := s.catalogEnabled()
	if s.cfg.Ledger != nil {
		s.handleRevoked(revoked)
		s.reportInstalls(ctx)
	}
	if !catalogOn {
		return true
	}
	report, problems, err := s.scanCatalog(agents)
	if err != nil {
		// 整轮性失败：这轮不上报（下一轮重试），绝不能把空清单发上去。
		s.errorf("scan: %v", err)
		return false
	}
	for _, p := range problems {
		// 按措辞分流是务实做法：含「失败」的是持续且用户可修的毛病（如手改
		// 坏了配置文件），静默模式下也必须让人看见；其余是良性的单条目跳过
		// （链接、超限），留 infof。
		if strings.Contains(p, "失败") {
			s.errorf("%s", p)
		} else {
			s.infof("%s", p)
		}
	}
	if sha := report.SHA(); sha != s.reported {
		if err := client.PutCatalog(ctx, s.cfg.ServerURL, s.token(), report); err != nil {
			s.errorf("put catalog: %v", err)
			return false
		}
		s.reported = sha
	}
	return true
}

// pollJobs 取指令并执行，返回服务端报的「本机已装但已不可见」的分享。ok 为
// false 表示这一轮到此为止（取指令失败，或进程正在退出）。
//
// 不开等待式（PollWait 为 0）时每轮取一次。开了之后：没有指令的请求由服务端
// 挂起，空手而归且本轮间隔还没用完就接着再等——指令在任何时刻到达都几乎
// 立刻取到。旧服务端不认等待式（没有响应头），这时不连着重试，保持每轮一次。
func (s *Syncer) pollJobs(ctx context.Context) (revoked []share.ShareRef, ok bool) {
	if s.cfg.PollWait <= 0 {
		pctx, cancel := context.WithTimeout(ctx, tickTimeout)
		defer cancel()
		pulled, err := client.PullJobs(pctx, s.cfg.ServerURL, s.token())
		if err != nil {
			s.pullFailed(err)
			return nil, false
		}
		s.runJobs(ctx, pulled.Jobs)
		s.reportInstallsAfterJobs(ctx, len(pulled.Jobs))
		return pulled.Revoked, true
	}
	deadline := time.Now().Add(s.pollHorizon())
	for {
		wait := s.cfg.PollWait
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait < pollMinWait {
			return revoked, true // 本轮间隔用完
		}
		started := time.Now()
		pulled, held, err := client.PullJobsWait(ctx, s.cfg.ServerURL, s.token(), wait)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false // 进程退出：不算故障，不记日志
			}
			s.pullFailed(err)
			return nil, false
		}
		s.runJobs(ctx, pulled.Jobs)
		s.reportInstallsAfterJobs(ctx, len(pulled.Jobs))
		revoked = pulled.Revoked
		if !held {
			return revoked, true // 服务端不认等待式：每轮一次
		}
		if idle := pollMinIdle - time.Since(started); len(pulled.Jobs) == 0 && idle > 0 {
			sleepUnlessDone(ctx, idle)
		}
	}
}

// reportInstallsAfterJobs 在刚执行过指令时立刻上报安装状态。开了等待式的一轮
// 执行完还要接着等下去，网页上的安装状态徽标不该等到一轮结束才更新；内容
// 没变时 reportInstalls 自己会跳过。
func (s *Syncer) reportInstallsAfterJobs(ctx context.Context, ran int) {
	if ran > 0 && s.cfg.Ledger != nil {
		s.reportInstalls(ctx)
	}
}

// pollHorizon 是一轮里等待取指令的总时长：默认就是两轮之间的间隔。
func (s *Syncer) pollHorizon() time.Duration {
	if s.pollFor > 0 {
		return s.pollFor
	}
	return TickEvery
}

// pullFailed 处理取指令失败。设备在网页上被移除（验收 A4）时重置进程内的登记
// 与两个指纹，下一轮重新登记、重新上报——长跑的 watcher 不需要重启。新设备行
// 是空的，清单与安装上报的指纹必须一并作废，不然会把新设备当成「没变」而漏报。
func (s *Syncer) pullFailed(err error) {
	if client.IsDeviceNotRegistered(err) {
		s.registered = ""
		s.reported = ""
		s.installsDigest = ""
		return
	}
	s.errorf("pull jobs: %v", err)
}

// runJobs 执行一批指令并回报结果。环境级失败（网络、5xx、本机 IO）不回报：
// 作业在服务端仍 pending，下轮重做；单个坏作业不饿死后续作业（continue）。
func (s *Syncer) runJobs(ctx context.Context, jobs []share.Job) {
	ctx, cancel := context.WithTimeout(ctx, tickTimeout)
	defer cancel()
	for _, job := range jobs {
		switch {
		case job.Kind == "prepare":
			status, detail, err := s.runPrepare(ctx, job, s.cfg.Agents)
			if err != nil {
				// 本轮环境级失败（网络、5xx、本机 IO）：不回报，下轮重试。
				// 计划偏差：这里 continue 而不是 return——单个坏作业不该饿死
				// 后续作业与清单上报；真正的终态在 runPrepare 里已是 failed。
				s.errorf("prepare %s（%s）: %v", job.ID, job.ItemKey, err)
				continue
			}
			if err := client.PostJobResult(ctx, s.cfg.ServerURL, s.token(), job.ID,
				share.JobResult{Status: status, Detail: detail}); err != nil {
				// 回报失败同样是环境级：作业在服务端仍 pending，下轮重做。
				s.errorf("job result %s（%s）: %v", job.ID, job.ItemKey, err)
				continue
			}
			s.infof("prepare %s → %s", job.ItemKey, status)
		case job.Kind == "install" && s.cfg.Ledger != nil:
			status, detail, err := s.runInstall(ctx, job)
			if err != nil {
				// 环境级（网络、IO、ErrHeld）：不回报，下轮重试。
				s.errorf("install %s（%s）: %v", job.ID, job.ShareID, err)
				continue
			}
			if err := client.PostJobResult(ctx, s.cfg.ServerURL, s.token(), job.ID,
				share.JobResult{Status: status, Detail: detail}); err != nil {
				s.errorf("job result %s: %v", job.ID, err)
				continue
			}
			s.infof("install %s → %s", job.ShareID, status)
		case job.Kind == "uninstall" && s.cfg.Ledger != nil:
			status, detail, err := s.runUninstall(ctx, job)
			if err != nil {
				s.errorf("uninstall %s（%s）: %v", job.ID, job.ShareID, err)
				continue
			}
			if err := client.PostJobResult(ctx, s.cfg.ServerURL, s.token(), job.ID,
				share.JobResult{Status: status, Detail: detail}); err != nil {
				s.errorf("job result %s: %v", job.ID, err)
				continue
			}
			s.infof("uninstall %s → %s", job.ShareID, status)
		default:
			// uninstall 也走"需要更新的客户端"日志（Task 10 接管）；Ledger 为
			// nil 时的 install 同样从这里跳过。
			s.infof("job %s kind=%s 需要更新的客户端，跳过", job.ID, job.Kind)
		}
	}
}

// sleepUnlessDone 等 d（两次空手而归的取指令之间的间隔）；ctx 结束时提前返回。
func sleepUnlessDone(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (s *Syncer) register(ctx context.Context, agents []string, catalogOn bool) error {
	if agents == nil {
		agents = []string{}
	}
	info := share.DeviceInfo{
		// Name 只在该 token 首次登记时生效；已有设备的名字由用户在网页上改，
		// 登记不得覆盖（spec §15.1 I1）。主机名变化想改设备名，走网页。
		Name:           hostname(),
		Platform:       runtime.GOOS,
		Version:        version.Version,
		Agents:         agents,
		CatalogEnabled: catalogOn,
	}
	tok := s.token()
	if _, err := client.RegisterDevice(ctx, s.cfg.ServerURL, tok, info); err != nil {
		// 旧服务端只认 claude/codex：降级成子集重试一次（本地仍装全量）。
		if st, rejected := client.IsRejected(err); rejected && st == http.StatusBadRequest {
			info.Agents = legacyAgents(agents)
			_, retryErr := client.RegisterDevice(ctx, s.cfg.ServerURL, tok, info)
			return retryErr
		}
		return err
	}
	return nil
}

// catalogEnabled 读清单上报的开关。settings.json 读不了时按开处理，与 watcher
// 读不了设置时的 allow/deny 过滤一致；坏掉的设置只在状态变化时报一次日志，
// 不然每 60 秒刷一条 error。
func (s *Syncer) catalogEnabled() bool {
	settings, err := client.LoadSettings()
	if err != nil {
		if !s.settingsErrSeen {
			s.settingsErrSeen = true
			s.errorf("load settings: %v（清单上报按开处理）", err)
		}
		return true
	}
	if s.settingsErrSeen {
		s.settingsErrSeen = false // 恢复了：下次再坏还要报一次
	}
	return settings.CatalogEnabled()
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

func (s *Syncer) infof(format string, args ...any) {
	if s.cfg.Quiet {
		return
	}
	log.Printf("[share] "+format, args...)
}

// errorf 输出错误日志，任何模式都输出。
func (s *Syncer) errorf(format string, args ...any) {
	log.Printf("[share] "+format, args...)
}

// legacyAgents 过滤出旧服务端认识的两个 agent。
func legacyAgents(in []string) []string {
	out := make([]string, 0, len(in))
	for _, a := range in {
		if a == share.AgentClaude || a == share.AgentCodex {
			out = append(out, a)
		}
	}
	return out
}
