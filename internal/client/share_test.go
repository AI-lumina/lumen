package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 清单上报默认是开的；关掉之后落盘，重新读取还是关的，别的设置不受影响。
func TestSettingsCatalogSwitch(t *testing.T) {
	dir := useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.CatalogEnabled() {
		t.Fatal("清单上报默认应当是开的")
	}
	if err := s.Deny("github.com/o/r"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCatalog(false); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.CatalogEnabled() {
		t.Error("关掉之后重新读取还是开的")
	}
	if reloaded.IsAllowed("github.com/o/r") {
		t.Error("写开关的时候把 repo 设置弄丢了")
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || !strings.Contains(string(data), `"catalog": false`) {
		t.Errorf("settings.json = %s, %v；应当有 \"catalog\": false", data, err)
	}
	if err := reloaded.SetCatalog(true); err != nil {
		t.Fatal(err)
	}
	again, err := LoadSettings()
	if err != nil || !again.CatalogEnabled() {
		t.Errorf("重新打开 = %v, %v", again, err)
	}
}

// 升级上来的 settings.json 没有 share 这一项：按开处理。
func TestSettingsCatalogLegacyFile(t *testing.T) {
	dir := useConfigDir(t)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"mode":"allowlist","repos":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings()
	if err != nil || !s.CatalogEnabled() || s.Mode != ModeAllowlist {
		t.Fatalf("老文件 = %+v, %v", s, err)
	}
}

func TestShareAPICalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		got = append(got, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /api/device/register":
			var in share.DeviceInfo
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name != "pc" || !in.CatalogEnabled ||
				!reflect.DeepEqual(in.Agents, []string{"claude"}) {
				t.Errorf("register body = %+v, %v", in, err)
			}
			_, _ = w.Write([]byte(`{"id":"d1","name":"pc","catalogEnabled":true}`))
		case "GET /api/device/jobs":
			_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
		case "PUT /api/device/catalog":
			var rep share.CatalogReport
			if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || len(rep.Skills) != 1 || rep.Skills[0].Name != "x" {
				t.Errorf("catalog body = %+v, %v", rep, err)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	dev, err := RegisterDevice(ctx, srv.URL, "t1", share.DeviceInfo{
		Name: "pc", Platform: "windows", Agents: []string{"claude"}, CatalogEnabled: true})
	if err != nil || dev.ID != "d1" || !dev.CatalogEnabled {
		t.Errorf("RegisterDevice = %+v, %v", dev, err)
	}
	jobs, err := PullJobs(ctx, srv.URL, "t1")
	if err != nil || jobs.Jobs == nil || len(jobs.Jobs) != 0 {
		t.Errorf("PullJobs = %+v, %v", jobs, err)
	}
	if err := PutCatalog(ctx, srv.URL, "t1", share.CatalogReport{Skills: []share.CatalogItem{{Name: "x"}}}); err != nil {
		t.Errorf("PutCatalog: %v", err)
	}
	want := []string{"POST /api/device/register", "GET /api/device/jobs", "PUT /api/device/catalog"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("请求 = %v, want %v", got, want)
	}
}

// 登录接管面：similar 把名字与平台编进查询串、解析 device（null → nil）；
// takeover 发 deviceId + 登记信息。
func TestSimilarAndTakeoverCalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		got = append(got, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		switch r.Method + " " + r.URL.Path {
		case "GET /api/device/similar":
			if r.URL.Query().Get("name") != "pc" || r.URL.Query().Get("platform") != "windows" {
				t.Errorf("similar query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"device":{"id":"d-old","name":"pc","platform":"windows","lastSeenAt":1,"createdAt":2}}`))
		case "POST /api/device/takeover":
			var in struct {
				DeviceID string `json:"deviceId"`
				share.DeviceInfo
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.DeviceID != "d-old" ||
				in.Name != "pc" || in.Version != "v2" {
				t.Errorf("takeover body = %+v, %v", in, err)
			}
			_, _ = w.Write([]byte(`{"device":{"id":"d-old","name":"pc","version":"v2"}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	old, err := SimilarDevice(ctx, srv.URL, "t1", "pc", "windows")
	if err != nil || old == nil || old.ID != "d-old" {
		t.Fatalf("SimilarDevice = %+v, %v", old, err)
	}
	dev, err := TakeoverDevice(ctx, srv.URL, "t1", old.ID, share.DeviceInfo{Name: "pc", Platform: "windows", Version: "v2"})
	if err != nil || dev.ID != "d-old" || dev.Version != "v2" {
		t.Errorf("TakeoverDevice = %+v, %v", dev, err)
	}
	want := []string{"GET /api/device/similar?name=pc&platform=windows", "POST /api/device/takeover?"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("请求 = %v, want %v", got, want)
	}
}

func TestShareAPIServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	ctx := context.Background()

	if _, err := RegisterDevice(ctx, srv.URL, "bad", share.DeviceInfo{Name: "pc"}); err == nil {
		t.Error("RegisterDevice 401 应当报错")
	}
	if _, err := PullJobs(ctx, srv.URL, "bad"); err == nil {
		t.Error("PullJobs 401 应当报错")
	}
	err := PutCatalog(ctx, srv.URL, "bad", share.CatalogReport{})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("PutCatalog = %v，want 带 401 的错误", err)
	}
}

// IsDeviceNotRegistered 识别服务端的 device_not_registered；别的错误一律 false。
func TestIsDeviceNotRegistered(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"device_not_registered"}`))
	}))
	_, err := PullJobs(ctx, srv.URL, "t")
	if err == nil || !IsDeviceNotRegistered(err) {
		t.Errorf("404 device_not_registered = %v，want true", err)
	}
	srv.Close()

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	_, err = PullJobs(ctx, srv.URL, "t")
	if err == nil || IsDeviceNotRegistered(err) {
		t.Errorf("401 = %v，want false", err)
	}

	// 网络错误（连不上）不是"设备未登记"。
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	_, err = PullJobs(ctx, srv.URL, "t")
	if err == nil || IsDeviceNotRegistered(err) {
		t.Errorf("网络错误 = %v，want false", err)
	}
}

// IsRejected 识别服务端的明确拒绝（4xx）：终态，重试无益；5xx 与网络错误
// 不算，可重试。
func TestIsRejected(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"draft_not_pending"}`))
	}))
	_, err := PullJobs(ctx, srv.URL, "t") // 任意设备端点都行：409 会在 PullJobs 里变成 *apiError
	srv.Close()
	st, ok := IsRejected(err)
	if err == nil || !ok || st != http.StatusConflict {
		t.Errorf("409 = (%d, %v)，want (%d, true)", st, ok, http.StatusConflict)
	}

	// 5xx 是可重试的服务端毛病，不是"明确拒绝"。
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err = PullJobs(ctx, srv.URL, "t")
	if _, ok := IsRejected(err); err == nil || ok {
		t.Errorf("500 = %v，want not rejected", err)
	}

	// 网络错误同样可重试。
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	_, err = PullJobs(ctx, srv.URL, "t")
	if _, ok := IsRejected(err); err == nil || ok {
		t.Errorf("网络错误 = %v，want not rejected", err)
	}
}
