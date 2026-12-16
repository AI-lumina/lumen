// lumen mcp 与它的 install/uninstall/status 子命令（协作设计 §10.4）。
//
//	lumen mcp            运行 stdio MCP server（由 agent 作为子进程启动）
//	lumen mcp install    把 lumen 条目写进 Claude Code 与 Codex 的用户级 MCP 配置
//	lumen mcp install --print
//	                     只打印两家的条目文本，供其他支持 MCP 的 agent 手工粘贴
//	lumen mcp uninstall  移除自己写入的条目
//	lumen mcp status     从两份配置读状态（不写分享的 installed 表：那张表以
//	                     share_id 为主键且会上报对账，塞进去会被当成不存在的分享）
//
// 写入面与装共享 MCP 是同一条链：share.MCPSpec → agentcfg.WriteMCP，两家包在
// configedit.Atomically 里（一处失败整体回滚），不新增写入口。所有权：已有的
// lumen 条目若命令是 lumen 自己（文件名 lumen 且 args=["mcp"]）→ 更新；否则
// 判为冲突，拒绝且什么都不写。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/configedit"
	"lumen/internal/mcpserver"
	"lumen/internal/share"
	"lumen/internal/watcher"
)

// mcpName 是写入两家的条目名。
const mcpName = "lumen"

// mcpInstallOpts 注入目录与输出，测试隔离真实家目录。
type mcpInstallOpts struct {
	Config    agentcfg.Config // 已 Fill
	ExePath   string          // lumen 可执行文件的绝对路径
	BackupDir string          // 空则不备份（测试）
	Stdout    io.Writer
}

// lumenMCPSpec 是写进两家的条目（§10.4）。
func lumenMCPSpec(exePath string) share.MCPSpec {
	return share.MCPSpec{
		Name:      mcpName,
		Transport: share.TransportStdio,
		Command:   exePath,
		Args:      []string{"mcp"},
	}
}

// isOwnLumenEntry 判断既有条目是不是 lumen 自己写的：stdio、命令的文件名是
// lumen（.exe 后缀与大小写不敏感，Windows 路径习惯）、参数恰是 ["mcp"]。
func isOwnLumenEntry(e share.MCPSpec) bool {
	if e.Transport != share.TransportStdio {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(e.Command)), ".exe")
	if base != mcpName {
		return false
	}
	return len(e.Args) == 1 && e.Args[0] == "mcp"
}

// cmdMcp 分发 lumen mcp 与其子命令。
func cmdMcp(args []string) error {
	if len(args) == 0 {
		// stdin 关闭（agent 退出）即结束；Ctrl+C 也走优雅取消。
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := mcpserver.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}
	opts, err := newMCPInstallOpts()
	if err != nil {
		return err
	}
	switch args[0] {
	case "install":
		return runMCPInstall(args[1:], opts)
	case "uninstall":
		return runMCPUninstall(opts)
	case "status":
		return runMCPStatus(opts)
	default:
		return fmt.Errorf("未知子命令 %q（无参数运行 server；install [--print] | uninstall | status）", args[0])
	}
}

// newMCPInstallOpts 组装生产环境的注入面：两家目录、自己的可执行路径、备份目录。
func newMCPInstallOpts() (mcpInstallOpts, error) {
	var cfg agentcfg.Config
	if err := cfg.Fill(); err != nil {
		return mcpInstallOpts{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return mcpInstallOpts{}, fmt.Errorf("取 lumen 可执行路径失败：%w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return mcpInstallOpts{}, err
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return mcpInstallOpts{}, err
	}
	return mcpInstallOpts{
		Config:    cfg,
		ExePath:   exe,
		BackupDir: filepath.Join(stateDir, "library", "backup"),
		Stdout:    os.Stdout,
	}, nil
}

// detectAgents 返回本机在用的、有 MCP 通道的 agent（目录存在才算——lumen 不
// 创建 agent 目录）。
func detectAgents(cfg agentcfg.Config) ([]string, error) {
	var out []string
	for _, a := range cfg.Detected() {
		if spec, ok := agentcfg.Spec(a); ok && spec.HasMCP() {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("本机没有检测到支持 MCP 的 agent；" +
			"可用 lumen mcp install --print 查看条目形状")
	}
	return out, nil
}

// findForeign 查一个 agent 配置里同名的非 lumen 条目，返回它的描述。
func findForeign(cfg agentcfg.Config, agent string) (string, error) {
	entries, err := cfg.ReadMCP(agent)
	if err != nil {
		return "", fmt.Errorf("读 %s 配置失败：%w", agent, err)
	}
	for _, e := range entries {
		if e.Name == mcpName && !isOwnLumenEntry(e) {
			return fmt.Sprintf("%s：%s", agent, entryDesc(e)), nil
		}
	}
	return "", nil
}

// entryDesc 是冲突信息里对既有条目的一句话描述。
func entryDesc(e share.MCPSpec) string {
	switch e.Transport {
	case share.TransportStdio:
		return fmt.Sprintf("stdio 命令 %q 参数 %v", e.Command, e.Args)
	case share.TransportHTTP, share.TransportSSE:
		return fmt.Sprintf("%s 地址 %q", e.Transport, e.URL)
	default:
		return "未知传输"
	}
}

// mcpPaths 是 detected 各家的配置文件路径（预留：需要整体回滚时用）。
func mcpPaths(cfg agentcfg.Config, detected []string) []string {
	var paths []string
	for _, a := range detected {
		if p := cfg.MCMPaths(a); len(p) > 0 {
			paths = append(paths, p[0])
		}
	}
	return paths
}

// runMCPInstall 写入（或更新）所有已检测 agent 的 lumen 条目；--print 只打印。
func runMCPInstall(args []string, opts mcpInstallOpts) error {
	printOnly := false
	for _, a := range args {
		switch a {
		case "--print":
			printOnly = true
		default:
			return fmt.Errorf("未知参数 %q（用法：lumen mcp install [--print]）", a)
		}
	}
	spec := lumenMCPSpec(opts.ExePath)
	if printOnly {
		return printMCPEntries(opts, spec)
	}
	detected, err := detectAgents(opts.Config)
	if err != nil {
		return err
	}
	// 所有权检查先全量做：任一家有外来的同名条目就拒绝，不半写。
	var conflicts []string
	for _, a := range detected {
		f, err := findForeign(opts.Config, a)
		if err != nil {
			return err
		}
		if f != "" {
			conflicts = append(conflicts, f)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("已有同名条目 %q 不是 lumen 写入的，拒绝覆盖；请改名后重试：%s",
			mcpName, strings.Join(conflicts, "；"))
	}
	var written []string
	var failed []string
	for _, a := range detected {
		if err := agentcfg.WriteMCP(opts.Config, a, mcpName, spec, opts.BackupDir); err != nil {
			failed = append(failed, a+"："+err.Error())
			continue
		}
		written = append(written, a)
	}
	if len(written) == 0 {
		return fmt.Errorf("写入失败：%s", strings.Join(failed, "；"))
	}
	fmt.Fprintf(opts.Stdout, "已把 %s MCP 条目写进 %s（命令 %s mcp）。\n重启对应 agent 后生效。\n",
		mcpName, strings.Join(written, "、"), opts.ExePath)
	if len(failed) > 0 {
		fmt.Fprintf(opts.Stdout, "未写入：%s\n", strings.Join(failed, "；"))
	}
	return nil
}

// printMCPEntries 打印参考条目，不落任何盘（D23）。25 家里 22 家有 MCP 通道，
// `lumen mcp install` 会按各家格式自动写入；这里给出 Claude 形状（mcpServers）
// 与 Codex 的 TOML 两种最常见的参考。
func printMCPEntries(opts mcpInstallOpts, spec share.MCPSpec) error {
	entry := map[string]any{"command": spec.Command, "args": spec.Args}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{mcpName: entry}}, "", "  ")
	if err != nil {
		return err
	}
	table := configedit.TOMLTableKey([]string{"mcp_servers", mcpName})
	fmt.Fprintf(opts.Stdout, `lumen 作为 MCP server（stdio）。有 MCP 通道的 22 家工具由 lumen mcp install 按各自格式写入；下面是两种参考形状。

Claude 族（mcpServers，如 ~/.claude.json、~/.cursor/mcp.json）：
%s

Codex 族（config.toml）：
[%s]
command = %s
args = ["mcp"]

粘好之后，agent 重启即可看到 task_list / task_get / task_update / task_comment / task_attach 与 expert_list / expert_get / expert_read_file 八个工具，以及内置专家斜杠命令。
`, b, table, configedit.TOMLQuoteString(spec.Command))
	return nil
}

// runMCPUninstall 移除自己写入的条目；外来的同名条目拒绝且什么都不删。
func runMCPUninstall(opts mcpInstallOpts) error {
	detected, err := detectAgents(opts.Config)
	if err != nil {
		return err
	}
	var conflicts []string
	for _, a := range detected {
		f, err := findForeign(opts.Config, a)
		if err != nil {
			return err
		}
		if f != "" {
			conflicts = append(conflicts, f)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("已有同名条目 %q 不是 lumen 写入的，拒绝删除：%s",
			mcpName, strings.Join(conflicts, "；"))
	}
	var removed []string
	var failed []string
	for _, a := range detected {
		changed, err := agentcfg.DeleteMCP(opts.Config, a, mcpName, opts.BackupDir)
		if err != nil {
			failed = append(failed, a+"："+err.Error())
			continue
		}
		if changed {
			removed = append(removed, a)
		}
	}
	if len(removed) == 0 && len(failed) == 0 {
		fmt.Fprintln(opts.Stdout, "已检测的 agent 里都没有 lumen 的 MCP 条目，无需卸载。")
		return nil
	}
	if len(removed) > 0 {
		fmt.Fprintf(opts.Stdout, "已从 %s 移除 lumen MCP 条目。重启对应 agent 后生效。\n",
			strings.Join(removed, "、"))
	}
	if len(failed) > 0 {
		return fmt.Errorf("部分删除失败：%s", strings.Join(failed, "；"))
	}
	return nil
}

// runMCPStatus 从各家配置读状态，不写任何东西。
func runMCPStatus(opts mcpInstallOpts) error {
	for _, a := range agentcfg.Agents {
		if !a.HasMCP() {
			continue
		}
		if !dirExists(opts.Config.Home(a.ID)) {
			fmt.Fprintf(opts.Stdout, "%-16s 本机未安装\n", a.ID)
			continue
		}
		entries, err := opts.Config.ReadMCP(a.ID)
		if err != nil {
			fmt.Fprintf(opts.Stdout, "%-16s 配置读不了：%v\n", a.ID, err)
			continue
		}
		var found *share.MCPSpec
		for i := range entries {
			if entries[i].Name == mcpName {
				found = &entries[i]
				break
			}
		}
		switch {
		case found == nil:
			fmt.Fprintf(opts.Stdout, "%-16s 未安装\n", a.ID)
		case isOwnLumenEntry(*found):
			fmt.Fprintf(opts.Stdout, "%-16s 已安装（命令 %s mcp）\n", a.ID, found.Command)
		default:
			fmt.Fprintf(opts.Stdout, "%-16s 有同名条目，但不是 lumen 写入的（%s）\n", a.ID, entryDesc(*found))
		}
	}
	return nil
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
