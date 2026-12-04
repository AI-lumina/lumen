package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"lumen/internal/hookcap"
	"lumen/internal/watcher"
)

// cmdHooks 实现 `lumen hooks install|remove|status [--tool <id>]`：把 lumen 的
// hook 条目写进 / 收出各 agent 工具的配置（hook-capture 设计 §8）。这是「写用户
// agent 配置」的显式入口——只能用户亲手跑；install 探测不通过的工具直接跳过，
// 绝不给没装的工具造目录。
func cmdHooks(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：lumen hooks install|remove|status [--tool <id>]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "install", "remove", "status":
	default:
		return fmt.Errorf("未知子命令 %q（可用：install | remove | status）", sub)
	}
	toolID, err := parseHooksArgs(rest)
	if err != nil {
		return err
	}
	opts, err := hooksOpts()
	if err != nil {
		return err
	}
	return runHooks(sub, toolID, opts, os.Stdout)
}

// parseHooksArgs 解析 `--tool <id>`（可省 = 全部工具）。
func parseHooksArgs(args []string) (string, error) {
	var toolID string
	for i := 0; i < len(args); i++ {
		if args[i] == "--tool" {
			if i+1 >= len(args) {
				return "", errors.New("--tool 需要一个值（工具 id，见 lumen hooks status）")
			}
			i++
			toolID = args[i]
			continue
		}
		return "", fmt.Errorf("无法识别的参数 %q", args[i])
	}
	return toolID, nil
}

// hooksOpts 组装安装器注入项：lumen 稳定路径、用户家目录、环境、状态目录。
func hooksOpts() (hookcap.InstallOpts, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return hookcap.InstallOpts{}, fmt.Errorf("取用户家目录失败：%w", err)
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return hookcap.InstallOpts{}, fmt.Errorf("取 lumen 状态目录失败：%w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return hookcap.InstallOpts{}, fmt.Errorf("取 lumen 可执行文件路径失败：%w（请先 lumen install 固定路径）", err)
	}
	return hookcap.InstallOpts{
		LumenPath: exe,
		UserHome:  home,
		LookupEnv: os.Getenv,
		StateDir:  stateDir,
	}, nil
}

// runHooks 是三个子命令的主体（opts/w 注入，测试直接调用）。
func runHooks(sub, toolID string, opts hookcap.InstallOpts, w io.Writer) error {
	switch sub {
	case "status":
		return hooksStatus(toolID, opts, w)
	case "install":
		return hooksInstallRemove("install", toolID, opts, w)
	case "remove":
		return hooksInstallRemove("remove", toolID, opts, w)
	}
	return nil
}

// hooksInstallRemove 对（过滤后的）工具逐个执行 install/remove 并打印结果。
// 显式 --tool 的失败按错误返回（脚本要能断言）；全量跑时单工具失败只打印，
// 最后汇总（一个工具配置坏了不该挡住其他工具）。
func hooksInstallRemove(sub, toolID string, opts hookcap.InstallOpts, w io.Writer) error {
	tools, err := selectedTools(toolID)
	if err != nil {
		return err
	}
	failures := 0
	for _, spec := range tools {
		switch sub {
		case "install":
			res, err := hookcap.Install(spec, opts)
			if err != nil {
				failures++
				fmt.Fprintf(w, "%s: 安装失败：%v\n", spec.ID, err)
				continue
			}
			switch res.Status {
			case hookcap.StatusInstalled:
				fmt.Fprintf(w, "%s: 已安装\n", spec.ID)
				if res.NeedsTrust {
					fmt.Fprintln(w, "  注意：Codex 只运行已信任的 hook——请在 Codex 里重新信任这些条目（/hooks），否则不会触发。")
				}
			case hookcap.StatusUnchanged:
				fmt.Fprintf(w, "%s: 已是最新，无改动\n", spec.ID)
			case hookcap.StatusNotInstalled:
				fmt.Fprintf(w, "%s: 本机未检测到该工具，跳过\n", spec.ID)
			case hookcap.StatusUnsupported:
				fmt.Fprintf(w, "%s: 无 hook 面，跳过\n", spec.ID)
			}
		case "remove":
			removed, err := hookcap.Remove(spec, opts)
			if err != nil {
				failures++
				fmt.Fprintf(w, "%s: 卸载失败：%v\n", spec.ID, err)
				continue
			}
			switch {
			case spec.Format == hookcap.FormatNone:
				fmt.Fprintf(w, "%s: 无 hook 面，跳过\n", spec.ID)
			case removed:
				fmt.Fprintf(w, "%s: 已卸载\n", spec.ID)
			default:
				fmt.Fprintf(w, "%s: 本来就没有安装，无改动\n", spec.ID)
			}
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d 个工具处理失败", failures)
	}
	return nil
}

// hooksStatus 每工具一行四态：已装 / 未安装 / 未装（工具不存在）/ 无 hook 面。
func hooksStatus(toolID string, opts hookcap.InstallOpts, w io.Writer) error {
	if toolID != "" {
		spec, ok := hookcap.Get(toolID)
		if !ok {
			fmt.Fprintf(w, "%-16s %s\n", toolID, "未装（工具不存在）")
			return nil
		}
		return printHookState(spec, opts, w)
	}
	for _, spec := range hookcap.Tools {
		if err := printHookState(spec, opts, w); err != nil {
			return err
		}
	}
	return nil
}

func printHookState(spec hookcap.ToolSpec, opts hookcap.InstallOpts, w io.Writer) error {
	state, err := hookcap.State(spec, opts)
	if err != nil {
		return fmt.Errorf("%s: %w", spec.ID, err)
	}
	text := ""
	switch state {
	case hookcap.HookInstalled:
		text = "已装"
	case hookcap.HookNotInstalled:
		text = "未安装"
	case hookcap.HookNoSurface:
		text = "无 hook 面"
	case hookcap.HookUnknownTool:
		text = "未装（工具不存在）"
	}
	fmt.Fprintf(w, "%-16s %s\n", spec.ID, text)
	return nil
}

// selectedTools 解析 --tool 过滤：空 = 全部工具；未知 id 报错。
func selectedTools(toolID string) ([]hookcap.ToolSpec, error) {
	if toolID == "" {
		return hookcap.Tools, nil
	}
	spec, ok := hookcap.Get(toolID)
	if !ok {
		return nil, fmt.Errorf("未知工具 %q（id 见 lumen hooks status）", toolID)
	}
	return []hookcap.ToolSpec{spec}, nil
}
