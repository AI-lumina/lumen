// Package hookcap 是 hook 会话采集（hook-capture 设计，2026-12-04）：
// 接收各 agent 工具的 hook 事件、落 spool、由 watcher drain 合成会话上传。
// watcher 仍是会话真相的主通道；hook 是显式安装后的加法来源。
package hookcap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// 事件种类（spec §5.1）。宿主的各类事件名经 NormalizeKind 归一化到这里。
const (
	KindSessionStart = "session_start"
	KindPromptSubmit = "prompt_submit"
	KindToolUse      = "tool_use"
	KindStop         = "stop"
	KindSessionEnd   = "session_end"
)

// 截断边界：spool 里永远是有界数据（设计 §5.1）。
const (
	MaxPrompt   = 2000
	MaxTail     = 500
	MaxToolName = 100
)

// Event 是 spool 里的最小记录单元。JSONL 每行一个；drain 聚合的输入。
type Event struct {
	Version   int    `json:"v"` // 恒 1
	Tool      string `json:"tool"`
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd,omitempty"`
	Prompt    string `json:"prompt,omitempty"`   // prompt_submit 正文，截到 MaxPrompt
	ToolName  string `json:"toolName,omitempty"` // tool_use 只记工具名，不记输入
	Tail      string `json:"tail,omitempty"`     // stop 时的尾部摘录，截到 MaxTail
	Tokens    *int   `json:"tokens,omitempty"`   // 宿主自报 token（多数宿主没有）
	At        int64  `json:"at"`                 // 接收器收到事件的毫秒时间
}

// key 是去重身份：同一事件被宿主重放时视为同一条（设计 §7）。
func (e Event) key() string {
	return e.Tool + "\x00" + e.SessionID + "\x00" + e.Kind + "\x00" + fmt.Sprint(e.At)
}

// hostEventKey 把宿主事件名归一成可比形态：小写、去掉分隔符。
// Claude 的 SessionStart、Cursor 的 beforeSubmitPrompt、agy 的 PreInvocation
// 于是都能落到同一张表（设计 §7：单一全局映射，不分工具档位）。
func hostEventKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if r == '-' || r == '_' || r == ' ' || r == '.' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// kindMap 宿主事件 → lumen kind。表驱动：新宿主的事件名只改这里。
// PreToolUse / SubagentStart 这类 lumen v1 不消费的事件刻意不在表里（静默丢弃）。
var kindMap = map[string]string{
	"sessionstart":       KindSessionStart,
	"sessionbegin":       KindSessionStart, // kiro
	"startup":            KindSessionStart, // hermes on_session_start
	"userpromptsubmit":   KindPromptSubmit,
	"promptsubmit":       KindPromptSubmit,
	"beforesubmitprompt": KindPromptSubmit, // cursor
	"preinvocation":      KindPromptSubmit, // agy
	"prellmcall":         KindPromptSubmit, // hermes
	"promptsubmitted":    KindPromptSubmit, // openclaw
	"posttooluse":        KindToolUse,
	"tooluse":            KindToolUse,
	"aftertooluse":       KindToolUse, // agy
	"toolexecutionend":   KindToolUse, // omp/pi
	"stop":               KindStop,
	"agentturncomplete":  KindStop, // agy
	"turnend":            KindStop, // omp/pi
	"sessionend":         KindSessionEnd,
	"processexit":        KindSessionEnd,
	"sessionstop":        KindSessionEnd, // openclaw
}

// NormalizeKind 把宿主事件名归一化为 lumen 的 kind；ok=false 表示 v1 不消费，调用方直接丢弃。
func NormalizeKind(hostEvent string) (kind string, ok bool) {
	kind, ok = kindMap[hostEventKey(hostEvent)]
	return kind, ok
}

// validSessionID 防路径注入：派生结果必须落在安全字符集里（teamai 同款约束）。
var validSessionID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// DeriveSessionID 从 hook payload 派生会话 id（设计 §5.1）：
// payload 的 session_id / sessionId / conversation_id → LUMEN_SESSION / CLAUDE_SESSION_ID 环境 →
// "pid-<ppid>" 兜底（同一宿主进程 = 同一会话）。派生不出稳定 id 的字段（太长或含非法字符）
// 用其 sha256 前 32 位代替，而不是丢弃——事件仍可归属到一个稳定键。
func DeriveSessionID(payload map[string]any, lookupEnv func(string) string, ppid int, cwd string) string {
	return DeriveSessionIDLazy(payload, lookupEnv, func() int { return ppid }, cwd)
}

// DeriveSessionIDLazy 是 DeriveSessionID 的惰性形态：ppid 只在真的要用（上面的候选
// 全部落空）时才取。
//
// 宿主每触发一次 hook 就起一个 lumen 进程，而 Go 在 Windows 上取父进程号要给全部
// 进程拍一张快照再逐个找——进程多的机器上实测一次 50ms，是这条命令里最贵的一步。
// 绝大多数宿主都会在 payload 里带上会话 id，根本用不到它，不该每次都先算出来。
func DeriveSessionIDLazy(payload map[string]any, lookupEnv func(string) string, ppid func() int, cwd string) string {
	candidates := []string{
		strField(payload, "session_id"),
		strField(payload, "sessionId"),
		strField(payload, "conversation_id"),
		strField(payload, "conversationId"),
		lookupEnv("LUMEN_SESSION"),
		lookupEnv("CLAUDE_SESSION_ID"),
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if validSessionID.MatchString(c) {
			return c
		}
		sum := sha256.Sum256([]byte(c))
		return hex.EncodeToString(sum[:])[:32]
	}
	if cwd != "" {
		sum := sha256.Sum256([]byte(cwd))
		return fmt.Sprintf("pid-%d-%s", ppid(), hex.EncodeToString(sum[:])[:8])
	}
	return fmt.Sprintf("pid-%d", ppid())
}

// strField 取 payload 里的字符串字段（宿主 JSON 字段类型不可信）。
func strField(payload map[string]any, key string) string {
	if v, ok := payload[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// Truncate 按 rune 截断（宿主文本任意）。
func Truncate(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max])
}
