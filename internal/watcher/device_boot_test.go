package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestWatcherEnsureTokenBackoffAndRecover 验证免登录启动时：
// 1. EnsureToken 初始因服务端 503 失败，watcher 进入 serverGate 退避而不退出；
// 2. 服务端恢复后，EnsureToken 成功拿到 device_token 并填入 cfg.Token；
// 3. 随后 probeServer 调 GET /api/device/ping（带 Bearer <device_token>）成功；
// 4. 本地会话文件完成去抖并上传到 POST /api/ingest（带 Authorization: Bearer <device_token>）。
func TestWatcherEnsureTokenBackoffAndRecover(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(dir, "state"))
	t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
	claudeDir := filepath.Join(dir, "claude")
	writeClaudeSession(t, claudeDir, "boot.jsonl",
		`{"uuid":"u1","type":"user","timestamp":"2026-12-17T10:00:00Z","message":{"role":"user","content":"hello device first"}}`)

	const wantToken = "dev-token-boot-001"

	var (
		healthy     atomic.Bool
		enrollCalls atomic.Int32
		pingCalls   atomic.Int32
		pingAuth    atomic.Value
		uploadAuth  atomic.Value
		uploaded    = make(chan struct{}, 4)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/device/enroll":
			enrollCalls.Add(1)
			if !healthy.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"unavailable"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device":{"id":"dev-1"},"deviceToken":"` + wantToken + `"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/device/ping":
			pingCalls.Add(1)
			pingAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"mode":"device","bound":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ingest":
			uploadAuth.Store(r.Header.Get("Authorization"))
			select {
			case uploaded <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"tr-1","status":"created"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ensureToken := func(ctx context.Context) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/device/enroll", nil)
		if err != nil {
			return "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("enroll status %d", resp.StatusCode)
		}
		var out struct {
			DeviceToken string `json:"deviceToken"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		return out.DeviceToken, nil
	}

	logs := captureLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			ServerURL:        srv.URL,
			Token:            "",
			EnsureToken:      ensureToken,
			CodexDir:         filepath.Join(dir, "no-codex"),
			ClaudeDir:        claudeDir,
			ZcodeDir:         filepath.Join(dir, "no-zcode"),
			AntigravityDir:   filepath.Join(dir, "no-antigravity"),
			Interval:         25 * time.Millisecond,
			Quiet:            true,
			probeBackoffBase: 20 * time.Millisecond,
			probeBackoffCap:  60 * time.Millisecond,
		})
	}()

	// 等待至少失败两次，证明 watcher 在 503 下未退出而是按退避重试。
	deadline := time.Now().Add(5 * time.Second)
	for enrollCalls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("expected >=2 enroll retries during 503, got %d; logs:\n%s", enrollCalls.Load(), logs())
		}
		select {
		case err := <-done:
			t.Fatalf("watcher exited on enroll 503 instead of backing off: %v", err)
		case <-uploaded:
			t.Fatal("uploaded before enroll succeeded")
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 恢复服务端：EnsureToken 应拿到 device_token，probeServer 调 /api/device/ping，随后上传会话。
	healthy.Store(true)

	select {
	case <-uploaded:
	case err := <-done:
		t.Fatalf("watcher exited unexpectedly: %v\nlogs:\n%s", err, logs())
	case <-time.After(10 * time.Second):
		t.Fatalf("capture did not upload after server recovered; enrollCalls=%d pingCalls=%d\nlogs:\n%s",
			enrollCalls.Load(), pingCalls.Load(), logs())
	}

	if pingCalls.Load() < 1 {
		t.Fatalf("expected probeServer to call /api/device/ping at least once, got %d", pingCalls.Load())
	}
	wantHeader := "Bearer " + wantToken
	if got, _ := pingAuth.Load().(string); got != wantHeader {
		t.Fatalf("/api/device/ping Authorization = %q, want %q", got, wantHeader)
	}
	if got, _ := uploadAuth.Load().(string); got != wantHeader {
		t.Fatalf("/api/ingest Authorization = %q, want %q", got, wantHeader)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error on cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not exit on cancel")
	}
}

// TestWatcherOnceWithEnsureToken 验证 --once 模式下 Token 为空时也会调用 EnsureToken：
//  1. 失败时直接返回错误（且不启动 DrainLoop 等无用 goroutine）；
//  2. 成功时拿到 device_token、跑完三轮去抖并携带 Authorization: Bearer <device_token>
//     上传本地会话文件，最终返回 nil。
func TestWatcherOnceWithEnsureToken(t *testing.T) {
	t.Run("enroll fails returns error", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(dir, "state"))
		t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))

		var drainCalled atomic.Bool
		err := Run(context.Background(), Config{
			ServerURL:      "http://127.0.0.1:1",
			Token:          "",
			Once:           true,
			Quiet:          true,
			CodexDir:       filepath.Join(dir, "no-codex"),
			ClaudeDir:      filepath.Join(dir, "no-claude"),
			ZcodeDir:       filepath.Join(dir, "no-zcode"),
			AntigravityDir: filepath.Join(dir, "no-antigravity"),
			DrainLoop: func(context.Context) {
				drainCalled.Store(true)
			},
			EnsureToken: func(context.Context) (string, error) {
				return "", errors.New("enroll boom")
			},
		})
		if err == nil || !strings.Contains(err.Error(), "enroll boom") {
			t.Fatalf("--once with failing EnsureToken: err = %v, want enroll boom", err)
		}
		if drainCalled.Load() {
			t.Fatal("DrainLoop must not start when --once EnsureToken fails")
		}
	})

	t.Run("enroll succeeds runs 3 passes and uploads", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(dir, "state"))
		t.Setenv("LUMEN_SINGLETON_PORT", freeSingletonPort(t))
		claudeDir := filepath.Join(dir, "claude")
		writeClaudeSession(t, claudeDir, "once.jsonl",
			`{"uuid":"u1","type":"user","timestamp":"2026-12-17T10:00:00Z","message":{"role":"user","content":"hello once"}}`)

		const wantToken = "dev-token-once-001"
		var (
			uploads     atomic.Int32
			uploadAuth  atomic.Value
			ensureCalls atomic.Int32
			sharedTok   atomic.Value
			drainSawTok atomic.Value
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/ingest" {
				uploads.Add(1)
				uploadAuth.Store(r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"tr-once-1","status":"created"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		drainDone := make(chan struct{})
		err := Run(context.Background(), Config{
			ServerURL:      srv.URL,
			Token:          "",
			Once:           true,
			Quiet:          true,
			CodexDir:       filepath.Join(dir, "no-codex"),
			ClaudeDir:      claudeDir,
			ZcodeDir:       filepath.Join(dir, "no-zcode"),
			AntigravityDir: filepath.Join(dir, "no-antigravity"),
			EnsureToken: func(context.Context) (string, error) {
				ensureCalls.Add(1)
				sharedTok.Store(wantToken)
				return wantToken, nil
			},
			DrainLoop: func(context.Context) {
				if v, ok := sharedTok.Load().(string); ok {
					drainSawTok.Store(v)
				}
				close(drainDone)
			},
		})
		if err != nil {
			t.Fatalf("--once with succeeding EnsureToken returned error: %v", err)
		}
		if ensureCalls.Load() != 1 {
			t.Fatalf("EnsureToken calls = %d, want 1", ensureCalls.Load())
		}
		if uploads.Load() != 1 {
			t.Fatalf("uploads = %d, want 1 after 3 once passes", uploads.Load())
		}
		wantHeader := "Bearer " + wantToken
		if got, _ := uploadAuth.Load().(string); got != wantHeader {
			t.Fatalf("/api/ingest Authorization = %q, want %q", got, wantHeader)
		}
		select {
		case <-drainDone:
		case <-time.After(time.Second):
			t.Fatal("DrainLoop did not run in --once mode")
		}
		if got, _ := drainSawTok.Load().(string); got != wantToken {
			t.Fatalf("DrainLoop saw token %q, want %q (EnsureToken must run before startDrainLoop)", got, wantToken)
		}
	})
}

// TestProbeServerPingAndLegacyFallback 验证 probeServer：
// 1. 优先请求 GET /api/device/ping（带 Bearer token），200 成功且不再请求 /api/me；
// 2. 遇旧版服务端 /api/device/ping 返回 404 时，自动回退请求 GET /api/me（带 Bearer token），200 成功；
// 3. 服务端不可达时返回连接错误。
func TestProbeServerPingAndLegacyFallback(t *testing.T) {
	t.Run("device ping 200", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		var methods []string
		var auths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			methods = append(methods, r.Method)
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			if r.URL.Path == "/api/device/ping" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true,"mode":"device","bound":false}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		if err := probeServer(context.Background(), srv.URL, "dev-tok"); err != nil {
			t.Fatalf("probeServer failed on 200 ping: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(paths) != 1 || paths[0] != "/api/device/ping" || methods[0] != http.MethodGet {
			t.Fatalf("requests = %v %v, want single GET /api/device/ping", methods, paths)
		}
		if auths[0] != "Bearer dev-tok" {
			t.Fatalf("Authorization = %q, want %q", auths[0], "Bearer dev-tok")
		}
	})

	t.Run("404 fallback to /api/me", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		var methods []string
		var auths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			methods = append(methods, r.Method)
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			switch r.URL.Path {
			case "/api/device/ping":
				w.WriteHeader(http.StatusNotFound)
			case "/api/me":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"u1"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		if err := probeServer(context.Background(), srv.URL, "legacy-tok"); err != nil {
			t.Fatalf("probeServer failed on 404 -> /api/me 200 fallback: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(paths) != 2 || paths[0] != "/api/device/ping" || paths[1] != "/api/me" {
			t.Fatalf("paths = %v, want [/api/device/ping /api/me]", paths)
		}
		if methods[0] != http.MethodGet || methods[1] != http.MethodGet {
			t.Fatalf("methods = %v, want [GET GET]", methods)
		}
		if auths[0] != "Bearer legacy-tok" || auths[1] != "Bearer legacy-tok" {
			t.Fatalf("auths = %v, want Bearer legacy-tok for both", auths)
		}
	})

	t.Run("unreachable server returns error", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		if err := probeServer(context.Background(), "http://"+addr, "dev-tok"); err == nil {
			t.Fatal("probeServer on closed port must return error")
		}
	})
}
