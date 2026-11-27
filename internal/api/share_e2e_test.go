package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
)

// 端到端：真实的客户端分享循环对着真实的服务端 handler 跑。
// 两端各自的单测都用假的对面，这里验证的是 wire 类型真的对得上（设计文档 §12）。
func TestShareLoopAgainstServer(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	// 客户端：家目录与配置目录都指到临时目录，不读真实的 ~/.claude 与 ~/.codex。
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{agents.ClaudeDir, agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skillDir := filepath.Join(agents.AgentsDir, "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: 端到端用的 skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const key = "ghp_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 符合真实令牌的形态
	claudeJSON := `{"oauthAccount":{"accountUuid":"private-account-uuid"},"mcpServers":{"github":{"type":"stdio",` +
		`"command":"npx","args":["-y","server-github"],"env":{"GITHUB_TOKEN":"` + key + `"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// 记下设备发来的每个请求。
	calls := map[string]int{}
	inner := ts.Config.Handler
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.Method+" "+r.URL.Path]++
		inner.ServeHTTP(w, r)
	})
	cfg := library.Config{ServerURL: ts.URL, Token: token, Agents: agents, Quiet: true}

	library.New(cfg).Tick(context.Background())

	// 设备登记上了，带着检测到的两个 agent。
	devices := decode[struct {
		Devices []shareDevice `json:"devices"`
	}](t, mustGet(t, ts, "Bearer "+token, "/api/devices")).Devices
	if len(devices) != 1 || devices[0].Name == "" || devices[0].Platform == "" ||
		!reflect.DeepEqual(devices[0].Agents, bothAgents()) || !devices[0].CatalogEnabled {
		t.Fatalf("设备 = %+v", devices)
	}
	devID := devices[0].ID

	// 清单里的 skill 与 MCP 都来自真实文件。devices 与设备列表一样是 db.Device
	// 序列化的：同样不许带出用户的内部 ID（db.Device.UserID 的 json:"-"）。
	// 大小写不敏感地匹配，删 tag 后的默认形态 "UserID" 也算泄漏。
	raw := mustGet(t, ts, "Bearer "+token, "/api/shares/catalog")
	for _, leak := range []string{"userid", "user_id"} {
		if strings.Contains(strings.ToLower(string(raw)), leak) {
			t.Errorf("清单响应泄漏了 %q：%s", leak, raw)
		}
	}
	view := decode[catalogView](t, raw)
	demo := byName(t, view.Skills)["demo"]
	if demo.Description != "端到端用的 skill" || demo.FileCount != 1 || !demo.ValidName ||
		len(demo.Devices) != 1 || demo.Devices[0].DeviceID != devID ||
		!strings.HasSuffix(filepath.ToSlash(demo.Devices[0].ItemKey), "/demo") {
		t.Errorf("demo = %+v", demo)
	}
	if len(view.MCPs) != 1 {
		t.Fatalf("mcp = %+v", view.MCPs)
	}
	if github := view.MCPs[0]; github.Name != "github" || github.Command != "npx" || github.Transport != "stdio" ||
		!reflect.DeepEqual(github.Secrets, []string{"GITHUB_TOKEN"}) || github.Devices[0].ItemKey != "claude/github" {
		t.Errorf("github = %+v", github)
	}

	// 不变量（设计文档 §10.3）：服务端收到并存下的清单里没有密钥值、登录账号、args。
	var meta string
	if err := s.DB.QueryRow(`SELECT meta FROM device_catalog WHERE name='github'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	var item map[string]any
	if err := json.Unmarshal([]byte(meta), &item); err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"args", "url", "env", "headers"} {
		if _, ok := item[absent]; ok {
			t.Errorf("清单条目里不该有 %q：%s", absent, meta)
		}
	}
	for _, leak := range []string{key, "private-account-uuid", "server-github"} {
		if strings.Contains(meta, leak) {
			t.Errorf("服务端存下的清单里带出了 %q", leak)
		}
	}

	// 后面几轮的机理：第一轮（上面的 library.New）是一个进程的首轮，登记、取指令、
	// 上报全做；syncer 模拟一个新进程，它的首轮重新登记并重新上报——两个操作都
	// 幂等，库里不会多出来；它的次轮靠进程内指纹把登记与上报都跳过，只有取指令照常。
	syncer := library.New(cfg)
	syncer.Tick(context.Background())
	syncer.Tick(context.Background())
	// 只看设备端点：calls 里还有测试自己发的 /api/devices 与 /api/shares/catalog。
	for path, want := range map[string]int{
		"POST /api/device/register": 2, // 首轮一次，新进程的首轮一次
		"PUT /api/device/catalog":   2,
		"GET /api/device/jobs":      3, // 每轮都取
	} {
		if calls[path] != want {
			t.Errorf("设备的 %s 请求 = %d, want %d（全部请求：%v）", path, calls[path], want, calls)
		}
	}

	// 重启之后指纹不在了，会重新登记并重新上报一次；两者都幂等，库里不会多出来。
	library.New(cfg).Tick(context.Background())
	for table, want := range map[string]int{"devices": 1, "device_catalog": 2} {
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s 有 %d 行（%v），want %d", table, n, err, want)
		}
	}

	// 网页上移除设备（验收 A4）：长跑的 watcher 不重启，下一个 Tick 拿到
	// device_not_registered 后重置进程内指纹，再下一轮重新登记出新的设备行、
	// 重报清单（新设备行是空目录，必须重报）。
	if code, body := jsonRequest(t, ts, http.MethodDelete, "Bearer "+token, "/api/devices/"+devID, nil); code != 200 {
		t.Fatalf("delete device: %d %s", code, body)
	}
	syncer.Tick(context.Background()) // PullJobs 404：只重置指纹，不做别的
	syncer.Tick(context.Background()) // 重新登记 + 重报
	devs := decode[struct {
		Devices []shareDevice `json:"devices"`
	}](t, mustGet(t, ts, "Bearer "+token, "/api/devices")).Devices
	if len(devs) != 1 || devs[0].ID == devID {
		t.Fatalf("移除后 = %+v，want 重新登记出的一台新设备（旧的是 %s）", devs, devID)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM device_catalog`).Scan(&n); err != nil || n != 2 {
		t.Errorf("device_catalog 有 %d 行（%v），want 2（新设备重新上报）", n, err)
	}
}

// shareDevice 只取端到端测试要断言的字段（与 db.Device、share.Device 同形）。
type shareDevice struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
}
