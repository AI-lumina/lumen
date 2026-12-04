package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/watcher"
)

// T6（stage-2）：lumen sync 三子命令。三件套显式隔离（USERPROFILE/HOME/
// LUMEN_CONFIG_DIR），不碰真实家目录；origin 是 t.TempDir 里的本地 git 仓库。
// 注意：本测试会跑真实的 git clone/pull（系统 git，本地路径）。

func syncTestEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", filepath.Join(home, "cfg"))
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func gitCommitAll(t *testing.T, dir, msg string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("add", "-A")
	run("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-m", msg)
}

func TestCmdSyncArgsAndUnconfigured(t *testing.T) {
	syncTestEnv(t)
	if err := cmdSync(nil); err == nil {
		t.Fatal("无参数应报用法错误")
	}
	if err := cmdSync([]string{"--ref", "dev"}); err == nil {
		t.Fatal("只有 flags 没有地址应报错")
	}
	if err := cmdSync([]string{"status"}); err != nil {
		t.Fatalf("未配置的 status 应可运行：%v", err)
	}
	if err := cmdSync([]string{"off"}); err != nil {
		t.Fatalf("未配置的 off 应幂等成功：%v", err)
	}
}

func TestCmdSyncOnOffRoundTrip(t *testing.T) {
	home := syncTestEnv(t)
	// 本地 origin：一个 skill，无密钥（不碰 keyring）
	origin := filepath.Join(home, "origin")
	if err := os.MkdirAll(filepath.Join(origin, "skills", "cliskill"), 0o755); err != nil {
		t.Fatal(err)
	}
	runInit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = origin
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	runInit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(origin, "skills", "cliskill", "SKILL.md"),
		[]byte("---\nname: cliskill\ndescription: d\n---\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAll(t, origin, "seed")

	// `lumen sync <url> --ref main`（flags 在地址后面）：写配置 + 立即拉一轮
	if err := cmdSync([]string{origin, "--ref", "main"}); err != nil {
		t.Fatalf("sync on: %v", err)
	}
	settings, err := client.LoadSettings()
	if err != nil || !settings.SyncEnabled() || settings.Sync.Repo != origin || settings.Sync.Ref != "main" {
		t.Fatalf("settings = %+v err=%v", settings.Sync, err)
	}
	// 装上了：junction 在、记账是 git/ 行
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "cliskill")); err != nil {
		t.Fatalf("junction 应存在：%v", err)
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := library.OpenLedger(filepath.Join(stateDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	recs, err := ledger.List()
	if err != nil {
		t.Fatal(err)
	}
	ledger.Close()
	found := false
	for _, r := range recs {
		if strings.HasPrefix(r.ShareID, "git/") && r.Name == "cliskill" {
			found = true
		}
	}
	if !found {
		t.Fatalf("记账里应有 git/ 行：%+v", recs)
	}
	// status 可运行
	if err := cmdSync([]string{"status"}); err != nil {
		t.Fatalf("status: %v", err)
	}
	// off：卸载 git/ 条目 + 清配置 + junction 消失
	if err := cmdSync([]string{"off"}); err != nil {
		t.Fatalf("sync off: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "cliskill")); !os.IsNotExist(err) {
		t.Fatal("off 后 junction 应消失")
	}
	settings, err = client.LoadSettings()
	if err != nil || settings.SyncEnabled() {
		t.Fatalf("off 后应无配置：%+v err=%v", settings.Sync, err)
	}
	ledger2, err := library.OpenLedger(filepath.Join(stateDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger2.Close()
	recs, err = ledger2.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if strings.HasPrefix(r.ShareID, "git/") {
			t.Fatalf("off 后不应有 git/ 记账：%+v", r)
		}
	}
}
