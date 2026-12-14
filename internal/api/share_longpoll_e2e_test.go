package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
	"lumen/internal/share"
)

// 端到端：设备开着等待式取指令（library.Config.PollWait）对着真实的服务端跑。
// 一轮还在进行的时候：网页点了「开启分享」，设备几乎立刻取到 prepare 并上传
// 草稿；发布后导入，设备取到 install 并执行，安装状态随即上报——都不用等下一轮
// 60 秒的循环。
func TestShareLoopLongPollAgainstServer(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	// 客户端：家目录与配置目录都指到临时目录，不读真实的 ~/.claude 与 ~/.codex。
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{agents.ClaudeDir, agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skillDir := filepath.Join(agents.AgentsDir, "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: 端到端用的 skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	ledger, err := library.OpenLedger(filepath.Join(base, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })

	// 一轮要持续整个间隔（60 秒）：放在 goroutine 里跑，测完取消。
	cfg := library.Config{ServerURL: ts.URL, Token: token, Agents: agents, Quiet: true,
		LibraryDir: filepath.Join(base, "library"), Ledger: ledger, PollWait: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		library.New(cfg).Tick(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	auth := "Bearer " + token
	// 这一轮刚开头：设备已登记、清单已上报（不用等这一轮结束）
	waitFor(t, 5*time.Second, "设备上报清单", func() bool {
		return strings.Contains(string(mustGet(t, ts, auth, "/api/shares/catalog")), `"name":"demo"`)
	})
	devID := decode[struct {
		Devices []shareDevice `json:"devices"`
	}](t, mustGet(t, ts, auth, "/api/devices")).Devices[0].ID

	// 网页：开启分享 → 设备取到 prepare，打包上传草稿
	code, raw := jsonRequest(t, ts, http.MethodPost, auth, "/api/shares/prepare", map[string]any{
		"kind": share.KindSkill, "deviceId": devID, "itemKey": filepath.Clean(skillDir),
	})
	if code != 200 {
		t.Fatalf("prepare = %d %s", code, raw)
	}
	draftID := decode[struct {
		DraftID string `json:"draftId"`
	}](t, raw).DraftID
	waitFor(t, 10*time.Second, "设备打包上传草稿", func() bool {
		return strings.Contains(string(mustGet(t, ts, auth, "/api/shares/drafts")), `"state":"ready"`)
	})

	// 网页：发布，然后导入到这台设备 → 设备取到 install 并执行
	if code, raw := jsonRequest(t, ts, http.MethodPost, auth,
		"/api/shares/drafts/"+draftID+"/publish", map[string]any{"visibility": "team"}); code != 200 {
		t.Fatalf("publish = %d %s", code, raw)
	}
	shareID := findShareID(t, ts, token, share.KindSkill, "demo")
	code, raw = jsonRequest(t, ts, http.MethodPost, auth,
		"/api/shares/skill/"+shareID+"/install", map[string]any{"deviceId": devID})
	if code != 200 {
		t.Fatalf("install job = %d %s", code, raw)
	}
	jobID := decode[struct {
		JobID string `json:"jobId"`
	}](t, raw).JobID
	waitFor(t, 10*time.Second, "设备执行安装", func() bool {
		return strings.Contains(string(mustGet(t, ts, auth, "/api/jobs/"+jobID)), `"state":"done"`)
	})

	// 安装状态随即上报，不用等这一轮结束
	waitFor(t, 3*time.Second, "安装状态上报", func() bool {
		var state string
		err := s.DB.QueryRow(`SELECT state FROM device_installs WHERE share_id = ?`, shareID).Scan(&state)
		return err == nil && state == "ok"
	})
}

// waitFor 每 100ms 问一次 cond，直到它为真；超过 limit 就以 what 报失败。
func waitFor(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等不到：%s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
