package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lumen/internal/share"
)

// 等待式取指令：GET /api/device/jobs?wait=N 在没有指令时把请求挂起，指令一出现
// 就返回（最多等 N 秒）。网页点了分享/导入/卸载之后，设备不必等下一轮 60 秒的
// 取指令循环。不带 wait 是原行为；响应头 X-Lumen-Long-Poll 让客户端知道这个
// 服务端认等待式。
func TestDeviceJobsLongPoll(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	get := func(wait string) (*http.Response, string) {
		t.Helper()
		path := "/api/device/jobs"
		if wait != "" {
			path += "?wait=" + wait
		}
		req, _ := http.NewRequest("GET", tsrv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+env.userToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(body)
	}

	// 不带 wait：原行为——立刻返回，没有响应头
	started := time.Now()
	resp, _ := get("")
	if resp.Header.Get("X-Lumen-Long-Poll") != "" || time.Since(started) > 500*time.Millisecond {
		t.Errorf("不带 wait 不该挂起，也不该带响应头：header=%q elapsed=%v",
			resp.Header.Get("X-Lumen-Long-Poll"), time.Since(started))
	}

	// 带 wait、没有指令：挂起约 wait 秒再回空，并带上响应头
	started = time.Now()
	resp, body := get("1")
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
		t.Errorf("wait=1 实际挂起 %v，want 约 1 秒", elapsed)
	}
	if resp.Header.Get("X-Lumen-Long-Poll") != "1" || !strings.Contains(body, `"jobs":[]`) {
		t.Errorf("wait=1：header=%q body=%s", resp.Header.Get("X-Lumen-Long-Poll"), body)
	}

	// 挂起期间来了指令：不用等满就返回
	prepared := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		b, _ := json.Marshal(map[string]string{
			"kind": share.KindSkill, "deviceId": env.deviceID, "itemKey": "C:\\u\\skills\\demo",
		})
		req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/prepare", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+env.userToken)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != 200 {
				err = fmt.Errorf("prepare = %d", resp.StatusCode)
			}
		}
		prepared <- err
	}()
	started = time.Now()
	resp, body = get("3")
	if err := <-prepared; err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 2500*time.Millisecond {
		t.Errorf("指令已经到了，却等了 %v", elapsed)
	}
	if resp.Header.Get("X-Lumen-Long-Poll") != "1" || !strings.Contains(body, `"kind":"prepare"`) {
		t.Errorf("有指令时应带回指令：header=%q body=%s", resp.Header.Get("X-Lumen-Long-Poll"), body)
	}
}
