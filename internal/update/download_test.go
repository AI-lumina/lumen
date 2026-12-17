package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// makeTestZip 按字典序把 entries 打包成 zip 字节，供下载、安装与端到端测试复用。
func makeTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close test zip: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func useFastRetries(t *testing.T, waits []time.Duration) {
	t.Helper()
	orig := retryWaits
	retryWaits = waits
	t.Cleanup(func() { retryWaits = orig })
}

func TestDownloadResumesAfterMidStreamDrop(t *testing.T) {
	useFastRetries(t, []time.Duration{10 * time.Millisecond, 20 * time.Millisecond})

	payload := bytes.Repeat([]byte("lumen-resume-chunk-0123456789abcdef\n"), 2048)
	half := len(payload) / 2
	wantHash := sha256Hex(payload)

	var calls atomic.Int32
	var mu sync.Mutex
	var gotRange string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(payload))
			_, _ = rw.Write(payload[:half])
			_ = rw.Flush()
			_ = conn.Close()
			return
		}

		rng := r.Header.Get("Range")
		mu.Lock()
		gotRange = rng
		mu.Unlock()

		wantRng := fmt.Sprintf("bytes=%d-", half)
		if rng != wantRng {
			http.Error(w, fmt.Sprintf("unexpected range %q", rng), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(payload)-1, len(payload)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)-half))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[half:])
	}))
	defer srv.Close()

	var progMu sync.Mutex
	var lastDone, lastTotal int64
	var progCount int
	var steps []string

	ctx := WithProgress(context.Background(), func(done, total int64) {
		progMu.Lock()
		lastDone = done
		lastTotal = total
		progCount++
		progMu.Unlock()
	})
	ctx = WithStep(ctx, func(step string) {
		progMu.Lock()
		steps = append(steps, step)
		progMu.Unlock()
	})

	dst := filepath.Join(t.TempDir(), "lumen.zip")
	a := Asset{
		Name:   "lumen.zip",
		URL:    srv.URL + "/lumen.zip",
		Size:   int64(len(payload)),
		SHA256: wantHash,
	}

	if err := downloadFile(ctx, a, dst); err != nil {
		t.Fatalf("downloadFile failed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
	mu.Lock()
	rng := gotRange
	mu.Unlock()
	if want := fmt.Sprintf("bytes=%d-", half); rng != want {
		t.Fatalf("Range header = %q, want %q", rng, want)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: got %d bytes, want %d", len(got), len(payload))
	}

	progMu.Lock()
	defer progMu.Unlock()
	if progCount == 0 || lastDone != int64(len(payload)) || lastTotal != int64(len(payload)) {
		t.Fatalf("progress = (count=%d, done=%d, total=%d), want done=total=%d", progCount, lastDone, lastTotal, len(payload))
	}
	joined := strings.Join(steps, ",")
	for _, wantStep := range []string{StepDownload, StepRetry, StepVerify} {
		if !strings.Contains(joined, wantStep) {
			t.Fatalf("steps %v missing %q", steps, wantStep)
		}
	}
}

func TestDownloadHandles416ByRestartingWhole(t *testing.T) {
	useFastRetries(t, []time.Duration{10 * time.Millisecond})

	payload := bytes.Repeat([]byte("lumen-416-restart-body\n"), 512)
	half := len(payload) / 2
	wantHash := sha256Hex(payload)

	t.Run("via_downloadFile_after_partial", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			switch n {
			case 1:
				hj, ok := w.(http.Hijacker)
				if !ok {
					http.Error(w, "no hijack", http.StatusInternalServerError)
					return
				}
				conn, rw, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(payload))
				_, _ = rw.Write(payload[:half])
				_ = rw.Flush()
				_ = conn.Close()
			case 2:
				if r.Header.Get("Range") == "" {
					http.Error(w, "expected Range header", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			case 3:
				if r.Header.Get("Range") != "" {
					http.Error(w, "expected no Range after 416 restart", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			default:
				http.Error(w, "too many requests", http.StatusInternalServerError)
			}
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "lumen.zip")
		a := Asset{
			Name:   "lumen.zip",
			URL:    srv.URL + "/lumen.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := downloadFile(context.Background(), a, dst); err != nil {
			t.Fatalf("downloadFile failed: %v", err)
		}
		if calls.Load() != 3 {
			t.Fatalf("calls = %d, want 3", calls.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(got))
		}
	})

	t.Run("via_fetchOnce_with_preexisting_partial", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n == 1 {
				if r.Header.Get("Range") == "" {
					http.Error(w, "expected Range", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if r.Header.Get("Range") != "" {
				http.Error(w, "unexpected Range after 416", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "stale.zip")
		if err := os.WriteFile(dst, []byte("stale-partial-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := Asset{
			Name:   "stale.zip",
			URL:    srv.URL + "/stale.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := fetchOnce(context.Background(), fileClient(), a.URL, a, dst, ""); err != nil {
			t.Fatalf("fetchOnce failed: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", calls.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(got))
		}
	})

	t.Run("bad_206_content_range_restarts_whole", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n == 1 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload)
				return
			}
			if r.Header.Get("Range") != "" {
				http.Error(w, "unexpected Range after bad 206 restart", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "bad206.zip")
		if err := os.WriteFile(dst, payload[:16], 0o644); err != nil {
			t.Fatal(err)
		}
		a := Asset{
			Name:   "bad206.zip",
			URL:    srv.URL + "/bad206.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := fetchOnce(context.Background(), fileClient(), a.URL, a, dst, ""); err != nil {
			t.Fatalf("fetchOnce failed: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", calls.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(got))
		}
	})

	t.Run("existing_complete_valid_file_skips_http", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "done.zip")
		if err := os.WriteFile(dst, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		a := Asset{
			Name:   "done.zip",
			URL:    srv.URL + "/done.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := fetchOnce(context.Background(), fileClient(), a.URL, a, dst, ""); err != nil {
			t.Fatalf("fetchOnce on valid complete file failed: %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls for valid complete file, got %d", calls.Load())
		}
	})

	t.Run("restart_removes_stale_file_before_retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			switch n {
			case 1:
				if r.Header.Get("Range") == "" {
					http.Error(w, "expected Range", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			case 2:
				if r.Header.Get("Range") != "" {
					http.Error(w, "unexpected Range on restart", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				http.Error(w, "unexpected call", http.StatusInternalServerError)
			}
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "stale-clean.zip")
		if err := os.WriteFile(dst, []byte("stale-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := Asset{
			Name:   "stale-clean.zip",
			URL:    srv.URL + "/stale-clean.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		err := fetchOnce(context.Background(), fileClient(), a.URL, a, dst, "")
		if !Network(err) {
			t.Fatalf("expected Network error after 503, got %v", err)
		}
		if _, statErr := os.Stat(dst); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("stale file should be removed on restart, stat err = %v", statErr)
		}
	})
}

func TestDownloadStallTriggersRetry(t *testing.T) {
	useFastRetries(t, []time.Duration{10 * time.Millisecond, 20 * time.Millisecond})
	origStall := stallAfter
	stallAfter = 120 * time.Millisecond
	t.Cleanup(func() { stallAfter = origStall })

	payload := bytes.Repeat([]byte("lumen-stall-recovery-payload\n"), 512)
	wantHash := sha256Hex(payload)

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:64])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			// 保持连接打开但不发数据，等待客户端 stall 取消。
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		if r.Header.Get("Range") == "bytes=64-" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 64-%d/%d", len(payload)-1, len(payload)))
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)-64))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[64:])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "stalled.zip")
	a := Asset{
		Name:   "stalled.zip",
		URL:    srv.URL + "/stalled.zip",
		Size:   int64(len(payload)),
		SHA256: wantHash,
	}

	if err := downloadFile(context.Background(), a, dst); err != nil {
		t.Fatalf("downloadFile failed after stall: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("content mismatch after stall recovery: err=%v len=%d", err, len(got))
	}
}

func TestDownloadMirrorFailureFallsBackToDirect(t *testing.T) {
	useFastRetries(t, []time.Duration{5 * time.Millisecond})

	payload := []byte("real-github-release-binary-payload")
	wantHash := sha256Hex(payload)

	t.Run("mirror_http_error_falls_back", func(t *testing.T) {
		var mu sync.Mutex
		var hosts []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hosts = append(hosts, r.Host)
			mu.Unlock()

			switch r.Host {
			case "mirror.test":
				w.WriteHeader(http.StatusBadGateway)
			case "github.com":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			default:
				http.Error(w, "unexpected host "+r.Host, http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ctx := WithMirror(WithProxy(context.Background(), srv.URL), "http://mirror.test")
		dst := filepath.Join(t.TempDir(), "fallback.zip")
		a := Asset{
			Name:   "fallback.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/fallback.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := downloadFile(ctx, a, dst); err != nil {
			t.Fatalf("downloadFile should fall back to direct: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("content mismatch: err=%v got=%q", err, string(got))
		}
		mu.Lock()
		seen := append([]string(nil), hosts...)
		mu.Unlock()
		if len(seen) < 2 || seen[0] != "mirror.test" || seen[len(seen)-1] != "github.com" {
			t.Fatalf("unexpected route order: %v", seen)
		}
	})

	t.Run("mirror_bad_checksum_falls_back", func(t *testing.T) {
		var mirrorHits, directHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Host {
			case "mirror.test":
				mirrorHits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("tampered-mirror-response-page-xxxx"))
			case "github.com":
				directHits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			default:
				http.Error(w, "unexpected host", http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ctx := WithMirror(WithProxy(context.Background(), srv.URL), "http://mirror.test")
		dst := filepath.Join(t.TempDir(), "fallback-sha.zip")
		a := Asset{
			Name:   "fallback-sha.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/fallback-sha.zip",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := downloadFile(ctx, a, dst); err != nil {
			t.Fatalf("downloadFile should fall back after mirror bad checksum: %v", err)
		}
		if mirrorHits.Load() != 1 || directHits.Load() != 1 {
			t.Fatalf("hits mirror=%d direct=%d, want 1 and 1", mirrorHits.Load(), directHits.Load())
		}
	})

	t.Run("direct_failure_falls_back_to_api_route", func(t *testing.T) {
		var mu sync.Mutex
		var apiAccept string
		var directHits, apiHits atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/direct/file.zip":
				directHits.Add(1)
				w.WriteHeader(http.StatusNotFound)
			case "/api/assets/123":
				apiHits.Add(1)
				mu.Lock()
				apiAccept = r.Header.Get("Accept")
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "api-fallback.zip")
		a := Asset{
			Name:   "api-fallback.zip",
			URL:    srv.URL + "/direct/file.zip",
			API:    srv.URL + "/api/assets/123",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := downloadFile(context.Background(), a, dst); err != nil {
			t.Fatalf("downloadFile should fall back to API route: %v", err)
		}
		if directHits.Load() != 1 || apiHits.Load() != 1 {
			t.Fatalf("hits direct=%d api=%d, want 1 and 1", directHits.Load(), apiHits.Load())
		}
		mu.Lock()
		accept := apiAccept
		mu.Unlock()
		if accept != "application/octet-stream" {
			t.Fatalf("API Accept header = %q, want application/octet-stream", accept)
		}
	})

	t.Run("mirror_and_direct_failure_falls_back_to_api_route", func(t *testing.T) {
		var mu sync.Mutex
		var hosts []string
		var apiAccept string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hosts = append(hosts, r.Host)
			mu.Unlock()

			switch r.Host {
			case "mirror.test":
				w.WriteHeader(http.StatusNotFound)
			case "github.com":
				w.WriteHeader(http.StatusNotFound)
			case "api.github.com":
				mu.Lock()
				apiAccept = r.Header.Get("Accept")
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			default:
				http.Error(w, "unexpected host "+r.Host, http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ctx := WithMirror(WithProxy(context.Background(), srv.URL), "http://mirror.test")
		dst := filepath.Join(t.TempDir(), "three-tier.zip")
		a := Asset{
			Name:   "three-tier.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/three-tier.zip",
			API:    "http://api.github.com/repos/AI-lumina/lumen/releases/assets/42",
			Size:   int64(len(payload)),
			SHA256: wantHash,
		}
		if err := downloadFile(ctx, a, dst); err != nil {
			t.Fatalf("downloadFile should fall back mirror -> direct -> API: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("content mismatch: err=%v got=%q", err, string(got))
		}
		mu.Lock()
		seen := append([]string(nil), hosts...)
		accept := apiAccept
		mu.Unlock()
		if want := []string{"mirror.test", "github.com", "api.github.com"}; strings.Join(seen, ",") != strings.Join(want, ",") {
			t.Fatalf("route order = %v, want %v", seen, want)
		}
		if accept != "application/octet-stream" {
			t.Fatalf("API Accept header = %q, want application/octet-stream", accept)
		}
	})
}

func TestDownloadRejectsBadChecksum(t *testing.T) {
	useFastRetries(t, []time.Duration{5 * time.Millisecond})

	good := []byte("expected-good-release-content")
	bad := []byte("tampered-evil-release-content")

	var badCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bad)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "bad.zip")
	a := Asset{
		Name:   "bad.zip",
		URL:    srv.URL + "/bad.zip",
		Size:   int64(len(good)),
		SHA256: sha256Hex(good),
	}
	err := downloadFile(context.Background(), a, dst)
	if err == nil {
		t.Fatal("expected checksum mismatch error, got nil")
	}
	if Network(err) {
		t.Fatalf("checksum mismatch should not be Network error: %v", err)
	}
	if _, statErr := os.Stat(dst); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("bad checksum file should be removed, stat err = %v", statErr)
	}

	// 缺少合法 SHA-256 时直接拒绝且不发任何网络请求。
	var invalidCalls atomic.Int32
	invalidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		invalidCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer invalidSrv.Close()

	invalidAsset := Asset{Name: "x.zip", URL: invalidSrv.URL + "/x.zip", SHA256: "not-a-sha"}
	if err := downloadFile(context.Background(), invalidAsset, dst); err == nil {
		t.Fatal("expected invalid sha256 error")
	}
	if got := invalidCalls.Load(); got != 0 {
		t.Fatalf("invalid sha256 should send 0 HTTP requests, got %d", got)
	}
}

func TestDownloadRedactsCredentialsInErrors(t *testing.T) {
	useFastRetries(t, nil)

	t.Run("proxy_credentials_redacted", func(t *testing.T) {
		ctx := WithProxy(context.Background(), "http://alice:proxysecret@127.0.0.1:1")
		dst := filepath.Join(t.TempDir(), "proxy.zip")
		a := Asset{
			Name:   "proxy.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/proxy.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := downloadFile(ctx, a, dst)
		if err == nil {
			t.Fatal("expected error for unreachable proxy")
		}
		if !Network(err) {
			t.Fatalf("expected Network error, got %v", err)
		}
		msg := err.Error()
		if strings.Contains(msg, "proxysecret") || strings.Contains(msg, "alice") {
			t.Fatalf("error leaked proxy credentials: %q", msg)
		}
	})

	t.Run("proxy_url_in_transport_err_redacted", func(t *testing.T) {
		ctx := WithProxy(context.Background(), "http://alice:proxysecret@127.0.0.1:7890")
		c := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("proxyconnect tcp: http://alice:proxysecret@127.0.0.1:7890: refused")
			}),
		}
		dst := filepath.Join(t.TempDir(), "proxy-rt.zip")
		a := Asset{
			Name:   "proxy-rt.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/proxy-rt.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := fetchOnce(ctx, c, a.URL, a, dst, "")
		if !Network(err) {
			t.Fatalf("expected Network error, got %v", err)
		}
		msg := err.Error()
		if strings.Contains(msg, "proxysecret") || strings.Contains(msg, "alice") {
			t.Fatalf("transport error leaked proxy credentials: %q", msg)
		}
		if !strings.Contains(msg, "***@127.0.0.1:7890") {
			t.Fatalf("expected redacted proxy marker in %q", msg)
		}
	})

	t.Run("mirror_credentials_redacted", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		ctx := WithMirror(WithProxy(context.Background(), srv.URL), "http://bob:mirrorsecret@mirror.test")
		dst := filepath.Join(t.TempDir(), "mirror.zip")
		a := Asset{
			Name:   "mirror.zip",
			URL:    "http://github.com/AI-lumina/lumen/releases/download/v0.3.0/mirror.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := downloadFile(ctx, a, dst)
		if err == nil {
			t.Fatal("expected 404 error")
		}
		if m := MirrorOf(err); strings.Contains(m, "mirrorsecret") || strings.Contains(m, "bob") {
			t.Fatalf("MirrorOf leaked mirror credentials: %q", m)
		}
		if msg := err.Error(); strings.Contains(msg, "mirrorsecret") || strings.Contains(msg, "bob") {
			t.Fatalf("error leaked mirror credentials: %q", msg)
		}
	})
}

func TestDownloadPropagatesContextCanceled(t *testing.T) {
	useFastRetries(t, []time.Duration{5 * time.Millisecond})

	t.Run("canceled_during_503_response", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cancel()
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		dst := filepath.Join(t.TempDir(), "cancel-503.zip")
		a := Asset{
			Name:   "cancel-503.zip",
			URL:    srv.URL + "/cancel-503.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := downloadFile(ctx, a, dst)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("already_canceled_sends_zero_requests", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		dst := filepath.Join(t.TempDir(), "pre-canceled.zip")
		a := Asset{
			Name:   "pre-canceled.zip",
			URL:    srv.URL + "/pre-canceled.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := downloadFile(ctx, a, dst)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 requests on canceled ctx, got %d", calls.Load())
		}
	})

	t.Run("canceled_when_503_status_returned", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				cancel()
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Status:     "503 Service Unavailable",
					Header:     make(http.Header),
					Body:       http.NoBody,
				}, nil
			}),
		}
		dst := filepath.Join(t.TempDir(), "cancel-503-rt.zip")
		a := Asset{
			Name:   "cancel-503-rt.zip",
			URL:    "http://example.invalid/a.zip",
			SHA256: sha256Hex([]byte("x")),
		}
		err := fetchOnce(ctx, c, a.URL, a, dst, "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("503 branch swallowed context.Canceled, got: %v", err)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestExtractExeFromZip(t *testing.T) {
	t.Run("extracts_target_only", func(t *testing.T) {
		dir := t.TempDir()
		exeBytes := []byte("MZ-fake-lumen-binary")
		zipBytes := makeTestZip(t, map[string][]byte{
			"lumen-v0.3.0/lumen.exe":     exeBytes,
			"lumen-v0.3.0/defaults.json": []byte(`{"server_url":"https://example.com"}`),
		})
		zp := filepath.Join(dir, "pkg.zip")
		if err := os.WriteFile(zp, zipBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "out", "lumen.exe")
		if err := extractExeFromZip(zp, "lumen.exe", dst); err != nil {
			t.Fatalf("extractExeFromZip failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, exeBytes) {
			t.Fatalf("extracted content mismatch: err=%v got=%q", err, string(got))
		}
		if _, err := os.Stat(filepath.Join(dir, "out", "defaults.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("defaults.json should not be extracted, err=%v", err)
		}
	})

	t.Run("missing_target_errors", func(t *testing.T) {
		dir := t.TempDir()
		zp := filepath.Join(dir, "no-exe.zip")
		if err := os.WriteFile(zp, makeTestZip(t, map[string][]byte{
			"defaults.json": []byte(`{}`),
		}), 0o644); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "lumen.exe")
		if err := extractExeFromZip(zp, "lumen.exe", dst); err == nil {
			t.Fatal("expected error when target exe missing")
		}
	})

	t.Run("rejects_path_traversal", func(t *testing.T) {
		for _, entries := range []map[string][]byte{
			{"../lumen.exe": []byte("evil")},
			{"a/lumen.exe": []byte("ok"), "z/../evil": []byte("evil")},
		} {
			dir := t.TempDir()
			zp := filepath.Join(dir, "evil.zip")
			if err := os.WriteFile(zp, makeTestZip(t, entries), 0o644); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, "lumen.exe")
			if err := extractExeFromZip(zp, "lumen.exe", dst); err == nil {
				t.Fatalf("expected path traversal rejected for %v", entries)
			}
			if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dst should not exist after rejected traversal, err=%v", err)
			}
		}
	})

	t.Run("ignores_symlink_entry", func(t *testing.T) {
		dir := t.TempDir()
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		hdr := &zip.FileHeader{Name: "lumen.exe"}
		hdr.SetMode(fs.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("/etc/passwd"))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		zp := filepath.Join(dir, "sym.zip")
		if err := os.WriteFile(zp, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "lumen.exe")
		if err := extractExeFromZip(zp, "lumen.exe", dst); err == nil {
			t.Fatal("expected symlink entry ignored and target not found")
		}
	})

	t.Run("rejects_dot_want_name", func(t *testing.T) {
		dir := t.TempDir()
		zp := filepath.Join(dir, "pkg.zip")
		if err := os.WriteFile(zp, makeTestZip(t, map[string][]byte{"lumen.exe": []byte("ok")}), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, badName := range []string{".", "..", "", "a/b"} {
			if err := extractExeFromZip(zp, badName, filepath.Join(dir, "out.exe")); err == nil {
				t.Fatalf("expected wantName %q rejected", badName)
			}
		}
	})
}

func TestDownloadErrorsAndPlatformHelpers(t *testing.T) {
	var nilNet *NetError
	if nilNet.Error() != "" || nilNet.Unwrap() != nil || Network(nilNet) {
		t.Fatalf("nil *NetError should be safe")
	}
	base := errors.New("connection reset")
	ne := &NetError{File: "lumen.zip", Err: base}
	if !Network(ne) || !errors.Is(ne, base) || !strings.Contains(ne.Error(), "lumen.zip") {
		t.Fatalf("unexpected NetError behavior: %v", ne)
	}
	se := &saidError{said: "被占用", err: base}
	if se.Error() != "被占用" || !errors.Is(se, base) {
		t.Fatalf("unexpected saidError behavior: %v", se)
	}

	// 平台辅助函数检查。
	cmd := exec.Command("dummy")
	detachCmd(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("detachCmd should set SysProcAttr")
	}
	p := filepath.Join(t.TempDir(), "hidden.tmp")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	hidePath(p)

	if runtime.GOOS == "windows" {
		if !heldOpen(syscall.Errno(32)) || !heldOpen(syscall.Errno(33)) || heldOpen(errors.New("other")) {
			t.Fatal("heldOpen mismatch on windows")
		}
		if !policyRefused(syscall.Errno(1260)) || !policyRefused(syscall.Errno(4551)) || policyRefused(syscall.Errno(4600)) {
			t.Fatal("policyRefused mismatch on windows")
		}
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := trialStart(exe); err != nil {
			t.Fatalf("trialStart(%q) unexpected error: %v", exe, err)
		}
		// 预先带 CREATE_NO_WINDOW 时，detachCmd 必须先清除互斥位再设置 DETACHED_PROCESS。
		const (
			createNoWindow  = uint64(0x08000000)
			detachedProcess = uint64(0x00000008)
			createNewGroup  = uint64(0x00000200)
		)
		dcmd := exec.Command("dummy")
		dcmd.SysProcAttr = &syscall.SysProcAttr{}
		flagsField := reflect.ValueOf(dcmd.SysProcAttr).Elem().FieldByName("CreationFlags")
		flagsField.SetUint(createNoWindow)
		detachCmd(dcmd)
		flags := flagsField.Uint()
		if flags&createNoWindow != 0 {
			t.Fatalf("detachCmd should clear CREATE_NO_WINDOW, got flags=0x%x", flags)
		}
		if flags&(detachedProcess|createNewGroup) != (detachedProcess | createNewGroup) {
			t.Fatalf("detachCmd missing detached flags, got flags=0x%x", flags)
		}
	} else {
		if heldOpen(errors.New("any")) || policyRefused(errors.New("any")) {
			t.Fatal("non-windows heldOpen/policyRefused should return false")
		}
		if err := trialStart(p); err != nil {
			t.Fatalf("non-windows trialStart should return nil, got %v", err)
		}
	}
}

func TestStallWatchActivityPreventsFalseCancel(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	w := newStallWatch(80*time.Millisecond, cancel)
	// 持续活跃超过单次超时窗口，不应误取消。
	for range 5 {
		time.Sleep(30 * time.Millisecond)
		w.touch()
		if ctx.Err() != nil {
			t.Fatalf("stallWatch canceled active stream: %v", context.Cause(ctx))
		}
	}
	w.stop()
	time.Sleep(100 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatalf("stallWatch canceled after stop: %v", context.Cause(ctx))
	}
}
