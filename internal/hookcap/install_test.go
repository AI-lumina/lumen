package hookcap

// T5（设计 §11）：安装器的黄金文件测试。每个格式族一条：在 t.TempDir() 造该
// 工具的假家目录（含他人条目）→ Install → 断言 lumen 条目在场且他人条目保留 →
// 再装一次断言 unchanged → Remove → 断言文件与基线语义等价 → manifest 清空。
// 全部路径注入（UserHome/LookupEnv/StateDir），不碰真实家目录。
//
// 已知例外（断言时按注释放宽）：
//   - claude/qoder 族读时容忍 JSONC 注释，重写后注释丢失（纯 JSON）；
//   - zcode 卸载不回拨 hooks.enabled（teamai 同款裁决：用户可能装了自己的
//     hook 依赖它开着）；
//   - agy / dsh / allowlist 等整文件重写的小文件按 JSON 语义等价断言。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testEnv 造一个隔离的假环境：GOOS 注入 linux（POSIX 命令形态，任何宿主平台
// 结果一致），其余环境变量按 seedEnv 注入。返回家目录与注入好的 InstallOpts。
func testEnv(t *testing.T, seedEnv map[string]string) (string, InstallOpts) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{"GOOS": "linux"}
	for k, v := range seedEnv {
		env[k] = v
	}
	return home, InstallOpts{
		LumenPath: "/opt/lumen/lumen",
		UserHome:  home,
		LookupEnv: func(k string) string { return env[k] },
		StateDir:  filepath.Join(home, "lumen-state"),
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s：%v", path, err)
	}
	return string(data)
}

func parseJSON(t *testing.T, data string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(data), &doc); err != nil {
		t.Fatalf("解析 JSON：%v\n%s", err, data)
	}
	return doc
}

func mustInstall(t *testing.T, toolID string, opts InstallOpts, want InstallStatus) InstallResult {
	t.Helper()
	spec, ok := Get(toolID)
	if !ok {
		t.Fatalf("工具 %q 不在描述表", toolID)
	}
	res, err := Install(spec, opts)
	if err != nil {
		t.Fatalf("Install %s：%v", toolID, err)
	}
	if res.Status != want {
		t.Fatalf("Install %s status = %q, want %q", toolID, res.Status, want)
	}
	return res
}

// hooksTableOf 取解析后文档的 hooks 表。
func hooksTableOf(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	table, ok := doc["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("文档没有 hooks 表：%v", doc)
	}
	return table
}

// groupCommands 取 hooks.<Event>[] 每个组的首个命令（claude 形）。
func groupCommands(t *testing.T, arr any) []string {
	t.Helper()
	list, ok := arr.([]any)
	if !ok {
		t.Fatalf("hooks 事件不是数组：%T", arr)
	}
	var out []string
	for _, g := range list {
		gm, ok := g.(map[string]any)
		if !ok {
			t.Fatalf("条目不是对象：%T", g)
		}
		hooks, ok := gm["hooks"].([]any)
		if !ok || len(hooks) == 0 {
			t.Fatalf("组没有 hooks 数组：%v", gm)
		}
		hm := hooks[0].(map[string]any)
		cmd, _ := hm["command"].(string)
		out = append(out, cmd)
	}
	return out
}

// ─── claude-settings 族 ───────────────────────────────────────────────────

const claudeBaseline = `{
  "model": "opus",
  "hooks": {
    "SessionStart": [
      {"matcher": "startup", "hooks": [{"type": "command", "command": "echo foreign-start"}]}
    ],
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo foreign-bash"}]}
    ]
  }
}`

func TestInstallClaudeSettingsGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	settings := filepath.Join(home, ".claude", "settings.json")
	writeFile(t, settings, claudeBaseline)

	res := mustInstall(t, "claude", opts, StatusInstalled)
	if len(res.Files) != 1 || res.Files[0] != settings {
		t.Fatalf("Files = %v, want [%s]", res.Files, settings)
	}
	if res.NeedsTrust {
		t.Fatal("claude 不应有信任门")
	}

	doc := parseJSON(t, readFile(t, settings))
	table := hooksTableOf(t, doc)
	if doc["model"] != "opus" {
		t.Fatalf("他人顶层成员丢了：model = %v", doc["model"])
	}
	// SessionStart：他人条目在前、lumen 条目追加在后。
	cmds := groupCommands(t, table["SessionStart"])
	if len(cmds) != 2 || cmds[0] != "echo foreign-start" {
		t.Fatalf("SessionStart = %v", cmds)
	}
	if !isLumenCommand(cmds[1]) || !strings.Contains(cmds[1], "hook SessionStart --tool claude") {
		t.Fatalf("lumen 条目不对：%q", cmds[1])
	}
	// PostToolUse 同理，且组带 matcher:"*"。
	list := table["PostToolUse"].([]any)
	if len(list) != 2 {
		t.Fatalf("PostToolUse 有 %d 组", len(list))
	}
	ours := list[1].(map[string]any)
	if ours["matcher"] != "*" {
		t.Fatalf("lumen 组 matcher = %v, want *", ours["matcher"])
	}
	// 新增的两个事件只有 lumen 条目。
	for _, ev := range []string{"UserPromptSubmit", "Stop"} {
		got := groupCommands(t, table[ev])
		if len(got) != 1 || !isLumenCommand(got[0]) {
			t.Fatalf("%s = %v", ev, got)
		}
	}

	// 幂等：再装一次无操作。
	mustInstall(t, "claude", opts, StatusUnchanged)
	if !manifestHas(opts.StateDir, "claude") {
		t.Fatal("manifest 没记账")
	}

	// lumen 换了路径：旧条目被替换而不是重复追加。
	opts2 := opts
	opts2.LumenPath = "/usr/local/bin/lumen"
	res2 := mustInstall(t, "claude", opts2, StatusInstalled)
	if res2.Status != StatusInstalled {
		t.Fatalf("换路径重装 status = %q", res2.Status)
	}
	cmds = groupCommands(t, hooksTableOf(t, parseJSON(t, readFile(t, settings)))["SessionStart"])
	if len(cmds) != 2 || !strings.Contains(cmds[1], "/usr/local/bin/lumen") || strings.Contains(cmds[1], "/opt/lumen/lumen") {
		t.Fatalf("旧路径条目没被替换：%v", cmds)
	}

	// 卸载：只剩他人条目，语义与基线一致；manifest 清空。
	removed, err := Remove(Get2(t, "claude"), opts2)
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	after := parseJSON(t, readFile(t, settings))
	if !jsonEqual(after, parseJSON(t, claudeBaseline)) {
		t.Fatalf("卸载后与基线不等：\n got %s", readFile(t, settings))
	}
	if manifestHas(opts.StateDir, "claude") {
		t.Fatal("卸载后 manifest 没清行")
	}
	// 再卸一次：幂等无操作。
	if removed, err := Remove(Get2(t, "claude"), opts2); err != nil || removed {
		t.Fatalf("重复 Remove = %v, %v", removed, err)
	}
}

// Get2 是测试里 Get 的包装（失败即 Fatal）。
func Get2(t *testing.T, id string) ToolSpec {
	t.Helper()
	spec, ok := Get(id)
	if !ok {
		t.Fatalf("工具 %q 不在描述表", id)
	}
	return spec
}

// JSONC 容忍：qoder 的 settings 允许 // 与 /* */ 注释——读成功、条目合并，
// 注释在重写后丢失（纯 JSON，已知例外）。
func TestClaudeFamilyJSONCTolerated(t *testing.T) {
	home, opts := testEnv(t, nil)
	settings := filepath.Join(home, ".qoder", "settings.json")
	writeFile(t, settings, `{
  // 默认模型
  "model": "qoder",
  /* 团队模板的 hooks */
  "hooks": {
    "Stop": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "echo bye"}]}
    ]
  }
}`)
	mustInstall(t, "qoder", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, settings)) // 重写后是纯 JSON：能直接解析
	table := hooksTableOf(t, doc)
	if doc["model"] != "qoder" {
		t.Fatal("他人成员丢了")
	}
	if got := groupCommands(t, table["Stop"]); len(got) != 2 || got[0] != "echo bye" {
		t.Fatalf("Stop = %v", got)
	}
	if !strings.Contains(readFile(t, settings), "hook UserPromptSubmit") {
		t.Fatal("lumen 条目没进来")
	}
	if removed, err := Remove(Get2(t, "qoder"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if !jsonEqual(parseJSON(t, readFile(t, settings)), parseJSON(t, `{
  "model": "qoder",
  "hooks": {
    "Stop": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "echo bye"}]}
    ]
  }
}`)) {
		t.Fatalf("卸载后与基线不等：%s", readFile(t, settings))
	}
}

// ─── codex-hooks 族 ───────────────────────────────────────────────────────

func TestInstallCodexGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	hooksJSON := filepath.Join(home, ".codex", "hooks.json")
	baseline := `{"hooks": {"SessionStart": [{"matcher": "manual", "hooks": [{"type": "command", "command": "echo hi"}]}]}}`
	writeFile(t, hooksJSON, baseline)

	res := mustInstall(t, "codex", opts, StatusInstalled)
	if !res.NeedsTrust {
		t.Fatal("codex 必须带 NeedsTrust（信任门）")
	}
	doc := parseJSON(t, readFile(t, hooksJSON))
	groups := hooksTableOf(t, doc)["SessionStart"].([]any)
	if len(groups) != 2 {
		t.Fatalf("SessionStart 有 %d 组", len(groups))
	}
	if groups[0].(map[string]any)["matcher"] != "manual" {
		t.Fatal("他人组的 matcher 丢了")
	}
	hook := groups[1].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if hook["type"] != "command" || hook["timeout"] != float64(10) {
		t.Fatalf("lumen 条目字段不对：%v", hook)
	}
	// command 恒 POSIX 形、commandWindows 恒 cmd 形（两字段并存的不变式）。
	if !strings.Contains(hook["command"].(string), `bash -lc "'/opt/lumen/lumen' hook SessionStart --tool codex 2>/dev/null" || true`) {
		t.Fatalf("command 形不对：%v", hook["command"])
	}
	wantWin := `cmd.exe /d /s /c ""/opt/lumen/lumen" hook SessionStart --tool codex 2>nul & exit /b 0"`
	if hook["commandWindows"] != wantWin {
		t.Fatalf("commandWindows = %v, want %s", hook["commandWindows"], wantWin)
	}
	// 其余三个事件也装了。
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse", "Stop"} {
		if got := hooksTableOf(t, doc)[ev].([]any); len(got) != 1 {
			t.Fatalf("%s 未装：%v", ev, got)
		}
	}

	mustInstall(t, "codex", opts, StatusUnchanged)
	removed, err := Remove(Get2(t, "codex"), opts)
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if !jsonEqual(parseJSON(t, readFile(t, hooksJSON)), parseJSON(t, baseline)) {
		t.Fatalf("卸载后与基线不等：%s", readFile(t, hooksJSON))
	}

	// codex-internal 同格式但无信任门（watcher 不扫它，hook 合成是唯一通道）。
	_, opts2 := testEnv(t, nil)
	writeFile(t, filepath.Join(opts2.UserHome, ".codex-internal", "hooks.json"), baseline)
	res2 := mustInstall(t, "codex-internal", opts2, StatusInstalled)
	if res2.NeedsTrust {
		t.Fatal("codex-internal 不该有信任门")
	}
}

// muse：同 codex 形但文件是 settings.json，且必须补 schema_version: 1。
func TestInstallMuseGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	settings := filepath.Join(home, ".config", "muse", "settings.json")
	writeFile(t, settings, `{"theme": "dark"}`)
	mustInstall(t, "muse", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, settings))
	if doc["schema_version"] != float64(1) {
		t.Fatalf("schema_version = %v", doc["schema_version"])
	}
	if doc["theme"] != "dark" {
		t.Fatal("他人成员丢了")
	}
	if len(hooksTableOf(t, doc)["Stop"].([]any)) != 1 {
		t.Fatal("Stop 没装上")
	}
	if removed, err := Remove(Get2(t, "muse"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	after := readFile(t, settings)
	if !strings.Contains(after, `"theme"`) || strings.Contains(after, "lumen") {
		t.Fatalf("卸载不干净：%s", after)
	}
}

// ─── cursor 族 ────────────────────────────────────────────────────────────

func TestInstallCursorGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	hooksJSON := filepath.Join(home, ".cursor", "hooks.json")
	baseline := `{"version": 1, "hooks": {"sessionStart": [{"command": "echo hi", "timeout": 5}]}}`
	writeFile(t, hooksJSON, baseline)

	mustInstall(t, "cursor", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, hooksJSON))
	if doc["version"] != float64(1) {
		t.Fatalf("version = %v", doc["version"])
	}
	table := hooksTableOf(t, doc)
	// 事件键是 camelCase。
	entries := table["sessionStart"].([]any)
	if len(entries) != 2 || entries[0].(map[string]any)["command"] != "echo hi" {
		t.Fatalf("sessionStart = %v", entries)
	}
	ours := entries[1].(map[string]any)
	if ours["timeout"] != float64(10) || !strings.Contains(ours["command"].(string), "hook SessionStart --tool cursor") {
		t.Fatalf("lumen 条目不对：%v", ours)
	}
	if _, ok := table["beforeSubmitPrompt"].([]any); !ok {
		t.Fatal("beforeSubmitPrompt 没装")
	}
	if _, ok := table["userPromptSubmit"]; ok {
		t.Fatal("写错了 PascalCase 事件键 userPromptSubmit")
	}

	mustInstall(t, "cursor", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "cursor"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if !jsonEqual(parseJSON(t, readFile(t, hooksJSON)), parseJSON(t, baseline)) {
		t.Fatalf("卸载后与基线不等：%s", readFile(t, hooksJSON))
	}

	// Windows 形态：command 是 PowerShell 形（GOOS 注入）。
	_, wopts := testEnv(t, map[string]string{"GOOS": "windows"})
	whooks := filepath.Join(wopts.UserHome, ".cursor", "hooks.json")
	writeFile(t, whooks, baseline)
	mustInstall(t, "cursor", wopts, StatusInstalled)
	entries = hooksTableOf(t, parseJSON(t, readFile(t, whooks)))["sessionStart"].([]any)
	cmd := entries[1].(map[string]any)["command"].(string)
	if !strings.HasPrefix(cmd, "& '/opt/lumen/lumen' hook ") || !strings.HasSuffix(cmd, "2>$null; exit 0") {
		t.Fatalf("Windows 形命令不对：%q", cmd)
	}
}

// ─── copilot 族 ───────────────────────────────────────────────────────────

func TestInstallCopilotGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	hooksJSON := filepath.Join(home, ".copilot", "hooks", "lumen.json")
	baseline := `{"version": 1, "hooks": {"SessionStart": [
    {"type": "command", "bash": "echo hi", "powershell": "Write-Host hi", "command": "echo hi"}
  ]}}`
	writeFile(t, hooksJSON, baseline)

	mustInstall(t, "copilot", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, hooksJSON))
	entries := hooksTableOf(t, doc)["SessionStart"].([]any)
	if len(entries) != 2 {
		t.Fatalf("SessionStart 有 %d 条", len(entries))
	}
	ours := entries[1].(map[string]any)
	if ours["type"] != "command" || ours["timeoutSec"] != float64(10) {
		t.Fatalf("lumen 条目字段不对：%v", ours)
	}
	if !strings.Contains(ours["bash"].(string), "hook SessionStart --tool copilot 2>/dev/null") {
		t.Fatalf("bash 字段不对：%v", ours["bash"])
	}
	if !strings.Contains(ours["powershell"].(string), "2>$null; exit 0") {
		t.Fatalf("powershell 字段不对：%v", ours["powershell"])
	}
	if ours["command"] != ours["bash"] {
		t.Fatal("command 字段应与 bash 一致")
	}
	// Stop / PostToolUse / UserPromptSubmit 都在（PascalCase）。
	for _, ev := range []string{"Stop", "PostToolUse", "UserPromptSubmit"} {
		if got := hooksTableOf(t, doc)[ev].([]any); len(got) != 1 {
			t.Fatalf("%s 未装", ev)
		}
	}

	mustInstall(t, "copilot", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "copilot"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if !jsonEqual(parseJSON(t, readFile(t, hooksJSON)), parseJSON(t, baseline)) {
		t.Fatalf("卸载后与基线不等：%s", readFile(t, hooksJSON))
	}
}

// ─── zcode 族 ─────────────────────────────────────────────────────────────

const zcodeBaseline = `{
  "mcp": {"servers": {"fs": {"command": "npx"}}},
  "hooks": {
    "enabled": false,
    "events": {
      "PreToolUse": [
        {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo x"}]}
      ]
    }
  }
}`

func TestInstallZcodeGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	config := filepath.Join(home, ".zcode", "cli", "config.json")
	writeFile(t, config, zcodeBaseline)

	mustInstall(t, "zcode", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, config))
	if doc["mcp"].(map[string]any)["servers"].(map[string]any)["fs"].(map[string]any)["command"] != "npx" {
		t.Fatal("mcp 配置被动了")
	}
	table := hooksTableOf(t, doc)
	if table["enabled"] != true {
		t.Fatalf("hooks.enabled = %v, want true", table["enabled"])
	}
	events := table["events"].(map[string]any)
	// 他人事件原样。
	pre := events["PreToolUse"].([]any)
	if len(pre) != 1 || pre[0].(map[string]any)["matcher"] != "Bash" {
		t.Fatalf("PreToolUse = %v", pre)
	}
	// lumen 条目是 process argv。
	group := events["SessionStart"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if group["type"] != "process" || group["command"] != opts.LumenPath || group["timeoutMs"] != float64(60000) {
		t.Fatalf("process 条目不对：%v", group)
	}
	args := fmtArgs(group["args"])
	if strings.Join(args, " ") != "hook SessionStart --tool zcode" {
		t.Fatalf("args = %v", args)
	}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse", "Stop"} {
		if got := events[ev].([]any); len(got) != 1 {
			t.Fatalf("%s 未装", ev)
		}
	}

	mustInstall(t, "zcode", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "zcode"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	after := parseJSON(t, readFile(t, config))
	atable := hooksTableOf(t, after)
	aevents := atable["events"].(map[string]any)
	if len(aevents) != 1 || aevents["PreToolUse"] == nil {
		t.Fatalf("卸载后 events = %v", aevents)
	}
	// 已知例外：enabled 不回拨（用户级的开关，卸载不动它）。
	if atable["enabled"] != true {
		t.Fatalf("enabled = %v（不回拨是既定裁决）", atable["enabled"])
	}
}

func fmtArgs(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, a := range arr {
		s, _ := a.(string)
		out = append(out, s)
	}
	return out
}

// ─── agy ──────────────────────────────────────────────────────────────────

func TestInstallAgyGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	hooksJSON := filepath.Join(home, ".gemini", "config", "hooks.json")
	baseline := `{"mine": {"SessionStart": [{"type": "command", "command": "echo x", "timeout": 5}]}}`
	writeFile(t, hooksJSON, baseline)

	mustInstall(t, "agy", opts, StatusInstalled)
	doc := parseJSON(t, readFile(t, hooksJSON))
	if _, ok := doc["mine"]; !ok {
		t.Fatal("他人命名 hook 丢了")
	}
	ours := doc["lumen"].(map[string]any)
	// 文件事件键是 agy 的原生名：prompt 事件叫 PreInvocation，命令参数仍是
	// 规范安装事件名。
	if _, ok := ours["UserPromptSubmit"]; ok {
		t.Fatal("文件键写成了 UserPromptSubmit，agy 认的是 PreInvocation")
	}
	pre := ours["PreInvocation"].([]any)[0].(map[string]any)
	if pre["type"] != "command" || pre["timeout"] != float64(60) {
		t.Fatalf("PreInvocation 条目不对：%v", pre)
	}
	if !strings.Contains(pre["command"].(string), "hook UserPromptSubmit --tool agy") {
		t.Fatal("PreInvocation 命令参数不对")
	}
	if _, ok := ours["SessionStart"].([]any); !ok {
		t.Fatal("SessionStart 没装")
	}
	// PostToolUse 带 matcher 包一层组。
	ptu := ours["PostToolUse"].([]any)[0].(map[string]any)
	if ptu["matcher"] != "*" {
		t.Fatalf("PostToolUse matcher = %v", ptu["matcher"])
	}

	mustInstall(t, "agy", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "agy"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if !jsonEqual(parseJSON(t, readFile(t, hooksJSON)), parseJSON(t, baseline)) {
		t.Fatalf("卸载后与基线不等：%s", readFile(t, hooksJSON))
	}
}

// ─── kiro ─────────────────────────────────────────────────────────────────

func TestInstallKiroGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	hookFile := filepath.Join(home, ".kiro", "hooks", "lumen.json")
	// 探测门槛：~/.kiro 在才装（安装器自己只建 hooks 子目录下的文件）。
	if err := os.MkdirAll(filepath.Join(home, ".kiro"), 0o755); err != nil {
		t.Fatal(err)
	}

	mustInstall(t, "kiro", opts, StatusInstalled)
	var doc map[string]any
	if err := json.Unmarshal([]byte(readFile(t, hookFile)), &doc); err != nil {
		t.Fatalf("lumen.json 不是 JSON：%v", err)
	}
	hooks := doc["hooks"].([]any)
	if doc["version"] != "v1" || len(hooks) != 1 {
		t.Fatalf("文档形不对：%v", doc)
	}
	h := hooks[0].(map[string]any)
	if h["name"] != "lumen-session-start" || h["trigger"] != "SessionStart" || h["enabled"] != true || h["timeout"] != float64(30) {
		t.Fatalf("hook 条目不对：%v", h)
	}
	action := h["action"].(map[string]any)
	if action["type"] != "command" || !strings.Contains(action["command"].(string), "hook SessionStart --tool kiro") {
		t.Fatalf("action 不对：%v", action)
	}

	mustInstall(t, "kiro", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "kiro"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if _, err := os.Stat(hookFile); !os.IsNotExist(err) {
		t.Fatalf("卸载后文件还在（err=%v）", err)
	}

	// 他人的同名文件：拒绝，不覆盖。
	writeFile(t, hookFile, `{"version":"v1","hooks":[{"name":"someone-elses","trigger":"SessionStart","enabled":true,"action":{"type":"command","command":"echo mine"}}]}`)
	if _, err := Install(Get2(t, "kiro"), opts); err == nil {
		t.Fatal("他人的 lumen.json 应当拒绝安装")
	}
	if !strings.Contains(readFile(t, hookFile), "someone-elses") {
		t.Fatal("他人文件被覆盖了")
	}
}

// ─── hermes ───────────────────────────────────────────────────────────────

const hermesBaselineYAML = `# hermes user config
model: m1
hooks:
  on_session_start:
    - command: /bin/echo foreign
      timeout: 10
  on_session_end:
    - command: /bin/echo end
      timeout: 5
`

func TestInstallHermesGolden(t *testing.T) {
	hermesHome := ""
	home, opts := testEnv(t, nil)
	// HERMES_HOME 顶替家目录。
	envHome := filepath.Join(home, "hermes-home")
	hermesHome = envHome
	writeFile(t, filepath.Join(envHome, "config.yaml"), hermesBaselineYAML)
	opts.LookupEnv = func(k string) string {
		if k == "HERMES_HOME" {
			return hermesHome
		}
		if k == "GOOS" {
			return "linux"
		}
		return ""
	}
	script := filepath.Join(envHome, "hooks", "lumen-status-report.sh")
	yaml := filepath.Join(envHome, "config.yaml")
	allowlist := filepath.Join(envHome, "shell-hooks-allowlist.json")

	res := mustInstall(t, "hermes", opts, StatusInstalled)
	if len(res.Files) != 3 {
		t.Fatalf("Files = %v", res.Files)
	}
	// ① 脚本：带标记、命令行正确、可执行位。
	scriptText := readFile(t, script)
	if !strings.HasPrefix(scriptText, "#!/usr/bin/env bash\n") || !strings.Contains(scriptText, "[lumen]") {
		t.Fatalf("脚本头不对：%q", firstLine(scriptText))
	}
	if !strings.Contains(scriptText, `'/opt/lumen/lumen' hook session-start --tool hermes >/dev/null 2>&1 || true`) {
		t.Fatalf("脚本命令不对：%s", scriptText)
	}
	if runtime.GOOS != "windows" {
		// Windows 的 chmod 不承载执行位；POSIX 上必须可执行。
		if fi, err := os.Stat(script); err != nil || fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("脚本不可执行：%v", err)
		}
	}
	// ② config.yaml：他人条目与注释逐字保留，自己的条目插在 on_session_start 里。
	yamlText := readFile(t, yaml)
	for _, want := range []string{"# hermes user config", "- command: /bin/echo foreign", "timeout: 10", "- command: /bin/echo end", "on_session_end"} {
		if !strings.Contains(yamlText, want) {
			t.Fatalf("yaml 丢了他人内容 %q：\n%s", want, yamlText)
		}
	}
	// yaml 里的命令是带引号的脚本路径（不是 lumen 二进制路径）。
	if !strings.Contains(yamlText, "- command: '"+script+"'") || !strings.Contains(yamlText, "timeout: 60") {
		t.Fatalf("yaml 没写入自己的条目：\n%s", yamlText)
	}
	// ③ allowlist：自己的 approval 在，格式 {approvals:[{event,command}]}。
	al := parseJSON(t, readFile(t, allowlist))
	approvals := al["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %v", approvals)
	}
	if approvals[0].(map[string]any)["event"] != "on_session_start" {
		t.Fatalf("approval event = %v", approvals[0])
	}

	mustInstall(t, "hermes", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "hermes"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Fatal("脚本没删掉")
	}
	yamlText = readFile(t, yaml)
	if strings.Contains(yamlText, "lumen-status-report") {
		t.Fatalf("yaml 条目没撤干净：\n%s", yamlText)
	}
	for _, want := range []string{"# hermes user config", "- command: /bin/echo foreign", "on_session_end"} {
		if !strings.Contains(yamlText, want) {
			t.Fatalf("卸载动了他人的内容 %q：\n%s", want, yamlText)
		}
	}
	if _, err := os.Stat(allowlist); !os.IsNotExist(err) {
		t.Fatal("allowlist 只剩自己的 approval，应整文件删除")
	}
}

// ─── openclaw ─────────────────────────────────────────────────────────────

func TestInstallOpenclawGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	stateDir := filepath.Join(home, "openclaw-state")
	ws := filepath.Join(home, "my-workspace")
	writeFile(t, filepath.Join(stateDir, "openclaw.json"), `{"agents":{"defaults":{"workspace":"`+filepath.ToSlash(ws)+`"}}}`)
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	opts.LookupEnv = func(k string) string {
		switch k {
		case "OPENCLAW_STATE_DIR":
			return stateDir
		case "GOOS":
			return "linux"
		}
		return ""
	}
	hookDir := filepath.Join(ws, "hooks", "lumen-status-report")
	hookMd := filepath.Join(hookDir, "HOOK.md")
	handlerTs := filepath.Join(hookDir, "handler.ts")

	mustInstall(t, "openclaw", opts, StatusInstalled)
	md := readFile(t, hookMd)
	if !strings.Contains(md, "[lumen]") || !strings.Contains(md, "handler: ./handler.ts") {
		t.Fatalf("HOOK.md 不对：\n%s", md)
	}
	ts := readFile(t, handlerTs)
	if !strings.Contains(ts, `spawn(LUMEN, ['hook', dispatch, '--tool', TOOL]`) || !strings.Contains(ts, `const TOOL = "openclaw"`) {
		t.Fatalf("handler.ts 不对：\n%s", ts)
	}
	if !strings.Contains(ts, `"/opt/lumen/lumen"`) {
		t.Fatal("handler.ts 没带 lumen 路径")
	}

	mustInstall(t, "openclaw", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "openclaw"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if _, err := os.Stat(hookDir); !os.IsNotExist(err) {
		t.Fatal("hook 目录没收掉")
	}
	if _, err := os.Stat(ws); err != nil {
		t.Fatal("工作区本身不该被动")
	}
}

// ─── 扩展族（omp / pi / opencode）─────────────────────────────────────────

func TestInstallExtensionGolden(t *testing.T) {
	cases := []struct {
		id       string
		seedEnv  map[string]string
		extFile  func(home string) string
		wantSub  string // 生成文件里必有的事件订阅特征
		noCreate bool   // 家目录探测路径（缺目录应跳过）
	}{
		{
			id: "omp",
			extFile: func(home string) string {
				return filepath.Join(home, ".omp", "agent", "extensions", "lumen-hooks.ts")
			},
			wantSub: `omp.on("session_start"`,
		},
		{
			id: "pi",
			extFile: func(home string) string {
				return filepath.Join(home, ".pi", "agent", "extensions", "lumen-hooks.ts")
			},
			wantSub: `pi.on("agent_settled"`,
		},
		{
			id:      "opencode",
			seedEnv: map[string]string{"OPENCODE_CONFIG_DIR": ""}, // 占位，下面按 home 注入
			extFile: func(home string) string {
				return filepath.Join(home, "oc-config", "plugin", "lumen-hooks.ts")
			},
			wantSub: `"tool.execute.after"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			home, opts := testEnv(t, nil)
			ext := tc.extFile(home)
			if tc.id == "opencode" {
				ocDir := filepath.Join(home, "oc-config")
				opts.LookupEnv = func(k string) string {
					if k == "OPENCODE_CONFIG_DIR" {
						return ocDir
					}
					if k == "GOOS" {
						return "linux"
					}
					return ""
				}
			}
			// 家目录（探测路径）先存在 + 一个他人扩展文件。
			if err := os.MkdirAll(filepath.Dir(ext), 0o755); err != nil {
				t.Fatal(err)
			}
			foreign := filepath.Join(filepath.Dir(ext), "someone.ts")
			writeFile(t, foreign, "// someone else's extension\n")

			mustInstall(t, tc.id, opts, StatusInstalled)
			content := readFile(t, ext)
			if !strings.HasPrefix(content, "// [lumen] hooks extension") {
				t.Fatalf("缺标记头：%q", firstLine(content))
			}
			if !strings.Contains(content, tc.wantSub) || !strings.Contains(content, `"hook", event, "--tool", TOOL`) {
				t.Fatalf("订阅面不对：\n%s", content)
			}
			if !strings.Contains(content, `const LUMEN = "/opt/lumen/lumen"`) {
				t.Fatal("没带 lumen 路径")
			}
			if readFile(t, foreign) != "// someone else's extension\n" {
				t.Fatal("他人扩展被动了")
			}

			mustInstall(t, tc.id, opts, StatusUnchanged)
			if removed, err := Remove(Get2(t, tc.id), opts); err != nil || !removed {
				t.Fatalf("Remove = %v, %v", removed, err)
			}
			if _, err := os.Stat(ext); !os.IsNotExist(err) {
				t.Fatal("扩展没删掉")
			}
			if _, err := os.Stat(foreign); err != nil {
				t.Fatal("他人扩展被删了")
			}
			// 他人的同名扩展：拒绝。
			writeFile(t, ext, "// someone else's lumen-hooks.ts\n")
			if _, err := Install(Get2(t, tc.id), opts); err == nil {
				t.Fatal("他人同名扩展应拒绝")
			}
		})
	}
}

// ─── dsh ──────────────────────────────────────────────────────────────────

func TestInstallDshGolden(t *testing.T) {
	home, opts := testEnv(t, nil)
	dshHome := filepath.Join(home, "dsh-home")
	patch := filepath.Join(dshHome, "cordis.patch.yml")
	writeFile(t, patch, `# my dsh patch rows
- insert:
    - id: foreign-row
      name: foreign
      config: {}
`)
	opts.LookupEnv = func(k string) string {
		switch k {
		case "DSH_HOME":
			return dshHome
		case "GOOS":
			return "linux"
		}
		return ""
	}
	hooksJSON := filepath.Join(opts.StateDir, "hooks", "dsh", "hooks.json")

	res := mustInstall(t, "dsh", opts, StatusInstalled)
	if len(res.Files) != 2 {
		t.Fatalf("Files = %v", res.Files)
	}
	// ① hooks.json：claude 形四事件，直跑命令。
	doc := parseJSON(t, readFile(t, hooksJSON))
	grp := hooksTableOf(t, doc)["Stop"].([]any)[0].(map[string]any)
	cmd := grp["hooks"].([]any)[0].(map[string]any)["command"].(string)
	if !strings.HasPrefix(cmd, `"/opt/lumen/lumen" hook Stop --tool dsh`) {
		t.Fatalf("dsh 命令不对：%q", cmd)
	}
	// ② patch：自己的挂载块追加，他人的行与注释逐字保留。
	patchText := readFile(t, patch)
	for _, want := range []string{"# my dsh patch rows", "- id: foreign-row", "name: foreign"} {
		if !strings.Contains(patchText, want) {
			t.Fatalf("patch 丢了他人内容 %q：\n%s", want, patchText)
		}
	}
	if !strings.Contains(patchText, "id: lumen-hooks-claude-code") || !strings.Contains(patchText, "configPath:") {
		t.Fatalf("patch 没写入挂载块：\n%s", patchText)
	}

	mustInstall(t, "dsh", opts, StatusUnchanged)
	if removed, err := Remove(Get2(t, "dsh"), opts); err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	patchText = readFile(t, patch)
	if strings.Contains(patchText, "lumen-hooks-claude-code") {
		t.Fatalf("挂载块没撤掉：\n%s", patchText)
	}
	if !strings.Contains(patchText, "foreign-row") || !strings.Contains(patchText, "# my dsh patch rows") {
		t.Fatalf("卸载动了他人的行：\n%s", patchText)
	}
	if _, err := os.Stat(hooksJSON); !os.IsNotExist(err) {
		t.Fatal("lumen 自己的 hooks.json 应整文件删除")
	}
}

// ─── 探测纪律 / 拒绝面 / manifest ─────────────────────────────────────────

// 未安装的工具：not_installed 且绝不创建任何目录。
func TestInstallNotInstalledCreatesNothing(t *testing.T) {
	home, opts := testEnv(t, nil)
	before := listAll(t, home)
	for _, id := range []string{"cursor", "claude", "codex", "hermes", "kiro", "dsh"} {
		spec := Get2(t, id)
		res, err := Install(spec, opts)
		if err != nil {
			t.Fatalf("Install %s：%v", id, err)
		}
		if res.Status != StatusNotInstalled {
			t.Fatalf("Install %s status = %q, want not_installed", id, res.Status)
		}
	}
	if after := listAll(t, home); len(after) != len(before) {
		t.Fatalf("给未安装的工具造了目录：before %v after %v", before, after)
	}
	if manifestHas(opts.StateDir, "cursor") {
		t.Fatal("没装不应记账")
	}
}

func listAll(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// trae/trae-cn：无 hook 面，装与卸都直接跳过；空 spec 同样拒绝。
func TestInstallNoneAndUnknownRejected(t *testing.T) {
	_, opts := testEnv(t, nil)
	res, err := Install(Get2(t, "trae"), opts)
	if err != nil || res.Status != StatusUnsupported {
		t.Fatalf("trae install = %v, %v", res.Status, err)
	}
	removed, err := Remove(Get2(t, "trae"), opts)
	if err != nil || removed {
		t.Fatalf("trae remove = %v, %v", removed, err)
	}
	state, err := State(Get2(t, "trae"), opts)
	if err != nil || state != HookNoSurface {
		t.Fatalf("trae state = %q, %v", state, err)
	}
	if _, err := Install(ToolSpec{ID: "", Format: FormatClaudeSettings}, opts); err == nil {
		t.Fatal("空 spec 应拒绝")
	}
}

// manifest：记账、幂等不重写、卸载清行。
func TestManifestLifecycle(t *testing.T) {
	home, opts := testEnv(t, nil)
	writeFile(t, filepath.Join(home, ".cursor", "hooks.json"), `{"version":1,"hooks":{}}`)
	mustInstall(t, "cursor", opts, StatusInstalled)
	m := loadManaged(opts.StateDir)
	if m.Version != 1 || len(m.Entries) != 1 || m.Entries[0].Tool != "cursor" || m.Entries[0].Kind != string(FormatCursor) {
		t.Fatalf("manifest = %+v", m)
	}
	if m.Entries[0].InstalledAt <= 0 {
		t.Fatal("InstalledAt 没写")
	}
	first := readFile(t, managedPath(opts.StateDir))
	mustInstall(t, "cursor", opts, StatusUnchanged)
	if second := readFile(t, managedPath(opts.StateDir)); first != second {
		t.Fatalf("unchanged 重装不应重写 manifest：\n%s\n%s", first, second)
	}
	if err := clearManifest(opts.StateDir, "cursor"); err != nil {
		t.Fatal(err)
	}
	if manifestHas(opts.StateDir, "cursor") {
		t.Fatal("clearManifest 没清掉")
	}
	// 损坏的 manifest 按空账本自愈：再装一次照常成功并重新记账。
	writeFile(t, managedPath(opts.StateDir), "{broken")
	mustInstall(t, "cursor", opts, StatusInstalled)
	if !manifestHas(opts.StateDir, "cursor") {
		t.Fatal("坏账本后没有重新记账")
	}
}

// State 四态（unknown-tool 在 cmd 层判，包内只测三种可达态）。
func TestHookStateProbe(t *testing.T) {
	home, opts := testEnv(t, nil)
	hooksJSON := filepath.Join(home, ".cursor", "hooks.json")
	writeFile(t, hooksJSON, `{"version":1,"hooks":{}}`)
	state, err := State(Get2(t, "cursor"), opts)
	if err != nil || state != HookNotInstalled {
		t.Fatalf("未装 state = %q, %v", state, err)
	}
	mustInstall(t, "cursor", opts, StatusInstalled)
	state, err = State(Get2(t, "cursor"), opts)
	if err != nil || state != HookInstalled {
		t.Fatalf("已装 state = %q, %v", state, err)
	}
	// 用户手删条目后如实报未装。
	if _, err := Remove(Get2(t, "cursor"), opts); err != nil {
		t.Fatal(err)
	}
	if state, err := State(Get2(t, "cursor"), opts); err != nil || state != HookNotInstalled {
		t.Fatalf("卸载后 state = %q, %v", state, err)
	}
	// 家目录不在：未安装（工具不在本机）。
	_, opts2 := testEnv(t, nil)
	if state, err := State(Get2(t, "cursor"), opts2); err != nil || state != HookNotInstalled {
		t.Fatalf("无家目录 state = %q, %v", state, err)
	}
}

// hookCmdMarker：各命令形态都能识别为 lumen 的，他人命令不误伤。
func TestHookCommandMarker(t *testing.T) {
	yes := []string{
		posixCommand(`/opt/lumen/lumen`, "SessionStart", "claude"),
		posixCommand(`C:\Program Files\Lumen\lumen.exe`, "Stop", "claude"),
		cmdCommand(`C:\tools\lumen.exe`, "Stop", "codex"),
		powershellCommand(`/opt/lumen/lumen`, "Stop", "copilot"),
		plainCommand(`/opt/lumen/lumen`, "Stop", "dsh"),
		`C:\tools\lumen.exe hook Stop --tool zcode`, // zcode command+args 拼接形
		`/opt/lumen/lumen hook session-start --tool hermes >/dev/null 2>&1 || true`,
		// 桌面窗口构建的二进制名：lumen-wails.exe / lumen-wails（2026-12-06 抓到的缺口）
		posixCommand(`C:\Users\x\AppData\Local\Programs\lumen\lumen-wails.exe`, "Stop", "cursor"),
		cmdCommand(`C:\tools\lumen-wails.exe`, "Stop", "codex"),
		plainCommand(`/opt/lumen/lumen-wails`, "Stop", "dsh"),
	}
	no := []string{
		"echo hello hook world",
		"my-lumenkit hook Stop --tool x",
		"teamai hook-dispatch session-start --tool claude",
		"/usr/bin/luminaire hook Stop",
	}
	for _, cmd := range yes {
		if !isLumenCommand(cmd) {
			t.Errorf("应识别为 lumen：%q", cmd)
		}
	}
	for _, cmd := range no {
		if isLumenCommand(cmd) {
			t.Errorf("不应识别为 lumen：%q", cmd)
		}
	}
}
