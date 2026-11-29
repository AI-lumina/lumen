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
	skArc, err := share.BuildArchive(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	serveSkillVersion(mux, "rp2", 1, skArc)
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
