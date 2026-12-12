package library

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/share"
)

func TestHandleRevokedMarksLedgerOnly(t *testing.T) {
	f, rec := installSkillForUninstall(t, "rv1")

	f.s.handleRevoked([]share.ShareRef{{ShareID: "rv1"}})
	got, _ := f.s.cfg.Ledger.Get("rv1")
	if got == nil || got.State != "source_revoked" {
		t.Fatalf("ledger = %+v", got)
	}
	// 文件都在：撤回不删任何东西
	if _, err := os.Stat(rec.EntityDir); err != nil {
		t.Fatal("entity removed on revoke")
	}
	if _, err := os.Lstat(filepath.Join(f.agents.SkillsDir("claude"), "s3demo")); err != nil {
		t.Fatal("link removed on revoke")
	}
	// 再来一次幂等
	f.s.handleRevoked([]share.ShareRef{{ShareID: "rv1"}})
	got, _ = f.s.cfg.Ledger.Get("rv1")
	if got == nil || got.State != "source_revoked" {
		t.Fatalf("second revoke = %+v", got)
	}
}

func TestRetryNeedsSecretAfterSlotFilled(t *testing.T) {
	mux := http.NewServeMux()
	serveMCPVersion(mux, "rt1", 1, share.TransportStdio)
	f := newInstallFixture(t, mux)

	// 先装出 needs_secret
	status, _, err := f.s.runInstall(context.Background(), installJob("rt1", 1, "mcp"))
	if err != nil || status != "needs_secret" {
		t.Fatalf("status=%s err=%v", status, err)
	}
	// 没录值：retry 保持 needs_secret
	f.s.retryNeedsSecret(context.Background())
	got, _ := f.s.cfg.Ledger.Get("rt1")
	if got == nil || got.State != "needs_secret" {
		t.Fatalf("after empty retry = %+v", got)
	}
	// 录值（环境变量兜底）：retry 装上 → 记账 ok、配置有明文
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	f.s.retryNeedsSecret(context.Background())
	got, _ = f.s.cfg.Ledger.Get("rt1")
	if got == nil || got.State != "ok" {
		t.Fatalf("after filled retry = %+v", got)
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || !strings.Contains(string(cb), `"v1"`) {
		t.Fatalf("claude.json = %s err=%v", cb, err)
	}
}

func TestRetryNeedsSecretGoneMarksRevoked(t *testing.T) {
	// 版本端点 404：不可见 → 记账标 source_revoked，不再重试
	mux := http.NewServeMux()
	mux.HandleFunc("/api/shares/mcp/rt2/versions/1", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not_found", http.StatusNotFound)
	})
	f := newInstallFixture(t, mux)
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "mcp", ShareID: "rt2",
		Name: "s3mcp", Version: 1, ContentSHA: "x", State: "needs_secret",
		Detail: "K"}); err != nil {
		t.Fatal(err)
	}
	f.s.retryNeedsSecret(context.Background())
	got, _ := f.s.cfg.Ledger.Get("rt2")
	if got == nil || got.State != "source_revoked" {
		t.Fatalf("got = %+v", got)
	}
}

func TestReportInstallsStates(t *testing.T) {
	mux := http.NewServeMux()
	serveMCPVersion(mux, "rp1", 1, share.TransportStdio)
	var reported []share.InstallReport
	installedCalled := false
	mux.HandleFunc("/api/device/installs", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &reported)
		installedCalled = true
		w.WriteHeader(http.StatusOK)
	})
	f := newInstallFixture(t, mux)
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	if status, _, err := f.s.runInstall(context.Background(), installJob("rp1", 1, "mcp")); err != nil || status != "ok" {
		t.Fatalf("install status=%s", status)
	}
	// 再装一个 skill（同夹具同记账）并手动塞一条 conflict 记账（指令链路
	// 写入的状态保持原值）
	files := map[string][]byte{"SKILL.md": []byte("---\nname: s3demo\ndescription: d\n---\n")}
	serveSkillVersion(mux, "rp2", 1, files)
	if status, _, ierr := f.s.runInstall(context.Background(), installJob("rp2", 1, "skill")); ierr != nil || status != "ok" {
		t.Fatalf("skill install status=%s err=%v", status, ierr)
	}
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "skill", ShareID: "rp3",
		Name: "x", Version: 1, ContentSHA: "y", State: "conflict", Detail: "z"}); err != nil {
		t.Fatal(err)
	}
	// skill 记账指到不存在的实体 → missing
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "skill", ShareID: "rp4",
		Name: "gone", Version: 1, ContentSHA: "y", EntityDir: filepath.Join(f.libDir, "nope"),
		LinkPaths: []string{filepath.Join(f.libDir, "nope-link")}, State: "ok"}); err != nil {
		t.Fatal(err)
	}
	f.s.reportInstalls(context.Background())
	if !installedCalled {
		t.Fatal("PUT /api/device/installs not called")
	}
	byID := map[string]share.InstallReport{}
	for _, r := range reported {
		byID[r.ShareID] = r
	}
	if byID["rp1"].State != "ok" || byID["rp1"].Version != 1 {
		t.Fatalf("rp1 = %+v", byID["rp1"])
	}
	if byID["rp2"].State != "ok" {
		t.Fatalf("rp2 = %+v", byID["rp2"])
	}
	if byID["rp3"].State != "conflict" || byID["rp3"].Detail != "z" {
		t.Fatalf("rp3 = %+v", byID["rp3"])
	}
	if byID["rp4"].State != "missing" {
		t.Fatalf("rp4 = %+v", byID["rp4"])
	}
	// modified：改掉 codex 条目后核对为 modified
	cfgPath := filepath.Join(f.agents.CodexDir, "config.toml")
	tb, rerr := os.ReadFile(cfgPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(tb), `"srv"`, `"srv-x"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	f.s.reportInstalls(context.Background())
	for _, r := range reported {
		if r.ShareID == "rp1" && r.State != "modified" {
			t.Fatalf("rp1 after modify = %+v", r)
		}
	}
}

// T5（stage-2）：git/ 前缀的记账行不上报——服务端 ReplaceDeviceInstalls 只认
// 已知 share_id，会整体丢弃这些行（stage-2 设计 §1）。
func TestReportInstallsFiltersGitEntries(t *testing.T) {
	var reported []share.InstallReport
	called := false
	mux := http.NewServeMux()
	mux.HandleFunc("/api/device/installs", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &reported)
		called = true
		w.WriteHeader(http.StatusOK)
	})
	f := newInstallFixture(t, mux)
	// 一条普通分享记账 + 两条 git 来源记账（不同形态：ok 与 needs_secret）
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "mcp", ShareID: "srv-share",
		Name: "m", Version: 1, ContentSHA: "x", State: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "skill", ShareID: "git/github.com/o/r/greet",
		Name: "greet", Version: 2, ContentSHA: "y", State: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.cfg.Ledger.Upsert(InstallRecord{Kind: "mcp", ShareID: "git/local-path-repo/keyed",
		Name: "keyed", Version: 1, ContentSHA: "z", State: "needs_secret", Detail: "K"}); err != nil {
		t.Fatal(err)
	}
	f.s.reportInstalls(context.Background())
	if !called {
		t.Fatal("PUT /api/device/installs not called")
	}
	if len(reported) != 1 || reported[0].ShareID != "srv-share" {
		t.Fatalf("应只上报非 git 行：%+v", reported)
	}
}

// §8 是整表替换：载荷与上次被服务端接受的一致就不再 PUT；PUT 失败的轮次不记
// 指纹，下一轮必须重试；本机核对结果变了（载荷变）才再发。
func TestReportInstallsSkipsUnchangedPut(t *testing.T) {
	puts := 0
	fail := false
	mux := http.NewServeMux()
	serveMCPVersion(mux, "rp9", 1, share.TransportStdio)
	mux.HandleFunc("/api/device/installs", func(w http.ResponseWriter, r *http.Request) {
		puts++
		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	f := newInstallFixture(t, mux)
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	if status, _, err := f.s.runInstall(context.Background(), installJob("rp9", 1, "mcp")); err != nil || status != "ok" {
		t.Fatalf("install status=%s err=%v", status, err)
	}
	ctx := context.Background()

	// 首轮就撞上服务端拒绝：PUT 发出去了，指纹不记，下一轮必须重试
	fail = true
	f.s.reportInstalls(ctx)
	if puts != 1 {
		t.Fatalf("失败也应发出 PUT，实际 %d", puts)
	}
	fail = false
	f.s.reportInstalls(ctx)
	if puts != 2 {
		t.Fatalf("失败后的下一轮必须重试 PUT，实际 %d", puts)
	}

	// 被接受之后，载荷没变就不再 PUT
	f.s.reportInstalls(ctx)
	if puts != 2 {
		t.Fatalf("载荷没变不应再 PUT，实际 %d", puts)
	}

	// 本机核对结果变了（codex 条目被改 → modified）：载荷变 → 再 PUT
	cfgPath := filepath.Join(f.agents.CodexDir, "config.toml")
	tb, rerr := os.ReadFile(cfgPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if err := os.WriteFile(cfgPath, []byte(strings.Replace(string(tb), `"srv"`, `"srv-x"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	f.s.reportInstalls(ctx)
	if puts != 3 {
		t.Fatalf("载荷变了应再 PUT，实际 %d", puts)
	}
	f.s.reportInstalls(ctx)
	if puts != 3 {
		t.Fatalf("与上次被接受的一致时不应重复 PUT，实际 %d", puts)
	}
}

// 链接被别的同名分享占了：这条安装实际已经不在 agent 目录里，要报 missing，
// 不能因为路径上还有个链接就报 ok。
func TestCurrentInstallStateForeignLinkIsMissing(t *testing.T) {
	f, rec := installSkillForUninstall(t, "fl1")
	p := filepath.Join(f.agents.SkillsDir("claude"), "s3demo")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	linkDir(t, filepath.Join(f.libDir, "skills", "share-b", "1"), p)
	if got := f.s.currentInstallState(*rec); got != "missing" {
		t.Fatalf("state = %s; want missing", got)
	}
}
