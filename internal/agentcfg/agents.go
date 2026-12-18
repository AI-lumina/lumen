// Package agentcfg 的 agent 描述表：每个受支持工具把用户级 skill 与 MCP
// 配置放在哪里、是什么格式、哪些通道已验证（设计补遗
// docs/superpowers/plans/2026-12-07-lumen-all-agent-distribution.md §2）。
//
// 这张表是唯一事实源：探测、清单扫描、安装、卸载、网页展示都从它派生。
// 这里只有数据与最少的判断函数，不碰文件系统——目录推导在 Config.Fill，
// 写入在 mcp_write.go 与后续的格式族里。新增工具只改这张表。
//
// 路径基准只有两条，别混：
//   - 不带前缀 = 相对「解析后的工具家目录」（HomeEnv 优先，其次 HomeRel）。
//     工具家目录被环境变量搬走时，skills 与配置文件跟着走。
//   - 以 "~/" 开头 = 相对用户家目录。共享 skills 目录与 ~/.claude.json 这类
//     跨工具/在家目录根上的文件用它，不随工具家目录移动。
package agentcfg

import "lumen/internal/share"

// Evidence 是一个通道事实的可靠程度（计划 D2）。写用户目录之前必须知道
// 这条路径是怎么来的：真机验证过、工具源码/文档写了、还是按家目录约定推断的。
type Evidence string

const (
	// EvidenceVerified 是真机或 lumen 现有实现验证过的通道。
	EvidenceVerified Evidence = "verified"
	// EvidenceSource 来自工具源码或官方文档，未在 lumen 里真机验证。
	EvidenceSource Evidence = "source"
	// EvidenceAssumed 是按家目录约定推断的路径，工具是否读取未验证。
	// 安装照常进行，但清单标 unverified、doctor 警告、可逐个关闭（D3）。
	EvidenceAssumed Evidence = "assumed"
	// EvidenceNone 表示工具没有这个通道，安装时明确 unsupported，不猜路径。
	EvidenceNone Evidence = "none"
)

// Valid 报告证据级别是否合法。
func (e Evidence) Valid() bool {
	switch e {
	case EvidenceVerified, EvidenceSource, EvidenceAssumed, EvidenceNone:
		return true
	}
	return false
}

// MCPFormat 是一个工具 MCP 配置的写入族（计划 §3）。族内共享渲染与解析，
// 差异用 MCPSpec 的开关表达，不给 25 家各写一份。
type MCPFormat string

const (
	MCPClaude      MCPFormat = "claude"   // mcpServers；stdio 不写 type，http/sse 写
	MCPCursor      MCPFormat = "cursor"   // mcpServers；远端条目省略 type
	MCPAntigravity MCPFormat = "agy"      // mcpServers；绝不写 type
	MCPPi          MCPFormat = "pi"       // mcpServers；stdio/http
	MCPMuse        MCPFormat = "muse"     // mcpServers；拒绝 sse
	MCPBuddy       MCPFormat = "buddy"    // mcpServers；远端写 type，可选 timeout
	MCPCopilot     MCPFormat = "copilot"  // mcpServers；type local/http + tools:["*"]
	MCPOpenCode    MCPFormat = "opencode" // mcp；type local/remote，command 是数组
	MCPOpenClaw    MCPFormat = "openclaw" // mcp.servers；transport + requestTimeoutMs
	MCPHermes      MCPFormat = "hermes"   // YAML mcp_servers；timeout 秒
	MCPDSH         MCPFormat = "dsh"      // insert 列表的 mcp-client 实例
	MCPCodex       MCPFormat = "codex"    // TOML [mcp_servers.<name>]
	MCPZCode       MCPFormat = "zcode"    // mcp.servers 嵌套键，其余同 claude
	MCPNone        MCPFormat = "none"     // 没有 MCP 通道
)

// SkillsSpec 是一个工具的 skills 通道。
type SkillsSpec struct {
	// Own 是本工具自己的用户级 skills 目录，相对工具家目录；安装只往这里建链接。
	Own []string
	// Shared 是工具额外读取的目录，必须用 "~/" 前缀（相对用户家目录），
	// 可能是别家的（OpenCode、Muse 读 ~/.claude/skills）或中立的
	// ~/.agents/skills。它只用于清单归属与去重：别家的 home 不存在时不替它
	// 创建目录。
	Shared []string
	// Evidence 是这个通道的证据级别；Own 为空时必须是 EvidenceNone。
	Evidence Evidence
}

// MCPSpec 是一个工具的 MCP 通道。
type MCPSpec struct {
	// Paths 是配置文件；相对工具家目录，或 "~/" 开头（用户家目录）。多于一个
	// 表示按顺序取第一个存在的（CodeBuddy / WorkBuddy）；都不存在时写第一个。
	Paths []string
	// Format 是写入族；MCPNone 表示没有通道。
	Format MCPFormat
	// Key 是服务器映射所在的键路径；nil 用族的默认值。
	Key []string
	// JSONC 表示文件可能带注释（Qoder）。
	JSONC bool
	// JSON5 表示文件可能是 JSON5（OpenClaw）；只接受能严格化的文件。
	JSON5 bool
	// Evidence 是这个通道的证据级别；Format 为 MCPNone 时必须是 EvidenceNone。
	Evidence Evidence
}

// AgentSpec 是一个受支持工具的全部用户级事实。
type AgentSpec struct {
	ID   string // kebab id，与 hookcap 的 Tools.ID 同一套
	Name string // 展示名，与 hookcap 的 Tools.Name 一致
	// HomeEnv 非空时优先用它的值当家目录（工具自己的配置变量）。
	HomeEnv string
	// HomeRel 是家目录的默认相对路径（用户家目录下的子目录）。
	HomeRel string
	Skills  SkillsSpec
	MCP     MCPSpec
	// Transports 是 MCP 能表达的传输方式，取自 share.Transport*。
	// MCPNone 时为空。
	Transports []string
	Note       string
}

// HasSkills 报告工具是否有可写的 skills 通道。
func (s AgentSpec) HasSkills() bool { return len(s.Skills.Own) > 0 }

// HasMCP 报告工具是否有 MCP 通道。
func (s AgentSpec) HasMCP() bool { return s.MCP.Format != MCPNone }

// Supports 报告工具能否表达该 MCP 传输。
func (s AgentSpec) Supports(transport string) bool {
	for _, t := range s.Transports {
		if t == transport {
			return true
		}
	}
	return false
}

// AgentIDs 返回全部受支持工具的 ID，顺序与 Agents 一致（按 ID 排序）。
func AgentIDs() []string {
	out := make([]string, len(Agents))
	for i, a := range Agents {
		out[i] = a.ID
	}
	return out
}

// Spec 按 ID 查描述表。
func Spec(id string) (AgentSpec, bool) {
	for _, a := range Agents {
		if a.ID == id {
			return a, true
		}
	}
	return AgentSpec{}, false
}

// Agents 是 25 个受支持工具的描述表，按 ID 排序。与 hookcap.Tools 的 ID
// 集合做锁定测试：两张表必须同时增删，不能各自漂移。
//
// 证据级别逐通道记录——同一个工具可能 skills 已真机验证、MCP 只是推断。
var Agents = []AgentSpec{
	{
		ID: "agy", Name: "Antigravity",
		HomeRel: ".gemini/config",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Shared:   []string{"~/.agents/skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"mcp_config.json"},
			Format:   MCPAntigravity,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "无 sse；条目不能带 type 键",
	},
	{
		ID: "claude", Name: "Claude Code",
		HomeRel: ".claude",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"~/.claude.json"},
			Format:   MCPClaude,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "保持现状：不读 CLAUDE_CONFIG_DIR；写入走 Claude 自己的配置锁",
	},
	{
		ID: "claude-internal", Name: "Claude Code (internal build)",
		HomeRel: ".claude-internal",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"~/.claude-internal.json"},
			Format:   MCPClaude,
			Evidence: EvidenceAssumed,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "内部构建的 MCP 文件按 Claude Code 的约定推断为 ~/.claude-internal.json，未验证",
	},
	{
		ID: "codebuddy", Name: "CodeBuddy",
		HomeEnv: "CODEBUDDY_CONFIG_DIR", HomeRel: ".codebuddy",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{".mcp.json", "mcp.json", "~/.codebuddy.json"},
			Format:   MCPBuddy,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "MCP 按顺序取第一个存在的文件；远端条目写 type，可选 timeout；CODEBUDDY_CONFIG_DIR 设置时 .codebuddy.json 在它里面（Task 3 特判）",
	},
	{
		ID: "codex", Name: "Codex",
		HomeEnv: "CODEX_HOME", HomeRel: ".codex",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Shared:   []string{"~/.agents/skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"config.toml"},
			Format:   MCPCodex,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "认 CODEX_HOME；无 sse",
	},
	{
		ID: "codex-internal", Name: "Codex (internal build)",
		HomeRel: ".codex-internal",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"config.toml"},
			Format:   MCPCodex,
			Evidence: EvidenceAssumed,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "内部构建按 Codex 的目录约定推断，未验证；无 sse",
	},
	{
		ID: "copilot", Name: "GitHub Copilot CLI",
		HomeRel: ".copilot",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"mcp-config.json"},
			Format:   MCPCopilot,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "type 用 local/http；必须带 tools:[\"*\"]；stdio 的 args 必写",
	},
	{
		ID: "cursor", Name: "Cursor",
		HomeRel: ".cursor",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"mcp.json"},
			Format:   MCPCursor,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "skills 目录按约定推断；MCP 远端条目不写 type（有 url 即 http）",
	},
	{
		ID: "dsh", Name: "DeepSeek Harness",
		HomeEnv: "DSH_HOME", HomeRel: ".dsh",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"cordis.patch.yml"},
			Format:   MCPDSH,
			Key:      []string{"insert"},
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "cordis.patch.yml 的 insert 列表；每个服务器是 dsh-mcp-client 的一个实例；无 sse",
	},
	{
		ID: "hermes", Name: "Hermes",
		HomeEnv: "HERMES_HOME", HomeRel: ".hermes",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceSource,
		},
		MCP: MCPSpec{
			Paths:    []string{"config.yaml"},
			Format:   MCPHermes,
			Key:      []string{"mcp_servers"},
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "YAML 顶层 mcp_servers；无 transport 即 Streamable HTTP，SSE 才写 transport；timeout 用秒；profiles 目录未接入",
	},
	{
		ID: "joycode", Name: "JoyCode",
		HomeRel: ".joycode",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP:  MCPSpec{Format: MCPNone, Evidence: EvidenceNone},
		Note: "没有 MCP 通道；skills 目录按约定推断，未验证",
	},
	{
		ID: "kiro", Name: "Kiro",
		HomeRel: ".kiro",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"settings/mcp.json"},
			Format:   MCPClaude,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "MCP 走 claude 形状；skills 目录按约定推断",
	},
	{
		ID: "muse", Name: "Muse",
		HomeRel: ".config/muse",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Shared:   []string{"~/.agents/skills", "~/.claude/skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"settings.json"},
			Format:   MCPMuse,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "无 sse：一个 sse 条目会让启动校验失败、所有 MCP 都不加载",
	},
	{
		ID: "omp", Name: "Oh-My-Pi",
		HomeRel: ".omp/agent",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"mcp.json"},
			Format:   MCPPi,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "PI_CONFIG_DIR / profile 的目录切换留到 Task 4；先按 ~/.omp/agent",
	},
	{
		ID: "openclaw", Name: "OpenClaw",
		HomeEnv: "OPENCLAW_STATE_DIR", HomeRel: ".openclaw",
		Skills: SkillsSpec{Evidence: EvidenceNone},
		MCP: MCPSpec{
			Paths:    []string{"openclaw.json"},
			Format:   MCPOpenClaw,
			Key:      []string{"mcp", "servers"},
			JSON5:    true,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "skills 跟随会话工作区，没有固定用户级目录，v1 不支持；MCP 是 JSON5，只接受能严格化的文件",
	},
	{
		ID: "opencode", Name: "OpenCode",
		HomeEnv: "OPENCODE_CONFIG_DIR", HomeRel: ".config/opencode",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Shared:   []string{"~/.claude/skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"opencode.json"},
			Format:   MCPOpenCode,
			Key:      []string{"mcp"},
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "type 用 local/remote；stdio 的 command 是数组、env 叫 environment、每项带 enabled",
	},
	{
		ID: "pi", Name: "Pi",
		HomeEnv: "PI_CODING_AGENT_DIR", HomeRel: ".pi/agent",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceVerified,
		},
		MCP: MCPSpec{
			Paths:    []string{"mcp.json"},
			Format:   MCPPi,
			Evidence: EvidenceVerified,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "无 sse",
	},
	{
		ID: "qoder", Name: "Qoder",
		HomeEnv: "QODER_CONFIG_DIR", HomeRel: ".qoder",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"settings.json"},
			Format:   MCPClaude,
			JSONC:    true,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "settings.json 允许注释；改写会丢注释（与 hook 安装同款）",
	},
	{
		ID: "qoder-cn", Name: "Qoder (CN)",
		HomeEnv: "QODERCN_CONFIG_DIR", HomeRel: ".qoder-cn",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"settings.json"},
			Format:   MCPClaude,
			JSONC:    true,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "同 Qoder；CN 版配置目录独立",
	},
	{
		ID: "tclaude", Name: "tclaude",
		HomeRel: ".tclaude",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"settings.json"},
			Format:   MCPClaude,
			Evidence: EvidenceAssumed,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "Claude Code 形状的构建，路径按约定推断，未验证",
	},
	{
		ID: "tcodex", Name: "tcodex",
		HomeRel: ".tcodex",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"config.toml"},
			Format:   MCPCodex,
			Evidence: EvidenceAssumed,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP},
		Note:       "Codex 形状的构建，路径按约定推断，未验证；无 sse",
	},
	{
		ID: "trae", Name: "Trae",
		HomeRel: ".trae",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP:  MCPSpec{Format: MCPNone, Evidence: EvidenceNone},
		Note: "用户级没有 MCP（只有项目级 .trae/mcp.json，v1 不做项目级）；skills 目录按约定推断",
	},
	{
		ID: "trae-cn", Name: "Trae (CN)",
		HomeRel: ".trae-cn",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP:  MCPSpec{Format: MCPNone, Evidence: EvidenceNone},
		Note: "同 Trae；CN 版目录独立",
	},
	{
		ID: "workbuddy", Name: "WorkBuddy",
		HomeRel: ".workbuddy",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{".mcp.json", "mcp.json", "~/.codebuddy.json"},
			Format:   MCPBuddy,
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "与 WorkBuddy AI 共用引擎，活根由 last-launch.json 决定；skills 读取未验证",
	},
	{
		ID: "zcode", Name: "ZCode",
		HomeRel: ".zcode",
		Skills: SkillsSpec{
			Own:      []string{"skills"},
			Evidence: EvidenceAssumed,
		},
		MCP: MCPSpec{
			Paths:    []string{"cli/config.json"},
			Format:   MCPZCode,
			Key:      []string{"mcp", "servers"},
			Evidence: EvidenceSource,
		},
		Transports: []string{share.TransportStdio, share.TransportHTTP, share.TransportSSE},
		Note:       "MCP 在 config.json 的 mcp.servers 下；skills 目录按约定推断",
	},
}
