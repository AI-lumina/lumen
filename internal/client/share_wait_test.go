package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 等待式取指令：请求带 ?wait=N（整秒）；服务端认等待式时带响应头
// X-Lumen-Long-Poll，函数如实报告。旧服务端忽略 wait、立刻返回且没有响应头，
// 调用方据此退回每轮取一次。
func TestPullJobsWait(t *testing.T) {
	var waits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/device/jobs" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		waits = append(waits, r.URL.Query().Get("wait"))
		w.Header().Set("X-Lumen-Long-Poll", "1")
		// 真实服务端会挂起到指令出现或超时；这里只挂一小会儿，证明请求等得住
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
	}))
	t.Cleanup(srv.Close)

	res, held, err := PullJobsWait(context.Background(), srv.URL, "tok", 2*time.Second)
	if err != nil || res == nil || !held {
		t.Fatalf("res=%v held=%v err=%v; want 支持等待式", res, held, err)
	}
	if len(waits) != 1 || waits[0] != "2" {
		t.Errorf("wait 参数 = %v; want [2]", waits)
	}
	// 不足一秒的等待按一秒报（协议是整秒）
	if _, held, err := PullJobsWait(context.Background(), srv.URL, "tok", 200*time.Millisecond); err != nil || !held {
		t.Fatalf("held=%v err=%v", held, err)
	}
	if len(waits) != 2 || waits[1] != "1" {
		t.Errorf("wait 参数 = %v; want 第二次是 1", waits)
	}
}

func TestPullJobsWaitOldServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 老服务端：不认识 wait，立刻返回，没有响应头
		_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
	}))
	t.Cleanup(srv.Close)

	res, held, err := PullJobsWait(context.Background(), srv.URL, "tok", 2*time.Second)
	if err != nil || res == nil || held {
		t.Fatalf("res=%v held=%v err=%v; want 旧服务端不报成支持等待式", res, held, err)
	}
}
