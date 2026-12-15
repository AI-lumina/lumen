package library

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/share"
)

// T3（stage-2）：InstallFromContent / InstallMCPFromContent 与指令路径的等价
// 断言——从字节安装的产物（实体、链接、记账、配置）与走指令路径完全同构。
// 既有 install 测试是回归网：抽取后它们保持全绿，这里补「直接入口」的形态。

func contentSkillVersion(files map[string][]byte, name string, ver int) *share.ShareVersion {
	archive, err := share.BuildArchive(files, map[string]bool{"scripts/x.sh": true})
	if err != nil {
		panic(err)
	}
	var m share.SkillManifest
	exec := map[string]bool{"scripts/x.sh": true}
	for rel, body := range files {
		m.Files = append(m.Files, share.SkillFile{Path: rel, SHA256: testSHA(body),
			Size: int64(len(body)), Executable: exec[rel]})
	}
	slices.SortFunc(m.Files, func(a, b share.SkillFile) int { return strings.Compare(a.Path, b.Path) })
	m.Name = name
	if body, ok := files["SKILL.md"]; ok {
		_, desc := share.ParseFrontmatter(body)
		m.Description = share.ClipDescription(desc)
	}
	def, _ := json.Marshal(map[string]any{"name": name})
	return &share.ShareVersion{Kind: share.KindSkill, Name: name, Version: ver,
		ContentSHA: m.ContentSHA(), ArchiveSHA: testSHA(archive),
		Definition: string(def), Secrets: []string{}, Size: int64(len(archive))}
}

func TestInstallFromContentSkillEquivalence(t *testing.T) {
	files := map[string][]byte{
		"SKILL.md":     []byte("---\nname: byteskill\ndescription: d\n---\n# hi\n"),
		"scripts/x.sh": []byte("echo hi\n"),
	}
	ver := contentSkillVersion(files, "byteskill", 1)
	archive, err := share.BuildArchive(files, map[string]bool{"scripts/x.sh": true})
	if err != nil {
		t.Fatal(err)
	}
	f := newInstallFixture(t, http.NewServeMux()) // 不触网：内容全在本地

	status, detail, err := f.s.InstallFromContent("git/github.com/o/r/byteskill", ver, archive)
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	id := "git/github.com/o/r/byteskill"
	rec, err := f.s.cfg.Ledger.Get(id)
	if err != nil || rec == nil || rec.State != "ok" || rec.Version != 1 || rec.Name != "byteskill" {
		t.Fatalf("rec = %+v err=%v", rec, err)
	}
	if b, err := os.ReadFile(filepath.Join(rec.EntityDir, "scripts", "x.sh")); err != nil || string(b) != "echo hi\n" {
		t.Fatalf("entity err=%v", err)
	}
	for _, dir := range []string{f.agents.SkillsDir("claude"), f.agents.SkillsDir("codex")} {
		entries, err := agentcfg.ListSkillDirs(dir)
		if err != nil || len(entries) != 1 || entries[0].Name != "byteskill" || !entries[0].IsLink {
			t.Fatalf("dir %s entries=%v err=%v", dir, entries, err)
		}
	}
	// 重放（同版本同内容同位置）→ 幂等 ok
	status, _, err = f.s.InstallFromContent(id, ver, archive)
	if err != nil || status != "ok" {
		t.Fatalf("replay status=%s err=%v", status, err)
	}
}

func TestInstallMCPFromContentEquivalence(t *testing.T) {
	def := map[string]any{"name": "bytemcp", "transport": share.TransportStdio,
		"command": "npx", "args": []string{"-y", "srv"},
		"env": map[string]string{"DEMO_K": "{{lumen-secret:DEMO_K}}"}}
	d, _ := json.Marshal(def)
	ver := &share.ShareVersion{Kind: share.KindMCP, Name: "bytemcp", Version: 1,
		ContentSHA: "m1", Definition: string(d), Secrets: []string{"DEMO_K"}}

	// 先验 needs_secret（环境变量还没设）：与指令路径同词汇，配置不动
	home2 := t.TempDir()
	agents2 := agentcfg.Config{ClaudeDir: filepath.Join(home2, "claude"),
		ClaudeJSON: filepath.Join(home2, "claude.json"), CodexDir: filepath.Join(home2, "codex")}
	for _, d2 := range []string{agents2.ClaudeDir, agents2.CodexDir} {
		if err := os.MkdirAll(d2, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ledger2, _ := OpenLedger(filepath.Join(t.TempDir(), "s.db"))
	defer ledger2.Close()
	s2 := New(Config{ServerURL: "http://127.0.0.1:1", Token: "t", Agents: agents2,
		LibraryDir: filepath.Join(t.TempDir(), "lib"), Ledger: ledger2, Quiet: true})
	status, detail, err := s2.InstallMCPFromContent("git/x/keyed", ver)
	if err != nil || status != "needs_secret" || !strings.Contains(detail, "DEMO_K") {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if b, err := os.ReadFile(agents2.ClaudeJSON); err == nil && strings.Contains(string(b), "bytemcp") {
		t.Fatalf("needs_secret 不应写配置：%s", b)
	}

	// 录入（环境变量兜底）→ ok，配置里是明文（与指令路径同构）
	f := newInstallFixture(t, http.NewServeMux())
	t.Setenv("LUMEN_SECRET_DEMO_K", "plain-value")
	status, detail, err = f.s.InstallMCPFromContent("git/github.com/o/r/bytemcp", ver)
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), "plain-value") {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
	rec, _ := f.s.cfg.Ledger.Get("git/github.com/o/r/bytemcp")
	if rec == nil || rec.State != "ok" || rec.EntrySHA == "" || rec.Version != 1 {
		t.Fatalf("rec = %+v", rec)
	}
	// 记账存的是槽引用版定义，明文只进 agent 配置（不存明文裁决）
	if rec.EntrySlots == "" || !strings.Contains(rec.EntrySlots, "{{lumen-secret:DEMO_K}}") {
		t.Fatalf("entry slots = %s", rec.EntrySlots)
	}
	if strings.Contains(rec.EntrySlots, "plain-value") {
		t.Fatal("plaintext leaked into ledger")
	}
}

// contentMCPVersion 构造一个 MCP 版本定义（InstallMCPFromContent 的输入）。
func contentMCPVersion(name, transport string, ver int) *share.ShareVersion {
	var d []byte
	secrets := []string{}
	if transport == share.TransportSSE {
		d, _ = json.Marshal(map[string]any{"name": name, "transport": transport,
			"url": "https://mcp.example/s"})
	} else {
		d, _ = json.Marshal(map[string]any{"name": name, "transport": transport,
			"command": "npx", "args": []string{"-y", "srv"},
			"env": map[string]string{"DEMO_K": "{{lumen-secret:DEMO_K}}"}})
		secrets = []string{"DEMO_K"}
	}
	return &share.ShareVersion{Kind: share.KindMCP, Name: name, Version: ver,
		ContentSHA: "m" + fmt.Sprint(ver), Definition: string(d), Secrets: secrets}
}

// 同名条目是用户自己的 → 该 agent 跳过、其余照装（部分成功），用户条目原样。
func TestInstallMCPFromContentConflictPreservesForeign(t *testing.T) {
	ver := contentMCPVersion("bytemcp", share.TransportStdio, 1)
	f := newInstallFixture(t, http.NewServeMux())
	if err := os.WriteFile(filepath.Join(f.agents.CodexDir, "config.toml"),
		[]byte("# my config\n\n[mcp_servers.bytemcp]\ncommand = \"other\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	status, detail, err := f.s.InstallMCPFromContent("git/github.com/o/r/bytemcp", ver)
	if err != nil || status != "partial" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "codex/bytemcp") {
		t.Fatalf("detail = %s", detail)
	}
	b, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml"))
	if err != nil || string(b) != "# my config\n\n[mcp_servers.bytemcp]\ncommand = \"other\"\n" {
		t.Fatalf("foreign entry disturbed:\n%s err=%v", b, err)
	}
	rec, _ := f.s.cfg.Ledger.Get("git/github.com/o/r/bytemcp")
	if rec == nil || rec.State != "partial" || len(rec.Agents) != 1 || rec.Agents[0] != "claude" {
		t.Fatalf("rec = %+v", rec)
	}
}

// SSE 无密钥槽 → 直接装；codex 不支持 sse 被跳过；只有 codex 的机器 → unsupported。
func TestInstallMCPFromContentSSESkipsCodex(t *testing.T) {
	ver := contentMCPVersion("bytemcp", share.TransportSSE, 1)
	f := newInstallFixture(t, http.NewServeMux())
	status, detail, err := f.s.InstallMCPFromContent("git/github.com/o/r/bytemcp", ver)
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "codex") || !strings.Contains(detail, "跳过") {
		t.Fatalf("detail = %s", detail)
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), `"type":"sse"`) || !strings.Contains(string(cb), "https://mcp.example/s") {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
	if b, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml")); err == nil && strings.Contains(string(b), "bytemcp") {
		t.Fatalf("codex should be skipped: %s", b)
	}

	// 只有 codex 的机器 → unsupported
	home := t.TempDir()
	agents2 := agentcfg.Config{CodexDir: filepath.Join(home, "codex"),
		ClaudeDir: filepath.Join(home, "claude")}
	if err := os.MkdirAll(agents2.CodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ledger2, err := OpenLedger(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger2.Close()
	s2 := New(Config{ServerURL: "http://127.0.0.1:1", Token: "t", Agents: agents2,
		LibraryDir: filepath.Join(t.TempDir(), "lib"), Ledger: ledger2, Quiet: true})
	status, _, err = s2.InstallMCPFromContent("git/x/sse", ver)
	if err != nil || status != "unsupported" {
		t.Fatalf("status=%s err=%v", status, err)
	}
}

func TestInstallFromContentLedgerNilErrors(t *testing.T) {
	srv := httptest.NewServer(http.NewServeMux())
	defer srv.Close()
	home := t.TempDir()
	agents := agentcfg.Config{ClaudeDir: filepath.Join(home, "claude"),
		ClaudeJSON: filepath.Join(home, "claude.json"), CodexDir: filepath.Join(home, "codex")}
	s := New(Config{ServerURL: srv.URL, Token: "t", Agents: agents,
		LibraryDir: filepath.Join(t.TempDir(), "lib"), Ledger: nil, Quiet: true})
	if _, _, err := s.InstallFromContent("x", &share.ShareVersion{}, nil); err == nil {
		t.Fatal("Ledger 为 nil 应报错而不是装出无账状态")
	}
	if _, _, err := s.InstallMCPFromContent("x", &share.ShareVersion{}); err == nil {
		t.Fatal("Ledger 为 nil 应报错")
	}
}
