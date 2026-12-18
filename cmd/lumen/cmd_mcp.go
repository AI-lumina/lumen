// lumen mcp 与它的 install/uninstall/status 子命令（协作设计 §10.4）。
//
//	lumen mcp            运行 stdio MCP server（由 agent 作为子进程启动）
//	lumen mcp install    把 lumen 条目写进本机已检测支持 MCP 的各 agent 用户级配置
//	lumen mcp install --print
//	                     只打印参考条目文本，供其他支持 MCP 的 agent 手工粘贴
//	lumen mcp uninstall  移除自己写入的条目
//	lumen mcp status     从各家配置读状态并校验启用态、可执行路径与 MCP 握手
//	                     （不写分享的 installed 表：那张表以 share_id 为主键且会上报对账）
//
// 写入面与装共享 MCP 是同一条链：share.MCPSpec → agentcfg.WriteMCP。
// 逐个客户端错误隔离（D4 部分成功）：单个客户端配置损坏、读失败或存在外来同名条目时，
// 保留该客户端原文件不动并记录失败，不阻断其余正常客户端的安装或卸载。
// 所有权：已有的 lumen 条目若命令是 lumen 自己（文件名 lumen 且 args=["mcp"]）→ 更新；
// 否则判为冲突，拒绝覆盖该客户端。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/configedit"
	"lumen/internal/mcpserver"
	"lumen/internal/share"
	"lumen/internal/watcher"
)

// mcpName 是写入各家配置的条目名。
const mcpName = "lumen"

// mcpProbeTimeout 是 status 校验 MCP initialize 握手的超时时间。
const mcpProbeTimeout = 5 * time.Second

// mcpInstallOpts 注入目录与输出，测试隔离真实家目录。
type mcpInstallOpts struct {
	Config    agentcfg.Config // 已 Fill
	ExePath   string          // lumen 可执行文件的绝对路径
	BackupDir string          // 空则不备份（测试）
	Stdout    io.Writer
	// ProbeMCP 探测目标命令能否完成 MCP initialize 握手；nil 时用真实子进程探测。
	ProbeMCP func(command string, args []string) error
}

// lumenMCPSpec 是写进各家配置的条目（§10.4）。
func lumenMCPSpec(exePath string) share.MCPSpec {
	return share.MCPSpec{
		Name:      mcpName,
		Transport: share.TransportStdio,
		Command:   exePath,
		Args:      []string{"mcp"},
	}
}

// isOwnLumenEntry 判断既有条目是不是 lumen 自己写的：stdio、命令的文件名是
// lumen（兼容 Windows 反斜杠与 POSIX 正斜杠路径，.exe 后缀与大小写不敏感）、参数恰是 ["mcp"]。
func isOwnLumenEntry(e share.MCPSpec) bool {
	if e.Transport != share.TransportStdio {
		return false
	}
	normalized := strings.ReplaceAll(strings.TrimSpace(e.Command), "\\", "/")
	base := strings.TrimSuffix(strings.ToLower(path.Base(normalized)), ".exe")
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

// stableExePath 解析当前 lumen 二进制的规范绝对路径（尽量展开符号链接，避免短路径或软链漂移）。
func stableExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("取 lumen 可执行路径失败：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	return filepath.Clean(exe), nil
}

// newMCPInstallOpts 组装生产环境的注入面：各家目录、自己的可执行路径、备份目录。
func newMCPInstallOpts() (mcpInstallOpts, error) {
	var cfg agentcfg.Config
	if err := cfg.Fill(); err != nil {
		return mcpInstallOpts{}, err
	}
	exe, err := stableExePath()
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
			return entryDesc(e), nil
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

// installMCPForAgent 对单个 agent 执行所有权校验并写入 lumen MCP 条目。
// 读取/解析失败或存在外来同名条目时均保留原文件不动，仅返回该 agent 的错误。
func installMCPForAgent(opts mcpInstallOpts, agent string, spec share.MCPSpec) error {
	foreign, err := findForeign(opts.Config, agent)
	if err != nil {
		return err
	}
	if foreign != "" {
		return fmt.Errorf("已有同名条目 %q 不是 lumen 写入的，拒绝覆盖（%s）", mcpName, foreign)
	}
	return agentcfg.WriteMCP(opts.Config, agent, mcpName, spec, opts.BackupDir)
}

// uninstallMCPForAgent 对单个 agent 执行所有权校验并移除 lumen MCP 条目。
func uninstallMCPForAgent(opts mcpInstallOpts, agent string) (bool, error) {
	foreign, err := findForeign(opts.Config, agent)
	if err != nil {
		return false, err
	}
	if foreign != "" {
		return false, fmt.Errorf("已有同名条目 %q 不是 lumen 写入的，拒绝删除（%s）", mcpName, foreign)
	}
	return agentcfg.DeleteMCP(opts.Config, agent, mcpName, opts.BackupDir)
}

// runMCPInstall 逐个客户端写入（或更新）lumen 条目，单个客户端失败不阻断其余客户端；
// --print 只打印参考条目。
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
	var written []string
	var failedMsgs []string
	var failures []error
	for _, a := range detected {
		if err := installMCPForAgent(opts, a, spec); err != nil {
			agentErr := fmt.Errorf("%s：%w", a, err)
			failures = append(failures, agentErr)
			failedMsgs = append(failedMsgs, agentErr.Error())
			continue
		}
		written = append(written, a)
	}
	if len(written) > 0 {
		fmt.Fprintf(opts.Stdout, "已把 %s MCP 条目写进 %s（命令 %s mcp）。\n重启对应 agent 后生效。\n",
			mcpName, strings.Join(written, "、"), opts.ExePath)
	}
	if len(failures) > 0 {
		if len(written) > 0 {
			fmt.Fprintf(opts.Stdout, "未写入（已跳过，其余客户端不受影响）：%s\n", strings.Join(failedMsgs, "；"))
		}
		return errors.Join(failures...)
	}
	return nil
}

// refreshInstalledMCPPaths 把本机已写入 lumen 自己 MCP 条目的客户端刷新到新可执行路径。
// 仅更新原本就是 lumen 写入且路径不同的条目，不给未安装 MCP 的客户端新增条目。
func refreshInstalledMCPPaths(newExe string) ([]string, []string) {
	var cfg agentcfg.Config
	if err := cfg.Fill(); err != nil {
		return nil, nil
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return nil, nil
	}
	backupDir := filepath.Join(stateDir, "library", "backup")
	spec := lumenMCPSpec(newExe)

	var updated, failed []string
	for _, a := range cfg.Detected() {
		as, ok := agentcfg.Spec(a)
		if !ok || !as.HasMCP() {
			continue
		}
		entries, err := cfg.ReadMCP(a)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Name != mcpName || !isOwnLumenEntry(e) {
				continue
			}
			if samePath(e.Command, newExe) {
				break
			}
			if err := agentcfg.WriteMCP(cfg, a, mcpName, spec, backupDir); err != nil {
				failed = append(failed, a+"："+err.Error())
			} else {
				updated = append(updated, a)
			}
			break
		}
	}
	return updated, failed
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

粘好之后，agent 重启即可看到 task_list / task_get / task_update / task_comment / task_attach 与 expert_list / expert_get / expert_get_member / expert_read_file 工具，以及内置专家斜杠命令。
`, b, table, configedit.TOMLQuoteString(spec.Command))
	return nil
}

// runMCPUninstall 逐个客户端移除自己写入的条目；单家配置损坏或有外来条目时保留原文件，
// 不阻断其余客户端卸载。
func runMCPUninstall(opts mcpInstallOpts) error {
	detected, err := detectAgents(opts.Config)
	if err != nil {
		return err
	}
	var removed []string
	var failures []error
	for _, a := range detected {
		changed, err := uninstallMCPForAgent(opts, a)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s：%w", a, err))
			continue
		}
		if changed {
			removed = append(removed, a)
		}
	}
	if len(removed) == 0 && len(failures) == 0 {
		fmt.Fprintln(opts.Stdout, "已检测的 agent 里都没有 lumen 的 MCP 条目，无需卸载。")
		return nil
	}
	if len(removed) > 0 {
		fmt.Fprintf(opts.Stdout, "已从 %s 移除 lumen MCP 条目。重启对应 agent 后生效。\n",
			strings.Join(removed, "、"))
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return nil
}

// runMCPStatus 从各家配置读状态并做四步真实性检查（配置存在 → 启用态 → 可执行文件存在 → MCP 握手），
// 不写任何东西。
func runMCPStatus(opts mcpInstallOpts) error {
	probe := opts.ProbeMCP
	if probe == nil {
		probe = probeMCPServer
	}
	probeCache := make(map[string]error)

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
		case !isOwnLumenEntry(*found):
			fmt.Fprintf(opts.Stdout, "%-16s 有同名条目，但不是 lumen 写入的（%s）\n", a.ID, entryDesc(*found))
		default:
			resolvedCmd, exeErr := resolveExecutable(found.Command)
			if found.Disabled {
				if exeErr != nil {
					fmt.Fprintf(opts.Stdout, "%-16s 已禁用且路径失效（命令 %s mcp；%v）\n", a.ID, found.Command, exeErr)
				} else {
					fmt.Fprintf(opts.Stdout, "%-16s 已禁用（命令 %s mcp）\n", a.ID, found.Command)
				}
				continue
			}
			if exeErr != nil {
				fmt.Fprintf(opts.Stdout, "%-16s 路径失效（命令 %s mcp；%v）\n", a.ID, found.Command, exeErr)
				continue
			}
			cacheKey := resolvedCmd + "\x00" + strings.Join(found.Args, "\x00")
			probeErr, seen := probeCache[cacheKey]
			if !seen {
				probeErr = probe(resolvedCmd, found.Args)
				probeCache[cacheKey] = probeErr
			}
			if probeErr != nil {
				fmt.Fprintf(opts.Stdout, "%-16s 握手失败（命令 %s mcp；%v）\n", a.ID, found.Command, probeErr)
				continue
			}
			fmt.Fprintf(opts.Stdout, "%-16s 已安装（命令 %s mcp）\n", a.ID, found.Command)
		}
	}
	return nil
}

// resolveExecutable 校验 MCP 命令指向的可执行文件是否存在且非目录。
// 含路径分隔符时按路径直接 Stat，不回退 PATH；裸命令名按 LookPath 查找。
func resolveExecutable(command string) (string, error) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", errors.New("命令路径为空")
	}
	if filepath.IsAbs(cmd) || strings.ContainsAny(cmd, `/\`) {
		fi, err := os.Stat(cmd)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", errors.New("可执行文件不存在")
			}
			return "", err
		}
		if fi.IsDir() {
			return "", errors.New("目标路径是目录而非可执行文件")
		}
		return cmd, nil
	}
	p, err := exec.LookPath(cmd)
	if err != nil {
		return "", errors.New("在 PATH 中找不到可执行文件")
	}
	return p, nil
}

// probeMCPServer 拉起目标命令发送一次 MCP initialize 请求，验证其能在超时内返回有效响应。
func probeMCPServer(command string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), mcpProbeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, command, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("建立 stdin 失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("建立 stdout 失败：%w", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动失败：%w", err)
	}

	lineCh := make(chan struct {
		line string
		err  error
	}, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		if sc.Scan() {
			lineCh <- struct {
				line string
				err  error
			}{line: sc.Text()}
			return
		}
		if err := sc.Err(); err != nil {
			lineCh <- struct {
				line string
				err  error
			}{err: err}
			return
		}
		lineCh <- struct {
			line string
			err  error
		}{err: io.EOF}
	}()

	const initReq = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"lumen-status","version":"0"}}}`
	if _, err := fmt.Fprintln(stdin, initReq); err != nil {
		_ = stdin.Close()
		cancel()
		_ = cmd.Wait()
		return fmt.Errorf("发送 initialize 失败：%w", err)
	}

	var respLine string
	var readErr error
	select {
	case r := <-lineCh:
		respLine, readErr = r.line, r.err
	case <-ctx.Done():
		readErr = errors.New("MCP 握手超时")
	}

	_ = stdin.Close()
	if readErr != nil {
		cancel()
	}
	_ = cmd.Wait()

	if readErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%v（stderr: %s）", readErr, msg)
		}
		return readErr
	}

	var resp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Result *struct {
			ServerInfo *struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(respLine), &resp); err != nil {
		return fmt.Errorf("initialize 响应不是合法 JSON：%w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("initialize 返回错误 %d：%s", resp.Error.Code, resp.Error.Message)
	}
	if resp.JSONRPC != "2.0" || resp.Result == nil || resp.Result.ServerInfo == nil || resp.Result.ServerInfo.Name == "" {
		return errors.New("initialize 响应缺少 serverInfo")
	}
	return nil
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
