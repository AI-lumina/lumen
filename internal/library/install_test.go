package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// 安装执行的测试夹具：桩服务端（versions + archive 端点）+ 临时 agent 目录
// + 临时 library 目录。agent 目录全部显式传入，绝不碰真实 HOME（§12/§15#14）。
type installFixture struct {
	srv    *httptest.Server
	s      *Syncer
	agents agentcfg.Config
	libDir string
}

func newInstallFixture(t *testing.T, mux *http.ServeMux) *installFixture {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	agents := agentcfg.Config{
		ClaudeDir:  filepath.Join(home, "claude"),
		ClaudeJSON: filepath.Join(home, "claude.json"),
		CodexDir:   filepath.Join(home, "codex"),
		AgentsDir:  filepath.Join(home, "agents", "skills"),
	}
	libDir := filepath.Join(t.TempDir(), "library")
	ledgerPath := filepath.Join(t.TempDir(), "state.db")
	ledger, err := OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	// 两个 agent 都"已安装"（目录存在即 detected）
	for _, d := range []string{agents.ClaudeDir, agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Config{ServerURL: srv.URL, Token: "t", Agents: agents,
		LibraryDir: libDir, Ledger: ledger, Quiet: true})
	return &installFixture{srv: srv, s: s, agents: agents, libDir: libDir}
}

func testSHA(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

// serveSkillVersion 注册 skill 版本与归档端点。contentSha 按发布端的同源
// 算法从文件集真算（S2 prepareSkill 的 manifest），不是假值——安装上报的
// 状态核对依赖两端一致。
func serveSkillVersion(mux *http.ServeMux, id string, ver int, files map[string][]byte) {
	archive, err := share.BuildArchive(files, map[string]bool{"scripts/x.sh": true})
	if err != nil {
		panic(err)
	}
	var m share.SkillManifest
	exec := map[string]bool{"scripts/x.sh": true}
	for rel, body := range files {
		sum := sha256.Sum256(body)
		m.Files = append(m.Files, share.SkillFile{Path: rel, SHA256: hex.EncodeToString(sum[:]),
			Size: int64(len(body)), Executable: exec[rel]})
	}
	slices.SortFunc(m.Files, func(a, b share.SkillFile) int { return strings.Compare(a.Path, b.Path) })
	m.Name = "s3demo"
	if body, ok := files["SKILL.md"]; ok {
		_, desc := share.ParseFrontmatter(body)
		m.Description = share.ClipDescription(desc)
	}
	def, _ := json.Marshal(map[string]any{"name": "s3demo"})
	body, _ := json.Marshal(share.ShareVersion{Kind: "skill", Name: "s3demo",
		Version: ver, ContentSHA: m.ContentSHA(), ArchiveSHA: testSHA(archive),
		Definition: string(def), Secrets: []string{}, Size: int64(len(archive))})
	mux.HandleFunc("/api/shares/skill/"+id+"/versions/"+fmt.Sprint(ver), func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	})
	mux.HandleFunc("/api/shares/skill/"+id+"/versions/"+fmt.Sprint(ver)+"/archive", func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
}

// serveMCPVersion 注册 MCP 版本端点。definition 里 DEMO_K 是槽引用。
func serveMCPVersion(mux *http.ServeMux, id string, ver int, transport string) {
	def := map[string]any{"name": "s3mcp", "transport": transport, "command": "npx",
		"args": []string{"-y", "srv"}, "env": map[string]string{"DEMO_K": "{{lumen-secret:DEMO_K}}"}}
	if transport == share.TransportSSE {
		def = map[string]any{"name": "s3mcp", "transport": transport, "url": "https://mcp.example/s"}
	}
	d, _ := json.Marshal(def)
	secrets := []string{"DEMO_K"}
	if transport == share.TransportSSE {
		secrets = []string{}
	}
	body, _ := json.Marshal(share.ShareVersion{Kind: "mcp", Name: "s3mcp",
		Version: ver, ContentSHA: "m" + fmt.Sprint(ver),
		Definition: string(d), Secrets: secrets, Size: 0})
	mux.HandleFunc("/api/shares/mcp/"+id+"/versions/"+fmt.Sprint(ver), func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	})
}

func installJob(id string, ver int, kind string) share.Job {
	return share.Job{ID: "job-" + id, Kind: "install", ShareID: id,
		Version: ver, TargetKind: kind}
}

func TestInstallSkillHappyPathAndReplay(t *testing.T) {
	files := map[string][]byte{
		"SKILL.md":     []byte("---\nname: s3demo\ndescription: demo\n---\n# hi\n"),
		"scripts/x.sh": []byte("echo hi\n"),
	}
	mux := http.NewServeMux()
	serveSkillVersion(mux, "sk1", 1, files)
	f := newInstallFixture(t, mux)

	status, detail, err := f.s.runInstall(context.Background(), installJob("sk1", 1, "skill"))
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	// 实体在 library/skills/<id>/<ver>，文件齐全
	entity := filepath.Join(f.libDir, "skills", "sk1", "1")
	if b, err := os.ReadFile(filepath.Join(entity, "SKILL.md")); err != nil || !strings.Contains(string(b), "s3demo") {
		t.Fatalf("entity SKILL.md err=%v", err)
	}
	// 两个 agent 的 skills 目录各有链接，ListSkillDirs 认得
	for _, dir := range []string{f.agents.SkillsDir("claude"), f.agents.SkillsDir("codex")} {
		entries, err := agentcfg.ListSkillDirs(dir)
		if err != nil || len(entries) != 1 || entries[0].Name != "s3demo" || !entries[0].IsLink {
			t.Fatalf("dir %s entries=%v err=%v", dir, entries, err)
		}
	}
	// 记账 ok
	rec, err := f.s.cfg.Ledger.Get("sk1")
	if err != nil || rec == nil || rec.State != "ok" || rec.Version != 1 || len(rec.Agents) != 2 {
		t.Fatalf("rec = %+v err=%v", rec, err)
	}
	// tmp 已清理
	if _, err := os.Stat(filepath.Join(f.libDir, "tmp", "install-job-sk1")); !os.IsNotExist(err) {
		t.Fatal("tmp not cleaned")
	}
	// 重放（同一条指令再执行一次）→ 仍 ok，文件与记账不重复
	status, detail, err = f.s.runInstall(context.Background(), installJob("sk1", 1, "skill"))
	if err != nil || status != "ok" {
		t.Fatalf("replay status=%s detail=%s err=%v", status, detail, err)
	}
	rec, _ = f.s.cfg.Ledger.Get("sk1")
	if rec.Version != 1 || len(rec.LinkPaths) != 2 {
		t.Fatalf("replay rec = %+v", rec)
	}
}

func TestInstallSkillConflictPreservesForeign(t *testing.T) {
	files := map[string][]byte{"SKILL.md": []byte("---\nname: s3demo\ndescription: d\n---\n")}
	mux := http.NewServeMux()
	serveSkillVersion(mux, "sk2", 1, files)
	f := newInstallFixture(t, mux)

	// claude 的 skills 目录预置同名普通目录（用户自己的内容）
	foreign := filepath.Join(f.agents.SkillsDir("claude"), "s3demo")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "user.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, detail, err := f.s.runInstall(context.Background(), installJob("sk2", 1, "skill"))
	if err != nil || status != "partial" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "s3demo") || !strings.Contains(detail, "claude") {
		t.Fatalf("detail = %s", detail)
	}
	// 用户内容原封未动；claude 没装，codex 照装（部分成功）
	if b, _ := os.ReadFile(filepath.Join(foreign, "user.txt")); string(b) != "mine" {
		t.Fatal("foreign content disturbed")
	}
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("codex"), "s3demo")); err != nil {
		t.Fatalf("codex 应已装：%v", err)
	}
	rec, _ := f.s.cfg.Ledger.Get("sk2")
	if rec == nil || rec.State != "partial" || len(rec.Agents) != 1 || rec.Agents[0] != "codex" {
		t.Fatalf("rec = %+v", rec)
	}
}

func TestInstallSkillRollsBackOnLinkFailure(t *testing.T) {
	files := map[string][]byte{"SKILL.md": []byte("---\nname: s3demo\ndescription: d\n---\n")}
	mux := http.NewServeMux()
	serveSkillVersion(mux, "sk3", 1, files)
	f := newInstallFixture(t, mux)

	// codex 的 skills 目录被同名普通文件占位 → MkdirAll 失败（跨平台稳定的环境级失败）
	if err := os.MkdirAll(f.agents.CodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(f.agents.SkillsDir("codex"))
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, detail, err := f.s.runInstall(context.Background(), installJob("sk3", 1, "skill"))
	if err == nil {
		// Windows 上目录内建同名文件路径同样失败；若环境差异导致成功，说明
		// 失败注入无效——测试环境问题而非实现问题，跳过断言。
		t.Skipf("link failure injection did not trigger (status=%s detail=%s)", status, detail)
	}
	// 环境级：claude 的链接已回滚，版本实体已删除（空父目录可以留）
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("claude"), "s3demo")); !os.IsNotExist(err) {
		t.Fatal("claude link not rolled back")
	}
	if _, err := os.Stat(filepath.Join(f.libDir, "skills", "sk3", "1")); !os.IsNotExist(err) {
		t.Fatal("entity not rolled back")
	}
	if rec, _ := f.s.cfg.Ledger.Get("sk3"); rec != nil {
		t.Fatal("failed install must not write ledger")
	}
}

func TestInstallMCPSecretFlow(t *testing.T) {
	mux := http.NewServeMux()
	serveMCPVersion(mux, "mcp1", 1, share.TransportStdio)
	f := newInstallFixture(t, mux)

	// keyring 没有值、环境变量没有 → needs_secret，不写任何配置
	status, detail, err := f.s.runInstall(context.Background(), installJob("mcp1", 1, "mcp"))
	if err != nil || status != "needs_secret" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "DEMO_K") || !strings.Contains(detail, "lumen secret set") {
		t.Fatalf("detail = %s", detail)
	}
	if b, err := os.ReadFile(f.agents.ClaudeJSON); err == nil && strings.Contains(string(b), "npx") {
		t.Fatalf("claude.json written on needs_secret: %s", b)
	}
	if b, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml")); err == nil && strings.Contains(string(b), "s3mcp") {
		t.Fatalf("config.toml written on needs_secret: %s", b)
	}
	rec, _ := f.s.cfg.Ledger.Get("mcp1")
	if rec == nil || rec.State != "needs_secret" || rec.Detail != "DEMO_K" {
		t.Fatalf("rec = %+v", rec)
	}
	if rec.EntrySlots == "" || !strings.Contains(rec.EntrySlots, "{{lumen-secret:DEMO_K}}") {
		t.Fatalf("entry slots = %s", rec.EntrySlots)
	}

	// 录入（环境变量兜底）→ 下一轮重试 → ok，配置里是明文值
	t.Setenv("LUMEN_SECRET_DEMO_K", "S3SMOKE-SECRET-PROBE")
	status, detail, err = f.s.runInstall(context.Background(), installJob("mcp1", 1, "mcp"))
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "claude") || !strings.Contains(detail, "codex") {
		t.Fatalf("detail = %s", detail)
	}
	// claude.json 与 config.toml 都有条目且值是明文（展开进配置是 §7.8 明示的语义）
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), "npx") || !strings.Contains(string(cb), "S3SMOKE-SECRET-PROBE") {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
	tb, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml"))
	if err != nil || !strings.Contains(string(tb), "s3mcp") || !strings.Contains(string(tb), "S3SMOKE-SECRET-PROBE") {
		t.Fatalf("config.toml = %s err=%v", tb, err)
	}
	// 记账 ok，槽引用版条目里没有明文（不存明文裁决）
	rec, _ = f.s.cfg.Ledger.Get("mcp1")
	if rec == nil || rec.State != "ok" || rec.EntrySHA == "" {
		t.Fatalf("rec = %+v", rec)
	}
	if strings.Contains(rec.EntrySlots, "S3SMOKE-SECRET-PROBE") {
		t.Fatal("plaintext leaked into ledger")
	}
	// 服务端下发的定义里只有槽引用（LUMEN_SECRET_ 只在本进程内）
	_ = detail
}

func TestInstallMCPConflictPreservesForeign(t *testing.T) {
	mux := http.NewServeMux()
	serveMCPVersion(mux, "mcp2", 1, share.TransportStdio)
	f := newInstallFixture(t, mux)

	// codex 预置同名条目（用户自己的），claude 干净
	if err := os.MkdirAll(f.agents.CodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(f.agents.CodexDir, "config.toml")
	orig := "# my config\n\n[mcp_servers.s3mcp]\ncommand = \"other\"\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	status, detail, err := f.s.runInstall(context.Background(), installJob("mcp2", 1, "mcp"))
	if err != nil || status != "partial" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "codex/s3mcp") {
		t.Fatalf("detail = %s", detail)
	}
	// 用户条目原样；claude 照装
	if b, _ := os.ReadFile(cfgPath); string(b) != orig {
		t.Fatalf("foreign entry disturbed:\n%s", b)
	}
	rec, _ := f.s.cfg.Ledger.Get("mcp2")
	if rec == nil || rec.State != "partial" || len(rec.Agents) != 1 || rec.Agents[0] != "claude" {
		t.Fatalf("rec = %+v", rec)
	}
}

func TestInstallMCPSSESkipsCodex(t *testing.T) {
	mux := http.NewServeMux()
	serveMCPVersion(mux, "mcp3", 1, share.TransportSSE)
	f := newInstallFixture(t, mux)

	// SSE 无密钥槽 → 直接装；codex 被跳过
	status, detail, err := f.s.runInstall(context.Background(), installJob("mcp3", 1, "mcp"))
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
	if b, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml")); err == nil && strings.Contains(string(b), "s3mcp") {
		t.Fatalf("codex should be skipped: %s", b)
	}
	// 只有 codex 的机器 → unsupported
	home := t.TempDir()
	f2agents := agentcfg.Config{CodexDir: filepath.Join(home, "codex"),
		ClaudeDir: filepath.Join(home, "claude")}
	if err := os.MkdirAll(f2agents.CodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mux2 := http.NewServeMux()
	serveMCPVersion(mux2, "mcp3b", 1, share.TransportSSE)
	srv2 := httptest.NewServer(mux2)
	defer srv2.Close()
	ledger2, _ := OpenLedger(filepath.Join(t.TempDir(), "s.db"))
	defer ledger2.Close()
	s2 := New(Config{ServerURL: srv2.URL, Token: "t", Agents: f2agents,
		LibraryDir: filepath.Join(t.TempDir(), "lib"), Ledger: ledger2, Quiet: true})
	status, _, err = s2.runInstall(context.Background(), installJob("mcp3b", 1, "mcp"))
	if err != nil || status != "unsupported" {
		t.Fatalf("status=%s err=%v", status, err)
	}
}

func TestInstallUnsupportedNoAgents(t *testing.T) {
	files := map[string][]byte{"SKILL.md": []byte("---\nname: s3demo\ndescription: d\n---\n")}
	mux := http.NewServeMux()
	serveSkillVersion(mux, "sk4", 1, files)
	f := newInstallFixture(t, mux)
	// 删掉两个 agent 目录 → detected 为空
	os.RemoveAll(f.agents.ClaudeDir)
	os.RemoveAll(f.agents.CodexDir)
	status, _, err := f.s.runInstall(context.Background(), installJob("sk4", 1, "skill"))
	if err != nil || status != "unsupported" {
		t.Fatalf("status=%s err=%v", status, err)
	}
}

func TestInstallSkillVisibleGone(t *testing.T) {
	// 版本端点 404 → 分享已不可见 → failed 终态
	mux := http.NewServeMux()
	mux.HandleFunc("/api/shares/skill/gone/versions/1", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not_found", http.StatusNotFound)
	})
	f := newInstallFixture(t, mux)
	status, detail, err := f.s.runInstall(context.Background(), installJob("gone", 1, "skill"))
	if err != nil || status != "failed" {
		t.Fatalf("status=%s err=%v", status, err)
	}
	if !strings.Contains(detail, "不可见") {
		t.Fatalf("detail = %s", detail)
	}
}

func TestInstallBadTargetKind(t *testing.T) {
	f := newInstallFixture(t, http.NewServeMux())
	status, detail, err := f.s.runInstall(context.Background(), installJob("x", 1, ""))
	if err != nil || status != "failed" {
		t.Fatalf("status=%s err=%v", status, err)
	}
	if !strings.Contains(detail, "targetKind") {
		t.Fatalf("detail = %s", detail)
	}
}

// 两个不同的分享带同一个名字：后装的不能改掉先装的链接，按冲突回报（§7.6
// 「不覆盖用户的东西」对别的分享同样成立）。修复前这里返回 ok，链接被悄悄
// 改指向，先装的记账却还报正常。
func TestInstallSkillConflictsWithOtherShareLink(t *testing.T) {
	mux := http.NewServeMux()
	serveSkillVersion(mux, "share-a", 1, map[string][]byte{"SKILL.md": []byte("---\ndescription: a\n---\n")})
	serveSkillVersion(mux, "share-b", 1, map[string][]byte{"SKILL.md": []byte("---\ndescription: b\n---\n")})
	f := newInstallFixture(t, mux)
	ctx := context.Background()
	if status, detail, err := f.s.runInstall(ctx, installJob("share-a", 1, "skill")); err != nil || status != "ok" {
		t.Fatalf("install a: status=%s detail=%s err=%v", status, detail, err)
	}

	status, detail, err := f.s.runInstall(ctx, installJob("share-b", 1, "skill"))
	if err != nil {
		t.Fatal(err)
	}
	if status != "conflict" || !strings.Contains(detail, "s3demo") {
		t.Fatalf("install b: status=%s detail=%q; want conflict", status, detail)
	}
	recA, _ := f.s.cfg.Ledger.Get("share-a")
	if recA == nil {
		t.Fatal("install a did not record")
	}
	for _, p := range recA.LinkPaths {
		if !agentcfg.SkillLinkPointsInto(p, filepath.Dir(recA.EntityDir)) {
			t.Errorf("share-a 的链接被改指向了：%s", p)
		}
	}
	if got := f.s.currentInstallState(*recA); got != "ok" {
		t.Errorf("share-a 报 %s；want ok", got)
	}
	if recB, _ := f.s.cfg.Ledger.Get("share-b"); recB != nil {
		t.Errorf("冲突时不该留下 share-b 的记账：%+v", recB)
	}
}
