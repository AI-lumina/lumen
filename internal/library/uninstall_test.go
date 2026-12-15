package library

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/share"
)

// installSkillForUninstall 建夹具并装一个 skill，返回（夹具, 记账）。
func installSkillForUninstall(t *testing.T, id string) (*installFixture, *InstallRecord) {
	t.Helper()
	files := map[string][]byte{"SKILL.md": []byte("---\nname: s3demo\ndescription: d\n---\n")}
	mux := http.NewServeMux()
	serveSkillVersion(mux, id, 1, files)
	f := newInstallFixture(t, mux)
	status, detail, err := f.s.runInstall(context.Background(), installJob(id, 1, "skill"))
	if err != nil || status != "ok" {
		t.Fatalf("install status=%s detail=%s err=%v", status, detail, err)
	}
	rec, _ := f.s.cfg.Ledger.Get(id)
	if rec == nil {
		t.Fatal("install did not record")
	}
	return f, rec
}

func TestUninstallSkillRemovesLinksAndEntity(t *testing.T) {
	f, rec := installSkillForUninstall(t, "u1")

	status, detail, err := f.s.runUninstall(context.Background(),
		share.Job{ID: "ju1", Kind: "uninstall", ShareID: "u1"})
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	for _, dir := range []string{f.agents.SkillsDir("claude"), f.agents.SkillsDir("codex")} {
		if _, err := os.Lstat(filepath.Join(dir, "s3demo")); !os.IsNotExist(err) {
			t.Fatalf("link kept in %s", dir)
		}
	}
	if _, err := os.Stat(rec.EntityDir); !os.IsNotExist(err) {
		t.Fatal("entity kept")
	}
	if got, _ := f.s.cfg.Ledger.Get("u1"); got != nil {
		t.Fatal("ledger kept")
	}
	// 重放：目标已不存在 → 直接成功（§7.5）
	status, _, err = f.s.runUninstall(context.Background(),
		share.Job{ID: "ju1", Kind: "uninstall", ShareID: "u1"})
	if err != nil || status != "ok" {
		t.Fatalf("replay status=%s err=%v", status, err)
	}
}

func TestUninstallSkillModifiedEntityGoesToBackup(t *testing.T) {
	f, rec := installSkillForUninstall(t, "u2")

	if err := os.WriteFile(filepath.Join(rec.EntityDir, "user.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, detail, err := f.s.runUninstall(context.Background(),
		share.Job{ID: "ju2", Kind: "uninstall", ShareID: "u2"})
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "backup") {
		t.Fatalf("detail = %s", detail)
	}
	var saved []byte
	err = filepath.WalkDir(filepath.Join(f.libDir, "backup"), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "user.txt" {
			saved, _ = os.ReadFile(p)
		}
		return nil
	})
	if err != nil || string(saved) != "mine" {
		t.Fatalf("backup walk err=%v saved=%q", err, saved)
	}
	if _, err := os.Stat(rec.EntityDir); !os.IsNotExist(err) {
		t.Fatal("entity still at original location")
	}
}

func TestUninstallSkillRepointedLinkUntouched(t *testing.T) {
	f, _ := installSkillForUninstall(t, "u3")

	// 用户把 claude 的链接换指向到自己的目录（直接用 LinkSkill 建链——指向
	// library 之外，就不是这个分享的链接）
	other := filepath.Join(t.TempDir(), "other-skill")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(f.agents.SkillsDir("claude"), "s3demo")
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := agentcfg.LinkSkill(filepath.Dir(linkPath), "s3demo", other); err != nil {
		t.Fatal(err)
	}
	status, detail, err := f.s.runUninstall(context.Background(),
		share.Job{ID: "ju3", Kind: "uninstall", ShareID: "u3"})
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	if !strings.Contains(detail, "换指向") {
		t.Fatalf("detail = %s", detail)
	}
	if _, err := os.Stat(filepath.Join(other, "keep.txt")); err != nil {
		t.Fatal("repointed target disturbed")
	}
	if _, err := os.Lstat(linkPath); err != nil {
		t.Fatal("repointed link removed")
	}
	if got, _ := f.s.cfg.Ledger.Get("u3"); got != nil {
		t.Fatal("ledger should be cleared")
	}
}

// MCP 记账行来自团队仓库对账（InstallMCPFromContent）。用户改过条目 →
// 卸载保留条目只清记账；干净 → 逐 agent 删除。
func TestUninstallMCPModifiedKeptAndClean(t *testing.T) {
	f := newInstallFixture(t, http.NewServeMux())
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	ver := contentMCPVersion("gitum", share.TransportStdio, 1)
	if status, detail, err := f.s.InstallMCPFromContent("git/o/gitum", ver); err != nil || status != "ok" {
		t.Fatalf("install status=%s detail=%s err=%v", status, detail, err)
	}
	// 用户改了 codex 里的条目值
	cfgPath := filepath.Join(f.agents.CodexDir, "config.toml")
	tb, _ := os.ReadFile(cfgPath)
	modified := strings.Replace(string(tb), `"srv"`, `"srv-user"`, 1)
	if err := os.WriteFile(cfgPath, []byte(modified), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.s.cfg.Ledger.Get("git/o/gitum")
	if rec == nil {
		t.Fatal("install did not record")
	}
	detail, err := f.s.uninstallRecord(*rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "保留未删") {
		t.Fatalf("detail = %s", detail)
	}
	if b, _ := os.ReadFile(cfgPath); !strings.Contains(string(b), "srv-user") {
		t.Fatal("modified codex entry disturbed")
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || strings.Contains(string(cb), "gitum") {
		t.Fatalf("claude entry not removed: %s err=%v", cb, err)
	}
	if got, _ := f.s.cfg.Ledger.Get("git/o/gitum"); got != nil {
		t.Fatal("ledger should be cleared")
	}
}

func TestUninstallMCPCleanRemovesBothAgents(t *testing.T) {
	f := newInstallFixture(t, http.NewServeMux())
	t.Setenv("LUMEN_SECRET_DEMO_K", "v1")
	ver := contentMCPVersion("gitclean", share.TransportStdio, 1)
	if status, _, err := f.s.InstallMCPFromContent("git/o/gitclean", ver); err != nil || status != "ok" {
		t.Fatalf("install status=%s err=%v", status, err)
	}
	rec, _ := f.s.cfg.Ledger.Get("git/o/gitclean")
	if rec == nil {
		t.Fatal("install did not record")
	}
	if _, err := f.s.uninstallRecord(*rec); err != nil {
		t.Fatal(err)
	}
	cb, err := os.ReadFile(f.agents.ClaudeJSON)
	if err != nil || strings.Contains(string(cb), "gitclean") {
		t.Fatalf("claude entry kept: %s", cb)
	}
	tb, err := os.ReadFile(filepath.Join(f.agents.CodexDir, "config.toml"))
	if err != nil || strings.Contains(string(tb), "gitclean") {
		t.Fatalf("codex entry kept: %s", tb)
	}
	if got, _ := f.s.cfg.Ledger.Get("git/o/gitclean"); got != nil {
		t.Fatal("ledger should be cleared")
	}
}

// 修复前留下的状态：链接已经被另一个同名分享改指向。卸载旧分享时不能把
// 别人的链接删掉。
func TestUninstallKeepsOtherShareLink(t *testing.T) {
	f, _ := installSkillForUninstall(t, "ua")
	theirs := filepath.Join(f.libDir, "skills", "share-b", "1")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	var links []string
	for _, dir := range []string{f.agents.SkillsDir("claude"), f.agents.SkillsDir("codex")} {
		p := filepath.Join(dir, "s3demo")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		linkDir(t, theirs, p)
		links = append(links, p)
	}

	status, detail, err := f.s.runUninstall(context.Background(),
		share.Job{ID: "ju", Kind: "uninstall", ShareID: "ua"})
	if err != nil || status != "ok" {
		t.Fatalf("status=%s detail=%s err=%v", status, detail, err)
	}
	for _, p := range links {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("别的分享的链接被删了：%s", p)
		}
	}
	if !strings.Contains(detail, "未删除") {
		t.Errorf("报告里要说明链接没删：%s", detail)
	}
}
