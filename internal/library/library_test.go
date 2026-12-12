package library

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"time"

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
	// 目录里有链接：进不了清单（分享不了），但要在清单里带着原因出现——网页上
	// 显示成灰色的行，用户才知道有这个 skill、为什么分享不了。日志照报。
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
		if item.Name == "with-link" && (item.Problem == "" || item.ContentSHA != "" || item.NameClash) {
			t.Errorf("with-link 应带着原因、没有内容指纹、不算同名冲突：%+v", item)
		}
	}
	if strings.Join(names, ",") != "clash,clash,with-link" {
		t.Errorf("清单里的 skill = %v；want 两个 clash 和带着问题的 with-link", names)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "with-link") || !strings.Contains(problems[0], "链接") {
		t.Errorf("problems = %v", problems)
	}
}

// 进不了清单的条目不参与同名判断：同名的那份好好的，不能因为另一份有问题
// 就被标成冲突。
func TestScanSkillsProblemDoesNotClash(t *testing.T) {
	c := setUp(t)
	writeFile(t, filepath.Join(c.AgentsDir, "demo", "SKILL.md"), "---\ndescription: good\n---\n")
	bad := filepath.Join(c.SkillsDir("claude"), "demo")
	writeFile(t, filepath.Join(bad, "SKILL.md"), "---\ndescription: has a link\n---\n")
	mkdir(t, filepath.Join(c.AgentsDir, "elsewhere"))
	linkDir(t, filepath.Join(c.AgentsDir, "elsewhere"), filepath.Join(bad, "sub"))

	rep, _, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	problems := 0
	for _, item := range rep.Skills {
		if item.NameClash {
			t.Errorf("%+v 不该标 nameClash", item)
		}
		if item.Problem != "" {
			problems++
		}
	}
	if len(rep.Skills) != 2 || problems != 1 {
		t.Errorf("skills = %+v；want 一份好的 demo 和一份带问题的 demo", rep.Skills)
	}
}

// 同名同内容的多份副本不算冲突：一个 skill 分别装给不共用目录的几个 agent，
// 就是几份一模一样的真实目录，发哪一份都一样。
func TestScanSkillsSameNameSameContentIsNotClash(t *testing.T) {
	c := setUp(t)
	skillMD := "---\ndescription: 两份一样的\n---\n"
	// 共享目录里一份实体，Claude 自己的目录里另一份实体（不是链接）。
	writeFile(t, filepath.Join(c.AgentsDir, "demo", "SKILL.md"), skillMD)
	writeFile(t, filepath.Join(c.SkillsDir("claude"), "demo", "SKILL.md"), skillMD)

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.Skills) != 2 || rep.Skills[0].Name != "demo" || rep.Skills[1].Name != "demo" ||
		rep.Skills[0].ContentSHA != rep.Skills[1].ContentSHA {
		t.Fatalf("skills = %+v；want 同名同指纹的两份 demo", rep.Skills)
	}
	for _, item := range rep.Skills {
		if item.NameClash {
			t.Errorf("%s：同名同内容不该标 nameClash", item.Key)
		}
	}
}

// 多级链接解析到底：agent 目录 → 工具的 library 目录 → 共享目录是两跳，清单里
// 只能有一个条目，指纹按最终目录里的文件算。只解析一跳时中间那个链接会被
// 当成真实目录，走出一份空清单——同一个目录就成了「同名不同内容」。
func TestScanSkillsFollowsLinkChain(t *testing.T) {
	c := setUp(t)
	real := filepath.Join(c.AgentsDir, "demo")
	skillMD := "---\ndescription: 经两跳链接可见\n---\n"
	writeFile(t, filepath.Join(real, "SKILL.md"), skillMD)
	// library 目录里是一个链接，指向共享目录里的实体；Claude 的目录再链到它。
	mid := filepath.Join(c.Home("claude"), "library", "demo")
	mkdir(t, filepath.Dir(mid))
	linkDir(t, real, mid)
	linkDir(t, mid, filepath.Join(c.SkillsDir("claude"), "demo"))

	rep, problems, err := Scan(c, bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.Skills) != 1 {
		t.Fatalf("skills = %+v；want 一个 demo", rep.Skills)
	}
	got := rep.Skills[0]
	if got.Key != real || got.Name != "demo" || got.FileCount != 1 || got.Size != int64(len(skillMD)) {
		t.Errorf("got %+v；want 真实目录 %s 里的 1 个文件", got, real)
	}
}

// 扫描时给「仅本机可用」的 MCP 打标：地址是本机回环的、命令写成绝对路径的。
// 装到别的设备上不能用，清单行和导入确认框靠这个标记提醒。
func TestScanMCPMarksLocalOnly(t *testing.T) {
	c := setUp(t)
	writeFile(t, c.ClaudeJSON, `{"mcpServers": {
	  "local-proxy": {"type": "http", "url": "http://127.0.0.1:3425/mcp"},
	  "absolute": {"type": "stdio", "command": "C:\\Users\\me\\bin\\tool.exe"},
	  "portable": {"type": "stdio", "command": "npx", "args": ["-y", "server-x"]}
	}}`)

	rep, problems, err := Scan(c, []string{share.AgentClaude})
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	byName := map[string]share.CatalogItem{}
	for _, it := range rep.MCPs {
		byName[it.Name] = it
	}
	for _, name := range []string{"local-proxy", "absolute"} {
		if !byName[name].LocalOnly {
			t.Errorf("%s 仅本机可用，该标 localOnly：%+v", name, byName[name])
		}
	}
	if byName["portable"].LocalOnly {
		t.Errorf("portable 可以装到别的机器上，不该标：%+v", byName["portable"])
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
	order     []string // 设备端点被调用的先后：register | jobs | catalog | installs
	fail      string   // register | jobs | catalog
	longPoll  bool     // 认等待式取指令：带 wait 的请求回 X-Lumen-Long-Poll
	waits     []string // 取指令请求带的 wait（整秒）
	installs  int      // 安装状态上报的次数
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
		f.order = append(f.order, "register")
		_, _ = w.Write([]byte(`{"id":"dev-1"}`))
	case "GET /api/device/jobs":
		if f.fail == "jobs" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		f.jobsCalls++
		f.order = append(f.order, "jobs")
		if wait := r.URL.Query().Get("wait"); wait != "" && f.longPoll {
			f.waits = append(f.waits, wait)
			// 真实服务端会挂起；这里立刻回空，验证的是设备端连续等待的节奏
			w.Header().Set("X-Lumen-Long-Poll", "1")
		}
		_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
	case "PUT /api/device/installs":
		f.installs++
		f.order = append(f.order, "installs")
		_, _ = w.Write([]byte(`{"ok":true}`))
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
		f.order = append(f.order, "catalog")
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

// 等待式取指令（PollWait）：服务端认等待式时，一轮里没有指令就连续等待，到
// 本轮间隔用完才做清单上报等收尾——指令在任何时刻到达都几乎立刻取到。服务端
// 立刻回空时，每次至少隔一小会儿再问，不会把它打满。
func TestTickLongPollWaitsUntilHorizon(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	s.cfg.PollWait = 300 * time.Millisecond
	s.pollFor = 1200 * time.Millisecond // 测试里把「一轮」缩短
	f.longPoll = true

	started := time.Now()
	s.Tick(context.Background())
	if elapsed := time.Since(started); elapsed < s.pollFor {
		t.Errorf("一轮不到间隔就结束了：%v", elapsed)
	}
	if f.jobsCalls < 2 {
		t.Errorf("一轮里应该连续取多次指令，实际 %d 次", f.jobsCalls)
	}
	if len(f.waits) != f.jobsCalls {
		t.Errorf("每次取指令都该带 wait：%v（共 %d 次请求）", f.waits, f.jobsCalls)
	}
	if len(f.catalogs) != 1 {
		t.Errorf("间隔用完后要照常上报清单，实际 %d 次", len(f.catalogs))
	}
}

// 旧服务端不认等待式（没有响应头）：每轮还是只取一次，不多等。
func TestTickLongPollOldServerFallsBack(t *testing.T) {
	s, f := newSyncer(t)
	s.cfg.PollWait = 300 * time.Millisecond
	s.pollFor = 1200 * time.Millisecond

	started := time.Now()
	s.Tick(context.Background())
	if f.jobsCalls != 1 {
		t.Errorf("旧服务端每轮只取一次，实际 %d 次", f.jobsCalls)
	}
	if elapsed := time.Since(started); elapsed > 900*time.Millisecond {
		t.Errorf("旧服务端不该多等，实际一轮 %v", elapsed)
	}
}

// 开了等待式，进程的第一轮要先上报清单再开始等待：一轮要持续整个间隔，等它
// 结束才上报的话，刚启动的设备要一分钟之后才出现在网页上。
func TestTickLongPollReportsCatalogBeforeWaiting(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	s.cfg.PollWait = 300 * time.Millisecond
	s.pollFor = 1200 * time.Millisecond
	f.longPoll = true

	s.Tick(context.Background())
	if len(f.order) < 3 || f.order[0] != "register" || f.order[1] != "catalog" || f.order[2] != "jobs" {
		t.Errorf("第一轮应先上报清单再等待指令，实际顺序：%v", f.order)
	}
}

// 指纹缓存（60 秒循环的扫描优化）：大小与修改时间（含纳秒）都没变的文件不重读。
// 证明方式：把内容换成同长度的不同字节、再把 mtime 拨回原值——缓存命中的话
// 指纹不变（哈希来自缓存而不是重读）；一旦重读，sha 必变。大小变了则必须重读。
func TestScanCacheSkipsUnchangedFiles(t *testing.T) {
	c := setUp(t)
	s := New(Config{Agents: c, Quiet: true})
	skill := filepath.Join(c.AgentsDir, "demo", "SKILL.md")
	writeFile(t, skill, "---\ndescription: v1\n---\n")

	rep1, _, err := s.scanCatalog(bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep1.Skills) != 1 {
		t.Fatalf("skills = %+v", rep1.Skills)
	}
	sha1 := rep1.Skills[0].ContentSHA
	if len(s.shaCache) != 1 {
		t.Fatalf("扫描后缓存应有 1 条，实际 %d 条", len(s.shaCache))
	}
	info, err := os.Stat(skill)
	if err != nil {
		t.Fatal(err)
	}

	// 同长度不同内容 + mtime 拨回原值：缓存命中 → 指纹不变
	if err := os.WriteFile(skill, []byte("---\ndescription: v2\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(skill, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	rep2, _, err := s.scanCatalog(bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Skills[0].ContentSHA != sha1 {
		t.Fatal("大小与 mtime 都没变的文件被重读了：缓存未生效")
	}

	// 大小变了：必须重读，新内容进指纹
	writeFile(t, skill, "---\ndescription: v3 更长\n---\n")
	rep3, _, err := s.scanCatalog(bothAgents())
	if err != nil {
		t.Fatal(err)
	}
	if rep3.Skills[0].ContentSHA == sha1 {
		t.Fatal("内容变了指纹没变：没有重读")
	}
}

// 缓存不得无界增长：skill 被删之后，它的缓存条目在下一轮扫描结束时应被清掉。
func TestScanCachePrunesVanishedPaths(t *testing.T) {
	c := setUp(t)
	s := New(Config{Agents: c, Quiet: true})
	writeFile(t, filepath.Join(c.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	if _, _, err := s.scanCatalog(bothAgents()); err != nil {
		t.Fatal(err)
	}
	if len(s.shaCache) == 0 {
		t.Fatal("扫描后缓存应有条目")
	}
	if err := os.RemoveAll(filepath.Join(c.AgentsDir, "demo")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.scanCatalog(bothAgents()); err != nil {
		t.Fatal(err)
	}
	if len(s.shaCache) != 0 {
		t.Fatalf("已删文件的缓存条目应被清掉，还剩 %d 条", len(s.shaCache))
	}
}

// BenchmarkScanCache 对比带缓存与不带缓存的扫描：同一个 400 文件的 skill，
// cold（每轮全读全哈希）与 warm（未变文件只 stat）各跑一份。省下的是文件读取
// 与哈希，省不下的是 walk 本身。
func BenchmarkScanCache(b *testing.B) {
	for _, cached := range []bool{false, true} {
		name := "cold"
		if cached {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			home := b.TempDir()
			b.Setenv("USERPROFILE", home)
			b.Setenv("HOME", home)
			b.Setenv("LUMEN_CONFIG_DIR", b.TempDir())
			c := agentcfg.Config{}
			if err := c.Fill(); err != nil {
				b.Fatal(err)
			}
			for _, d := range []string{c.ClaudeDir, c.CodexDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					b.Fatal(err)
				}
			}
			real := filepath.Join(c.AgentsDir, "bench")
			if err := os.MkdirAll(real, 0o755); err != nil {
				b.Fatal(err)
			}
			body := bytes.Repeat([]byte("0123456789abcdef"), 1024) // 16KB × 400 ≈ 6.5MB
			for i := 0; i < 400; i++ {
				if err := os.WriteFile(filepath.Join(real, fmt.Sprintf("f%03d.txt", i)), body, 0o644); err != nil {
					b.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(real, "SKILL.md"), []byte("---\ndescription: bench\n---\n"), 0o644); err != nil {
				b.Fatal(err)
			}
			detected := bothAgents()
			if !cached {
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, _, err := Scan(c, detected); err != nil {
						b.Fatal(err)
					}
				}
				return
			}
			s := New(Config{Agents: c, Quiet: true})
			if _, _, err := s.scanCatalog(detected); err != nil { // 预热缓存
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := s.scanCatalog(detected); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
