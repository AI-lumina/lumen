package main

// cmd_hooks 的测试：参数解析与三个子命令的输出（opts/输出都注入，不碰真实
// 家目录；真实写入路径的黄金文件测试在 internal/hookcap）。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/hookcap"
)

func TestParseHooksArgs(t *testing.T) {
	id, err := parseHooksArgs(nil)
	if err != nil || id != "" {
		t.Fatalf("无参数 = %q, %v", id, err)
	}
	id, err = parseHooksArgs([]string{"--tool", "cursor"})
	if err != nil || id != "cursor" {
		t.Fatalf("--tool cursor = %q, %v", id, err)
	}
	if _, err := parseHooksArgs([]string{"--tool"}); err == nil {
		t.Fatal("--tool 缺值应报错")
	}
	if _, err := parseHooksArgs([]string{"extra"}); err == nil {
		t.Fatal("多余参数应报错")
	}
}

func hooksTestOpts(t *testing.T) (hookcap.InstallOpts, string) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{"GOOS": "linux"}
	return hookcap.InstallOpts{
		LumenPath: "/opt/lumen/lumen",
		UserHome:  home,
		LookupEnv: func(k string) string { return env[k] },
		StateDir:  filepath.Join(home, "lumen-state"),
	}, home
}

func TestRunHooksStatus(t *testing.T) {
	opts, home := hooksTestOpts(t)
	// cursor 家目录在、没装；claude 家目录都不在。
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := runHooks("status", "", opts, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	line := func(id, text string) string { return fmt.Sprintf("%-16s %s\n", id, text) }
	if !strings.Contains(out, line("cursor", "未安装")) {
		t.Fatalf("cursor 应为未安装：\n%s", out)
	}
	if !strings.Contains(out, line("claude", "未安装")) {
		t.Fatalf("claude 应为未安装（工具不在本机）：\n%s", out)
	}
	if !strings.Contains(out, line("trae", "无 hook 面")) {
		t.Fatalf("trae 应为无 hook 面：\n%s", out)
	}
	if lines := strings.Count(out, "\n"); lines != len(hookcap.Tools) {
		t.Fatalf("status 应每工具一行，got %d 行", lines)
	}

	// 装上 cursor 后：已装。
	writeFileT(t, filepath.Join(home, ".cursor", "hooks.json"), `{"version":1,"hooks":{}}`)
	spec, _ := hookcap.Get("cursor")
	if _, err := hookcap.Install(spec, opts); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := runHooks("status", "", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), line("cursor", "已装")) {
		t.Fatalf("cursor 应为已装：\n%s", buf.String())
	}

	// --tool 未知 id：未装（工具不存在）。
	buf.Reset()
	if err := runHooks("status", "no-such-tool", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "未装（工具不存在）") {
		t.Fatalf("未知工具输出不对：\n%s", buf.String())
	}
}

func writeFileT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunHooksInstallRemove(t *testing.T) {
	opts, home := hooksTestOpts(t)
	writeFileT(t, filepath.Join(home, ".cursor", "hooks.json"), `{"version":1,"hooks":{}}`)

	var buf bytes.Buffer
	if err := runHooks("install", "cursor", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "cursor: 已安装") {
		t.Fatalf("install 输出不对：\n%s", buf.String())
	}
	buf.Reset()
	if err := runHooks("install", "cursor", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "cursor: 已是最新，无改动") {
		t.Fatalf("幂等重装输出不对：\n%s", buf.String())
	}
	buf.Reset()
	if err := runHooks("install", "trae", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "trae: 无 hook 面，跳过") {
		t.Fatalf("trae 安装输出不对：\n%s", buf.String())
	}
	buf.Reset()
	if err := runHooks("install", "claude", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "claude: 本机未检测到该工具，跳过") {
		t.Fatalf("claude 安装输出不对：\n%s", buf.String())
	}

	buf.Reset()
	if err := runHooks("remove", "cursor", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "cursor: 已卸载") {
		t.Fatalf("remove 输出不对：\n%s", buf.String())
	}
	buf.Reset()
	if err := runHooks("remove", "cursor", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "cursor: 本来就没有安装，无改动") {
		t.Fatalf("重复卸载输出不对：\n%s", buf.String())
	}

	// 未知工具：报错（显式 --tool 的失败必须可见）。
	if err := runHooks("install", "no-such-tool", opts, &buf); err == nil {
		t.Fatal("未知工具应报错")
	}
}

func TestCmdHooksUsage(t *testing.T) {
	// 无子命令 / 未知子命令直接报错，不碰文件系统。
	if err := cmdHooks(nil); err == nil {
		t.Fatal("无子命令应报错")
	}
	if err := cmdHooks([]string{"frobnicate"}); err == nil {
		t.Fatal("未知子命令应报错")
	}
}
