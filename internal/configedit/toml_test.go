package configedit

import (
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const sampleCodex = `# Codex 配置
model = "gpt-5"

[mcp_servers.older]
command = "old"
# 注释在表里

[mcp_servers.older.env]
OLD_KEY = "keep-out"

[profiles.fast]
model = "gpt-5-mini"
`

func TestSetTOMLTableReplacesBlockIncludingSubtables(t *testing.T) {
	lines := []string{
		`[mcp_servers.older]`,
		`command = "new"`,
		`args = ["x"]`,
		``,
		`[mcp_servers.older.env]`,
		`NEW_KEY = "value"`,
	}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "older"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, out)
	}
	s := string(out)
	if strings.Contains(s, "OLD_KEY") || strings.Contains(s, `"old"`) {
		t.Fatalf("stale content kept:\n%s", s)
	}
	if !strings.Contains(s, `NEW_KEY = "value"`) || !strings.Contains(s, `command = "new"`) {
		t.Fatalf("new content missing:\n%s", s)
	}
	if !strings.Contains(s, `# Codex 配置`) || !strings.Contains(s, `[profiles.fast]`) ||
		!strings.Contains(s, `model = "gpt-5-mini"`) {
		t.Fatalf("other content disturbed:\n%s", s)
	}
}

func TestSetTOMLTableAppendsMissing(t *testing.T) {
	lines := []string{`[mcp_servers.fresh]`, `command = "run"`}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "fresh"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `[mcp_servers.fresh]`) {
		t.Fatalf("append missing:\n%s", out)
	}
}

func TestSetTOMLTableQuotedName(t *testing.T) {
	name := TOMLTableKey([]string{"mcp_servers", "my.server"})
	if name != `mcp_servers."my.server"` {
		t.Fatalf("key = %s", name)
	}
	// TOMLTableKey 返回的是不带方括号的点分键（表头与 kv 裸键共用），
	// 落成表头行需要自己补方括号。
	lines := []string{"[" + name + "]", `command = "c"`}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "my.server"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCPServers["my.server"]; !ok {
		t.Fatalf("quoted table missing:\n%s", out)
	}
}

func TestSetTOMLTableNoPrefixSwallow(t *testing.T) {
	// 找 mcp_servers.a 时不得吞掉 mcp_servers.ab
	raw := "[mcp_servers.a]\nx = 1\n\n[mcp_servers.ab]\ny = 2\n"
	lines := []string{`[mcp_servers.a]`, `x = 9`}
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "y = 2") {
		t.Fatalf("neighbor table swallowed:\n%s", out)
	}
}

func TestDelTOMLTable(t *testing.T) {
	out, changed, err := DelTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "older"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if strings.Contains(string(out), "older") || strings.Contains(string(out), "OLD_KEY") {
		t.Fatalf("block not fully removed:\n%s", out)
	}
	if !strings.Contains(string(out), `[profiles.fast]`) {
		t.Fatalf("other tables disturbed:\n%s", out)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	_, changed2, err := DelTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "ghost"})
	if err != nil || changed2 {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
}

func TestTOMLQuoteString(t *testing.T) {
	if got := TOMLQuoteString(`he said "hi"\x`); got != `"he said \"hi\"\\x"` {
		t.Fatalf("got %s", got)
	}
	if got := TOMLQuoteString("a\nb"); got != `"a\nb"` {
		t.Fatalf("got %s", got)
	}
}
