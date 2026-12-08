package agentcfg

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"lumen/internal/share"
)

// TestAllMCPAgentsRoundTrip 是 22 家的写→读闭环：每家写 stdio 与 http，读回
// 必须得到同一份定义；删除后读不到。没有任何一家被跳过（没有 MCP 通道的
// JoyCode/Trae×2 不在循环里）。
func TestAllMCPAgentsRoundTrip(t *testing.T) {
	home := t.TempDir()
	for _, a := range Agents {
		if a.HomeEnv != "" {
			t.Setenv(a.HomeEnv, "")
		}
	}
	cfg := Config{UserHome: home}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	for _, a := range Agents {
		if !a.HasMCP() {
			continue
		}
		if err := os.MkdirAll(cfg.Homes[a.ID], 0o755); err != nil {
			t.Fatal(err)
		}
	}

	stdio := share.MCPSpec{
		Name: "demo", Transport: share.TransportStdio, Command: "npx",
		Args: []string{"srv", "--flag"}, Env: map[string]string{"TOKEN": "abc"},
	}
	http := share.MCPSpec{
		Name: "demo", Transport: share.TransportHTTP, URL: "https://example.com/mcp",
		Headers: map[string]string{"Authorization": "Bearer abc"},
	}
	for _, a := range Agents {
		if !a.HasMCP() {
			continue
		}
		t.Run(a.ID, func(t *testing.T) {
			if err := WriteMCP(cfg, a.ID, "demo", stdio, ""); err != nil {
				t.Fatalf("write stdio: %v", err)
			}
			got := findMCP(t, cfg, a.ID, "demo")
			if got.Transport != share.TransportStdio || got.Command != "npx" ||
				!reflect.DeepEqual(got.Args, stdio.Args) || got.Env["TOKEN"] != "abc" {
				t.Fatalf("stdio 读回不对：%+v", got)
			}
			if got.ContentSHA() != stdio.ContentSHA() {
				t.Fatalf("stdio canonical 不一致：写入 %s，读回 %s", stdio.ContentSHA(), got.ContentSHA())
			}

			if !a.Supports(share.TransportHTTP) {
				return
			}
			if err := WriteMCP(cfg, a.ID, "demo", http, ""); err != nil {
				t.Fatalf("write http: %v", err)
			}
			got = findMCP(t, cfg, a.ID, "demo")
			if got.Transport != share.TransportHTTP || got.URL != http.URL ||
				got.Headers["Authorization"] != "Bearer abc" {
				t.Fatalf("http 读回不对：%+v", got)
			}
			if got.ContentSHA() != http.ContentSHA() {
				t.Fatalf("http canonical 不一致：写入 %s，读回 %s\n%+v", http.ContentSHA(), got.ContentSHA(), got)
			}

			changed, err := DeleteMCP(cfg, a.ID, "demo", "")
			if err != nil || !changed {
				t.Fatalf("delete: changed=%v err=%v", changed, err)
			}
			for _, s := range mustReadMCP(t, cfg, a.ID) {
				if s.Name == "demo" {
					t.Fatalf("删除后仍读到：%+v", s)
				}
			}
		})
	}
}

func findMCP(t *testing.T, cfg Config, agent, name string) share.MCPSpec {
	t.Helper()
	for _, s := range mustReadMCP(t, cfg, agent) {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("%s 读不到 %s：%+v", agent, name, mustReadMCP(t, cfg, agent))
	return share.MCPSpec{}
}

func mustReadMCP(t *testing.T, cfg Config, agent string) []share.MCPSpec {
	t.Helper()
	out, err := cfg.ReadMCP(agent)
	if err != nil {
		t.Fatalf("%s 读取失败：%v", agent, err)
	}
	return out
}

// TestMCPFormatShapes 锁住每族最容易写错的键：不是「能读回」就够，工具只认
// 自己的拼写。
func TestMCPFormatShapes(t *testing.T) {
	stdio := share.MCPSpec{Name: "x", Transport: share.TransportStdio, Command: "run", Args: []string{"a"}}
	http := share.MCPSpec{Name: "x", Transport: share.TransportHTTP, URL: "https://e/x"}

	claude, _ := renderMCPEntry(MCPClaude, stdio)
	if _, ok := claude["type"]; ok {
		t.Fatal("claude 的 stdio 不该写 type")
	}
	agy, _ := renderMCPEntry(MCPAntigravity, http)
	if _, ok := agy["type"]; ok {
		t.Fatal("agy 不该写 type")
	}
	copilot, _ := renderMCPEntry(MCPCopilot, stdio)
	if copilot["type"] != "local" || !reflect.DeepEqual(copilot["tools"], []any{"*"}) {
		t.Fatalf("copilot 形状不对：%+v", copilot)
	}
	if _, ok := copilot["args"]; !ok {
		t.Fatal("copilot 的 stdio 必须写 args")
	}
	oc, _ := renderMCPEntry(MCPOpenCode, stdio)
	if oc["type"] != "local" || !reflect.DeepEqual(oc["command"], []any{"run", "a"}) || oc["enabled"] != true {
		t.Fatalf("opencode 形状不对：%+v", oc)
	}
	if _, ok := oc["environment"]; ok {
		t.Fatal("没有 env 时不该写 environment")
	}
	ocHTTP, _ := renderMCPEntry(MCPOpenCode, http)
	if ocHTTP["type"] != "remote" || ocHTTP["url"] != "https://e/x" {
		t.Fatalf("opencode 远端形状不对：%+v", ocHTTP)
	}
	claw, _ := renderMCPEntry(MCPOpenClaw, http)
	if claw["transport"] != "streamable-http" {
		t.Fatalf("openclaw 的 http 应写 streamable-http：%+v", claw)
	}
}

// TestMCPUnsupportedTransport 锁住不静默降级：Muse 写 sse 必须报错。
func TestMCPUnsupportedTransport(t *testing.T) {
	home := t.TempDir()
	cfg := Config{UserHome: home}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	spec := share.MCPSpec{Name: "x", Transport: share.TransportSSE, URL: "https://e/sse"}
	if err := WriteMCP(cfg, "muse", "x", spec, ""); err == nil {
		t.Fatal("muse 的 sse 应被拒绝")
	}
	if err := WriteMCP(cfg, "codex", "x", spec, ""); err == nil {
		t.Fatal("codex 的 sse 应被拒绝")
	}
}

// TestCodeBuddyEnvMovesHomeRootFile 锁住 CODEBUDDY_CONFIG_DIR 的搬迁：.codebuddy.json
// 跟着家目录走，不再按 ~/.codebuddy.json 找。
func TestCodeBuddyEnvMovesHomeRootFile(t *testing.T) {
	home := t.TempDir()
	custom := filepath.Join(home, "custom-codebuddy")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEBUDDY_CONFIG_DIR", custom)
	cfg := Config{UserHome: home}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(custom, ".codebuddy.json")
	if err := os.WriteFile(want, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths := cfg.MCMPaths("codebuddy")
	if len(paths) != 1 || paths[0] != want {
		t.Fatalf("MCMPaths = %v，want %s", paths, want)
	}
}

// TestSkillsSharedNotWritten 锁住共享目录只读：OpenCode 安装只写自己的
// skills，不替 Claude 创建目录。
func TestSkillsSharedNotWritten(t *testing.T) {
	home := t.TempDir()
	cfg := Config{UserHome: home}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	dirs := cfg.OwnSkillsDirs("opencode")
	if len(dirs) != 1 || filepath.Base(filepath.Dir(dirs[0])) != "opencode" {
		t.Fatalf("opencode 的自有目录不对：%v", dirs)
	}
	all := cfg.SkillsDirs("opencode")
	if len(all) != 2 {
		t.Fatalf("opencode 应能看到两个目录：%v", all)
	}
}
