package update

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type (
	mirrorKey   struct{}
	proxyKey    struct{}
	http1Key    struct{}
	apiRouteKey struct{}
)

// WithMirror 在 ctx 中绑定本次更新使用的 GitHub 镜像前缀；"off"/"direct" 表示显式禁用。
func WithMirror(ctx context.Context, prefix string) context.Context {
	if prefix = strings.TrimSpace(prefix); prefix == "" {
		return ctx
	}
	return context.WithValue(ctx, mirrorKey{}, prefix)
}

// MirrorOfContext 返回 ctx 中显式绑定的镜像前缀（"off"/"direct" 归一为空串）。
func MirrorOfContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	m, _ := ctx.Value(mirrorKey{}).(string)
	m = strings.TrimSpace(m)
	if m == "off" || m == "direct" {
		return ""
	}
	return m
}

// MirrorExplicitOff 报告 ctx 是否显式要求绕过镜像（如直连重试或 --mirror off）。
func MirrorExplicitOff(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	m, _ := ctx.Value(mirrorKey{}).(string)
	m = strings.TrimSpace(m)
	return m == "off" || m == "direct"
}

// WithProxy 在 ctx 中绑定本次更新使用的代理（"direct" 表示强制直连）。
func WithProxy(ctx context.Context, proxy string) context.Context {
	if proxy = strings.TrimSpace(proxy); proxy == "" {
		return ctx
	}
	return context.WithValue(ctx, proxyKey{}, proxy)
}

// ProxyOfContext 返回 ctx 中绑定的代理地址。
func ProxyOfContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	p, _ := ctx.Value(proxyKey{}).(string)
	return strings.TrimSpace(p)
}

func withHTTP1(ctx context.Context) context.Context {
	return context.WithValue(ctx, http1Key{}, true)
}

func useHTTP1(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(http1Key{}).(bool)
	return v
}

func withAPIRoute(ctx context.Context) context.Context {
	return context.WithValue(ctx, apiRouteKey{}, true)
}

func onAPIRoute(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(apiRouteKey{}).(bool)
	return v
}

// CheckMirror 校验 CLI 传入的镜像前缀（允许 http/https）。
func CheckMirror(prefix string) error {
	prefix = strings.TrimSpace(prefix)
	u, err := url.Parse(prefix)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.ContainsAny(prefix, " \t\r\n") {
		return fmt.Errorf("镜像前缀应为 http(s):// 地址（例如 https://ghfast.top/），收到 %q", prefix)
	}
	return nil
}

// CheckMirrorURL 校验设置页保存的镜像前缀（强制 https://）。
func CheckMirrorURL(prefix string) error {
	prefix = strings.TrimSpace(prefix)
	u, err := url.Parse(prefix)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.ContainsAny(prefix, " \t\r\n") {
		return errors.New("镜像前缀必须是完整的 https:// 地址（例如 https://ghfast.top/）")
	}
	return nil
}

// CheckProxy 校验代理地址（允许 "direct" 或 http/https/socks5/socks5h URL）。
func CheckProxy(proxy string) error {
	proxy = strings.TrimSpace(proxy)
	if strings.EqualFold(proxy, "direct") {
		return nil
	}
	if strings.ContainsAny(proxy, " \t\r\n") {
		return fmt.Errorf("代理地址格式错误（示例：http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）：%q", RedactProxy(proxy))
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("代理地址格式错误（示例：http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）：%q", RedactProxy(proxy))
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return fmt.Errorf("代理仅支持 http/https/socks5/socks5h 或 direct，收到 %q", RedactProxy(proxy))
	}
}

// RedactProxy 剥离代理 URL 中的用户名与密码，防止泄露到错误文案或日志。
func RedactProxy(proxy string) string {
	trimmed := strings.TrimSpace(proxy)
	if u, err := url.Parse(trimmed); err == nil && u.User != nil {
		u.User = nil
		s := u.String()
		if prefix := u.Scheme + "://"; u.Scheme != "" && strings.HasPrefix(s, prefix) {
			return prefix + "***@" + strings.TrimPrefix(s, prefix)
		}
		if strings.HasPrefix(s, "//") {
			return "//***@" + strings.TrimPrefix(s, "//")
		}
		return "***@" + s
	}
	// 兜底脱敏：处理 url.Parse 失败（如密码含未转义 %）或无 scheme 的 user:pass@host。
	start := 0
	if i := strings.Index(trimmed, "://"); i >= 0 {
		start = i + 3
	} else if strings.HasPrefix(trimmed, "//") {
		start = 2
	}
	end := len(trimmed)
	if sep := strings.IndexAny(trimmed[start:], "/?#"); sep >= 0 {
		end = start + sep
	}
	if at := strings.LastIndexByte(trimmed[start:end], '@'); at >= 0 {
		return trimmed[:start] + "***" + trimmed[start+at:]
	}
	return trimmed
}

func rawUserInfoAt(raw string) string {
	start := 0
	if i := strings.Index(raw, "://"); i >= 0 {
		start = i + 3
	} else if strings.HasPrefix(raw, "//") {
		start = 2
	}
	end := len(raw)
	if sep := strings.IndexAny(raw[start:], "/?#"); sep >= 0 {
		end = start + sep
	}
	if at := strings.LastIndexByte(raw[start:end], '@'); at > 0 {
		return raw[start : start+at+1]
	}
	return ""
}

// redactedError 包装脱敏后的错误展示文本，同时保留底层错误链供 errors.Is/As 穿透。
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

func (e *redactedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func sanitizeString(s string, secrets ...string) string {
	for _, raw := range secrets {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		redacted := RedactProxy(raw)
		if redacted == raw {
			continue
		}
		s = strings.ReplaceAll(s, raw, redacted)
		rawTrim := strings.TrimRight(raw, "/")
		redactedTrim := strings.TrimRight(redacted, "/")
		if rawTrim != "" && rawTrim != redactedTrim {
			s = strings.ReplaceAll(s, rawTrim, redactedTrim)
		}
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if userInfo := u.User.String(); userInfo != "" {
				s = strings.ReplaceAll(s, userInfo+"@", "***@")
			}
			if pass, ok := u.User.Password(); ok && pass != "" {
				s = strings.ReplaceAll(s, u.User.Username()+":"+pass+"@", "***@")
			}
		} else if userInfoAt := rawUserInfoAt(raw); userInfoAt != "" {
			s = strings.ReplaceAll(s, userInfoAt, "***@")
		}
	}
	return s
}

func sanitizeErr(ctx context.Context, mirror string, err error) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	clean := sanitizeString(
		orig,
		ProxyOfContext(ctx),
		mirror,
		os.Getenv("HTTP_PROXY"),
		os.Getenv("http_proxy"),
		os.Getenv("HTTPS_PROXY"),
		os.Getenv("https_proxy"),
		os.Getenv("ALL_PROXY"),
		os.Getenv("all_proxy"),
	)
	if clean == orig {
		return err
	}
	return &redactedError{msg: clean, err: err}
}

func mirrored(prefix, raw string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || prefix == "off" || prefix == "direct" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || !isGitHubHost(u.Hostname()) {
		return raw
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix + raw
}

func isGitHubHost(h string) bool {
	h = strings.ToLower(h)
	return h == "github.com" || strings.HasSuffix(h, ".github.com") || strings.HasSuffix(h, ".githubusercontent.com")
}

// MirrorError 标记经过镜像下载失败（含校验和不匹配），便于 UI 提示改直连重试。
type MirrorError struct {
	Mirror string
	Err    error
}

func (e *MirrorError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return "经镜像 " + e.Mirror + " 下载失败"
	}
	if strings.Contains(e.Err.Error(), e.Mirror) {
		return e.Err.Error()
	}
	return "经镜像 " + e.Mirror + " 下载失败：" + e.Err.Error()
}

func (e *MirrorError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// MirrorOf 提取错误中包含的镜像地址；非镜像错误返回空串。
func MirrorOf(err error) string {
	var m *MirrorError
	if errors.As(err, &m) && m != nil {
		return m.Mirror
	}
	return ""
}

// dispatchTransport 构建支持 ctx 级代理覆盖与 HTTP/1.1 降级切换的 RoundTripper。
type dispatchTransport struct {
	h2 *http.Transport
	h1 *http.Transport
}

func newBaseTransport(forceH1 bool) *http.Transport {
	t := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if p := ProxyOfContext(req.Context()); p != "" {
				if strings.EqualFold(p, "direct") {
					return nil, nil
				}
				return url.Parse(p)
			}
			return http.ProxyFromEnvironment(req)
		},
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     !forceH1,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if forceH1 {
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return t
}

func (d *dispatchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := d.h2
	if useHTTP1(req.Context()) {
		rt = d.h1
	}
	res, err := rt.RoundTrip(req)
	if err != nil {
		return nil, sanitizeErr(req.Context(), "", err)
	}
	return res, nil
}

var sharedTransport = &dispatchTransport{
	h2: newBaseTransport(false),
	h1: newBaseTransport(true),
}

// metaClient 用于拉取 Release 元数据与校验文件（有总超时）。
var metaClient = &http.Client{
	Timeout:   20 * time.Second,
	Transport: sharedTransport,
}

// fileClient 用于下载大文件（无总超时，由 download.go 的 stallAfter 计时器控制卡死）。
func fileClient() *http.Client {
	return &http.Client{
		Timeout:   0,
		Transport: sharedTransport,
	}
}
