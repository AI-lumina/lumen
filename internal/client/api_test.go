package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 假服务端按 M1 auth 端点协议应答，并断言请求形态。

func TestDeviceCode(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		_, _ = w.Write([]byte(`{"device_code":"dc123","user_code":"ABCD-2345",
			"verification_uri":"/device","interval":5}`))
	}))
	defer srv.Close()

	dc, err := DeviceCode(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/device/code" {
		t.Fatalf("request = %s %s, want POST /api/device/code", gotMethod, gotPath)
	}
	if dc.DeviceCode != "dc123" || dc.UserCode != "ABCD-2345" || dc.VerificationURI != "/device" || dc.Interval != 5 {
		t.Fatalf("device code = %+v", dc)
	}
}

func TestDevicePollMapsErrors(t *testing.T) {
	cases := []struct {
		body     string
		wantIs   error
		wantNone []error // 不得误判为这些 sentinel
	}{
		{`{"error":"authorization_pending"}`, ErrPending, []error{ErrDenied, ErrExpired}},
		{`{"error":"access_denied"}`, ErrDenied, []error{ErrPending, ErrExpired}},
		{`{"error":"expired_token"}`, ErrExpired, []error{ErrPending, ErrDenied}},
		// slow_down 按 pending 语义处理（调用方据此退避），但错误信息里带提示
		{`{"error":"slow_down"}`, ErrPending, []error{ErrDenied, ErrExpired}},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/device/token" {
				t.Errorf("request = %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(tc.body))
		}))
		_, err := DevicePoll(context.Background(), srv.URL, "dc")
		srv.Close()
		if err == nil || !errors.Is(err, tc.wantIs) {
			t.Fatalf("body %s: err = %v, want Is %v", tc.body, err, tc.wantIs)
		}
		for _, none := range tc.wantNone {
			if errors.Is(err, none) {
				t.Fatalf("body %s: err %v wrongly matches %v", tc.body, err, none)
			}
		}
	}
}

func TestDevicePollToken(t *testing.T) {
	var gotCode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DeviceCode string `json:"device_code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		gotCode = in.DeviceCode
		_, _ = w.Write([]byte(`{"token":"tok-9"}`))
	}))
	defer srv.Close()

	token, err := DevicePoll(context.Background(), srv.URL, "dc-xyz")
	if err != nil {
		t.Fatal(err)
	}
	if token != "tok-9" || gotCode != "dc-xyz" {
		t.Fatalf("token=%q code=%q", token, gotCode)
	}
}

func TestDevicePollServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`boom`))
	}))
	defer srv.Close()

	_, err := DevicePoll(context.Background(), srv.URL, "dc")
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want 500 failure", err)
	}
}

func TestMe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer t1" {
			t.Errorf("auth = %q", auth)
		}
		_, _ = w.Write([]byte(`{"user":{"id":"u1","username":"alice","displayName":"Alice",
			"email":"a@x.io","role":"admin"}}`))
	}))
	defer srv.Close()

	u, err := Me(context.Background(), srv.URL, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "u1" || u.Username != "alice" || u.DisplayName != "Alice" || u.Role != "admin" {
		t.Fatalf("user = %+v", u)
	}
}

func TestMeUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	if _, err := Me(context.Background(), srv.URL, "bad"); err == nil {
		t.Fatal("want error on 401")
	}
}

// 无 scheme 的 host 补 http://（本地服务器默认形态）；结尾斜杠归一化。
func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:3000":         "http://127.0.0.1:3000",
		"http://127.0.0.1:3000/": "http://127.0.0.1:3000",
		"https://lumen.example":  "https://lumen.example",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// 请求超时受 ctx 控制：已取消的 ctx 立即失败。
func TestDeviceCodeRespectsContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DeviceCode(ctx, srv.URL); err == nil {
		t.Fatal("want context error")
	}
}

// Logout：POST /api/auth/logout + Bearer；服务端 200 才算成功。
func TestLogout(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	if err := Logout(context.Background(), srv.URL, "tok-1"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/auth/logout" {
		t.Fatalf("request = %s %s, want POST /api/auth/logout", gotMethod, gotPath)
	}
	if gotAuth != "Bearer tok-1" {
		t.Fatalf("Authorization = %q, want Bearer tok-1", gotAuth)
	}
}
