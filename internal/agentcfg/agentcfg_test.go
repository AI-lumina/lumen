package agentcfg

import (
	"path/filepath"
	"strings"
	"testing"
)

// samePath 比较两个路径是否相同；Windows 不分大小写。
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return strings.EqualFold(a, b)
}

// setUpHome 把家目录指到临时目录，并填好默认目录。
func setUpHome(t *testing.T) (home string, cfg Config) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	// 25 家里的 HomeEnv 全部清空：测试世界不能因为本机装过某个工具而漂移。
	for _, a := range Agents {
		if a.HomeEnv != "" {
			t.Setenv(a.HomeEnv, "")
		}
	}
	cfg = Config{}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	return home, cfg
}

func TestFillAndDetect(t *testing.T) {
	home, cfg := setUpHome(t)

	for _, c := range []struct{ got, want string }{
		{cfg.ClaudeDir, filepath.Join(home, ".claude")},
		{cfg.ClaudeJSON, filepath.Join(home, ".claude.json")},
		{cfg.CodexDir, filepath.Join(home, ".codex")},
		{cfg.AgentsDir, filepath.Join(home, ".agents", "skills")},
		{cfg.SkillsDir("claude"), filepath.Join(home, ".claude", "skills")},
		{cfg.SkillsDir("codex"), filepath.Join(home, ".codex", "skills")},
	} {
		if !samePath(c.got, c.want) {
			t.Errorf("目录 = %s, want %s", c.got, c.want)
		}
	}

	// 目录不存在：一个 agent 都检测不到。
	if got := cfg.Detected(); len(got) != 0 {
		t.Errorf("空家目录检测到了 agent：%v", got)
	}
	// 只有 ~/.claude.json 文件、没有 ~/.claude 目录，不算装了 Claude Code。
	writeFile(t, cfg.ClaudeJSON, `{}`)
	if got := cfg.Detected(); len(got) != 0 {
		t.Errorf("只有 ~/.claude.json 不该算装了 Claude Code：%v", got)
	}
	// 目录存在即视为已安装，顺序固定。
	mkdir(t, cfg.CodexDir)
	mkdir(t, cfg.ClaudeDir)
	if got, want := cfg.Detected(), []string{"claude", "codex"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Detected = %v, want %v", got, want)
	}

	// 显式给的目录不会被覆盖。
	custom := Config{ClaudeDir: "/x/.claude"}
	if err := custom.Fill(); err != nil {
		t.Fatal(err)
	}
	if custom.ClaudeDir != "/x/.claude" || custom.AgentsDir == "" {
		t.Errorf("显式目录被覆盖了：%+v", custom)
	}
}

func TestSkipEnvHidesAgent(t *testing.T) {
	home, cfg := setUpHome(t)
	mkdir(t, cfg.ClaudeDir)
	mkdir(t, cfg.CodexDir)
	t.Setenv("LUMEN_AGENTS_SKIP", "claude")
	skipped := cfg
	if err := skipped.Fill(); err != nil {
		t.Fatal(err)
	}
	if got, want := skipped.Detected(), []string{"codex"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Detected = %v，want %v（home=%s）", got, want, home)
	}
}

func TestAgentCapabilities(t *testing.T) {
	if !ReadsSharedSkills("codex") || ReadsSharedSkills("claude") {
		t.Error("只有 Codex 直接读 ~/.agents/skills")
	}
	if !SupportsSSE("claude") || SupportsSSE("codex") {
		t.Error("只有 Claude Code 支持 sse")
	}
}

func TestReadMCPEdgeCases(t *testing.T) {
	_, cfg := setUpHome(t)
	if _, err := cfg.ReadMCP("nope"); err != ErrUnsupported {
		t.Errorf("ReadMCP(nope) = %v, want ErrUnsupported", err)
	}
	// 文件不存在：这台机器没配过，返回空切片，不是错误。
	for _, agent := range Supported {
		specs, err := cfg.ReadMCP(agent)
		if err != nil || specs == nil || len(specs) != 0 {
			t.Errorf("%s：文件不存在时应返回空切片，得到 %v, %v", agent, specs, err)
		}
	}
	// 文件坏了：报错，不静默当成没配过。
	writeFile(t, cfg.ClaudeJSON, `{not json`)
	if _, err := cfg.ReadMCP("claude"); err == nil {
		t.Error("~/.claude.json 坏了应当报错")
	}
	mkdir(t, cfg.CodexDir)
	writeFile(t, filepath.Join(cfg.CodexDir, "config.toml"), `[mcp_servers.x\n`)
	if _, err := cfg.ReadMCP("codex"); err == nil {
		t.Error("config.toml 坏了应当报错")
	}
}

func TestCodexHomeEnvOverride(t *testing.T) {
	home, _ := setUpHome(t)
	customCodex := filepath.Join(home, "custom-codex-home")
	mkdir(t, customCodex)
	t.Setenv("CODEX_HOME", "  "+customCodex+"  ")

	var cfg Config
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	if !samePath(cfg.Home("codex"), customCodex) {
		t.Fatalf("codex home = %q, want %q", cfg.Home("codex"), customCodex)
	}
	if !samePath(cfg.CodexDir, customCodex) {
		t.Fatalf("CodexDir = %q, want %q", cfg.CodexDir, customCodex)
	}
	paths := cfg.MCMPaths("codex")
	wantPath := filepath.Join(customCodex, "config.toml")
	if len(paths) != 1 || !samePath(paths[0], wantPath) {
		t.Fatalf("MCMPaths(codex) = %v, want %q", paths, wantPath)
	}
	detected := cfg.Detected()
	if len(detected) != 1 || detected[0] != "codex" {
		t.Fatalf("Detected = %v, want [codex]", detected)
	}
}
