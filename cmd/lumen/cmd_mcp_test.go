package main

// cmd_mcp install/uninstall/status 的黄金文件测试（§17 T8）：隔离两家目录，
// 断言写入内容；外来同名条目拒绝且零写入；卸载只删自己的；--print 不落盘。
// 不碰真实家目录（Config 显式指向 t.TempDir），不碰 keyring。

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/share"
)

// mcpTestOpts 造一个隔离的注入面：home 里有 .claude 与 .codex 目录（探测按
// 目录存在判定），ExePath 是伪路径，输出进 buffer。
func mcpTestOpts(t *testing.T) (mcpInstallOpts, string, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := agentcfg.Config{
		ClaudeDir:  filepath.Join(home, ".claude"),
		ClaudeJSON: filepath.Join(home, ".claude.json"),
		CodexDir:   filepath.Join(home, ".codex"),
	}
	var buf bytes.Buffer
	return mcpInstallOpts{
		Config:  cfg,
		ExePath: filepath.Join(home, "bin", "lumen.exe"),
		Stdout:  &buf,
	}, home, &buf
}

func readClaudeJSON(t *testing.T, home string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf(".claude.json 不是合法 JSON：%v（%s）", err, raw)
	}
	return top
}

func readCodexConfig(t *testing.T, home string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestMCPInstallWritesBoth(t *testing.T) {
	opts, home, out := mcpTestOpts(t)
	if err := runMCPInstall(nil, opts); err != nil {
		t.Fatal(err)
	}
	// Claude：mcpServers.lumen = {command, args:["mcp"]}，stdo 不写 type。
	top := readClaudeJSON(t, home)
	servers, _ := top["mcpServers"].(map[string]any)
	if servers == nil {
		t.Fatalf("缺 mcpServers：%v", top)
	}
	entry, _ := servers["lumen"].(map[string]any)
	if entry == nil {
		t.Fatalf("缺 lumen 条目：%v", servers)
	}
	if entry["command"] != opts.ExePath {
		t.Fatalf("command = %v, want %v", entry["command"], opts.ExePath)
	}
	args, _ := entry["args"].([]any)
	if len(args) != 1 || args[0] != "mcp" {
		t.Fatalf("args = %v", args)
	}
	if _, has := entry["type"]; has {
		t.Fatalf("stdio 条目不应写 type：%v", entry)
	}
	// Codex：[mcp_servers.lumen] 表。
	toml := readCodexConfig(t, home)
	for _, want := range []string{"[mcp_servers.lumen]", "command = ", "args = [\"mcp\"]"} {
		if !strings.Contains(toml, want) {
			t.Fatalf("config.toml 缺 %q：\n%s", want, toml)
		}
	}
	if !strings.Contains(out.String(), "已把 lumen MCP 条目写进") {
		t.Fatalf("输出不对：\n%s", out.String())
	}

	// 重装（换一个路径）：更新而非新增；两份配置仍然各只有一个 lumen。
	opts2 := opts
	opts2.ExePath = filepath.Join(home, "elsewhere", "lumen.exe")
	if err := runMCPInstall(nil, opts2); err != nil {
		t.Fatal(err)
	}
	entries, err := opts.Config.ReadMCP(share.AgentClaude)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(entries); n != 1 {
		t.Fatalf("claude 应只有 1 个条目，got %d：%v", n, entries)
	}
	if entries[0].Command != opts2.ExePath {
		t.Fatalf("路径应已更新为 %v，got %v", opts2.ExePath, entries[0].Command)
	}
	entries, err = opts.Config.ReadMCP(share.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(entries); n != 1 || entries[0].Command != opts2.ExePath {
		t.Fatalf("codex 条目 = %v", entries)
	}
}

func TestMCPInstallForeignConflictZeroWrite(t *testing.T) {
	opts, home, _ := mcpTestOpts(t)
	// 预置：claude 里有一个外来的 lumen 条目（命令名不是 lumen 的形式）。
	claudeJSON := filepath.Join(home, ".claude.json")
	foreign := `{"otherKey":1,"mcpServers":{"lumen":{"type":"stdio","command":"C:\\tools\\my-lumen.exe","args":["serve"]}}}`
	if err := os.WriteFile(claudeJSON, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runMCPInstall(nil, opts); err == nil {
		t.Fatal("外来同名条目应拒绝")
	} else if !strings.Contains(err.Error(), "拒绝") || !strings.Contains(err.Error(), "claude") {
		t.Fatalf("冲突信息不对：%v", err)
	}
	// 两份配置都没动：claude 逐字节原样，codex 没有生成 lumen 条目。
	raw, err := os.ReadFile(claudeJSON)
	if err != nil || string(raw) != foreign {
		t.Fatalf("claude.json 被改动：%s, %v", raw, err)
	}
	if toml := readCodexConfig(t, home); strings.Contains(toml, "lumen") {
		t.Fatalf("codex 配置不应被写：\n%s", toml)
	}

	// codex 侧的冲突同样拒绝（表头变体：带注释）。
	opts2, home2, _ := mcpTestOpts(t)
	codex := filepath.Join(home2, ".codex", "config.toml")
	foreignTOML := "[mcp_servers.lumen] # my own\ncommand = \"/usr/bin/lumen\"\nargs = [\"serve\"]\n"
	if err := os.WriteFile(codex, []byte(foreignTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runMCPInstall(nil, opts2); err == nil {
		t.Fatal("codex 外来条目应拒绝")
	}
	if got := readCodexConfig(t, home2); got != foreignTOML {
		t.Fatalf("config.toml 被改动：\n%s", got)
	}
}

func TestMCPInstallOwnEntryUpdatable(t *testing.T) {
	opts, home, _ := mcpTestOpts(t)
	// 预置一个「lumen 自己写的」旧条目（路径不同）：应被更新而非拒绝。
	oldPath := filepath.Join(home, "old", "LUMEN.EXE") // 大小写与 .exe 变体也算自己的
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := agentcfg.WriteMCP(opts.Config, share.AgentClaude, "lumen",
		share.MCPSpec{Name: "lumen", Transport: share.TransportStdio, Command: oldPath, Args: []string{"mcp"}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := runMCPInstall(nil, opts); err != nil {
		t.Fatalf("自己的旧条目应允许更新：%v", err)
	}
	entries, err := opts.Config.ReadMCP(share.AgentClaude)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Command != opts.ExePath {
		t.Fatalf("条目应更新为 %v，got %v", opts.ExePath, entries)
	}
}

func TestMCPUninstallRemovesOwnOnly(t *testing.T) {
	opts, home, _ := mcpTestOpts(t)
	// 没装时卸载：无事发生。
	if err := runMCPUninstall(opts); err != nil {
		t.Fatalf("未安装时卸载不应报错：%v", err)
	}
	// 装了再卸：两份都清掉。
	if err := runMCPInstall(nil, opts); err != nil {
		t.Fatal(err)
	}
	if err := runMCPUninstall(opts); err != nil {
		t.Fatal(err)
	}
	if top := readClaudeJSON(t, home); len(top) != 0 {
		// mcpServers 删空后，DelJSONMember 可能留下空对象或其他原样键；
		// 只断言没有 lumen。
		if servers, _ := top["mcpServers"].(map[string]any); servers != nil {
			if _, has := servers["lumen"]; has {
				t.Fatalf("claude 条目未删：%v", top)
			}
		}
	}
	if toml := readCodexConfig(t, home); strings.Contains(toml, "lumen") {
		t.Fatalf("codex 条目未删：\n%s", toml)
	}

	// 外来的 lumen 条目：拒绝删除且什么都不删。
	opts2, home2, _ := mcpTestOpts(t)
	claudeJSON := filepath.Join(home2, ".claude.json")
	foreign := `{"mcpServers":{"lumen":{"command":"C:\\tools\\my-lumen.exe","args":["serve"]}}}`
	if err := os.WriteFile(claudeJSON, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runMCPUninstall(opts2); err == nil {
		t.Fatal("外来条目应拒绝卸载")
	}
	if raw, _ := os.ReadFile(claudeJSON); string(raw) != foreign {
		t.Fatalf("claude.json 被改动：%s", raw)
	}
}

func TestMCPStatus(t *testing.T) {
	opts, home, out := mcpTestOpts(t)
	// codex 目录存在但没装；装上后变已安装。
	if err := runMCPStatus(opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "codex") || !strings.Contains(out.String(), "未安装") {
		t.Fatalf("status 输出不对：\n%s", out.String())
	}
	if err := runMCPInstall(nil, opts); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runMCPStatus(opts); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "已安装"); n != 2 {
		t.Fatalf("两家都应已安装：\n%s", out.String())
	}
	if !strings.Contains(out.String(), opts.ExePath) {
		t.Fatalf("status 应显示命令：\n%s", out.String())
	}
	// agent 目录不在 → 本机未安装。
	opts3, _, out3 := mcpTestOpts(t)
	opts3.Config.CodexDir = filepath.Join(home, "nope")
	if err := runMCPStatus(opts3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out3.String(), "本机未安装") {
		t.Fatalf("未安装的 agent 应标注：\n%s", out3.String())
	}
	// 外来条目 → 同名提示。
	opts4, home4, out4 := mcpTestOpts(t)
	if err := os.WriteFile(filepath.Join(home4, ".claude.json"),
		[]byte(`{"mcpServers":{"lumen":{"command":"C:\\x\\lumen-server.exe","args":["run"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runMCPStatus(opts4); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out4.String(), "不是 lumen 写入的") {
		t.Fatalf("同名条目应提示：\n%s", out4.String())
	}
}

func TestMCPPrintOnly(t *testing.T) {
	opts, home, out := mcpTestOpts(t)
	if err := runMCPInstall([]string{"--print"}, opts); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"mcpServers", "[mcp_servers.lumen]", "task_list"} {
		if !strings.Contains(text, want) {
			t.Fatalf("print 缺 %q：\n%s", want, text)
		}
	}
	// JSON 段里的路径是转义过的；按 JSON 编码后的形式断言。
	escaped, _ := json.Marshal(opts.ExePath)
	if !strings.Contains(text, string(escaped)) {
		t.Fatalf("print 应含可执行路径（%s）：\n%s", escaped, text)
	}
	// 不落盘：两份配置文件都不存在。
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("--print 不应写 .claude.json（%v）", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("--print 不应写 config.toml（%v）", err)
	}
}

func TestMCPUtilityPredicates(t *testing.T) {
	own := share.MCPSpec{Name: "lumen", Transport: share.TransportStdio, Command: "C:\\x\\lumen.exe", Args: []string{"mcp"}}
	if !isOwnLumenEntry(own) {
		t.Fatal("lumen.exe + [mcp] 应视为自己的")
	}
	for _, e := range []share.MCPSpec{
		{Transport: share.TransportStdio, Command: `C:\x\my-lumen.exe`, Args: []string{"mcp"}},
		{Transport: share.TransportStdio, Command: "C:\\x\\lumen.exe", Args: []string{"serve"}},
		{Transport: share.TransportStdio, Command: "C:\\x\\lumen.exe"},
		{Transport: share.TransportHTTP, URL: "http://x"},
		{Transport: share.TransportStdio, Command: "C:\\x\\other.exe", Args: []string{"mcp"}},
	} {
		if isOwnLumenEntry(e) {
			t.Fatalf("不应视为自己的：%+v", e)
		}
	}
	spec := lumenMCPSpec(`C:\bin\lumen.exe`)
	if spec.Name != "lumen" || spec.Transport != share.TransportStdio ||
		spec.Command != `C:\bin\lumen.exe` || len(spec.Args) != 1 || spec.Args[0] != "mcp" {
		t.Fatalf("条目形状不对：%+v", spec)
	}
}

func TestMCPInstallNoAgents(t *testing.T) {
	opts, _, _ := mcpTestOpts(t)
	opts.Config.ClaudeDir = filepath.Join(opts.Config.ClaudeDir, "gone")
	opts.Config.CodexDir = filepath.Join(opts.Config.CodexDir, "gone")
	err := runMCPInstall(nil, opts)
	if err == nil || !strings.Contains(err.Error(), "--print") {
		t.Fatalf("没有 agent 时应提示 --print：%v", err)
	}
}
