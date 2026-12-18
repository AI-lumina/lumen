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

func TestSetTOMLTableEOFAndTightLines(t *testing.T) {
	// 目标表是文件最后一个表（块到 EOF，无尾换行）
	raw := "[first]\nz = 1\n\n[mcp_servers.a]\nx = 1"
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"}, []string{`[mcp_servers.a]`, `x = 9`})
	if err != nil {
		t.Fatal(err)
	}
	if want := "[first]\nz = 1\n\n[mcp_servers.a]\nx = 9"; string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	// 目标表前面无空行、下一个表头紧贴其后
	raw2 := "[mcp_servers.a]\nx = 1\n[next]\ny = 2\n"
	out2, err := SetTOMLTable([]byte(raw2), []string{"mcp_servers", "a"}, []string{`[mcp_servers.a]`, `x = 9`})
	if err != nil {
		t.Fatal(err)
	}
	if want := "[mcp_servers.a]\nx = 9\n[next]\ny = 2\n"; string(out2) != want {
		t.Fatalf("got %q, want %q", out2, want)
	}
}

func TestSetTOMLTableBytePreservation(t *testing.T) {
	// 字节级保格式：块外（前导注释、空行、后续表）原样。表块按"表头到下一个
	// 表头之前"取界——块尾的空行与注释属于块、随替换一起消失（计划语义）。
	raw := "# top\nmodel = \"gpt-5\"\n\n[mcp_servers.a]\nx = 1\n\n# tail comment\n[other]\ny = 2\n"
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"}, []string{`[mcp_servers.a]`, `x = 9`})
	if err != nil {
		t.Fatal(err)
	}
	want := "# top\nmodel = \"gpt-5\"\n\n[mcp_servers.a]\nx = 9\n[other]\ny = 2\n"
	if string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestTOMLValueWithBracket(t *testing.T) {
	// 字符串值里的 ']' 不是表头，不影响定位
	raw := "[mcp_servers.a]\ncmd = \"a]b\"\n\n[next]\nz = 1\n"
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"}, []string{`[mcp_servers.a]`, `cmd = "c"`})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "[next]") || !strings.Contains(string(out), "z = 1") {
		t.Fatalf("other content disturbed:\n%s", out)
	}
}

func TestSetTOMLTableRejectsInvalidLines(t *testing.T) {
	// 出口门禁：替换进来的行非法（缺 =）必须报错，不能写出去
	raw := "[mcp_servers.a]\nx = 1\n"
	if _, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"},
		[]string{`[mcp_servers.a]`, `no_equals_here`}); err == nil {
		t.Fatal("want error on invalid lines")
	}
}

const sampleCodexCommented = `# 顶部注释
[mcp_servers.old] # 官方服务
command = "old"

[mcp_servers.old.env] # 环境变量表
OLD_KEY = "v"

[profiles.fast] # 保留我
model = "m"
`

func TestSetTOMLTableHeaderTailComment(t *testing.T) {
	// 表头尾注释在真实 Codex 配置里常见；父表与子表头都带注释的变体。
	lines := []string{`[mcp_servers.old]`, `command = "new"`}
	out, err := SetTOMLTable([]byte(sampleCodexCommented), []string{"mcp_servers", "old"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, out)
	}
	s := string(out)
	if strings.Contains(s, `"old"`) || strings.Contains(s, "OLD_KEY") {
		t.Fatalf("stale content kept:\n%s", s)
	}
	if !strings.Contains(s, `command = "new"`) {
		t.Fatalf("new content missing:\n%s", s)
	}
	// 目标块之外的内容（含其他表头的尾注释）原样保留
	if !strings.Contains(s, `# 顶部注释`) || !strings.Contains(s, `[profiles.fast] # 保留我`) ||
		!strings.Contains(s, `model = "m"`) {
		t.Fatalf("other content disturbed:\n%s", s)
	}
}

func TestDelTOMLTableHeaderTailComment(t *testing.T) {
	out, changed, err := DelTOMLTable([]byte(sampleCodexCommented), []string{"mcp_servers", "old"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if strings.Contains(string(out), "old") || strings.Contains(string(out), "OLD_KEY") {
		t.Fatalf("block not fully removed:\n%s", out)
	}
	if !strings.Contains(string(out), `[profiles.fast] # 保留我`) {
		t.Fatalf("other tables disturbed:\n%s", out)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, changed2, err := DelTOMLTable([]byte(sampleCodexCommented), []string{"mcp_servers", "ghost"}); err != nil || changed2 {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
}

func TestTOMLQuotedNameWithCloseBracket(t *testing.T) {
	// 引号段里的 ] 不参与表头结构；行尾注释与引号含 ] 叠加也要正确定位。
	raw := `[mcp_servers."a]b"] # 引号里的括号
command = "old"

[profiles.fast]
model = "m"
`
	lines := []string{`[mcp_servers."a]b"]`, `command = "new"`}
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a]b"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, out)
	}
	if got := cfg.MCPServers["a]b"]["command"]; got != "new" {
		t.Fatalf("command = %v\n%s", got, out)
	}
	if !strings.Contains(string(out), `[profiles.fast]`) || strings.Contains(string(out), `"old"`) {
		t.Fatalf("other content disturbed:\n%s", out)
	}
	out2, changed2, err := DelTOMLTable([]byte(raw), []string{"mcp_servers", "a]b"})
	if err != nil || !changed2 {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
	if strings.Contains(string(out2), "a]b") || !strings.Contains(string(out2), `[profiles.fast]`) {
		t.Fatalf("del wrong:\n%s", out2)
	}
	if err := toml.Unmarshal(out2, &cfg); err != nil {
		t.Fatal(err)
	}
}

func TestTOMLRefusesWhenScanAmbiguous(t *testing.T) {
	// 多行字符串里混入表头样式的行：行级扫描会误定界，编辑产出不合法 →
	// 出口门禁必须拒绝（扫描器局限的最后防线，不产出坏文件）
	raw := "[mcp_servers.a]\ndesc = \"\"\"\nline\n[mcp_servers.b]\nend\"\"\"\nx = 1\n"
	if _, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"},
		[]string{`[mcp_servers.a]`, `command = "c"`}); err == nil {
		t.Fatal("want refusal on ambiguous block")
	}
	if _, _, err := DelTOMLTable([]byte(raw), []string{"mcp_servers", "a"}); err == nil {
		t.Fatal("want refusal on ambiguous delete")
	}
}

func TestTOMLSingleQuotedTableKeys(t *testing.T) {
	// Windows Codex 真实 config.toml 会在 [mcp_servers.lumen] 后追加单引号路径表头，
	// 更新或删除 [mcp_servers.lumen] 绝不能吞掉后续表。
	raw := `[mcp_servers.lumen]
command = "C:\\old\\lumen.exe"
args = ["mcp"]

[projects.'C:\Users\2026\demo']
trust_level = "trusted"

[hooks.state.'C:\Users\2026\.codex\hooks.json:stop:0:0']
trusted_hash = "sha256:abc"
`
	lines := []string{
		`[mcp_servers.lumen]`,
		`command = "C:\\new\\lumen.exe"`,
		`args = ["mcp"]`,
	}
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "lumen"}, lines)
	if err != nil {
		t.Fatalf("SetTOMLTable: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `[projects.'C:\Users\2026\demo']`) ||
		!strings.Contains(s, `[hooks.state.'C:\Users\2026\.codex\hooks.json:stop:0:0']`) ||
		!strings.Contains(s, `C:\\new\\lumen.exe`) ||
		strings.Contains(s, `C:\\old\\lumen.exe`) {
		t.Fatalf("单引号后续表被破坏或旧值残留：\n%s", s)
	}

	// 单引号目标表头也能识别并替换，不会造成重复表名。
	rawSingle := "[mcp_servers.'lumen']\ncommand = \"old\"\n\n[projects.'C:\\a\\b']\ntrust_level = \"trusted\"\n"
	out2, err := SetTOMLTable([]byte(rawSingle), []string{"mcp_servers", "lumen"}, lines)
	if err != nil {
		t.Fatalf("单引号目标表替换失败：%v", err)
	}
	if !strings.Contains(string(out2), `[projects.'C:\a\b']`) || strings.Contains(string(out2), `"old"`) {
		t.Fatalf("单引号目标表替换结果不对：\n%s", out2)
	}
}
