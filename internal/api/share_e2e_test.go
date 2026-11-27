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

	// 清单里的 skill 与 MCP 都来自真实文件。
	view := decode[catalogView](t, mustGet(t, ts, "Bearer "+token, "/api/shares/catalog"))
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

	// 同一个进程的第二轮：设备已登记、清单没变，不再登记也不再上报；指令照常取。
	syncer := library.New(cfg)
	syncer.Tick(context.Background())
	syncer.Tick(context.Background())
	// 只看设备端点：calls 里还有测试自己发的 /api/devices 与 /api/shares/catalog。
	for path, want := range map[string]int{
		"POST /api/device/register": 2, // 最开始那个进程一次，这里一次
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
}

// shareDevice 只取端到端测试要断言的字段（与 db.Device、share.Device 同形）。
type shareDevice struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
}
