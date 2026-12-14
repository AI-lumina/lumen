package api

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// 响应压缩：客户端声明接受 gzip 时，压缩 JSON / 文本 / 脚本类响应。
//
// 会话详情是整份 transcript JSON（zcode 会话映射后可达 ~23MB），不压缩就是原样过网线；
// 文本类 JSON 压缩比通常在 8–12 倍。图片等本身已是压缩格式，不碰。
//
// 实现要点：
//   - 头一次 Write 之前不知道响应类型与大小，所以状态行与首批字节先攒着：凑够
//     minGzipBytes 再决定压不压，小响应（绝大多数错误体、写操作的回执）原样发出，
//     不白付 gzip 头尾；
//   - Content-Length 已知（静态文件）时直接按它判断；压缩后长度未知，删掉它走分块；
//   - 带 Range 的请求与 HEAD 不压缩——Range 的字节偏移不能被改写，HEAD 没有正文；
//   - 可压缩类型一律带 Vary: Accept-Encoding，无论这次压没压：缓存（浏览器、反代）
//     才不会把压缩版发给不接受的客户端。
//
// lumen 没有流式响应（SSE / 大文件分块刷出），推迟状态行不影响任何现有 handler。

// minGzipBytes：小于它的响应体不压缩。
const minGzipBytes = 1024

var gzipWriters = sync.Pool{New: func() any {
	// BestSpeed：会话详情这种大体积上，压缩耗时与传输耗时是同一量级，低级别更划算
	//（压缩比只差一成左右）。
	gz, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
	return gz
}}

// acceptsGzip 报告这条请求的响应能否用 gzip 改写。
func acceptsGzip(r *http.Request) bool {
	if r.Method == http.MethodHead || r.Header.Get("Range") != "" || r.Header.Get("Upgrade") != "" {
		return false
	}
	// gzip;q=0 是明确拒绝：写回了压缩体而对方不肯解，就是乱码。参数名不分大小写（Q 也算）。
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		token, param, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(token), "gzip") {
			continue
		}
		name, value, hasParam := strings.Cut(param, "=")
		if !hasParam || !strings.EqualFold(strings.TrimSpace(name), "q") {
			return true
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return err != nil || f > 0 // q 写坏了按没写处理
	}
	return false
}

// compressibleTypes 是值得压缩的媒体类型（小写、无参数）。
var compressibleTypes = map[string]bool{
	"application/json":          true,
	"application/javascript":    true,
	"application/manifest+json": true,
	"image/svg+xml":             true,
	"application/x-yaml":        true,
	"application/octet-stream":  false, // 显式列出：blob 的下载语义，不压
	"application/zip":           false,
}

func compressibleType(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		mt = strings.ToLower(strings.TrimSpace(ct))
	}
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	return compressibleTypes[mt]
}

// gzipResponseWriter 攒够 minGzipBytes 再决定压不压（见文件头注释）。
type gzipResponseWriter struct {
	http.ResponseWriter
	allow   bool // 请求接受 gzip
	status  int  // handler 调用的状态码；0 = 还没调（隐式 200）
	buf     []byte
	decided bool
	gz      *gzip.Writer // 非 nil = 正在压缩
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.status != 0 {
		return // 与 net/http 一致：只认第一次
	}
	g.status = code
}

// decide 定下压不压，并把攒着的状态行下发给底层。
func (g *gzipResponseWriter) decide(compress bool) {
	if g.decided {
		return
	}
	g.decided = true
	h := g.Header()
	if !compressibleType(h.Get("Content-Type")) {
		compress = false
	} else {
		h.Add("Vary", "Accept-Encoding")
	}
	if compress && g.allow && h.Get("Content-Encoding") == "" {
		if cl := h.Get("Content-Length"); cl != "" {
			if n, err := strconv.Atoi(cl); err == nil && n < minGzipBytes {
				compress = false
			}
		}
	} else {
		compress = false
	}
	if compress {
		g.gz = gzipWriters.Get().(*gzip.Writer)
		g.gz.Reset(g.ResponseWriter)
		h.Set("Content-Encoding", "gzip")
		h.Del("Content-Length")
	}
	if g.status == 0 {
		g.status = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(g.status)
}

// Write 遵守 io.Writer 契约：返回值只记本次入参 p 的那部分。
//
// 凑够阈值的那一次会把「之前攒下的 + p」一起写出，但先前那些字节早已各报过成功，
// 不能再记到 p 头上：io.Copy 见到 n != len(p) 就按短写中止（ErrShortWrite），而
// handler 通常不查这个错——结果是大响应被静默截断在第一块。这个坑踩过：会话详情
// 用 io.Copy 从文件流式写出，超过 32KB 的全被截在 32768 字节处。
func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	n := len(p)
	if !g.decided {
		g.buf = append(g.buf, p...)
		if len(g.buf) < minGzipBytes {
			return n, nil
		}
		g.decide(true)
		p, g.buf = g.buf, nil
	}
	var m int
	var err error
	if g.gz != nil {
		m, err = g.gz.Write(p)
	} else {
		m, err = g.ResponseWriter.Write(p)
	}
	switch {
	case m >= n:
		return n, err
	case err != nil:
		return m, err
	default:
		return m, io.ErrShortWrite
	}
}

// Flush 把攒着的字节按「不压缩」发出：调用方要的是立刻可见，不能再等阈值。
func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		g.decide(false)
		if len(g.buf) > 0 {
			g.ResponseWriter.Write(g.buf)
			g.buf = nil
		}
	}
	if g.gz != nil {
		g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// finish 在 handler 返回后收尾：没凑够阈值的原样发出，压缩中的写 gzip 尾。
func (g *gzipResponseWriter) finish() {
	if !g.decided {
		g.decide(false)
		if len(g.buf) > 0 {
			g.ResponseWriter.Write(g.buf)
			g.buf = nil
		}
	}
	if g.gz != nil {
		g.gz.Close()
		gzipWriters.Put(g.gz)
		g.gz = nil
	}
}

// compressResponses 包一层 gzipResponseWriter。
func compressResponses(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g := &gzipResponseWriter{ResponseWriter: w, allow: acceptsGzip(r)}
		next.ServeHTTP(g, r)
		g.finish()
	})
}
