package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// pruneTranscripts 按约定调 POST /api/transcripts/prune：Bearer 认证、body 是
// transcriptIds 数组、返回服务端报的删除数；主机地址末尾的斜杠不产生双斜杠。
func TestPruneTranscripts(t *testing.T) {
	var gotPath, gotAuth, gotCT string
	var gotBody map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotCT = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		if r.Method != http.MethodPost || r.URL.Path != "/api/transcripts/prune" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"deleted":3}`))
	}))
	defer srv.Close()

	n, err := pruneTranscripts(srv.URL+"/", "tok", []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("deleted = %d, want 3 (服务端报的数)", n)
	}
	if gotPath != "/api/transcripts/prune" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer tok" || gotCT != "application/json" {
		t.Errorf("auth = %q, content-type = %q", gotAuth, gotCT)
	}
	if len(gotBody["transcriptIds"]) != 2 || gotBody["transcriptIds"][0] != "a" || gotBody["transcriptIds"][1] != "b" {
		t.Errorf("body = %v, want transcriptIds [a b]", gotBody)
	}
}

// 服务端拒绝或响应读不懂时必须报错，不能当成「删了 0 个」——这是删数据的命令，
// 失败要让人看见。
func TestPruneTranscriptsFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"server error", http.StatusInternalServerError, `{"error":"internal"}`, "HTTP 500"},
		{"unreadable body", http.StatusOK, `not json`, "解析清理响应"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		n, err := pruneTranscripts(srv.URL, "tok", []string{"a"})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", tc.name, err, tc.want)
		}
		if n != 0 {
			t.Errorf("%s: deleted = %d, want 0 on failure", tc.name, n)
		}
	}
}
