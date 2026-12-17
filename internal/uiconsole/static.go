package uiconsole

// 页面：出嵌入的 React 构建产物（与服务端同一份界面）；前端没构建进二进制时
// 回退到包内的精简控制台。页面与静态资源不校验凭据（见包注释），但仍然过 Host
// 校验（guard）。

import (
	"bytes"
	"html"
	"io/fs"
	"net/http"
	"strings"
	"sync"

	"lumen/internal/client"
)

// staticAssets 是页面的来源。fsys / built 从 internal/webdist 来；测试可以换成
// 只有一张占位页的假 FS，以此走到回退分支。
type staticAssets struct {
	fsys  fs.FS
	built bool

	once  sync.Once
	files http.Handler
}

func (a *staticAssets) fileServer() http.Handler {
	a.once.Do(func() { a.files = http.FileServer(http.FS(a.fsys)) })
	return a.files
}

// htmlTag 是 web/index.html 的根元素（开标签）；壳标记作为属性写在它里面。
const htmlTag = `<html lang="zh-CN">`

func (c *Console) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.URL.Path == "/" && r.URL.Query().Has("token"):
		c.exchangeToken(w, r)
	case r.URL.Path == "/expired":
		c.serveExpired(w)
	case !c.static.built:
		c.serveLegacy(w, r)
	default:
		c.serveSPA(w, r)
	}
}

// serveSPA 与服务端 RegisterStatic 同一套口径：真实文件直出（带 hash 的资源长
// 缓存），其余路径回退 index.html 交给前端路由；/api/ 与 .. 一律 404。
func (c *Console) serveSPA(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if strings.HasPrefix(p, "api/") || strings.Contains(p, "..") {
		http.NotFound(w, r)
		return
	}
	if p != "" {
		if st, err := fs.Stat(c.static.fsys, p); err == nil && !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			c.static.fileServer().ServeHTTP(w, r)
			return
		}
	}
	index, err := fs.ReadFile(c.static.fsys, "index.html")
	if err != nil {
		http.Error(w, "frontend missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(c.injectShell(index))
}

// injectShell 往 <html> 上写壳标记：界面据此知道自己在壳里（登录页多一栏服务器
// 地址、顶栏多「本机」入口）；已保存的主题是亮色时顺带挂 class="light"——页面
// 第一帧就是对的配色，不会先画深色再翻亮色（前端 theme.ts 以 <html> 上已生效
// 的主题为准）。服务端网页出的 index.html 没有这些，一切照旧。
// 标记写不进去（模板变了）时原样返回——TestServesEmbeddedUI 会在前端构建出来的
// 时候抓到这种漂移。
func (c *Console) injectShell(index []byte) []byte {
	host := c.currentTargetHost()
	mark := `<html lang="zh-CN" data-lumen-shell="1" data-lumen-host="` + html.EscapeString(host) + `"`
	if c.opts.LoadSettings != nil {
		if s, err := c.opts.LoadSettings(); err == nil && s.UITheme() == client.ThemeLight {
			mark += ` class="light"`
		}
	}
	return bytes.Replace(index, []byte(htmlTag), []byte(mark+">"), 1)
}

// serveLegacy 出精简控制台：前端没构建进这个二进制（全新克隆直接 go build）时的
// 回退。页面顶部有一条说明，免得用户以为界面坏了。
func (c *Console) serveLegacy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	switch r.URL.Path {
	case "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(consoleHTML))
	case "/assets/app.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(consoleJS))
	default:
		http.NotFound(w, r)
	}
}

// serveExpired 是界面的「会话已失效」页：壳每次启动换一枚令牌，浏览器里留着的老
// 标签页带的是旧 Cookie，接口一律 404——界面的请求层认出这种 404 就跳到这里，
// 说清楚该怎么办，而不是满屏「加载失败」。
func (c *Console) serveExpired(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>lumen</title>
<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#09090b;color:#f4f4f5;font:14px/1.7 system-ui,"Segoe UI","Microsoft YaHei",sans-serif}
.card{max-width:26rem;padding:1.5rem;border:1px solid #27272a;border-radius:.75rem;background:#18181b}
h1{font-size:1rem;margin:0 0 .5rem}p{margin:.4rem 0;color:#a1a1aa}code{color:#e4e4e7}</style></head>
<body><div class="card"><h1>界面会话已失效</h1>
<p>lumen 每次启动都会换一枚本机令牌，这个页面是上一次留下的。</p>
<p>重新打开即可：<code>lumen ui</code>（或从开始菜单 / 托盘打开 lumen）。</p></div></body></html>
`))
}
