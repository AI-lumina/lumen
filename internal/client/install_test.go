package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 这一层的桩服务端只测请求形状与错误通道；业务正确性在 api 层测试
//（share_test.go 同一思路）。

func TestGetShareVersionRequest(t *testing.T) {
	var gotPath string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Write([]byte(`{"kind":"mcp","name":"demo","version":2,"contentSha":"ab","definition":"{}","secrets":["K"],"size":3}`))
	}))
	defer srv.Close()
	out, err := GetShareVersion(context.Background(), srv.URL, "tok", "mcp", "s1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/shares/mcp/s1/versions/2" || gotAuth != "Bearer tok" {
		t.Fatalf("path=%s auth=%s", gotPath, gotAuth)
	}
	if out.Kind != "mcp" || out.Version != 2 || len(out.Secrets) != 1 {
		t.Fatalf("out = %+v", out)
	}
}

func TestDownloadArchiveVerifiesSHA(t *testing.T) {
	body := []byte("fake-archive-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()
	if _, err := DownloadArchive(context.Background(), srv.URL, "t", "s1", 1, "deadbeef"); err == nil {
		t.Fatal("sha mismatch must fail")
	}
	out, err := DownloadArchive(context.Background(), srv.URL, "t", "s1", 1, sha256Hex(body))
	if err != nil || string(out) != string(body) {
		t.Fatalf("err=%v len=%d", err, len(out))
	}
	// 服务端 403 → apiError 且 IsRejected 成立
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv2.Close()
	_, err = DownloadArchive(context.Background(), srv2.URL, "t", "s1", 1, "x")
	if _, rejected := IsRejected(err); !rejected {
		t.Fatalf("want rejected, got %v", err)
	}
}

func TestPutInstalls(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := PutInstalls(context.Background(), srv.URL, "t",
		[]share.InstallReport{{ShareID: "s1", Version: 1, State: "ok", Agents: []string{"claude"}}}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/device/installs" || gotMethod != http.MethodPut {
		t.Fatalf("path=%s method=%s", gotPath, gotMethod)
	}
	if !strings.Contains(gotBody, `"shareId":"s1"`) || !strings.Contains(gotBody, `"state":"ok"`) {
		t.Fatalf("body = %s", gotBody)
	}
}
