package uiconsole

// 到服务器的代理（设计 §5）：壳里界面的 /api/… 请求，除本机端点外全部转给
// lumen-server，并带上本机的登录凭据。走本机代理而不是让界面直连服务器：直连要
// 服务端开 CORS、请求层自己带 token、图片与下载链接逐个拼 token；代理把这些一次
// 性解决，服务端零改动。

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// proxyTransport 在默认 Transport 上只收紧「建立连接 / 等响应头」这几步，不设整体
// 超时——会话详情能到几十 MB，慢网络下整体超时只会把正常下载掐断。连接走系统
// 代理设置，与 lumen 其余请求（http.DefaultClient）一致。
func proxyTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 10 * time.Second
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
}

type proxyTargetKey struct{}

type proxyTarget struct {
	host  string
	token string
}

// withProxyTarget 将本次请求解析出的上游 (host, token) 注入 context，避免 ReverseProxy.Rewrite
// 重复读取 keyring 或重复触发冷启动 enroll。
func withProxyTarget(ctx context.Context, host, token string) context.Context {
	return context.WithValue(ctx, proxyTargetKey{}, proxyTarget{host: host, token: token})
}

func proxyTargetFrom(ctx context.Context) (host, token string, ok bool) {
	t, ok := ctx.Value(proxyTargetKey{}).(proxyTarget)
	if !ok || t.host == "" || t.token == "" {
		return "", "", false
	}
	return t.host, t.token, true
}

// newServerProxy 建代理。Rewrite 严格消费 handleAPI 经 context 注入的双态目标 (host, token)，
// 避免单次请求重复读取凭据或重复 enroll。
//
//   - 请求：补 Authorization: Bearer；本机界面的 Cookie、Origin、Referer 是壳自己
//     的事，不外传（Referer 里还带着本次的随机主机名与端口）；其余头原样，包括
//     Accept-Encoding——服务器的 gzip 原样转给 WebView 去解。
//   - 响应：状态码与头原样（含 Content-Encoding / Content-Length），只剥 Set-Cookie
//     ——本机界面永远只有 Cookie 一种凭据，服务器那边只认 Bearer。
//   - FlushInterval = -1：边收边转，大响应不在壳里攒。
func newServerProxy() http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			host, token, ok := proxyTargetFrom(pr.In.Context())
			if !ok {
				return // handleAPI 已把未就绪请求拦在代理之前；这里仅作防御
			}
			pr.SetURL(serverTarget(host))
			pr.Out.Header.Set("Authorization", "Bearer "+token)
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Del("Referer")
			pr.Out.Header.Del("X-Lumen-Token") // 本机令牌只在本机有效，也不该让服务器看到
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// 对面关掉了页面（ctx 取消）不算事；其余（连不上、超时）留一条日志，
			// 分离启动的窗口进程里看不到 stderr，排查时看得到。
			if !errors.Is(err, context.Canceled) {
				log.Printf("lumen ui: proxy %s %s: %v", r.Method, r.URL.Path, err)
			}
			writeErr(w, http.StatusBadGateway, "server_unreachable")
		},
		FlushInterval: -1,
		Transport:     proxyTransport(),
	}
}

// serverTarget 把 server.json 里的地址变成代理目标。形态不对（不是 http/https、
// 没有主机名）时给一个必然拨不通的地址：结果是一次 502，而不是把请求发到
// 意外的地方。登录入口那边的 ValidateHost 已经在写盘前把形态管住了。
//
// 哨兵用回环而不是假域名：系统代理（HTTP_PROXY）会接管一切主机名，把哨兵也
// 转给代理，壳就拿不到自己的 502；回环地址按 Go 的 ProxyFromEnvironment 规则
// 一定绕过代理，端口 0 又没有监听者，连接立即失败，正好走 ErrorHandler。
func serverTarget(host string) *url.URL {
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return &url.URL{Scheme: "http", Host: "127.0.0.1:0"}
	}
	return u
}
