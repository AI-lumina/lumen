package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestLatestFromGitHubAPIAndChecksums(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("a", 64)
	var gotAccept, gotUA string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			gotAccept = r.Header.Get("Accept")
			gotUA = r.Header.Get("User-Agent")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.0",
				"body":     "## 更新内容\n- 自更新上线",
				"html_url": srv.URL + "/AI-lumina/lumen/releases/tag/v0.3.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.3.0-win64.zip",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/1",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0-win64.zip",
						"size":                 123456,
					},
					{
						"name":                 "lumen-v0.3.0.sha256",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/2",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0.sha256",
						"size":                 96,
					},
					{
						"name":                 "unlisted.bin",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/3",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.3.0/unlisted.bin",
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
	if gotAccept != "application/vnd.github+json" || gotUA != "lumen-updater" {
		t.Fatalf("unexpected headers: Accept=%q User-Agent=%q", gotAccept, gotUA)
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
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			w.WriteHeader(http.StatusForbidden)
		case "/AI-lumina/lumen/releases/latest":
			http.Redirect(w, r, srv.URL+"/AI-lumina/lumen/releases/tag/v0.4.0", http.StatusFound)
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

func TestLatestFallsBackToSHA256SUMS(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("d", 64)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.6.0",
				"html_url": srv.URL + "/AI-lumina/lumen/releases/tag/v0.6.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.6.0-win64.zip",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.6.0/lumen-v0.6.0-win64.zip",
						"size":                 654321,
					},
					{
						"name":                 "SHA256SUMS",
						"browser_download_url": srv.URL + "/AI-lumina/lumen/releases/download/v0.6.0/SHA256SUMS",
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

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/AI-lumina/lumen/releases/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.5.0",
				"assets": []map[string]any{
					{"name": "lumen-v0.5.0-win64.zip", "browser_download_url": srv.URL + "/zip"},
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
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/repos/AI-lumina/lumen/releases/latest" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name":   "v0.8.0",
						"draft":      tc.draft,
						"prerelease": tc.prerelease,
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
				t.Fatalf("expected error when release has %s=true", tc.name)
			}
		})
	}
}

func TestLatestChecksumsFallbackToAPIAsset(t *testing.T) {
	t.Setenv("LUMEN_UPDATE_FEED", "")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	wantHash := strings.Repeat("f", 64)
	var apiAccept string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/AI-lumina/lumen/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.8.0",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v0.8.0-win64.zip",
						"browser_download_url": srv.URL + "/dl/lumen-v0.8.0-win64.zip",
					},
					{
						"name":                 "lumen-v0.8.0.sha256",
						"url":                  srv.URL + "/repos/AI-lumina/lumen/releases/assets/99",
						"browser_download_url": srv.URL + "/broken-browser-url",
					},
				},
			})
		case "/broken-browser-url":
			w.WriteHeader(http.StatusBadGateway)
		case "/repos/AI-lumina/lumen/releases/assets/99":
			apiAccept = r.Header.Get("Accept")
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
	if apiAccept != "application/octet-stream" {
		t.Fatalf("expected Accept=application/octet-stream, got %q", apiAccept)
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

	t.Setenv("LUMEN_UPDATE_REPO", "  acme/custom-lumen \t ")
	if got := Repo(); got != "acme/custom-lumen" {
		t.Fatalf("overridden Repo() = %q, want acme/custom-lumen", got)
	}

	wantHash := strings.Repeat("9", 64)
	var requestedPath string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/custom-lumen/releases/latest":
			requestedPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.3",
				"html_url": srv.URL + "/acme/custom-lumen/releases/tag/v1.2.3",
				"assets": []map[string]any{
					{
						"name":                 "lumen-v1.2.3-win64.zip",
						"browser_download_url": srv.URL + "/acme/custom-lumen/releases/download/v1.2.3/lumen-v1.2.3-win64.zip",
					},
					{
						"name":                 "lumen-v1.2.3.sha256",
						"browser_download_url": srv.URL + "/acme/custom-lumen/releases/download/v1.2.3/lumen-v1.2.3.sha256",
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
	if requestedPath != "/repos/acme/custom-lumen/releases/latest" {
		t.Fatalf("requestedPath = %q", requestedPath)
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
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/AI-lumina/lumen/releases/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v0.5.0",
						"assets": []map[string]any{
							{
								"name":                 "lumen-v0.5.0.sha256",
								"browser_download_url": srv.URL + "/lumen-v0.5.0.sha256",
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
			name: "valid release normalizes name and sha256",
			rel: &Release{
				Version: "0.3.0",
				Assets: map[string]Asset{
					"lumen-v0.3.0-win64.zip": {URL: "https://example.test/a.zip", SHA256: strings.ToUpper(validHash)},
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
			if a.Name != "lumen-v0.3.0-win64.zip" || a.SHA256 != validHash {
				t.Fatalf("verify did not normalize asset: %+v", a)
			}
		})
	}
}
