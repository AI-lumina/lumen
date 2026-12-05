package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// 请求时不让 Transport 自动加 Accept-Encoding / 自动解压：测试要亲眼看到服务端发了什么。
func plainClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableCompression: true}}
}

func getWith(t *testing.T, url, token string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := plainClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// 中间件本身：阈值、类型、Range、HEAD、Vary。
func TestCompressResponses(t *testing.T) {
	big := strings.Repeat(`{"key":"value with plenty of repetition to compress well"},`, 60)
	files := fstest.MapFS{
		"assets/app.js":   {Data: []byte(big)},
		"assets/tiny.css": {Data: []byte("body{margin:0}")},
		"assets/logo.png": {Data: []byte(big)},
	}
	fileServer := http.FileServer(http.FS(files))
	h := compressResponses(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big.json", "/small.json":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/small.json" {
				io.WriteString(w, `{"ok":true}`)
			} else {
				io.WriteString(w, big)
			}
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, big)
		case "/status":
			w.WriteHeader(http.StatusNoContent)
		default:
			fileServer.ServeHTTP(w, r)
		}
	}))
	ts := httptest.NewServer(h)
	defer ts.Close()

	for _, tc := range []struct {
		name, path string
		hdr        map[string]string
		gzip       bool
		vary       bool
	}{
		{"大 JSON + gzip", "/big.json", map[string]string{"Accept-Encoding": "gzip"}, true, true},
		{"大 JSON 不接受 gzip", "/big.json", nil, false, true},
		{"大 JSON 接受 br", "/big.json", map[string]string{"Accept-Encoding": "br"}, false, true},
		{"gzip;q=0 是明确拒绝", "/big.json", map[string]string{"Accept-Encoding": "gzip;q=0"}, false, true},
		{"gzip;q=0.5 照压", "/big.json", map[string]string{"Accept-Encoding": "gzip; q=0.5"}, true, true},
		{"gzip;Q=0 大写也是拒绝", "/big.json", map[string]string{"Accept-Encoding": "GZIP;Q=0"}, false, true},
		{"小 JSON", "/small.json", map[string]string{"Accept-Encoding": "gzip"}, false, true},
		{"图片不压", "/png", map[string]string{"Accept-Encoding": "gzip"}, false, false},
		{"静态脚本", "/assets/app.js", map[string]string{"Accept-Encoding": "gzip"}, true, true},
		{"小静态文件", "/assets/tiny.css", map[string]string{"Accept-Encoding": "gzip"}, false, true},
		{"静态图片", "/assets/logo.png", map[string]string{"Accept-Encoding": "gzip"}, false, false},
		{"无正文的状态码", "/status", map[string]string{"Accept-Encoding": "gzip"}, false, false},
	} {
		resp, body := getWith(t, ts.URL+tc.path, "", tc.hdr)
		enc := resp.Header.Get("Content-Encoding")
		if got := enc == "gzip"; got != tc.gzip {
			t.Errorf("%s: Content-Encoding = %q, want gzip=%v", tc.name, enc, tc.gzip)
		}
		if got := resp.Header.Get("Vary") == "Accept-Encoding"; got != tc.vary {
			t.Errorf("%s: Vary = %q, want present=%v", tc.name, resp.Header.Get("Vary"), tc.vary)
		}
		if tc.gzip {
			// 压缩后原长度作废；net/http 可能按实际写出的字节数补一个（那是对的）
			if cl := resp.Header.Get("Content-Length"); cl != "" && cl != strconv.Itoa(len(body)) {
				t.Errorf("%s: Content-Length = %s, body is %d bytes", tc.name, cl, len(body))
			}
			if got := gunzip(t, body); got != big {
				t.Errorf("%s: gunzipped body differs (%d bytes)", tc.name, len(got))
			}
			if float64(len(body)) > 0.2*float64(len(big)) {
				t.Errorf("%s: barely compressed: %d -> %d", tc.name, len(big), len(body))
			}
		} else if string(body) != big && tc.path != "/small.json" && tc.path != "/status" && tc.path != "/assets/tiny.css" {
			t.Errorf("%s: body altered without compression", tc.name)
		}
	}

	// Range 的字节偏移不能被改写：带 Range 时不压缩，照常 206
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/assets/app.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Range", "bytes=10-19")
	resp, err := plainClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Encoding") != "" || string(body) != big[10:20] {
		t.Fatalf("range request: status=%d enc=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Encoding"), body)
	}
	// HEAD 没有正文
	req, _ = http.NewRequest(http.MethodHead, ts.URL+"/big.json", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err = plainClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("HEAD must not be compressed")
	}
}

// io.Writer 契约：分多块写的响应（io.Copy 是 32KB 一块）必须一字不少。
//
// 中间件攒够阈值的那一次 Write 会把先前攒下的一起写出；返回值若把那些也记上
// （n > len(p)），io.Copy 就按短写中止，而 handler 通常不查这个错——会话详情曾被
// 这样静默截断在 32768 字节处，单块写的小响应全测不出来。
func TestCompressResponsesMultiChunk(t *testing.T) {
	var payload strings.Builder
	for i := 0; payload.Len() < 300<<10; i++ { // 9 块以上
		payload.WriteString(`{"type":"tool-call","toolName":"Read","input":{"file_path":"internal/api/compress.go"},"output":"func (g *gzipResponseWriter) Write(p []byte) (int, error) {`)
		payload.WriteString(strconv.Itoa(i))
		payload.WriteString(`"},"a long tail of text that makes every record a different length `)
		payload.WriteString(strconv.Itoa(i * 7919))
		payload.WriteString(`"}` + "\n")
	}
	want := payload.String()
	// struct{ io.Reader } 藏掉 strings.Reader 的 WriterTo，逼 io.Copy 走 32KB 一块的通用路径。
	h := compressResponses(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"head":true,"body":"`) // 先写一小段，被中间件攒下
		if n, err := io.Copy(w, struct{ io.Reader }{strings.NewReader(want)}); err != nil || n != int64(len(want)) {
			t.Errorf("io.Copy: n=%d want %d err=%v", n, len(want), err)
		}
		io.WriteString(w, `"}`)
	}))
	ts := httptest.NewServer(h)
	defer ts.Close()

	for _, useGzip := range []bool{true, false} {
		hdr := map[string]string{}
		if useGzip {
			hdr["Accept-Encoding"] = "gzip"
		}
		resp, body := getWith(t, ts.URL+"/", "", hdr)
		if got := resp.Header.Get("Content-Encoding") == "gzip"; got != useGzip {
			t.Fatalf("gzip=%v: Content-Encoding = %q", useGzip, resp.Header.Get("Content-Encoding"))
		}
		if useGzip {
			body = []byte(gunzip(t, body))
		}
		if got := string(body); got != `{"head":true,"body":"`+want+`"}` {
			t.Fatalf("gzip=%v: body altered or truncated: got %d bytes, want %d", useGzip, len(got), len(want)+22)
		}
	}
}

// 真实链路：会话详情（整份 transcript JSON）接受 gzip 时压缩，解压后与原文一致；
// 小响应（/api/me）原样。Go 的默认客户端会自己加 Accept-Encoding 并透明解压，
// 所以其它测试不受影响——这里用关闭了自动压缩的客户端核对线上字节。
//
// 会话要够大（远超 io.Copy 的一块）：详情是流式写出的，只有多块才走到「阈值之后
// 继续写」那条路径。整份正文逐字节比对，不看「包含某段」。
func TestTranscriptDetailCompressed(t *testing.T) {
	s, ts := newTestServer(t)
	u := mustCreateUser(t, s, "carol")
	repoID := mustCreateRepo(t, s, "github.com/o/r")
	rowID := mustCreateTranscript(t, s, repoID, u.ID)
	var raw strings.Builder
	raw.WriteString(`{"v":1,"id":"tid","source":"claude-code","messages":[{"type":"user","text":"the quick brown fox jumps over the lazy dog. `)
	for raw.Len() < 200<<10 {
		raw.WriteString("pack my box with five dozen liquor jugs. ")
	}
	raw.WriteString(`"},{"type":"agent","text":"done"}]}`)
	mustStoreTranscriptJSON(t, s, rowID, u.ID, raw.String())
	token := loginAs(t, ts, u)

	for _, useGzip := range []bool{true, false} {
		hdr := map[string]string{}
		if useGzip {
			hdr["Accept-Encoding"] = "gzip"
		}
		resp, body := getWith(t, ts.URL+"/api/transcripts/"+rowID, token, hdr)
		if got := resp.Header.Get("Content-Encoding") == "gzip"; got != useGzip {
			t.Fatalf("gzip=%v: Content-Encoding = %q", useGzip, resp.Header.Get("Content-Encoding"))
		}
		wire := len(body)
		if useGzip {
			body = []byte(gunzip(t, body))
		}
		var got struct {
			Transcript json.RawMessage `json:"transcript"`
			Commits    []commitJSON    `json:"commits"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("gzip=%v: body is not valid JSON (%d bytes): %v", useGzip, len(body), err)
		}
		if string(got.Transcript) != raw.String() {
			t.Fatalf("gzip=%v: transcript altered or truncated: got %d bytes, want %d", useGzip, len(got.Transcript), raw.Len())
		}
		if len(got.Commits) != 0 {
			t.Fatalf("gzip=%v: commits = %v", useGzip, got.Commits)
		}
		if useGzip && float64(wire) > 0.25*float64(raw.Len()) {
			t.Fatalf("barely compressed: %d -> %d", raw.Len(), wire)
		}
	}

	resp, body := getWith(t, ts.URL+"/api/me", token, map[string]string{"Accept-Encoding": "gzip"})
	if resp.Header.Get("Content-Encoding") != "" || !strings.Contains(string(body), `"username":"carol"`) {
		t.Fatalf("small response must stay plain: enc=%q body=%s", resp.Header.Get("Content-Encoding"), body)
	}
}

// BenchmarkGzipTranscript：一份 4MB 左右的会话详情经压缩中间件写出的耗时与体积。
func BenchmarkGzipTranscript(b *testing.B) {
	var sb strings.Builder
	for sb.Len() < 4<<20 {
		sb.WriteString(`{"type":"agent","text":"I will update the handler in the server package. Here is the plan for the request.`)
		sb.WriteString(strconv.Itoa(sb.Len() % 997))
		sb.WriteString(`"},{"type":"tool-call","toolName":"Read","input":{"file_path":"internal/api/read_handlers.go"},"output":"func (s *Server) handleList(w http.ResponseWriter, r *http.Request) { rows, err := s.DB.List(userID) }"}
`)
	}
	body := []byte(`{"transcript":{"messages":[` + sb.String() + `]}}`)
	h := compressResponses(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	var out int
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		out = rec.Body.Len()
	}
	b.Logf("raw=%d gzip=%d ratio=%.1fx", len(body), out, float64(len(body))/float64(out))
}
