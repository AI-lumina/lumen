package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/hookcap"
	"lumen/internal/watcher"
)

// cmdHook 实现 `lumen hook <event> --tool <id>`：各 agent 工具的 hook 调用入口。
// 契约（hook-capture 设计 §7）：读一次 stdin、落一条 spool、永远 exit 0——
// 任何错误只写 stderr（多数宿主忽略 stderr），hook 绝不能打断 agent。
func cmdHook(args []string) error {
	event, toolID, err := parseHookArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hook:", err)
		return nil
	}
	spec, ok := hookcap.Get(toolID)
	if !ok || spec.Format == hookcap.FormatNone {
		fmt.Fprintf(os.Stderr, "hook: unknown tool %q\n", toolID)
		return nil
	}
	kind, ok := hookcap.NormalizeKind(event)
	if !ok {
		return nil // v1 不消费的事件：静默成功
	}
	payload := readHookStdin()
	spool := hookcap.Spool{Dir: hookSpoolDir()}
	if err := runHook(event, toolID, kind, payload, spool); err != nil {
		fmt.Fprintln(os.Stderr, "hook:", err)
	}
	// Antigravity 按 protojson 严格解析 hook stdout，空对象 {} 避免宿主记反序列化告警。
	if toolID == "agy" {
		_, _ = fmt.Fprintln(os.Stdout, "{}")
	}
	return nil
}

// parseHookArgs 解析 `lumen hook <event> --tool <id>`（参数极简，手工解析）。
func parseHookArgs(args []string) (event, toolID string, err error) {
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--tool":
			if i+1 >= len(args) {
				return "", "", errors.New("--tool 需要一个值")
			}
			i++
			toolID = args[i]
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) != 1 {
		return "", "", errors.New("用法：lumen hook <event> --tool <id>")
	}
	if toolID == "" {
		return "", "", errors.New("--tool 必填（工具 id，见 lumen hooks status）")
	}
	return rest[0], toolID, nil
}

// runHook 是接收器的核心（纯函数，测试直接喂 payload）。
func runHook(event, toolID, kind string, payload map[string]any, spool hookcap.Spool) error {
	cwd := hookCwd(payload)
	ev := hookcap.Event{
		Version: 1,
		Tool:    toolID,
		Kind:    kind,
		// 父进程号只在 payload 与环境变量都没给出会话 id 时才用得到：惰性求值，
		// 免得每个事件都白付一次取父进程号的代价（见 DeriveSessionIDLazy）。
		SessionID: hookcap.DeriveSessionIDLazy(payload, os.Getenv, os.Getppid, cwd),
		Cwd:       cwd,
		At:        time.Now().UnixMilli(),
	}
	if kind == hookcap.KindPromptSubmit {
		prompt := strField2(payload, "prompt")
		if prompt == "" {
			prompt = strField2(payload, "lastUserInput")
		}
		ev.Prompt = hookcap.Truncate(prompt, hookcap.MaxPrompt)
	}
	if kind == hookcap.KindToolUse {
		toolName := strField2(payload, "tool_name")
		if toolName == "" {
			if tc, ok := payload["toolCall"].(map[string]any); ok {
				toolName = strField2(tc, "name")
			}
		}
		ev.ToolName = hookcap.Truncate(toolName, hookcap.MaxToolName)
	}
	return spool.Append(ev)
}

// readHookStdin 读一次 stdin，500ms 内没闭合就放弃（有宿主不关 stdin）。
// 超时或非对象 JSON 都返回 nil——事件丢弃但不报错。
func readHookStdin() map[string]any {
	type read struct {
		data []byte
		err  error
	}
	ch := make(chan read, 1)
	go func() {
		data, err := io.ReadAll(os.Stdin)
		ch <- read{data, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || len(r.data) == 0 {
			return nil
		}
		var payload map[string]any
		if json.Unmarshal(r.data, &payload) != nil {
			return nil
		}
		return payload
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}

// hookCwd 从 payload 取工作目录：cwd 字符串优先，其次 cursor 的 workspace_roots
// 首项（URI 形式 C:/... 归一成路径）。
func hookCwd(payload map[string]any) string {
	if c := strField2(payload, "cwd"); c != "" {
		return c
	}
	for _, key := range []string{"workspace_roots", "workspacePaths"} {
		if roots, ok := payload[key].([]any); ok && len(roots) > 0 {
			if s, ok := roots[0].(string); ok {
				s = strings.TrimPrefix(s, "file://")
				return strings.TrimPrefix(s, "/c:/")
			}
		}
	}
	return ""
}

// strField2 是 hookcap 的 payload 字段读取在 cmd 侧的镜像（字段类型不可信）。
func strField2(payload map[string]any, key string) string {
	if v, ok := payload[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// hookSpoolDir 是 spool 的落点：<StateDir>/hooks/spool（设计 §4）。
func hookSpoolDir() string {
	dir, err := watcher.StateDir()
	if err != nil {
		// 状态目录推导失败极罕见（无 HOME 等）；退回临时目录，事件至少不阻塞 agent。
		return filepath.Join(os.TempDir(), "lumen-hook-spool")
	}
	return filepath.Join(dir, "hooks", "spool")
}
