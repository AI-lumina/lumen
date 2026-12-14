package configedit

import (
	"strings"
	"testing"
)

const yamlFixture = `# Hermes 配置
model: sonnet
mcp_servers:
  old:
    command: "/bin/old"
  keep:
    url: "https://example.com"
other: true
`

func TestSetYAMLMapEntryInserts(t *testing.T) {
	lines := []string{
		`  demo:`,
		`    command: "/bin/run"`,
		`    args: ["a", "b"]`,
	}
	out, err := SetYAMLMapEntry([]byte(yamlFixture), "mcp_servers", "demo", lines)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"  demo:", `command: "/bin/run"`, "  keep:", "other: true", "# Hermes 配置"} {
		if !strings.Contains(s, want) {
			t.Fatalf("缺 %q：\n%s", want, s)
		}
	}
	if strings.Index(s, "  demo:") > strings.Index(s, "other: true") {
		t.Fatalf("新条目应插在 mcp_servers 块内：\n%s", s)
	}
}

func TestSetYAMLMapEntryReplaces(t *testing.T) {
	lines := []string{`  old:`, `    command: "/bin/new"`}
	out, err := SetYAMLMapEntry([]byte(yamlFixture), "mcp_servers", "old", lines)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "/bin/old") || !strings.Contains(s, "/bin/new") {
		t.Fatalf("未替换：\n%s", s)
	}
	if !strings.Contains(s, "  keep:") {
		t.Fatalf("邻居被误删：\n%s", s)
	}
}

func TestDelYAMLMapEntry(t *testing.T) {
	out, changed, err := DelYAMLMapEntry([]byte(yamlFixture), "mcp_servers", "old")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	s := string(out)
	if strings.Contains(s, "/bin/old") || !strings.Contains(s, "  keep:") || !strings.Contains(s, "other: true") {
		t.Fatalf("删除结果不对：\n%s", s)
	}
}

func TestYAMLMissingTopKey(t *testing.T) {
	out, err := SetYAMLMapEntry([]byte("model: x\n"), "mcp_servers", "demo",
		[]string{"  demo:", `    command: "run"`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "mcp_servers:\n  demo:") {
		t.Fatalf("顶层键没补上：\n%s", out)
	}
}

func TestYAMLCRLFPreserved(t *testing.T) {
	raw := strings.ReplaceAll(yamlFixture, "\n", "\r\n")
	out, err := SetYAMLMapEntry([]byte(raw), "mcp_servers", "demo",
		[]string{"  demo:", `    command: "run"`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "\r\n  demo:\r\n") {
		t.Fatalf("CRLF 没保留：%q", out)
	}
}

func TestYAMLListEntry(t *testing.T) {
	raw := `insert:
  - id: a
    name: plugin
  - id: b
    name: plugin
next: 1
`
	out, err := SetYAMLListEntry([]byte(raw), "insert", "id", "a",
		[]string{"  - id: a", "    name: new-plugin"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "name: new-plugin") || strings.Contains(s, "  - id: a\n    name: plugin") {
		t.Fatalf("列表项未替换：\n%s", s)
	}
	if !strings.Contains(s, "  - id: b") || !strings.Contains(s, "next: 1") {
		t.Fatalf("邻居被误删：\n%s", s)
	}
	block, ok := YAMLListEntryBlock(out, "insert", "id", "a")
	if !ok || len(block) != 2 || block[1] != "    name: new-plugin" {
		t.Fatalf("读回不对：%v ok=%v", block, ok)
	}
	out, changed, err := DelYAMLListEntry(out, "insert", "id", "a")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if strings.Contains(string(out), "  - id: a") || !strings.Contains(string(out), "  - id: b") {
		t.Fatalf("列表删除不对：\n%s", out)
	}
}

func TestYAMLGateRejectsTab(t *testing.T) {
	_, err := SetYAMLMapEntry([]byte(yamlFixture), "mcp_servers", "demo",
		[]string{"  demo:", "\tcommand: run"})
	if err == nil {
		t.Fatal("tab 缩进应被拒绝")
	}
}
