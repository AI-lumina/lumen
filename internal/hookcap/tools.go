package hookcap

import (
	"os"
	"path/filepath"
	"strings"
)

// Format 是安装器要写的配置格式族（设计 §6）。一种格式一个写入函数。
type Format string

const (
	FormatClaudeSettings Format = "claude-settings" // JSON：~/.<home>/settings.json，hooks.<Event>[] 条目
	FormatCodexHooks     Format = "codex-hooks"     // JSON：~/.<home>/hooks.json，{matcher?,hooks:[{type:command,command}]}
	FormatCursor         Format = "cursor"          // JSON：~/.cursor/hooks.json，{version:1,hooks:{Event:[{command,...}]}}
	FormatCopilot        Format = "copilot"         // JSON：~/.copilot/hooks/lumen.json，{version:1,hooks:{Event:[{type,bash,powershell,...}]}}
	FormatZcode          Format = "zcode"           // JSON：~/.zcode/cli/config.json 的 hooks.events，type:"process" argv
	FormatAgy            Format = "agy"             // JSON：~/.gemini/config/hooks.json 单条目对象
	FormatKiro           Format = "kiro"            // 生成文件：~/.kiro/hooks/lumen.json（Kiro 扫描整个目录）
	FormatHermes         Format = "hermes"          // 生成脚本 + config.yaml 的 hooks.on_session_start + allowlist
	FormatOpenclaw       Format = "openclaw"        // 生成 HOOK.md + handler.ts 于 <workspace>/hooks/
	FormatExtension      Format = "extension"       // 生成 TS 扩展：omp/pi/opencode（各自扩展目录，自动加载）
	FormatDsh            Format = "dsh"             // lumen 状态目录里的 claude 形 hooks.json + $DSH_HOME/cordis.patch.yml 挂载行
	FormatNone           Format = "none"            // 该工具没有 hook 面（trae/trae-cn；连 teamai-cli 也不支持）
)

// ToolSpec 是一个 agent 工具的 hook 适配事实（约束 6：描述是数据，不是代码）。
// 全部路径相对用户家目录，用 / 分隔；HomeEnv 非空时整个家目录被该环境变量顶替
// （hermes 的 HERMES_HOME、opencode 的 OPENCODE_CONFIG_DIR 等）。
type ToolSpec struct {
	ID      string // kebab id：--tool 参数与 source "hook-<ID>" 的来源
	Name    string // 展示名
	HomeEnv string // 顶替家目录的环境变量（空 = 不顶替）
	HomeRel string // 家目录相对路径（探测存在性；空串 = 家目录本身）
	Format  Format
	Synth   bool   // drain 是否为它合成会话。false = lumen 的 watcher 直接采集它的会话文件（claude/codex/zcode），hook 只做信号，避免一稿两传
	Note    string // 安装器/文档要转述的特殊事实（沙盒、信任门、特殊路径）
}

// homeRoot Windows 下 LocalAppdata 的相对路径工具只此一家（hermes）。
const ldecl = "%LOCALAPPDATA%"

// Tools 是全部 25 个工具的描述表（teamai-cli TOOL_IDS 同名单）。锁定测试：
// 长度 25、id 唯一、trae/trae-cn = none、Synth=false 恰为 claude/codex/zcode 三个。
var Tools = []ToolSpec{
	// ---- Claude 格式族（settings.json，hooks.<Event>[]）----
	{ID: "claude", Name: "Claude Code", HomeRel: ".claude", Format: FormatClaudeSettings, Synth: false,
		Note: "watcher 直接扫 ~/.claude/projects"},
	{ID: "claude-internal", Name: "Claude Code (internal build)", HomeRel: ".claude-internal", Format: FormatClaudeSettings, Synth: true},
	{ID: "tclaude", Name: "tclaude", HomeRel: ".tclaude", Format: FormatClaudeSettings, Synth: true},
	{ID: "joycode", Name: "JoyCode", HomeRel: ".joycode", Format: FormatClaudeSettings, Synth: true},
	{ID: "qoder", Name: "Qoder", HomeRel: ".qoder", Format: FormatClaudeSettings, Synth: true,
		Note: "settings 允许 JSON 注释；lumen 重写时会丢注释（teamai 同款行为）"},
	{ID: "qoder-cn", Name: "Qoder (CN)", HomeRel: ".qoder-cn", Format: FormatClaudeSettings, Synth: true},
	{ID: "codebuddy", Name: "CodeBuddy", HomeRel: ".codebuddy", Format: FormatClaudeSettings, Synth: true,
		Note: "宿主 10s 强杀 hook（teamai #1788）——接收器必须 <50ms"},
	{ID: "workbuddy", Name: "WorkBuddy", HomeRel: ".workbuddy", Format: FormatClaudeSettings, Synth: true},
	{ID: "dsh", Name: "DeepSeek Harness", HomeEnv: "DSH_HOME", HomeRel: ".dsh", Format: FormatDsh, Synth: true,
		Note: "hooks.json 放 lumen 状态目录，经 $DSH_HOME/cordis.patch.yml 的 insert 行挂载；沙盒默认 workspace-write，写不进状态目录时事件丢失（验收项 A2）"},

	// ---- Codex 格式族（hooks.json，{matcher?,hooks:[{type:command,...}]}）----
	{ID: "codex", Name: "Codex", HomeRel: ".codex", Format: FormatCodexHooks, Synth: false,
		Note: "watcher 直接扫 ~/.codex/sessions；写完需信任登记（codex app-server），沙盒 workspace-write 下 hook 可能写不出 spool（验收项 A2）"},
	{ID: "codex-internal", Name: "Codex (internal build)", HomeRel: ".codex-internal", Format: FormatCodexHooks, Synth: true,
		Note: "会话格式与 codex 相同，但 watcher 只扫 ~/.codex——hook 合成是它唯一的采集通道"},
	{ID: "tcodex", Name: "tcodex", HomeRel: ".tcodex", Format: FormatCodexHooks, Synth: true,
		Note: "同 codex-internal：watcher 不扫它的家目录"},
	{ID: "muse", Name: "Muse", HomeRel: ".config/muse", Format: FormatCodexHooks, Synth: true,
		Note: "settings.json 用 codex 形 hook 条目"},

	// ---- 独立格式 ----
	{ID: "cursor", Name: "Cursor", HomeRel: ".cursor", Format: FormatCursor, Synth: true},
	{ID: "copilot", Name: "GitHub Copilot CLI", HomeRel: ".copilot", Format: FormatCopilot, Synth: true},
	{ID: "zcode", Name: "ZCode", HomeRel: ".zcode/cli", Format: FormatZcode, Synth: false,
		Note: "watcher 直接读 ~/.zcode/cli/db/db.sqlite"},
	{ID: "agy", Name: "Antigravity", HomeRel: ".gemini", Format: FormatAgy, Synth: false,
		Note: "watcher 直接扫 ~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl；hooks.json 在 <home>/config/ 下"},

	// ---- 生成文件族 ----
	{ID: "kiro", Name: "Kiro", HomeRel: ".kiro", Format: FormatKiro, Synth: true,
		Note: "Kiro 扫描 ~/.kiro/hooks 下全部 hook 文件，无需写 Kiro 自己的配置"},
	{ID: "hermes", Name: "Hermes", HomeEnv: "HERMES_HOME", HomeRel: ".hermes", Format: FormatHermes, Synth: true,
		Note: "脚本写 <home>/hooks/，注册进 config.yaml 的 hooks.on_session_start + shell-hooks-allowlist.json；Windows 下家目录在 %LOCALAPPDATA%/hermes"},
	{ID: "openclaw", Name: "OpenClaw", HomeEnv: "OPENCLAW_STATE_DIR", HomeRel: ".openclaw", Format: FormatOpenclaw, Synth: true,
		Note: "hook 装在 openclaw 的工作区 <workspace>/hooks/ 下；workspace 取 openclaw.json 的 agents.defaults.workspace 或 <stateDir>/workspace"},
	{ID: "omp", Name: "Oh-My-Pi", HomeRel: ".omp/agent", Format: FormatExtension, Synth: true,
		Note: "扩展目录 <home>/extensions，Bun 自动加载"},
	{ID: "pi", Name: "Pi", HomeRel: ".pi/agent", Format: FormatExtension, Synth: true,
		Note: "扩展目录 <home>/extensions；PI_CODING_AGENT_DIR 可整体搬走家目录"},
	{ID: "opencode", Name: "OpenCode", HomeEnv: "OPENCODE_CONFIG_DIR", HomeRel: ".config/opencode", Format: FormatExtension, Synth: true,
		Note: "插件目录 <home>/plugin，OpenCode 扫用户配置目录自动加载；XDG_CONFIG_HOME 未设时才落到 ~/.config/opencode"},

	// ---- 无 hook 面 ----
	{ID: "trae", Name: "Trae", Format: FormatNone, Note: "无 hook 机制（teamai-cli 同样不支持）", Synth: true},
	{ID: "trae-cn", Name: "Trae (CN)", Format: FormatNone, Note: "无 hook 机制（teamai-cli 同样不支持）", Synth: true},
}

// Get 按 id 取描述；未知名返回 false。
func Get(id string) (ToolSpec, bool) {
	for _, t := range Tools {
		if t.ID == id {
			return t, true
		}
	}
	return ToolSpec{}, false
}

// homeRoot 解析工具的家目录根。顺序：HomeEnv 显式指定 → 工具特有规则（hermes 的
// Windows LOCALAPPDATA、opencode 的 XDG_CONFIG_HOME）→ 用户家目录下的 HomeRel。
func (t ToolSpec) homeRoot(userHome string, lookupEnv func(string) string) string {
	if t.HomeEnv != "" {
		if v := strings.TrimSpace(lookupEnv(t.HomeEnv)); v != "" {
			return v
		}
	}
	switch {
	case t.ID == "hermes" && lookupEnv("GOOS") == "windows":
		if la := lookupEnv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "hermes")
		}
	case t.ID == "opencode":
		if xdg := lookupEnv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "opencode")
		}
	}
	return filepath.Join(userHome, filepath.FromSlash(t.HomeRel))
}

// Detect 探测工具是否安装：家目录（或其探测子路径）存在。绝不给未安装的工具造目录。
// lookupEnv / home 允许测试注入；生产用 os.Getenv / os.UserHomeDir。
func (t ToolSpec) Detect(home string) bool {
	if t.Format == FormatNone {
		return false
	}
	_, err := os.Stat(home)
	return err == nil
}

// ResolveHome 解析工具的家目录根（homeRoot 的导出形态，uiconsole 的探测展示
// 用）。只做路径推导，绝不创建目录、绝不访问文件系统。
func (t ToolSpec) ResolveHome(userHome string, lookupEnv func(string) string) string {
	return t.homeRoot(userHome, lookupEnv)
}

// hooksDir 返回 hook 条目的落点目录（多数格式就是家目录本身；生成族是子目录）。
func (t ToolSpec) hooksDir(home string) string {
	switch t.Format {
	case FormatKiro:
		return filepath.Join(home, "hooks")
	case FormatHermes:
		return filepath.Join(home, "hooks")
	default:
		return home
	}
}
