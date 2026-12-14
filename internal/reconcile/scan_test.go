package reconcile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T1：ScanRepo 的布局解析——正常条目、已知忽略、坏名字、坏定义。

func TestScanRepoLayout(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "skills", "alpha", "SKILL.md"),
		"---\nname: whatever\ndescription: 第一个\n---\n# alpha\n")
	write(t, filepath.Join(root, "skills", "beta", "SKILL.md"),
		"# beta 无 frontmatter\n")
	write(t, filepath.Join(root, "skills", "beta", "ref.md"), "支撑文件\n")
	write(t, filepath.Join(root, "mcp", "echo.yaml"), ""+
		"# 整行注释\n"+
		"transport: stdio\n"+
		"command: npx\n"+
		"args:\n"+
		"  - -y\n"+
		"  - \"@scope/srv\"\n"+
		"  - --token={{lumen-secret:TOK}}\n"+
		"env:\n"+
		"  DEMO_KEY: \"{{lumen-secret:DEMO_KEY}}\"\n"+
		"  DEBUG: \"1\"\n")
	write(t, filepath.Join(root, "docs", "x.md"), "doc\n")
	write(t, filepath.Join(root, "rules", "r.md"), "rule\n")
	write(t, filepath.Join(root, "lumen.yaml"), "repo: x\n")
	write(t, filepath.Join(root, "README.md"), "readme\n")

	skills, mcps, ignored, err := ScanRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 2 || skills[0].Name != "alpha" || skills[1].Name != "beta" {
		t.Fatalf("skills = %+v", skills)
	}
	if skills[0].Description != "第一个" || skills[1].Description != "" {
		t.Fatalf("descriptions = %q / %q", skills[0].Description, skills[1].Description)
	}
	if len(mcps) != 1 {
		t.Fatalf("mcps = %+v", mcps)
	}
	m := mcps[0]
	if m.Name != "echo" || m.Problem != "" || m.Blocked {
		t.Fatalf("mcp entry = %+v", m)
	}
	if m.Spec.Transport != "stdio" || m.Spec.Command != "npx" || m.Spec.Name != "echo" {
		t.Fatalf("spec = %+v", m.Spec)
	}
	if len(m.Spec.Args) != 3 || m.Spec.Args[1] != "@scope/srv" ||
		m.Spec.Args[2] != "--token={{lumen-secret:TOK}}" {
		t.Fatalf("args = %+v", m.Spec.Args)
	}
	if m.Spec.Env["DEMO_KEY"] != "{{lumen-secret:DEMO_KEY}}" || m.Spec.Env["DEBUG"] != "1" {
		t.Fatalf("env = %+v", m.Spec.Env)
	}
	// 槽声明按出现顺序
	if len(m.Secrets) != 2 || m.Secrets[0] != "TOK" || m.Secrets[1] != "DEMO_KEY" {
		t.Fatalf("secrets = %+v", m.Secrets)
	}
	// docs / rules / lumen.yaml / README 都注明未消费
	joined := strings.Join(ignored, "\n")
	for _, want := range []string{"docs", "rules", "lumen.yaml", "README.md"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ignored 应注明 %s：%v", want, ignored)
		}
	}
}

func TestScanRepoSkipsBadEntries(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "skills", "Bad_Name", "SKILL.md"), "x\n") // 大写下划线
	write(t, filepath.Join(root, "skills", "-lead", "SKILL.md"), "x\n")    // 连字符开头
	write(t, filepath.Join(root, "skills", "noskill", "ref.md"), "x\n")    // 缺 SKILL.md
	write(t, filepath.Join(root, "skills", "plain.txt"), "x\n")            // 不是目录
	write(t, filepath.Join(root, "mcp", "Bad.yaml"), "transport: stdio\n") // 坏名字
	write(t, filepath.Join(root, "mcp", "dup.yaml"), "transport: stdio\ncommand: a\n")
	write(t, filepath.Join(root, "mcp", "dup.yml"), "transport: stdio\ncommand: b\n") // 同名重复
	write(t, filepath.Join(root, "mcp", "notes.txt"), "x\n")                          // 不是 yaml

	skills, mcps, ignored, err := ScanRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 0 {
		t.Fatalf("skills = %+v", skills)
	}
	joined := strings.Join(ignored, "\n")
	for _, want := range []string{"Bad_Name", "-lead", "noskill", "plain.txt", "Bad（名字不合规", "notes.txt", "dup.yml"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ignored 应注明 %s：%v", want, ignored)
		}
	}
	// dup.yaml 与 dup.yml 同名：留第一个，跳过第二个
	if len(mcps) != 1 || mcps[0].Name != "dup" {
		t.Fatalf("mcps = %+v", mcps)
	}
}

func TestScanRepoMCPProblemsAndBlocked(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "mcp", "notransport.yaml"), "command: x\n")
	write(t, filepath.Join(root, "mcp", "unknownkey.yaml"), "transport: stdio\ncommand: x\ncmd: typo\n")
	write(t, filepath.Join(root, "mcp", "flow.yaml"), "transport: stdio\nargs: [-y, srv]\n")
	write(t, filepath.Join(root, "mcp", "nocommand.yaml"), "transport: stdio\n")
	write(t, filepath.Join(root, "mcp", "badtransport.yaml"), "transport: grpc\ncommand: x\n")
	// 明文密钥：必命中样例（Anthropic key 前缀），第 3 行
	write(t, filepath.Join(root, "mcp", "plaintext.yaml"),
		"transport: stdio\ncommand: npx\nenv:\n  API_KEY: \"sk-ant-abcdefghijklmnopqrst\"\n")
	// 槽引用不是明文：不阻断
	write(t, filepath.Join(root, "mcp", "slotted.yaml"),
		"transport: stdio\ncommand: npx\nenv:\n  API_KEY: \"{{lumen-secret:API_KEY}}\"\n")

	_, mcps, _, err := ScanRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPEntry{}
	for _, m := range mcps {
		byName[m.Name] = m
	}
	for _, name := range []string{"notransport", "unknownkey", "flow", "nocommand", "badtransport"} {
		m := byName[name]
		if m.Problem == "" {
			t.Fatalf("%s 应有 Problem：%+v", name, m)
		}
	}
	p := byName["plaintext"]
	if !p.Blocked || p.Problem != "" {
		t.Fatalf("plaintext 应 Blocked：%+v", p)
	}
	if !strings.Contains(p.BlockedDetail, "plaintext.yaml:4") {
		t.Fatalf("detail 应含文件与行号：%q", p.BlockedDetail)
	}
	if strings.Contains(p.BlockedDetail, "sk-ant") {
		t.Fatalf("detail 绝不能回显值：%q", p.BlockedDetail)
	}
	s := byName["slotted"]
	if s.Blocked || s.Problem != "" {
		t.Fatalf("slotted 不该被阻断：%+v", s)
	}
	if len(s.Secrets) != 1 || s.Secrets[0] != "API_KEY" {
		t.Fatalf("slotted secrets = %+v", s.Secrets)
	}
}

func TestScanRepoEmptyAndMissing(t *testing.T) {
	empty := t.TempDir()
	skills, mcps, ignored, err := ScanRepo(empty)
	if err != nil || len(skills) != 0 || len(mcps) != 0 || len(ignored) != 0 {
		t.Fatalf("空仓库 = %v / %v / %v / %v", skills, mcps, ignored, err)
	}
	if _, _, _, err := ScanRepo(filepath.Join(empty, "nope")); err == nil {
		t.Fatal("根目录不存在应报整轮错误")
	}
	// skills/ 与 mcp/ 单独缺失也是合法的空
	root := t.TempDir()
	write(t, filepath.Join(root, "skills", "only", "SKILL.md"), "x\n")
	skills, mcps, _, err = ScanRepo(root)
	if err != nil || len(skills) != 1 || len(mcps) != 0 {
		t.Fatalf("缺 mcp/ 目录 = %+v / %+v / %v", skills, mcps, err)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanRepoIllegalSlotNameBlocked(t *testing.T) {
	// 槽名只允许 [A-Z0-9_]（与 SecretEnvName 的环境变量约定一致）：
	// 小写槽既提取不到（引擎以为没有槽），也会把字面量写进 agent 配置——必须拒装。
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write(filepath.Join("mcp", "bad.yaml"), strings.Join([]string{
		"transport: stdio",
		"command: git",
		"args:",
		"  - \"--version\"",
		"env:",
		"  DEMO_TOKEN: \"{{lumen-secret:demo-token}}\"", // 小写：非法
	}, "\n"))
	skills, mcps, _, err := ScanRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 0 || len(mcps) != 1 {
		t.Fatalf("scan = %d skills, %d mcps", len(skills), len(mcps))
	}
	if mcps[0].Problem == "" || !strings.Contains(mcps[0].Problem, "demo-token") {
		t.Errorf("illegal slot must produce Problem naming the literal, got %q", mcps[0].Problem)
	}
	if len(mcps[0].Secrets) != 0 {
		t.Errorf("illegal slot must not be declared: %v", mcps[0].Secrets)
	}
}

func TestScanRepoCommentSlotExampleIgnored(t *testing.T) {
	// 注释里的语法示例（{{lumen-secret:槽}}）不该把条目挡下来：整行注释忽略。
	dir := t.TempDir()
	p := filepath.Join(dir, "mcp", "ok.yaml")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(strings.Join([]string{
		"# 密钥以 {{lumen-secret:槽}} 声明——这行是注释。",
		"transport: stdio",
		"command: git",
		"args:",
		"  - \"--version\"",
		"env:",
		"  DEMO_TOKEN: \"{{lumen-secret:DEMO_TOKEN}}\"",
	}, "\n")), 0o644)
	_, mcps, _, err := ScanRepo(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(mcps) != 1 || mcps[0].Problem != "" {
		t.Fatalf("mcps = %+v", mcps)
	}
	if diff := strings.Join(mcps[0].Secrets, ","); diff != "DEMO_TOKEN" {
		t.Errorf("declared slots = %q", mcps[0].Secrets)
	}
}
