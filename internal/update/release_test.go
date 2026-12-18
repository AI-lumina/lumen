package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLatestFromGitHubAPIAndChecksums(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("a", 64)
	var mu sync.Mutex
	var gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			mu.Lock()
			gotAccept = r.Header.Get("Accept")
			gotUA = r.Header.Get("User-Agent")
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": " v0.3.0 ",
				"body":     "## 更新内容\n- 自更新上线",
				"html_url": base + "/AI-lumina/lumen/releases/tag/v0.3.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.3.0-win64.zip",
						"url":                  base + "/repos/AI-lumina/lumen/releases/assets/1",
						"browser_download_url": base + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0-win64.zip",
						"size":                 123456,
					},
					{
						"name":                 "lumen-v0.3.0.sha256",
						"url":                  base + "/repos/AI-lumina/lumen/releases/assets/2",
						"browser_download_url": base + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0.sha256",
						"size":                 96,
					},
					{
						"name":                 "unlisted.bin",
						"url":                  base + "/repos/AI-lumina/lumen/releases/assets/3",
						"browser_download_url": base + "/AI-lumina/lumen/releases/download/v0.3.0/unlisted.bin",
						"size":                 42,
					},
				},
			})
		case "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0.sha256":
			_, _ = w.Write([]byte(wantHash + "  lumen-v0.3.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	mu.Lock()
	accept, ua := gotAccept, gotUA
	mu.Unlock()
	if accept != "application/vnd.github+json" || ua != "lumen-updater" {
		t.Fatalf("unexpected headers: Accept=%q User-Agent=%q", accept, ua)
	}
	if rel.Version != "0.3.0" || rel.Tag != "v0.3.0" {
		t.Fatalf("version/tag = %q/%q", rel.Version, rel.Tag)
	}
	if rel.Notes != "## 更新内容\n- 自更新上线" {
		t.Fatalf("notes = %q", rel.Notes)
	}
	if _, exists := rel.Assets["unlisted.bin"]; exists {
		t.Fatal("unlisted asset without checksum must not enter rel.Assets")
	}
	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok {
		t.Fatal("SelectAsset(windows, amd64) not found")
	}
	if a.Name != "lumen-v0.3.0-win64.zip" || a.SHA256 != wantHash || a.Size != 123456 {
		t.Fatalf("asset mismatch: %+v", a)
	}
	if a.API != srv.URL+"/repos/AI-lumina/lumen/releases/assets/1" {
		t.Fatalf("asset API mismatch: %q", a.API)
	}
}

func TestLatestFallsBackToRedirectWhenAPIRateLimited(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("b", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			w.WriteHeader(http.StatusForbidden)
		case "/AI-lumina/lumen/releases/latest":
			http.Redirect(w, r, base+"/AI-lumina/lumen/releases/tag/v0.4.0", http.StatusFound)
		case "/AI-lumina/lumen/releases/download/v0.4.0/lumen-v0.4.0.sha256":
			_, _ = w.Write([]byte(strings.ToUpper(wantHash) + " *lumen-v0.4.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest fallback: %v", err)
	}
	if rel.Version != "0.4.0" || rel.Tag != "v0.4.0" {
		t.Fatalf("version/tag = %q/%q, want 0.4.0/v0.4.0", rel.Version, rel.Tag)
	}
	if rel.URL != srv.URL+"/AI-lumina/lumen/releases/tag/v0.4.0" {
		t.Fatalf("page url = %q", rel.URL)
	}
	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok || a.SHA256 != wantHash || a.Name != "lumen-v0.4.0-win64.zip" {
		t.Fatalf("asset = %+v, ok=%v", a, ok)
	}
	wantURL := srv.URL + "/AI-lumina/lumen/releases/download/v0.4.0/lumen-v0.4.0-win64.zip"
	if a.URL != wantURL {
		t.Fatalf("asset URL = %q, want %q", a.URL, wantURL)
	}
}

func TestLatestMalformedAPIJSONFallsBackToRedirect(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("7", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{malformed json"))
		case "/AI-lumina/lumen/releases/latest":
			http.Redirect(w, r, base+"/AI-lumina/lumen/releases/tag/v0.4.1", http.StatusFound)
		case "/AI-lumina/lumen/releases/download/v0.4.1/lumen-v0.4.1.sha256":
			_, _ = w.Write([]byte(wantHash + "  lumen-v0.4.1-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest malformed JSON fallback: %v", err)
	}
	if rel.Version != "0.4.1" || rel.Tag != "v0.4.1" {
		t.Fatalf("version/tag = %q/%q, want 0.4.1/v0.4.1", rel.Version, rel.Tag)
	}
	if a, ok := rel.SelectAsset("windows", "amd64"); !ok || a.SHA256 != wantHash {
		t.Fatalf("asset = %+v, ok=%v", a, ok)
	}
}

func TestLatestFallsBackToSHA256SUMS(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("d", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.6.0",
				"html_url": base + "/AI-lumina/lumen/releases/tag/v0.6.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.6.0-win64.zip",
						"browser_download_url": base + "/AI-lumina/lumen/releases/download/v0.6.0/lumen-v0.6.0-win64.zip",
						"size":                 654321,
					},
					{
						"name":                 "SHA256SUMS",
						"browser_download_url": base + "/AI-lumina/lumen/releases/download/v0.6.0/SHA256SUMS",
						"size":                 96,
					},
				},
			})
		case "/AI-lumina/lumen/releases/download/v0.6.0/lumen-v0.6.0.sha256":
			http.NotFound(w, r)
		case "/AI-lumina/lumen/releases/download/v0.6.0/SHA256SUMS":
			_, _ = w.Write([]byte(wantHash + "  lumen-v0.6.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest SHA256SUMS fallback: %v", err)
	}
	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok || a.SHA256 != wantHash || a.Size != 654321 {
		t.Fatalf("asset = %+v, ok=%v", a, ok)
	}
}

func TestLatestRejectsMissingChecksum(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		if r.URL.Path == "/repos/AI-lumina/lumen/releases/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.5.0",
				"assets": []map[string]any{
					{"name": "lumen-v0.5.0-win64.zip", "browser_download_url": base + "/zip"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	if _, err := Latest(context.Background()); err == nil {
		t.Fatal("expected error when checksum file missing")
	}
}

func TestLatestRejectsOversizedChecksum(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	oversized := strings.Repeat("a", maxChecksumLen+16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.5.1",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.5.1.sha256",
						"browser_download_url": base + "/oversized.sha256",
					},
				},
			})
		case "/oversized.sha256":
			_, _ = w.Write([]byte(oversized))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	_, err := Latest(context.Background())
	if err == nil {
		t.Fatal("expected error when checksum file exceeds 1MB")
	}
	if !strings.Contains(err.Error(), "校验文件过大") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLatestFromCustomFeedEnv(t *testing.T) {
	wantHash := strings.Repeat("c", 64)
	t.Run("valid feed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(Release{
				Version: "v0.9.0",
				Notes:   "mock feed",
				URL:     "http://example.test/v0.9.0",
				Assets: map[string]Asset{
					"lumen-v0.9.0-win64.zip": {URL: "http://example.test/a.zip", SHA256: wantHash, Size: 100},
				},
			})
		}))
		defer srv.Close()
		t.Setenv("LUMEN_UPDATE_FEED", srv.URL)

		rel, err := Latest(context.Background())
		if err != nil {
			t.Fatalf("Latest custom feed: %v", err)
		}
		if rel.Version != "0.9.0" || rel.Tag != "v0.9.0" {
			t.Fatalf("version/tag = %q/%q", rel.Version, rel.Tag)
		}
		a, ok := rel.SelectAsset("windows", "amd64")
		if !ok || a.Name != "lumen-v0.9.0-win64.zip" || a.SHA256 != wantHash {
			t.Fatalf("asset = %+v, ok=%v", a, ok)
		}
	})

	t.Run("rejects invalid sha256", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(Release{
				Version: "0.9.0",
				Tag:     "v0.9.0",
				Assets: map[string]Asset{
					"lumen-v0.9.0-win64.zip": {URL: "http://example.test/a.zip", SHA256: "not-a-valid-sha256", Size: 100},
				},
			})
		}))
		defer srv.Close()
		t.Setenv("LUMEN_UPDATE_FEED", srv.URL)

		if _, err := Latest(context.Background()); err == nil {
			t.Fatal("expected error for invalid SHA-256 in custom feed")
		}
	})
}

func TestSelectAssetBareExeFallback(t *testing.T) {
	wantHash := strings.Repeat("e", 64)
	rel := &Release{
		Version: "0.7.0",
		Tag:     "v0.7.0",
		Assets: map[string]Asset{
			"lumen-windows-amd64.exe": {
				URL:    "https://example.test/lumen-windows-amd64.exe",
				SHA256: wantHash,
				Size:   2048,
			},
		},
	}

	a, ok := rel.SelectAsset("windows", "amd64")
	if !ok {
		t.Fatal("expected bare exe fallback match for windows/amd64")
	}
	if a.Name != "lumen-windows-amd64.exe" || a.SHA256 != wantHash {
		t.Fatalf("asset = %+v", a)
	}

	// 通用平台：zip 优先，无 zip 回退裸二进制
	relLinux := &Release{
		Version: "0.7.0",
		Tag:     "v0.7.0",
		Assets: map[string]Asset{
			"lumen-linux-amd64": {
				URL:    "https://example.test/lumen-linux-amd64",
				SHA256: wantHash,
			},
		},
	}
	la, lok := relLinux.SelectAsset("linux", "amd64")
	if !lok || la.Name != "lumen-linux-amd64" {
		t.Fatalf("linux fallback asset = %+v, ok=%v", la, lok)
	}
}

func TestParseChecksumsFiltersUnsafeNames(t *testing.T) {
	h1 := strings.Repeat("1", 64)
	h2 := strings.Repeat("2", 64)
	text := strings.Join([]string{
		h1 + "  lumen-v0.8.0-win64.zip",
		h2 + "  ../escape.zip",
		h2 + "  sub/dir.zip",
		h2 + `  sub\dir.zip`,
		h2 + "  foo..bar.zip",
		"short  badhash.zip",
		h2 + "  *lumen-linux-amd64",
	}, "\n")

	sums := parseChecksums(text)
	if len(sums) != 2 {
		t.Fatalf("got %d entries: %+v", len(sums), sums)
	}
	if sums["lumen-v0.8.0-win64.zip"] != h1 || sums["lumen-linux-amd64"] != h2 {
		t.Fatalf("unexpected sums: %+v", sums)
	}
}

func TestLatestRejectsDraftAndPrerelease(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	for _, tc := range []struct {
		name       string
		draft      bool
		prerelease bool
	}{
		{name: "draft", draft: true},
		{name: "prerelease", prerelease: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var webHit atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/AI-lumina/lumen/releases/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name":   "v0.8.0",
						"draft":      tc.draft,
						"prerelease": tc.prerelease,
					})
				case "/AI-lumina/lumen/releases/latest":
					webHit.Store(true)
					http.Redirect(w, r, "http://"+r.Host+"/AI-lumina/lumen/releases/tag/v0.8.0", http.StatusFound)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			oldAPI, oldWeb := githubAPIBase, githubWebBase
			githubAPIBase, githubWebBase = srv.URL, srv.URL
			defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

			if _, err := Latest(context.Background()); err == nil {
				t.Fatalf("expected error when release has %s=true", tc.name)
			}
			if webHit.Load() {
				t.Fatalf("expected Web 302 fallback not to be called for %s release", tc.name)
			}
		})
	}
}

func TestLatestContextCanceledSkipsFallback(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	t.Run("canceled during primary API request skips web fallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var webHit atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/AI-lumina/lumen/releases/latest":
				cancel()
				w.WriteHeader(http.StatusInternalServerError)
			case "/AI-lumina/lumen/releases/latest":
				webHit.Store(true)
				http.Redirect(w, r, "http://"+r.Host+"/AI-lumina/lumen/releases/tag/v0.8.0", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		oldAPI, oldWeb := githubAPIBase, githubWebBase
		githubAPIBase, githubWebBase = srv.URL, srv.URL
		defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

		_, err := Latest(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if webHit.Load() {
			t.Fatal("expected Web 302 fallback not to be called after ctx canceled")
		}
	})

	t.Run("canceled during checksum fetch stops immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var sha256SumsHit atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			base := "http://" + r.Host
			switch r.URL.Path {
			case "/repos/AI-lumina/lumen/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v0.8.0",
					"assets": []map[string]any{
						{
							"name":                 "lumen-v0.8.0.sha256",
							"browser_download_url": base + "/cancel-checksum",
						},
						{
							"name":                 "SHA256SUMS",
							"browser_download_url": base + "/SHA256SUMS",
						},
					},
				})
			case "/cancel-checksum":
				cancel()
				w.WriteHeader(http.StatusBadGateway)
			case "/SHA256SUMS":
				sha256SumsHit.Store(true)
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		oldAPI, oldWeb := githubAPIBase, githubWebBase
		githubAPIBase, githubWebBase = srv.URL, srv.URL
		defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

		_, err := Latest(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if sha256SumsHit.Load() {
			t.Fatal("expected SHA256SUMS fallback not to be requested after ctx canceled")
		}
	})
}

func TestLatestChecksumsFallbackToAPIAsset(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("f", 64)
	var mu sync.Mutex
	var apiAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.8.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.8.0-win64.zip",
						"browser_download_url": base + "/dl/lumen-v0.8.0-win64.zip",
					},
					{
						"name":                 "lumen-v0.8.0.sha256",
						"url":                  base + "/repos/AI-lumina/lumen/releases/assets/99",
						"browser_download_url": base + "/broken-browser-url",
					},
				},
			})
		case "/broken-browser-url":
			w.WriteHeader(http.StatusBadGateway)
		case "/repos/AI-lumina/lumen/releases/assets/99":
			mu.Lock()
			apiAccept = r.Header.Get("Accept")
			mu.Unlock()
			_, _ = w.Write([]byte(wantHash + "  lumen-v0.8.0-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest API asset checksum fallback: %v", err)
	}
	mu.Lock()
	gotAccept := apiAccept
	mu.Unlock()
	if gotAccept != "application/octet-stream" {
		t.Fatalf("expected Accept=application/octet-stream, got %q", gotAccept)
	}
	if a, ok := rel.SelectAsset("windows", "amd64"); !ok || a.SHA256 != wantHash {
		t.Fatalf("asset = %+v, ok=%v", a, ok)
	}
}

func TestRepoAndEnvOverride(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")
	if got := Repo(); got != DefaultRepo {
		t.Fatalf("default Repo() = %q, want %q", got, DefaultRepo)
	}

	t.Setenv("LUMEN_UPDATE_REPO", "  /acme/custom-lumen/ \t ")
	if got := Repo(); got != "acme/custom-lumen" {
		t.Fatalf("overridden Repo() = %q, want acme/custom-lumen", got)
	}

	wantHash := strings.Repeat("9", 64)
	var mu sync.Mutex
	var requestedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/repos/acme/custom-lumen/releases/latest":
			mu.Lock()
			requestedPath = r.URL.Path
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.3",
				"html_url": base + "/acme/custom-lumen/releases/tag/v1.2.3",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v1.2.3-win64.zip",
						"browser_download_url": base + "/acme/custom-lumen/releases/download/v1.2.3/lumen-v1.2.3-win64.zip",
					},
					{
						"name":                 "lumen-v1.2.3.sha256",
						"browser_download_url": base + "/acme/custom-lumen/releases/download/v1.2.3/lumen-v1.2.3.sha256",
					},
				},
			})
		case "/acme/custom-lumen/releases/download/v1.2.3/lumen-v1.2.3.sha256":
			_, _ = w.Write([]byte(wantHash + "  lumen-v1.2.3-win64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldAPI, oldWeb := githubAPIBase, githubWebBase
	githubAPIBase, githubWebBase = srv.URL, srv.URL
	defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest with custom repo: %v", err)
	}
	mu.Lock()
	gotPath := requestedPath
	mu.Unlock()
	if gotPath != "/repos/acme/custom-lumen/releases/latest" {
		t.Fatalf("requestedPath = %q", gotPath)
	}
	if rel.Version != "1.2.3" {
		t.Fatalf("version = %q, want 1.2.3", rel.Version)
	}
}

func TestLatestRejectsEmptyOrInvalidChecksum(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	badHash := strings.Repeat("a", 64)
	cases := []struct {
		name string
		body string
	}{
		{name: "empty body", body: "   \n\t\n"},
		{name: "all invalid lines", body: strings.Join([]string{
			"# comment line",
			"not-a-hash  lumen-v0.5.0-win64.zip",
			badHash + "  ../escape.zip",
			badHash + "  dir/file.zip",
			badHash + `  dir\file.zip`,
		}, "\n")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := "http://" + r.Host
				switch r.URL.Path {
				case "/repos/AI-lumina/lumen/releases/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v0.5.0",
						"assets": []map[string]any{
							{
								"name":                 "lumen-v0.5.0.sha256",
								"browser_download_url": base + "/lumen-v0.5.0.sha256",
							},
						},
					})
				case "/lumen-v0.5.0.sha256":
					_, _ = w.Write([]byte(tc.body))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			oldAPI, oldWeb := githubAPIBase, githubWebBase
			githubAPIBase, githubWebBase = srv.URL, srv.URL
			defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

			if _, err := Latest(context.Background()); err == nil {
				t.Fatalf("expected error for %s checksum response", tc.name)
			}
		})
	}
}

func TestSelectAssetPriorityAndCurrentAsset(t *testing.T) {
	hZip := strings.Repeat("1", 64)
	hExe := strings.Repeat("2", 64)
	hCur := strings.Repeat("3", 64)

	currentName := fmt.Sprintf("lumen-v0.7.0-%s-%s.zip", runtime.GOOS, runtime.GOARCH)
	rel := &Release{
		Version: "0.7.0",
		Tag:     "v0.7.0",
		Assets: map[string]Asset{
			"lumen-v0.7.0-win64.zip": {
				URL:    "https://example.test/lumen-v0.7.0-win64.zip",
				SHA256: hZip,
			},
			"lumen-windows-amd64.exe": {
				URL:    "https://example.test/lumen-windows-amd64.exe",
				SHA256: hExe,
			},
			currentName: {
				URL:    "https://example.test/" + currentName,
				SHA256: hCur,
			},
		},
	}

	// windows/amd64 并存时优先命中 lumen-<tag>-win64.zip
	winAsset, ok := rel.SelectAsset("windows", "amd64")
	if !ok {
		t.Fatal("SelectAsset(windows, amd64) not found")
	}
	if winAsset.Name != "lumen-v0.7.0-win64.zip" || winAsset.SHA256 != hZip {
		t.Fatalf("expected win64.zip priority, got %+v", winAsset)
	}

	// CurrentAsset 委托 SelectAsset(runtime.GOOS, runtime.GOARCH)
	curAsset, ok := rel.CurrentAsset()
	wantAsset, wantOK := rel.SelectAsset(runtime.GOOS, runtime.GOARCH)
	if !ok || !wantOK || curAsset != wantAsset || curAsset.Name == "" {
		t.Fatalf("CurrentAsset() = (%+v, %v), want (%+v, %v)", curAsset, ok, wantAsset, wantOK)
	}

	var nilRel *Release
	if _, ok := nilRel.CurrentAsset(); ok {
		t.Fatal("expected false for nil Release CurrentAsset")
	}
}

func TestReleaseVerify(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	cases := []struct {
		name    string
		rel     *Release
		wantErr bool
	}{
		{
			name:    "nil release",
			rel:     nil,
			wantErr: true,
		},
		{
			name: "invalid version",
			rel: &Release{
				Version: "not-a-semver",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "https://example.test/a.zip", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "empty assets",
			rel: &Release{
				Version: "0.3.0",
				Assets:  map[string]Asset{},
			},
			wantErr: true,
		},
		{
			name: "unsafe asset map key",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"../escape.zip": {URL: "https://example.test/a.zip", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "unsafe asset name field",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {Name: "../evil.zip", URL: "https://example.test/a.zip", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "invalid sha256",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "https://example.test/a.zip", SHA256: "xyz"},
				},
			},
			wantErr: true,
		},
		{
			name: "empty url",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "   ", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "non-http file url",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "file:///etc/passwd", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "missing hostname url",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "https:///a.zip", SHA256: validHash},
				},
			},
			wantErr: true,
		},
		{
			name: "valid release normalizes name sha256 and url",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "  https://example.test/a.zip  ", SHA256: strings.ToUpper(validHash)},
				},
			},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.rel.verify()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected verify error for %s", tc.name)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected verify error: %v", err)
			}
			a := tc.rel.Assets["lumen-v0.3.0-win64.zip"]
			if a.Name != "lumen-v0.3.0-win64.zip" || a.SHA256 != validHash || a.URL != "https://example.test/a.zip" {
				t.Fatalf("verify did not normalize asset: %+v", a)
			}
		})
	}
}

func TestLatestRedactsProxyCredentials(t *testing.T) {
	t.Run("context WithProxy invalid percent password", func(t *testing.T) {
		t.Setenv("LUMEN_UPDATE_FEED", "")
		t.Setenv("LUMEN_UPDATE_REPO", "")

		oldAPI, oldWeb := githubAPIBase, githubWebBase
		githubAPIBase, githubWebBase = "https://update.example.invalid", "https://update.example.invalid"
		defer func() { githubAPIBase, githubWebBase = oldAPI, oldWeb }()

		ctx := WithProxy(context.Background(), "http://alice:sec%ret@127.0.0.1:7890")
		_, err := Latest(ctx)
		if err == nil {
			t.Fatal("expected error for invalid proxy credentials")
		}
		msg := err.Error()
		if strings.Contains(msg, "sec%ret") || strings.Contains(msg, "alice") {
			t.Fatalf("Latest leaked context proxy credentials: %q", msg)
		}
		if !strings.Contains(msg, "***@127.0.0.1:7890") {
			t.Fatalf("expected redacted proxy marker in %q", msg)
		}
	})

	t.Run("env HTTPS_PROXY credentials redacted and error chain preserved", func(t *testing.T) {
		t.Setenv("LUMEN_UPDATE_FEED", "https://update.example.invalid/feed.json")
		t.Setenv("LUMEN_UPDATE_REPO", "")
		t.Setenv("HTTPS_PROXY", "http://bob:envsecret@127.0.0.1:7890")

		sentinel := errors.New("proxyconnect tcp: http://bob:envsecret@127.0.0.1:7890: connection refused")
		origProxy := sharedTransport.h2.Proxy
		sharedTransport.h2.Proxy = func(req *http.Request) (*url.URL, error) {
			return nil, sentinel
		}
		defer func() { sharedTransport.h2.Proxy = origProxy }()

		_, err := Latest(context.Background())
		if err == nil {
			t.Fatal("expected error when HTTPS_PROXY fails")
		}
		msg := err.Error()
		if strings.Contains(msg, "envsecret") || strings.Contains(msg, "bob") {
			t.Fatalf("Latest leaked HTTPS_PROXY credentials: %q", msg)
		}
		if !strings.Contains(msg, "***@127.0.0.1:7890") {
			t.Fatalf("expected redacted proxy marker in %q", msg)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected errors.Is to unwrap sentinel through redacted error, got %v", err)
		}
	})

	t.Run("env HTTPS_PROXY invalid percent password", func(t *testing.T) {
		t.Setenv("LUMEN_UPDATE_FEED", "https://update.example.invalid/feed.json")
		t.Setenv("LUMEN_UPDATE_REPO", "")
		t.Setenv("HTTPS_PROXY", "http://bob:env%secret@127.0.0.1:7890")

		origProxy := sharedTransport.h2.Proxy
		sharedTransport.h2.Proxy = func(req *http.Request) (*url.URL, error) {
			return url.Parse("http://bob:env%secret@127.0.0.1:7890")
		}
		defer func() { sharedTransport.h2.Proxy = origProxy }()

		_, err := Latest(context.Background())
		if err == nil {
			t.Fatal("expected error for malformed HTTPS_PROXY")
		}
		msg := err.Error()
		if strings.Contains(msg, "env%secret") || strings.Contains(msg, "bob") {
			t.Fatalf("Latest leaked malformed HTTPS_PROXY credentials: %q", msg)
		}
		if !strings.Contains(msg, "***@127.0.0.1:7890") {
			t.Fatalf("expected redacted proxy marker in %q", msg)
		}
	})
}

func TestSelectAssetDarwinUniversalPreferred(t *testing.T) {
	hash := strings.Repeat("b", 64)
	rel := &Release{
		Version: "0.4.0",
		Tag:     "v0.4.0",
		Assets: map[string]Asset{
			"lumen-v0.4.0-darwin-universal.zip": {URL: "https://example.com/u.zip", SHA256: hash},
			"lumen-v0.4.0-darwin-arm64.zip":     {URL: "https://example.com/arm64.zip", SHA256: hash},
			"lumen-v0.4.0-darwin-amd64.zip":     {URL: "https://example.com/amd64.zip", SHA256: hash},
		},
	}

	for _, arch := range []string{"arm64", "amd64"} {
		a, ok := rel.SelectAsset("darwin", arch)
		if !ok {
			t.Fatalf("SelectAsset(darwin, %s) not found", arch)
		}
		if a.Name != "lumen-v0.4.0-darwin-universal.zip" {
			t.Fatalf("SelectAsset(darwin, %s) = %q, want universal zip", arch, a.Name)
		}
	}

	// 无 universal 资产时自动回退到单架构 zip
	delete(rel.Assets, "lumen-v0.4.0-darwin-universal.zip")
	a, ok := rel.SelectAsset("darwin", "arm64")
	if !ok || a.Name != "lumen-v0.4.0-darwin-arm64.zip" {
		t.Fatalf("fallback arm64 got (%+v, %v)", a, ok)
	}
}
