package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/pull"
	"lumen/internal/watcher"
)

// cmdPull 实现 `lumen pull <会话行 id> [--cwd <目录>]`：把平台上的 Codex 会话同步到
// 本机 Codex，生成一条新会话接着聊（设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md §7）。与桌面壳详情页的
// 「同步到本地」是同一条实现链（internal/pull）。
//
// 会话行 id 是详情页地址 /t/<id> 里那一个。--cwd 缺省取目录建议：恰好一个就用它，
// 没有或多个都报错并列出候选，让用户带 --cwd 重来。
func cmdPull(args []string) error {
	id, cwdArg, err := parsePullArgs(args)
	if err != nil {
		return err
	}
	host, token, err := requireAuth()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	var agents agentcfg.Config
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	deps := pull.DefaultDeps(agents, stateDir, home, os.Getenv)
	// 取数 + 落盘：大会话的下载可能要一会儿，上限 3 分钟（与 sync 同）。
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	dir := strings.TrimSpace(cwdArg)
	if dir == "" {
		pv, err := deps.Preview(ctx, host, token, id)
		if err != nil {
			return err
		}
		if dir, err = pickSuggestion(pv); err != nil {
			return err
		}
	}
	res, err := deps.Codex(ctx, host, token, id, dir)
	if err != nil {
		return err
	}
	printPullResult(os.Stdout, res)
	return nil
}

// parsePullArgs 解析 `lumen pull <会话行 id> [--cwd <目录>]`，返回会话行 id 与 --cwd（没给为空）。
// 手写而不走 flag 包：flag 遇到第一个位置参数就停，文档形态 `<id> --cwd <目录>` 里的
// --cwd 会被整个漏掉。这里只有这一个选项，手写最短也最直白。
func parsePullArgs(args []string) (id, cwd string, err error) {
	usage := errors.New("用法：lumen pull <会话行 id> [--cwd <目录>]")
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help" || a == "-help":
			return "", "", usage
		case a == "--cwd" || a == "-cwd":
			if i+1 >= len(args) {
				return "", "", errors.New("--cwd 后面要跟目录")
			}
			i++
			cwd = args[i]
		case strings.HasPrefix(a, "--cwd=") || strings.HasPrefix(a, "-cwd="):
			cwd = a[strings.IndexByte(a, '=')+1:]
		case strings.HasPrefix(a, "-"):
			return "", "", fmt.Errorf("未知参数 %s（%v）", a, usage)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) != 1 {
		return "", "", usage
	}
	return positional[0], cwd, nil
}

// pickSuggestion 在没给 --cwd 时从目录建议里定目录：恰好一个就用它，否则报错让
// 用户带 --cwd 重来。
func pickSuggestion(pv *pull.Preview) (string, error) {
	if !pv.Supported {
		return "", fmt.Errorf("只支持 Codex 会话（这条来自 %s）", pv.Source)
	}
	switch len(pv.Suggestions) {
	case 1:
		return pv.Suggestions[0].Cwd, nil
	case 0:
		return "", errors.New("没有找到合适的目录：请用 --cwd <目录> 指定一个本机上已有的目录")
	}
	var b strings.Builder
	b.WriteString("有多个候选目录，请用 --cwd <目录> 指定一个：\n")
	for _, s := range pv.Suggestions {
		reason := "同一仓库"
		if s.Reason == "own-path" {
			reason = "会话原目录"
		}
		fmt.Fprintf(&b, "  %s（%s）\n", s.Cwd, reason)
	}
	return "", errors.New(strings.TrimRight(b.String(), "\n"))
}

func printPullResult(w io.Writer, res *pull.Result) {
	if res.AlreadySynced {
		fmt.Fprintln(w, "这条会话已经同步过（内容没变），没有重复写入。")
	} else {
		fmt.Fprintln(w, "已同步到本机 Codex。")
	}
	fmt.Fprintf(w, "  线程：%s\n  目录：%s\n  文件：%s\n", res.ThreadID, res.Cwd, res.Path)
	for _, n := range res.Notes {
		fmt.Fprintf(w, "  提示：%s\n", n)
	}
	fmt.Fprintf(w, "继续对话：%s\n", res.ResumeCommand)
	if !res.AlreadySynced {
		fmt.Fprintln(w, "打开 Codex 的会话列表也能看到它；这条会话会被本机采集作为你的会话上传。")
	}
}
