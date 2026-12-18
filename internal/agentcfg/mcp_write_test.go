package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"lumen/internal/share"
)

func TestWriteMCPClaudeCreatesEntry(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	backup := filepath.Join(dir, "backup")
	// 备份语义是"写入前备份原文件"：原文件必须先存在，才有可备份的东西。
	os.WriteFile(c.ClaudeJSON, []byte("{}\n"), 0o644)
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio,
		Command: "npx", Args: []string{"-y", "srv"}, Env: map[string]string{"K": "V"}}
	if err := WriteMCP(c, "claude", "demo", spec, backup); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Type    string            `json:"type"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, raw)
	}
	e := top.MCPServers["demo"]
	if e.Command != "npx" || len(e.Args) != 2 || e.Env["K"] != "V" || e.Type != "" {
		t.Fatalf("entry = %+v", e)
	}
	// 备份落盘，且内容是写入前的旧内容（pin 住"备份先于写入"的时序：若备份
	// 被挪到写后，这里读到的会是新内容而不是 {}）
	matches, _ := filepath.Glob(filepath.Join(backup, "*", "claude-claude.json"))
	if len(matches) != 1 {
		t.Fatalf("backup = %v", matches)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "{}\n" {
		t.Fatalf("backup content = %q; want pre-write content %q", b, "{}\n")
	}
}

func TestWriteMCPClaudePreservesOtherContent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude.json")
	os.WriteFile(p, []byte("{\n  \"userID\": \"u1\",\n  \"flag\": true\n}\n"), 0o644)
	c := Config{ClaudeJSON: p}
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "demo", spec, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	s := string(raw)
	if !strings.Contains(s, `"userID": "u1"`) || !strings.Contains(s, `"flag": true`) {
		t.Fatalf("other content disturbed:\n%s", s)
	}
	// 键顺序：configedit 把新表插为顶层第一个成员（json.go 的既定语义），
	// 原有成员保持原样跟在后面。
	if strings.Index(s, `"mcpServers"`) > strings.Index(s, `"userID"`) {
		t.Fatal("insert position changed")
	}
}

func TestWriteMCPClaudeHTTP(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	spec := share.MCPSpec{Name: "remote", Transport: share.TransportHTTP,
		URL: "https://mcp.example/s", Headers: map[string]string{"Authorization": "Bearer tok"}}
	if err := WriteMCP(c, "claude", "remote", spec, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	e := top.MCPServers["remote"]
	if e.Type != "http" || e.URL != "https://mcp.example/s" || e.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestWriteDeleteMCPCodex(t *testing.T) {
	dir := t.TempDir()
	c := Config{CodexDir: filepath.Join(dir, "codex")}
	backup := filepath.Join(dir, "backup")
	os.MkdirAll(c.CodexDir, 0o755)
	os.WriteFile(filepath.Join(c.CodexDir, "config.toml"),
		[]byte("# my config\nmodel = \"x\"\n\n[mcp_servers.old]\ncommand = \"o\"\n"), 0o644)

	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio,
		Command: "npx", Args: []string{"srv"}, Env: map[string]string{"TOKEN": "abc"}}
	if err := WriteMCP(c, "codex", "demo", spec, backup); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `toml:"command"`
			Args    []string          `toml:"args"`
			Env     map[string]string `toml:"env"`
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, raw)
	}
	e := cfg.MCPServers["demo"]
	if e.Command != "npx" || e.Env["TOKEN"] != "abc" {
		t.Fatalf("entry = %+v", e)
	}
	// 其他内容原样保留（注释、model、已有的 old 表）
	if !strings.Contains(string(raw), "# my config") ||
		!strings.Contains(string(raw), `[mcp_servers.old]`) ||
		!strings.Contains(string(raw), `"o"`) {
		t.Fatalf("other content disturbed:\n%s", raw)
	}
	// 重写（整块替换，env 子表刷新）
	spec2 := spec
	spec2.Env = map[string]string{"TOKEN": "new"}
	if err := WriteMCP(c, "codex", "demo", spec2, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	if strings.Contains(string(raw), `"abc"`) {
		t.Fatalf("stale env kept:\n%s", raw)
	}
	// 删除
	changed, err := DeleteMCP(c, "codex", "demo", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	raw, _ = os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	if strings.Contains(string(raw), "demo") {
		t.Fatalf("entry kept:\n%s", raw)
	}
	// 再删：changed=false
	changed, err = DeleteMCP(c, "codex", "demo", "")
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestDeleteMCPClaude(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "demo", spec, ""); err != nil {
		t.Fatal(err)
	}
	changed, err := DeleteMCP(c, "claude", "demo", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil || len(top.MCPServers) != 0 {
		t.Fatalf("servers=%v err=%v raw=%s", top.MCPServers, err, raw)
	}
	changed, err = DeleteMCP(c, "claude", "demo", "")
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	// 与 WriteMCP 对齐（纵深防御）：非法名字在入口被拒，不进文件操作
	changed, err = DeleteMCP(c, "claude", "../evil", "")
	if err == nil || changed || !strings.Contains(err.Error(), "条目名不合法") {
		t.Fatalf("invalid name must be rejected: changed=%v err=%v", changed, err)
	}
}

func TestMCPWriteRoundTripThroughReader(t *testing.T) {
	// 写进去的定义必须能被自己的读端原样读回（lumen 装完 → 下轮扫描仍认得它）
	dir := t.TempDir()
	c := Config{CodexDir: filepath.Join(dir, "codex")}
	os.MkdirAll(c.CodexDir, 0o755)
	spec := share.MCPSpec{Name: "round", Transport: share.TransportStdio,
		Command: "node", Args: []string{"s.js"}, Env: map[string]string{"A": "1"}}
	if err := WriteMCP(c, "codex", "round", spec, ""); err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadMCP("codex")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "round" || got[0].Command != "node" ||
		got[0].Env["A"] != "1" || got[0].Transport != share.TransportStdio {
		t.Fatalf("read back %+v", got)
	}
	if spec.ContentSHA() != got[0].ContentSHA() {
		t.Fatalf("content sha drift: %s vs %s", spec.ContentSHA(), got[0].ContentSHA())
	}
}

func TestClaudeLockBlocksConcurrentWrite(t *testing.T) {
	// 冒烟：锁内写不炸（ErrHeld 的触发路径已由 configedit 的 stale 抢占测试覆盖）。
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	os.WriteFile(c.ClaudeJSON, []byte(`{}`), 0o644)
	spec := share.MCPSpec{Name: "d", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "d", spec, ""); err != nil {
		t.Fatal(err)
	}
}

func TestJSONMCPEmptyAndCorruptedFiles(t *testing.T) {
	// 0 字节、纯空白、UTF-8 BOM 空文件：读返回空切片、写按 "{}" 初始化、删返回 false 无错。
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"zero-bytes", []byte{}},
		{"whitespace-only", []byte(" \t\r\n ")},
		{"utf8-bom-empty", []byte{0xEF, 0xBB, 0xBF, '\n'}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			agyDir := filepath.Join(home, ".gemini", "config")
			if err := os.MkdirAll(agyDir, 0o755); err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(agyDir, "mcp_config.json")
			if err := os.WriteFile(cfgPath, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			c := Config{UserHome: home}
			if err := c.Fill(); err != nil {
				t.Fatal(err)
			}
			entries, err := c.ReadMCP("agy")
			if err != nil || len(entries) != 0 {
				t.Fatalf("ReadMCP 空文件 = (%v, %v), want ([], nil)", entries, err)
			}
			changed, err := DeleteMCP(c, "agy", "lumen", "")
			if err != nil || changed {
				t.Fatalf("DeleteMCP 空文件 = (%v, %v), want (false, nil)", changed, err)
			}
			spec := share.MCPSpec{Name: "lumen", Transport: share.TransportStdio, Command: "C:\\bin\\lumen.exe", Args: []string{"mcp"}}
			if err := WriteMCP(c, "agy", "lumen", spec, ""); err != nil {
				t.Fatalf("WriteMCP 空文件失败：%v", err)
			}
			got, err := c.ReadMCP("agy")
			if err != nil || len(got) != 1 || got[0].Command != spec.Command {
				t.Fatalf("写后读回不对：(%+v, %v)", got, err)
			}
		})
	}

	// 残缺 JSON：读写均报错且保留原文件不动。
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(agyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(agyDir, "mcp_config.json")
	broken := `{"mcpServers": {`
	if err := os.WriteFile(cfgPath, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Config{UserHome: home}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReadMCP("agy"); err == nil {
		t.Fatal("残缺 JSON 的 ReadMCP 必须报错")
	}
	spec := share.MCPSpec{Name: "lumen", Transport: share.TransportStdio, Command: "C:\\bin\\lumen.exe", Args: []string{"mcp"}}
	if err := WriteMCP(c, "agy", "lumen", spec, ""); err == nil {
		t.Fatal("残缺 JSON 的 WriteMCP 必须报错")
	}
	after, _ := os.ReadFile(cfgPath)
	if string(after) != broken {
		t.Fatalf("残缺文件被破坏：%q", after)
	}
}

func TestReadMCPDisabledFlags(t *testing.T) {
	home := t.TempDir()
	c := Config{UserHome: home}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	// Codex enabled = false
	if err := os.MkdirAll(c.Home("codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Home("codex"), "config.toml"), []byte(`
[mcp_servers.lumen]
command = "C:\\bin\\lumen.exe"
args = ["mcp"]
enabled = false
`), 0o644); err != nil {
		t.Fatal(err)
	}
	codexEntries, err := c.ReadMCP("codex")
	if err != nil || len(codexEntries) != 1 || !codexEntries[0].Disabled {
		t.Fatalf("codex enabled=false 未识别：(%+v, %v)", codexEntries, err)
	}
	// Disabled 不影响 ContentSHA
	active := codexEntries[0]
	active.Disabled = false
	if codexEntries[0].ContentSHA() != active.ContentSHA() {
		t.Fatalf("Disabled 不应影响 ContentSHA：%s vs %s", codexEntries[0].ContentSHA(), active.ContentSHA())
	}

	// Antigravity disabled = true
	if err := os.MkdirAll(c.Home("agy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Home("agy"), "mcp_config.json"), []byte(`{
  "mcpServers": {
    "lumen": {"command": "C:\\bin\\lumen.exe", "args": ["mcp"], "disabled": true}
  }
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	agyEntries, err := c.ReadMCP("agy")
	if err != nil || len(agyEntries) != 1 || !agyEntries[0].Disabled {
		t.Fatalf("agy disabled=true 未识别：(%+v, %v)", agyEntries, err)
	}
}
