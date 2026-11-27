package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
	"lumen/internal/version"
)

// setUp 把家目录与配置目录都指到临时目录（测试不得读真实的 ~/.claude、
// ~/.codex、~/.agents），建好两家的目录，返回填好的 agent 配置。
func setUp(t *testing.T) agentcfg.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	c := agentcfg.Config{}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	mkdir(t, c.ClaudeDir, c.CodexDir)
	return c
}

func mkdir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// linkDir 建一个目录链接：Windows 用 junction，类 Unix 用 symlink。
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	mkdir(t, filepath.Dir(link))
	if runtime.GOOS == "windows" {
		out, err := execMKLink(link, target)
		if err != nil {
			t.Fatalf("mklink /J %s %s: %v: %s", link, target, err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func execMKLink(link, target string) (string, error) {
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	return string(out), err
}

func bothAgents() []string { return []string{share.AgentClaude, share.AgentCodex} }

func TestScanNoAgents(t *testing.T) {
	c := setUp(t)
	rep, problems, err := Scan(c, nil)
	if err != nil {
		t.Fatalf("空扫描不该整轮失败：%v", err)
	}
	if rep.Skills == nil || rep.MCPs == nil || len(rep.Skills)+len(rep.MCPs) != 0 || len(problems) != 0 {
		t.Errorf("空扫描 = %+v, %v", rep, problems)
	}
	if rep.SHA() == "" {
		t.Error("空清单也要有指纹")
	}
}

// 同一份内容经链接和共享目录出现在多个 agent 面前，是一个条目。
func TestScanSkillsMergeByRealDir(t *testing.T) {
	c := setUp(t)
	real := filepath.Join(c.AgentsDir, "demo")
	skillMD := "---\nname: demo\ndescription: 演示用的 skill\n---\n\n# Demo\n"
	writeFile(t, filepath.Join(real, "SKILL.md"), skillMD)
	writeFile(t, filepath.Join(real, "scripts", "run.sh"), "echo hi\n")
	// 排除项不进清单。
	writeFile(t, filepath.Join(real, "node_modules", "x", "index.js"), "x")
	writeFile(t, filepath.Join(real, ".git", "config"), "x")
	// Claude 的目录里是一个链接；Codex 的目录里是另一个名字的链接，指向同一处。
	linkDir(t, real, filepath.Join(c.SkillsDir("claude"), "demo"))
	linkDir(t, real, filepath.Join(c.SkillsDir("codex"), "renamed"))

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.Skills) != 1 {
		t.Fatalf("skills = %+v", rep.Skills)
	}
	got := rep.Skills[0]
	// 名字取真实目录名；agents 不重复（Codex 经专属目录与共享目录各看到一次）。
	want := share.CatalogItem{
		Key:         real,
		Name:        "demo",
		Agents:      bothAgents(),
		Description: "演示用的 skill",
		FileCount:   2,
		Size:        int64(len(skillMD) + len("echo hi\n")),
	}
	if got.Key != want.Key || got.Name != want.Name || got.Description != want.Description ||
		got.FileCount != want.FileCount || got.Size != want.Size || got.NameClash ||
		got.ContentSHA == "" || !reflect.DeepEqual(got.Agents, want.Agents) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	// 只装了 Claude Code 时，只有它一个 agent。
	if rep, _, err = Scan(c, []string{share.AgentClaude}); err != nil {
		t.Fatal(err)
	}
	if len(rep.Skills) != 1 || !reflect.DeepEqual(rep.Skills[0].Agents, []string{share.AgentClaude}) {
		t.Errorf("只检测到 Claude Code 时 = %+v", rep.Skills)
	}
}

func TestScanSkillFingerprintFollowsContent(t *testing.T) {
	c := setUp(t)
	real := filepath.Join(c.AgentsDir, "demo")
	writeFile(t, filepath.Join(real, "SKILL.md"), "---\ndescription: v1\n---\n")
	first, _, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(real, "SKILL.md"), "---\ndescription: v2\n---\n")
	second, _, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if first.SHA() == second.SHA() || first.Skills[0].ContentSHA == second.Skills[0].ContentSHA {
		t.Error("内容变了，指纹没变")
	}
	third, _, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if second.SHA() != third.SHA() {
		t.Error("同样的内容两次扫描的指纹不同")
	}
}

func TestScanSkillsProblems(t *testing.T) {
	c := setUp(t)
	// 没有 SKILL.md 的目录不是 skill，也不算毛病。
	writeFile(t, filepath.Join(c.AgentsDir, "not-a-skill", "README.md"), "x")
	// 目录里有链接：不进清单，报一条。
	withLink := filepath.Join(c.AgentsDir, "with-link")
	writeFile(t, filepath.Join(withLink, "SKILL.md"), "---\ndescription: has a link\n---\n")
	mkdir(t, filepath.Join(c.AgentsDir, "elsewhere"))
	linkDir(t, filepath.Join(c.AgentsDir, "elsewhere"), filepath.Join(withLink, "sub"))
	// 两份不同内容叫同一个名字：都标上。
	writeFile(t, filepath.Join(c.AgentsDir, "clash", "SKILL.md"), "---\ndescription: from shared dir\n---\n")
	writeFile(t, filepath.Join(c.SkillsDir("claude"), "clash", "SKILL.md"), "---\ndescription: from claude\n---\n")

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(rep.Skills))
	for i, item := range rep.Skills {
		names[i] = item.Name
		if item.Name == "clash" && !item.NameClash {
			t.Errorf("%+v 该标 nameClash", item)
		}
	}
	if strings.Join(names, ",") != "clash,clash" {
		t.Errorf("清单里的 skill = %v；want 两个 clash", names)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "with-link") || !strings.Contains(problems[0], "链接") {
		t.Errorf("problems = %v", problems)
	}
}

func TestScanMCPMergesAndMasks(t *testing.T) {
	c := setUp(t)
	const (
		apiKey       = "sk-ant-" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ" // 符合真实密钥的形态
		queryToken   = "query-secret-value-0001"
		bearerToken  = "bearer-secret-value-0001"
		fsArgsMarker = "/tmp-workspace-marker"
	)
	writeFile(t, c.ClaudeJSON, `{"oauthAccount": {"accountUuid": "private-account-uuid"},
	  "mcpServers": {
	    "filesystem": {"type": "stdio", "command": "npx", "args": ["-y", "server-fs", "`+fsArgsMarker+`"],
	                   "env": {"API_KEY": "`+apiKey+`", "NODE_ENV": "production"}},
	    "remote": {"type": "http", "url": "https://mcp.example.invalid/mcp?token=`+queryToken+`",
	               "headers": {"Authorization": "Bearer `+bearerToken+`"}}
	  }}`)
	// Codex 里有一份完全相同的 filesystem 定义：归并成一个条目。
	writeFile(t, filepath.Join(c.CodexDir, "config.toml"), `
[mcp_servers.filesystem]
command = "npx"
args = ["-y", "server-fs", "`+fsArgsMarker+`"]
[mcp_servers.filesystem.env]
API_KEY = "`+apiKey+`"
NODE_ENV = "production"

[mcp_servers.github]
url = "https://api.githubcopilot.com/mcp/"
bearer_token_env_var = "GITHUB_TOKEN"
`)

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.MCPs) != 3 {
		t.Fatalf("mcps = %+v", rep.MCPs)
	}
	byName := map[string]share.CatalogItem{}
	for _, item := range rep.MCPs {
		byName[item.Name] = item
	}
	fs := byName["filesystem"]
	if !reflect.DeepEqual(fs.Agents, bothAgents()) || fs.Key != "claude/filesystem" || fs.Transport != "stdio" ||
		fs.Command != "npx" || !reflect.DeepEqual(fs.Secrets, []string{"API_KEY"}) || fs.HasLeftover {
		t.Errorf("filesystem = %+v", fs)
	}
	remote := byName["remote"]
	if !reflect.DeepEqual(remote.Agents, []string{"claude"}) || remote.Transport != "http" ||
		remote.Command != "" || !reflect.DeepEqual(remote.Secrets, []string{"HEADER__AUTHORIZATION", "URL__TOKEN"}) {
		t.Errorf("remote = %+v", remote)
	}
	if github := byName["github"]; !reflect.DeepEqual(github.Secrets, []string{"GITHUB_TOKEN"}) {
		t.Errorf("github = %+v", github)
	}

	// 不变量（设计文档 §7.2、§10.3）：清单里没有配置值。
	b, _ := json.Marshal(rep)
	for _, leak := range []string{apiKey, queryToken, bearerToken, fsArgsMarker, "mcp.example.invalid",
		"production", "api.githubcopilot.com", "private-account-uuid"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("清单里带出了 %q", leak)
		}
	}
}

// 单个 agent 的配置文件手改坏了：记一条 problem，skill 照常上报，整轮不失败。
func TestScanBadClaudeJSONKeepsSkills(t *testing.T) {
	c := setUp(t)
	writeFile(t, filepath.Join(c.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	writeFile(t, c.ClaudeJSON, "{not json")

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatalf("单个配置坏了不该整轮失败：%v", err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "claude") || !strings.Contains(problems[0], "失败") {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Name != "demo" {
		t.Errorf("skills = %+v；坏了的配置不该拖累 skill 上报", rep.Skills)
	}
	if len(rep.MCPs) != 0 {
		t.Errorf("mcps = %+v", rep.MCPs)
	}
}

// 同名但内容不同的 MCP 定义跨 agent：两条都进清单，都标 nameClash。
func TestScanMCPNameClashAcrossAgents(t *testing.T) {
	c := setUp(t)
	writeFile(t, c.ClaudeJSON, `{"mcpServers": {"shared": {"type": "stdio", "command": "npx", "args": ["a"]}}}`)
	writeFile(t, filepath.Join(c.CodexDir, "config.toml"), `
[mcp_servers.shared]
command = "bun"
args = ["b"]
`)

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.MCPs) != 2 {
		t.Fatalf("mcps = %+v", rep.MCPs)
	}
	for _, item := range rep.MCPs {
		if item.Name != "shared" || !item.NameClash {
			t.Errorf("%+v 该标 nameClash", item)
		}
	}
}

// fakeServer 记录设备发来的请求，并能让某一步失败。
type fakeServer struct {
	t         *testing.T
	mu        sync.Mutex
	registers []share.DeviceInfo
	jobsCalls int
	catalogs  []share.CatalogReport
	fail      string // register | jobs | catalog
}

func (f *fakeServer) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /api/device/register":
		if f.fail == "register" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var info share.DeviceInfo
		if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
			f.t.Errorf("decode register: %v", err)
		}
		f.registers = append(f.registers, info)
		_, _ = w.Write([]byte(`{"id":"dev-1"}`))
	case "GET /api/device/jobs":
		if f.fail == "jobs" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		f.jobsCalls++
		_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
	case "PUT /api/device/catalog":
		if f.fail == "catalog" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var rep share.CatalogReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			f.t.Errorf("decode catalog: %v", err)
		}
		f.catalogs = append(f.catalogs, rep)
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
}

func newSyncer(t *testing.T) (*Syncer, *fakeServer) {
	t.Helper()
	f := &fakeServer{t: t}
	ts := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(ts.Close)
	return New(Config{ServerURL: ts.URL, Token: "tok", Agents: setUp(t), Quiet: true}), f
}

func TestTickRegistersAndReportsOnce(t *testing.T) {
	s, f := newSyncer(t)
	skill := filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md")
	writeFile(t, skill, "---\ndescription: v1\n---\n")
	ctx := context.Background()

	s.Tick(ctx)
	if len(f.registers) != 1 || f.jobsCalls != 1 || len(f.catalogs) != 1 {
		t.Fatalf("首轮：register %d，jobs %d，catalog %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}
	info := f.registers[0]
	if info.Name == "" || info.Platform != runtime.GOOS || info.Version != version.Version ||
		!info.CatalogEnabled || !reflect.DeepEqual(info.Agents, bothAgents()) {
		t.Errorf("register = %+v", info)
	}
	if len(f.catalogs[0].Skills) != 1 {
		t.Errorf("catalog = %+v", f.catalogs[0])
	}

	// 没有变化：不再登记，也不再上报清单；jobs 每轮都取。
	s.Tick(ctx)
	if len(f.registers) != 1 || f.jobsCalls != 2 || len(f.catalogs) != 1 {
		t.Errorf("第二轮：register %d，jobs %d，catalog %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}

	// 内容变了才再报一次。
	writeFile(t, skill, "---\ndescription: v2\n---\n")
	s.Tick(ctx)
	if len(f.catalogs) != 2 || f.catalogs[0].Skills[0].ContentSHA == f.catalogs[1].Skills[0].ContentSHA {
		t.Errorf("内容变化后没有重新上报：%d 次", len(f.catalogs))
	}
}

func TestTickCatalogSwitch(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	ctx := context.Background()

	settings, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.CatalogEnabled() {
		t.Error("清单上报默认应当是开的")
	}
	if err := settings.SetCatalog(false); err != nil {
		t.Fatal(err)
	}
	s.Tick(ctx)
	if len(f.registers) != 1 || f.registers[0].CatalogEnabled || f.jobsCalls != 1 || len(f.catalogs) != 0 {
		t.Errorf("关闭上报：register %+v，jobs %d，catalog %d", f.registers, f.jobsCalls, len(f.catalogs))
	}

	// 重新打开：登记一次把开关同步过去，清单跟着上报。
	reloaded, err := client.LoadSettings()
	if err != nil || reloaded.CatalogEnabled() {
		t.Fatalf("重新读取设置 = %v, %v", reloaded, err)
	}
	if err := reloaded.SetCatalog(true); err != nil {
		t.Fatal(err)
	}
	s.Tick(ctx)
	if len(f.registers) != 2 || !f.registers[1].CatalogEnabled || len(f.catalogs) != 1 {
		t.Errorf("重新打开：register %d，catalog %d", len(f.registers), len(f.catalogs))
	}
}

func TestTickStopsAtFirstFailure(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	ctx := context.Background()

	f.fail = "register"
	s.Tick(ctx)
	if len(f.registers)+f.jobsCalls+len(f.catalogs) != 0 {
		t.Errorf("登记失败后不该继续：%d %d %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}
	f.fail = "jobs"
	s.Tick(ctx)
	if len(f.registers) != 1 || len(f.catalogs) != 0 {
		t.Errorf("取指令失败后不该上报清单：%d %d", len(f.registers), len(f.catalogs))
	}
	f.fail = ""
	s.Tick(ctx)
	if len(f.catalogs) != 1 {
		t.Errorf("服务端恢复后没有重试：catalog %d", len(f.catalogs))
	}
}

func TestTickNoDetectedAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	c := agentcfg.Config{}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{t: t}
	ts := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(ts.Close)

	New(Config{ServerURL: ts.URL, Token: "tok", Agents: c, Quiet: true}).Tick(context.Background())
	if len(f.registers) != 1 || f.registers[0].Agents == nil || len(f.registers[0].Agents) != 0 {
		t.Errorf("没有 agent 时 agents 应当是空切片而不是 null：%+v", f.registers)
	}
	if len(f.catalogs) != 1 || f.catalogs[0].Skills == nil || f.catalogs[0].MCPs == nil {
		t.Errorf("空清单的两个切片应当是 [] 而不是 null：%+v", f.catalogs)
	}
}
