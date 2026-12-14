package api

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"lumen/internal/webdist"
)

// newStaticServer 用真实嵌入 FS 组一个最小路由（/api/* + RegisterStatic）。
func newStaticServer() http.Handler {
	r := chi.NewRouter()
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "not_found") })
	r.Route("/api", func(api chi.Router) {
		api.Get("/nonexistent", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "not_found") })
	})
	RegisterStatic(r)
	return r
}

func TestStaticRootServesIndex(t *testing.T) {
	ts := httptest.NewServer(newStaticServer())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index cache-control %q, want no-cache", cc)
	}
}

func TestStaticSPAFallback(t *testing.T) {
	ts := httptest.NewServer(newStaticServer())
	defer ts.Close()
	for _, path := range []string{"/t/some-id", "/login", "/device", "/admin"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d, want 200 fallback", path, resp.StatusCode)
		}
	}
}

func TestStaticAPIPathsNotFallenBack(t *testing.T) {
	ts := httptest.NewServer(newStaticServer())
	defer ts.Close()
	// /api 前缀由 api 路由接管，未注册的 api 路径 404，不得回 index.html
	resp, err := http.Get(ts.URL + "/api/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("status %d, want 404 (no SPA fallback under /api)", resp.StatusCode)
	}
	// 前缀穿越形态同样拒绝
	resp2, err := http.Get(ts.URL + "/..%2f..%2fetc")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode == 200 {
		t.Fatal("traversal path should not serve index")
	}
}

func TestStaticAssetCacheHeaders(t *testing.T) {
	ts := httptest.NewServer(newStaticServer())
	defer ts.Close()
	// 从嵌入 FS 找一个 assets 文件名（构建后才存在；无 assets 时跳过并提示）
	entries, err := fs.ReadDir(webdist.FS(), "assets")
	if err != nil || len(entries) == 0 {
		t.Skip("no built assets embedded — run `cd web && bun run build` for full coverage")
	}
	name := "assets/" + entries[0].Name()
	resp, err := http.Get(ts.URL + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%s: status %d", name, resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset cache-control %q, want immutable", cc)
	}
}
