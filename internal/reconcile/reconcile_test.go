package reconcile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
)

// T4：端到端——真实 git 仓库（t.TempDir 里的本地 origin，系统 git）走
// install → update（版本 +1、旧实体清理）→ delete → uninstall；blocked 保留
// 旧版；pull 失败整轮跳过（已装内容不动）。测试绝不碰真实 HOME 与真实
// keyring：agent 目录显式指向临时目录，密钥用环境变量兜底。

type recFixture struct {
	agents  agentcfg.Config
	libDir  string
	syncDir string
	ledger  *library.Ledger
	origin  string
}

func newRecFixture(t *testing.T) *recFixture {
	t.Helper()
	home := t.TempDir()
	agents := agentcfg.Config{
		ClaudeDir:  filepath.Join(home, ".claude"),
		ClaudeJSON: filepath.Join(home, ".claude.json"),
		CodexDir:   filepath.Join(home, ".codex"),
		AgentsDir:  filepath.Join(home, ".agents", "skills"),
	}
	// 目录存在即 detected（agentcfg.Detected 的语义），绝不碰真实家目录
	for _, d := range []string{agents.ClaudeDir, agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ledger, err := library.OpenLedger(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	base := t.TempDir()
	f := &recFixture{
		agents:  agents,
		libDir:  filepath.Join(base, "library"),
		syncDir: filepath.Join(base, "sync"),
		ledger:  ledger,
		origin:  filepath.Join(base, "origin"),
	}
	if err := os.MkdirAll(f.origin, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.origin, "init", "-b", "main")
	return f
}

func (f *recFixture) reconciler() *Reconciler {
	return &Reconciler{
		Repo:       f.origin,
		Ref:        "main",
		LibraryDir: f.libDir,
		SyncDir:    f.syncDir,
		Ledger:     f.ledger,
		Agents:     f.agents,
		Quiet:      true,
	}
}

// gitRun 跑一个 git 命令，配置与全局/系统配置完全隔离（不读本机 gitconfig，
// 身份用环境变量注入——测试仓库绝不落进真实机器的状态；HOME 指向临时目录，
// git 不会再碰真实的家目录）。
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	emptyCfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyCfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+emptyCfg,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=smoke", "GIT_AUTHOR_EMAIL=smoke@example.com",
		"GIT_COMMITTER_NAME=smoke", "GIT_COMMITTER_EMAIL=smoke@example.com",
		"HOME="+t.TempDir(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func commitOrigin(t *testing.T, origin, msg string) {
	t.Helper()
	gitRun(t, origin, "add", "-A")
	gitRun(t, origin, "commit", "--allow-empty", "-m", msg)
}

func writeOriginSkill(t *testing.T, origin, name, body string) {
	t.Helper()
	p := filepath.Join(origin, "skills", name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeOriginMCP(t *testing.T, origin, name, body string) {
	t.Helper()
	p := filepath.Join(origin, "mcp", name+".yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertContains(t *testing.T, what string, list []string, want string) {
	t.Helper()
	for _, v := range list {
		if v == want {
			return
		}
	}
	t.Fatalf("%s 应含 %q：%v", what, want, list)
}

func assertNotContains(t *testing.T, what string, list []string, want string) {
	t.Helper()
	for _, v := range list {
		if v == want {
			t.Fatalf("%s 不应含 %q：%v", what, want, list)
		}
	}
}

func TestReconcileInstallUpdateRemove(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "greet", "---\nname: greet\ndescription: 打招呼\n---\n# hi\n")
	writeOriginMCP(t, f.origin, "echo", "transport: stdio\ncommand: echo\nargs:\n  - echo-smoke-probe\n")
	commitOrigin(t, f.origin, "seed")

	r := f.reconciler()
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round1 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Installed", res.Installed, "greet")
	assertContains(t, "Installed", res.Installed, "echo")
	skillID := ShareID(RepoSlug(f.origin), "greet")
	mcpID := ShareID(RepoSlug(f.origin), "echo")

	// skill：两个 agent 的 junction 都在，实体在 library/skills/<id>/1
	for _, dir := range []string{f.agents.SkillsDir("claude"), f.agents.SkillsDir("codex")} {
		entries, err := agentcfg.ListSkillDirs(dir)
		if err != nil || len(entries) != 1 || entries[0].Name != "greet" || !entries[0].IsLink {
			t.Fatalf("dir %s entries=%v err=%v", dir, entries, err)
		}
	}
	entity := filepath.Join(f.libDir, "skills", skillID, "1")
	if b, err := os.ReadFile(filepath.Join(entity, "SKILL.md")); err != nil || !strings.Contains(string(b), "# hi") {
		t.Fatalf("entity err=%v", err)
	}
	rec, err := f.ledger.Get(skillID)
	if err != nil || rec == nil || rec.Version != 1 || rec.State != "ok" {
		t.Fatalf("skill rec = %+v err=%v", rec, err)
	}
	// mcp：两家的配置都写入了命令参数（明文，无槽）
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), "echo-smoke-probe") {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
	tb, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml"))
	if err != nil || !strings.Contains(string(tb), "echo-smoke-probe") {
		t.Fatalf("config.toml = %s err=%v", tb, err)
	}
	if rec, _ = f.ledger.Get(mcpID); rec == nil || rec.State != "ok" {
		t.Fatalf("mcp rec = %+v", rec)
	}
	// 结果落盘，sync status 消费
	last, err := LoadLastResult(f.syncDir)
	if err != nil || last == nil || len(last.Installed) != 2 {
		t.Fatalf("last-result = %+v err=%v", last, err)
	}

	// 同仓库同内容再对账一轮 → 全 no-op，版本不动
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" ||
		len(res.Installed)+len(res.Updated)+len(res.Removed)+len(res.Blocked)+len(res.Failed) != 0 {
		t.Fatalf("no-op round: %+v err=%v skipped=%q", res, err, res.Skipped)
	}
	if rec, _ = f.ledger.Get(skillID); rec.Version != 1 {
		t.Fatalf("no-op round 动了版本：%+v", rec)
	}

	// 更新：改 SKILL.md + commit → 版本 +1、旧实体清理
	writeOriginSkill(t, f.origin, "greet", "---\nname: greet\ndescription: 打招呼\n---\n# hi v2\n")
	commitOrigin(t, f.origin, "update greet")
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round2 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Updated", res.Updated, "greet")
	if rec, _ = f.ledger.Get(skillID); rec.Version != 2 {
		t.Fatalf("update 后版本 = %+v", rec)
	}
	if _, err := os.Stat(filepath.Join(f.libDir, "skills", skillID, "1")); !os.IsNotExist(err) {
		t.Fatal("旧版本实体应清理")
	}
	if b, err := os.ReadFile(filepath.Join(f.libDir, "skills", skillID, "2", "SKILL.md")); err != nil || !strings.Contains(string(b), "v2") {
		t.Fatalf("新实体 err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(f.agents.SkillsDir("claude"), "greet")); err != nil {
		t.Fatalf("junction 应还在：%v", err)
	}

	// 删除：仓库树里去掉 → 卸载（junction、实体、记账全清）
	os.RemoveAll(filepath.Join(f.origin, "skills", "greet"))
	commitOrigin(t, f.origin, "remove greet")
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round3 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Removed", res.Removed, "greet")
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("claude"), "greet")); !os.IsNotExist(err) {
		t.Fatal("卸载后 junction 应消失")
	}
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("codex"), "greet")); !os.IsNotExist(err) {
		t.Fatal("卸载后 codex junction 应消失")
	}
	// 版本实体目录消失（library 会留空父目录，与分享卸载同规）
	if _, err := os.Stat(filepath.Join(f.libDir, "skills", skillID, "2")); !os.IsNotExist(err) {
		t.Fatal("卸载后实体应消失")
	}
	if rec, _ = f.ledger.Get(skillID); rec != nil {
		t.Fatal("卸载后记账应清除")
	}
	// echo 未动
	if rec, _ = f.ledger.Get(mcpID); rec == nil || rec.State != "ok" {
		t.Fatal("无关条目不应被卸载")
	}
}

func TestReconcileBlockedKeepsOldVersion(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "clean", "---\nname: clean\ndescription: d\n---\nv1\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	if res, err := r.Reconcile(context.Background()); err != nil || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v", res, err)
	}
	skillID := ShareID(RepoSlug(f.origin), "clean")

	// 推一版带密钥的：blocked，保留旧版（junction 与记账都还是 v1 的内容）
	writeOriginSkill(t, f.origin, "clean", "---\nname: clean\ndescription: d\n---\nv2\n")
	write(t, filepath.Join(f.origin, "skills", "clean", "creds.txt"),
		"api_key = \"sk-ant-abcdefghijklmnopqrst\"\n")
	commitOrigin(t, f.origin, "leaky update")
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round2 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Blocked", res.Blocked, "clean")
	rec, _ := f.ledger.Get(skillID)
	if rec == nil || rec.Version != 1 || rec.State != "ok" {
		t.Fatalf("blocked 应保留旧版：%+v", rec)
	}
	b, err := os.ReadFile(filepath.Join(f.libDir, "skills", skillID, "1", "SKILL.md"))
	if err != nil || !strings.Contains(string(b), "v1") {
		t.Fatalf("旧实体被动过：%s err=%v", b, err)
	}
	// 修好（去掉密钥文件）→ 更新到 v2
	os.Remove(filepath.Join(f.origin, "skills", "clean", "creds.txt"))
	commitOrigin(t, f.origin, "fix")
	res, err = r.Reconcile(context.Background())
	if err != nil || len(res.Updated) != 1 {
		t.Fatalf("round3 = %+v err=%v", res, err)
	}
	if rec, _ = f.ledger.Get(skillID); rec.Version != 2 {
		t.Fatalf("修复后版本 = %+v", rec)
	}
}

func TestReconcilePullFailureSkipsRound(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "stay", "---\nname: stay\ndescription: d\n---\nkeep\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	if res, err := r.Reconcile(context.Background()); err != nil || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v", res, err)
	}
	skillID := ShareID(RepoSlug(f.origin), "stay")

	// origin 整个没了：pull 必败 → 整轮跳过，已装内容绝不卸载
	os.RemoveAll(f.origin)
	res, err := r.Reconcile(context.Background())
	if res.Skipped == "" {
		t.Fatalf("应 Skipped：%+v err=%v", res, err)
	}
	if err == nil {
		t.Fatal("拉不起整轮应返回错误")
	}
	rec, _ := f.ledger.Get(skillID)
	if rec == nil || rec.Version != 1 {
		t.Fatalf("跳过的轮不得动账本：%+v", rec)
	}
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("claude"), "stay")); err != nil {
		t.Fatalf("跳过的轮不得动 junction：%v", err)
	}
}

func TestReconcileMCPNeedsSecretThenRetry(t *testing.T) {
	f := newRecFixture(t)
	writeOriginMCP(t, f.origin, "keyed",
		"transport: stdio\ncommand: echo\n"+
			"args:\n  - --token={{lumen-secret:TOK}}\n"+
			"env:\n  DEMO_KEY: \"{{lumen-secret:DEMO_KEY}}\"\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	mcpID := ShareID(RepoSlug(f.origin), "keyed")

	// 槽没录：needs_secret（Blocked 桶）、不写任何配置、记账版本 1
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round1 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Blocked", res.Blocked, "keyed")
	rec, _ := f.ledger.Get(mcpID)
	if rec == nil || rec.State != "needs_secret" || rec.Version != 1 {
		t.Fatalf("rec = %+v", rec)
	}
	if !strings.Contains(rec.Detail, "DEMO_KEY") || !strings.Contains(rec.Detail, "TOK") {
		t.Fatalf("detail = %q", rec.Detail)
	}
	if b, err := os.ReadFile(f.agents.ClaudeJSON); err == nil && strings.Contains(string(b), "keyed") {
		t.Fatalf("needs_secret 不应写配置：%s", b)
	}

	// 录入（环境变量兜底）→ 同内容重试，版本不涨，配置里有明文
	t.Setenv("LUMEN_SECRET_DEMO_KEY", "demo-value")
	t.Setenv("LUMEN_SECRET_TOK", "tok-value")
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round2 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Installed/Updated", append(res.Installed, res.Updated...), "keyed")
	rec, _ = f.ledger.Get(mcpID)
	if rec == nil || rec.State != "ok" || rec.Version != 1 {
		t.Fatalf("重试后 rec = %+v", rec)
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), "demo-value") || !strings.Contains(string(cb), "tok-value") {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
}

func TestReconcileRepoSwitchRemovesOldSlug(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "old", "---\nname: old\ndescription: d\n---\nx\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	if res, err := r.Reconcile(context.Background()); err != nil || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v", res, err)
	}
	oldID := ShareID(RepoSlug(f.origin), "old")

	// 换仓库（另一个 origin）：旧 slug 的条目不再受管理 → 卸载防僵尸
	other := filepath.Join(filepath.Dir(f.origin), "origin2")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "init", "-b", "main")
	writeOriginSkill(t, other, "new", "---\nname: new\ndescription: d\n---\ny\n")
	commitOrigin(t, other, "seed")
	r2 := &Reconciler{Repo: other, Ref: "main", LibraryDir: f.libDir,
		SyncDir: f.syncDir, Ledger: f.ledger, Agents: f.agents, Quiet: true}
	res, err := r2.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round2 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Removed", res.Removed, "old")
	assertContains(t, "Installed", res.Installed, "new")
	if rec, _ := f.ledger.Get(oldID); rec != nil {
		t.Fatal("旧 slug 记账应清除")
	}
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("claude"), "old")); !os.IsNotExist(err) {
		t.Fatal("旧 slug junction 应卸载")
	}
}

func TestReconcileRefSwitchReclones(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "onmain", "---\nname: onmain\ndescription: d\n---\nx\n")
	commitOrigin(t, f.origin, "main seed")
	gitRun(t, f.origin, "checkout", "-b", "dev")
	os.RemoveAll(filepath.Join(f.origin, "skills", "onmain"))
	writeOriginSkill(t, f.origin, "ondev", "---\nname: ondev\ndescription: d\n---\ny\n")
	commitOrigin(t, f.origin, "dev seed")
	gitRun(t, f.origin, "checkout", "main")

	// 先对账 main
	r := f.reconciler()
	res, err := r.Reconcile(context.Background())
	if err != nil || len(res.Installed) != 1 || res.Installed[0] != "onmain" {
		t.Fatalf("main 轮 = %+v err=%v", res, err)
	}
	// 换 dev：检出重克隆到 dev，条目随分支变化
	rdev := &Reconciler{Repo: f.origin, Ref: "dev", LibraryDir: f.libDir,
		SyncDir: f.syncDir, Ledger: f.ledger, Agents: f.agents, Quiet: true}
	res, err = rdev.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("dev 轮 err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Removed", res.Removed, "onmain")
	assertContains(t, "Installed", res.Installed, "ondev")
}

// T5（闲置轮）：HEAD 没动且已装 skill 完好 → 不重打包。证明方式：在检出工作
// 树里塞一个未提交的密钥文件——打包若跑起来必然命中 redact 进 Blocked，闲置轮
// 它必须缺席。自愈语义不放松：实体被删 → 下一轮同版本重装；上游新提交 →
// 下一轮就更新，都不需要额外触发。
func TestReconcileIdleTickSkipsPackagingButSelfHeals(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "greet", "---\nname: greet\ndescription: 打招呼\n---\n# hi\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v skipped=%q", res, err, res.Skipped)
	}
	skillID := ShareID(RepoSlug(f.origin), "greet")
	entity := filepath.Join(f.libDir, "skills", skillID, "1")

	// 闲置轮：HEAD 没动。未提交的密钥文件不该被看到（打包被跳过）
	write(t, filepath.Join(f.syncDir, "checkout", "skills", "greet", "creds.txt"),
		"api_key = \"sk-ant-abcdefghijklmnopqrst\"\n")
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("idle err=%v skipped=%q", err, res.Skipped)
	}
	if len(res.Installed)+len(res.Updated)+len(res.Removed)+len(res.Blocked)+len(res.Failed) != 0 {
		t.Fatalf("闲置轮应全 no-op（打包被跳过，密钥文件不该被看到）：%+v", res)
	}
	os.Remove(filepath.Join(f.syncDir, "checkout", "skills", "greet", "creds.txt"))

	// 自愈：实体被删（用户清理、同步盘搞坏）→ 下一轮同版本重装，无需新提交
	if err := os.RemoveAll(entity); err != nil {
		t.Fatal(err)
	}
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("heal err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Updated", res.Updated, "greet")
	if b, err := os.ReadFile(filepath.Join(entity, "SKILL.md")); err != nil || !strings.Contains(string(b), "# hi") {
		t.Fatalf("实体应同版本重装：%v", err)
	}
	if rec, _ := f.ledger.Get(skillID); rec == nil || rec.Version != 1 || rec.State != "ok" {
		t.Fatalf("自愈后记账 = %+v", rec)
	}

	// 上游新提交：下一轮就装上，版本 +1
	writeOriginSkill(t, f.origin, "greet", "---\nname: greet\ndescription: 打招呼\n---\n# hi v2\n")
	commitOrigin(t, f.origin, "update greet")
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("update err=%v skipped=%q", err, res.Skipped)
	}
	assertContains(t, "Updated", res.Updated, "greet")
	if rec, _ := f.ledger.Get(skillID); rec == nil || rec.Version != 2 {
		t.Fatalf("新提交应装上：%+v", rec)
	}
}

// 闲置轮不能把「缺记账」当成没事：某个技能的记账没了（被卸载、账本行丢失），
// HEAD 没动也必须在下一轮按期望状态装回来——完整路径一直是这么做的。只核对
// 「账本里已有的记录都完好」会漏掉这种：那一轮之后会一直闲置到上游有新提交。
func TestReconcileIdleTickReinstallsSkillWithoutLedgerRecord(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "greet", "---\nname: greet\ndescription: 打招呼\n---\n# hi\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	if res, err := r.Reconcile(context.Background()); err != nil || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v", res, err)
	}
	skillID := ShareID(RepoSlug(f.origin), "greet")

	// 记账被删（实体还在）：HEAD 没动，下一轮也要补回来。
	if err := f.ledger.Delete(skillID); err != nil {
		t.Fatal(err)
	}
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped != "" {
		t.Fatalf("round2 err=%v skipped=%q", err, res.Skipped)
	}
	if rec, _ := f.ledger.Get(skillID); rec == nil || rec.State != "ok" {
		t.Fatalf("缺记账的技能应在下一轮装回来：记账=%+v res=%+v", rec, res)
	}
}

// 被阻断的 skill 保留旧版之后，闲置轮不再重新打包，但阻断告警要一直都在：原先
// 每一轮都重新算出同一份名单，界面上一直看得见；不能因为跳过了打包就从
// last-result.json 里消失。
func TestReconcileIdleTickKeepsBlockedWarning(t *testing.T) {
	f := newRecFixture(t)
	writeOriginSkill(t, f.origin, "clean", "---\nname: clean\ndescription: d\n---\nv1\n")
	commitOrigin(t, f.origin, "seed")
	r := f.reconciler()
	if res, err := r.Reconcile(context.Background()); err != nil || len(res.Installed) != 1 {
		t.Fatalf("round1 = %+v err=%v", res, err)
	}
	// 推一版带密钥的：blocked，保留旧版。
	writeOriginSkill(t, f.origin, "clean", "---\nname: clean\ndescription: d\n---\nv2\n")
	write(t, filepath.Join(f.origin, "skills", "clean", "creds.txt"),
		"api_key = \"sk-ant-abcdefghijklmnopqrst\"\n")
	commitOrigin(t, f.origin, "leaky update")
	res, err := r.Reconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "Blocked", res.Blocked, "clean")

	// 之后的闲置轮（HEAD 不再动）：告警照旧，旧版也照旧。
	for i := 0; i < 2; i++ {
		res, err = r.Reconcile(context.Background())
		if err != nil || res.Skipped != "" {
			t.Fatalf("idle round %d err=%v skipped=%q", i+2, err, res.Skipped)
		}
		assertContains(t, "Blocked", res.Blocked, "clean")
	}
	last, err := LoadLastResult(f.syncDir)
	if err != nil || last == nil || len(last.Blocked) != 1 || last.Blocked[0] != "clean" {
		t.Fatalf("落盘的 last-result 应带着阻断告警：%+v err=%v", last, err)
	}
	if rec, _ := f.ledger.Get(ShareID(RepoSlug(f.origin), "clean")); rec == nil || rec.Version != 1 {
		t.Fatalf("blocked 应一直保留旧版：%+v", rec)
	}
}

func TestRepoSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://github.com/Owner/Repo.git", "github.com/owner/repo"},
		{"https://github.com/Owner/Repo", "github.com/owner/repo"},
		{"git@github.com:Owner/Repo.git", "github.com/owner/repo"},
		{"http://gitlab.example.com/group/sub/repo.git", "gitlab.example.com/group/sub/repo"},
	}
	for _, c := range cases {
		if got := RepoSlug(c.in); got != c.want {
			t.Errorf("RepoSlug(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// 本地路径 kebab 化：同一输入稳定，且不带路径分隔符
	p := filepath.Join(t.TempDir(), "Origin Repo.git")
	got := RepoSlug(p)
	if got == "" || strings.ContainsAny(got, " /\\.") {
		t.Errorf("kebab slug = %q", got)
	}
	if RepoSlug(p) != got {
		t.Errorf("同一输入应稳定：%q vs %q", RepoSlug(p), got)
	}
	if ShareID("github.com/o/r", "greet") != "git/github.com/o/r/greet" {
		t.Fatal("ShareID 形态")
	}
}

func TestReconcileUnconfiguredSkips(t *testing.T) {
	r := &Reconciler{Ledger: nil}
	res, err := r.Reconcile(context.Background())
	if err != nil || res.Skipped == "" {
		t.Fatalf("未配置应跳过：%+v err=%v", res, err)
	}
	// Ledger 为 nil、Repo 有值也跳过（不 clone——SyncDir 为空时的路径不该走）
	r = &Reconciler{Repo: t.TempDir(), SyncDir: t.TempDir()}
	res, err = r.Reconcile(context.Background())
	if err != nil || res.Skipped == "" {
		t.Fatalf("无账本应跳过：%+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(r.SyncDir, "checkout")); !os.IsNotExist(err) {
		t.Fatal("跳过的轮不得建检出")
	}
}

// 链接被别的同名分享占了不算完好：这条安装实际没生效，要让对账走完整路径并
// 按冲突报出来。用户自己换了指向仍然算完好（对账不抢用户改过的链接）。
func TestSkillIntactForeignShareLink(t *testing.T) {
	agents := agentcfg.Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	libDir := filepath.Join(t.TempDir(), "library")
	mine := filepath.Join(libDir, "skills", "git/x/demo", "1")
	theirs := filepath.Join(libDir, "skills", "share-b", "1")
	for _, e := range []string{agents.SkillsDir("claude"), mine, theirs} {
		if err := os.MkdirAll(e, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(agents.SkillsDir("claude"), "demo")
	rec := library.InstallRecord{ShareID: "git/x/demo", EntityDir: mine, LinkPaths: []string{link}}

	if err := agentcfg.LinkSkill(agents.SkillsDir("claude"), "demo", theirs); err != nil {
		t.Fatal(err)
	}
	if skillIntact(&rec, libDir) {
		t.Error("被别的分享占了的链接不该算完好")
	}
	// 链接指回自己的实体（LinkSkill 不肯改指向别人的链接，先手工删掉）
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := agentcfg.LinkSkill(agents.SkillsDir("claude"), "demo", mine); err != nil {
		t.Fatal(err)
	}
	if !skillIntact(&rec, libDir) {
		t.Error("指回自己的实体应该算完好")
	}
	userDir := filepath.Join(t.TempDir(), "user-copy")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := agentcfg.LinkSkill(agents.SkillsDir("claude"), "demo", userDir); err != nil {
		t.Fatal(err)
	}
	if !skillIntact(&rec, libDir) {
		t.Error("用户换了指向的链接应该仍然算完好")
	}
}
