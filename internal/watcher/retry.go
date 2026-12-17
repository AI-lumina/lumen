package watcher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 一次失败的成因分类，决定这个文件下一步怎么重试。
type failureKind int

const (
	// transient 是一时性失败（5xx、超时、文件被占用、转换失败……）：指数退避后重试。
	transient failureKind = iota
	// permanent 是同样的内容再试也必然失败（4xx）：文件变了才重试。
	permanent
	// unreachable 是连接层根本没连上服务端（拒绝连接 / DNS 失败 / 连接被断）：
	// 本轮就此中止，之后由 serverGate 探测恢复。
	unreachable
)

const (
	// transientBackoffBase / transientBackoffCap 是单个文件一时性失败的退避区间：
	// 1 分钟起翻倍，封顶 30 分钟。只管这一个文件，别的会话照常采集。
	transientBackoffBase = time.Minute
	transientBackoffCap  = 30 * time.Minute
	// probeBackoffBase / probeBackoffCap 是服务端不可达时探测间隔的区间：30 秒起
	// 翻倍，封顶 2 分钟。恢复后最多等这么久就续上采集，代价只是每 2 分钟一个极小
	// 的请求。
	//
	// 原先没有这道闸：服务端一停机，每一轮都把全部待传会话重新读、解压、转换、
	// 脱敏一遍，再在连接那一步失败，然后 10s→60s 退避重来。实测一轮约 100 CPU
	// 秒、读 500MB、峰值 1GB 以上，长期占住大半个核（2026-12-09 排查）。
	probeBackoffBase = 30 * time.Second
	probeBackoffCap  = 2 * time.Minute
	// probeTimeout 是探测请求的超时。放宽到 10 秒：只有连小请求都等不到回应的
	// 服务端才算不可达，慢一点但答得上话的照常采集。
	probeTimeout = 10 * time.Second
)

// backoff 给出第 streak 次连续失败的等待时长：base 起每次翻倍，封顶 cap。
func backoff(streak int, base, cap time.Duration) time.Duration {
	if streak <= 1 {
		return base
	}
	wait := base << (streak - 1)
	if wait <= 0 || wait > cap { // 移位溢出同样落到封顶
		return cap
	}
	return wait
}

// statusError 是服务端返回了非 2xx 状态的请求失败。label 是端点简称（ingest /
// commit-track <sha>），拼出来的错误文案与原先的 fmt.Errorf 逐字相同。
type statusError struct {
	label string
	code  int
	body  string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: status %d: %s", e.label, e.code, e.body)
}

// classifyFailure 判断一次失败的成因。
func classifyFailure(err error) failureKind {
	if err == nil {
		return transient
	}
	if errors.Is(err, context.Canceled) {
		return transient // watcher 正在退出：不算数
	}
	var st *statusError
	if errors.As(err, &st) {
		switch {
		case st.code >= 500, st.code == http.StatusRequestTimeout, st.code == http.StatusTooManyRequests:
			return transient
		case st.code == http.StatusUnauthorized, st.code == http.StatusForbidden:
			// 凭据问题不是内容的错：重新登录会重启 watcher，按一时性退避等它。
			return transient
		case st.code >= 400:
			return permanent
		}
		return transient
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return transient // 连上了但没在期限内传完：只让这一个文件退避
		}
		return unreachable
	}
	return transient
}

// fileError 是 processFile 往外带的失败：成因分类 + 给日志用的退避时长。
type fileError struct {
	kind    failureKind
	err     error
	retryIn time.Duration // permanent 时为 0
}

func (e *fileError) Error() string { return e.err.Error() }
func (e *fileError) Unwrap() error { return e.err }

// fileFailure 是一个文件最近一次失败的记录：指纹相同的文件在 nextTry 之前不再碰，
// permanent 的更是文件变了才碰。只在进程内存里记——跨重启多重试一次可以接受，
// 不值得为此往 state.db 里加状态。
type fileFailure struct {
	fp        string
	nextTry   time.Time
	lastWait  time.Duration
	streak    int
	permanent bool
}

// failureMemory 是单文件失败记忆（按去抖键）。原先失败没有任何记忆：指纹只在
// 成功后才记，下一轮同一个文件从头再来一遍。于是一个始终 413 的大会话，或
// commit 上报始终失败的会话（上传成功 → 上报失败 → 不记指纹 → 下轮把整个会话
// 重传一遍 → 再失败），每一轮都要白付一次完整的转换 + 上传。
type failureMemory map[string]*fileFailure

// onHold 报告 key 对应的文件此刻是否该跳过：内容没变，且还在退避期内，或已判定
// 为内容性的必然失败。
func (m failureMemory) onHold(key, fp string, now time.Time) bool {
	f := m[key]
	if f == nil || f.fp != fp {
		return false // 文件变了：立刻重新尝试
	}
	return f.permanent || now.Before(f.nextTry)
}

// record 记一次失败，返回这次要等多久再试（permanent 为 0）。同一指纹连续失败
// 越多等得越久；文件一变，计数从头来。
func (m failureMemory) record(key, fp string, kind failureKind, now time.Time, base time.Duration) time.Duration {
	if base <= 0 {
		base = transientBackoffBase
	}
	f := m[key]
	if f == nil || f.fp != fp {
		f = &fileFailure{fp: fp}
		m[key] = f
	}
	if kind == permanent {
		f.permanent = true
		f.nextTry = time.Time{}
		return 0
	}
	f.permanent = false
	f.streak++
	wait := backoff(f.streak, base, max(transientBackoffCap, base))
	f.lastWait = wait
	f.nextTry = now.Add(wait)
	return wait
}

// drop 忘掉 key 的失败记录（成功之后）。
func (m failureMemory) drop(key string) { delete(m, key) }

// serverGate 是「服务端不可达」的闸门。自上次连不上（failed）起关着，直到某次
// 探测拿到回应（recovered）才打开。关着期间主循环不碰任何会话文件，只在 nextTry
// 到点时发一个探测请求，连不上就继续等。
type serverGate struct {
	streak  int
	nextTry time.Time
}

// engaged 报告闸门是否关着。判断依据是「还没探测成功过」而不是「nextTry 是否已
// 到期」：主循环恰好睡满等待时长再进来，那时 nextTry 刚过，但服务端在不在自己
// 并不知道——必须去探一下。
func (g *serverGate) engaged() bool { return g.streak > 0 }

// failed 记一次连不上，返回这次的等待时长。
func (g *serverGate) failed(now time.Time, base, cap time.Duration) time.Duration {
	if base <= 0 {
		base = probeBackoffBase
	}
	if cap <= 0 {
		cap = probeBackoffCap
	}
	g.streak++
	wait := backoff(g.streak, base, max(cap, base))
	g.nextTry = now.Add(wait)
	return wait
}

// recovered 在探测成功后打开闸门。
func (g *serverGate) recovered() {
	g.streak = 0
	g.nextTry = time.Time{}
}

// probeClient 不复用连接：探测只是问问服务端在不在，没必要留一个空闲连接到
// 几十秒后的下一次请求。
var probeClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

// probeServer 用一个极小的请求判断服务端此刻连不连得上。优先请求
// GET /api/device/ping（支持设备态与用户态）；若旧版服务端尚未提供该端点
// （返回 404），自动回退请求 GET /api/me。拿到任何 HTTP 响应（2xx、401、
// 5xx 等）均视为可达；只有连接层失败（拒绝连接 / DNS / 超时）才算不可达。
func probeServer(ctx context.Context, serverURL, token string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	base := strings.TrimRight(serverURL, "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/device/ping", nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		return nil
	}

	// 兼容旧版服务端（尚无 /api/device/ping）：回退请求 GET /api/me。
	fallbackReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/me", nil)
	if err != nil {
		return err
	}
	if token != "" {
		fallbackReq.Header.Set("Authorization", "Bearer "+token)
	}
	fallbackResp, err := probeClient.Do(fallbackReq)
	if err != nil {
		return err
	}
	fallbackResp.Body.Close()
	return nil
}
