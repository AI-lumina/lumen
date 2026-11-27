// Package agentcfg 知道每个受支持的 agent 把用户级的 skill 与 MCP 配置放在
// 哪里、是什么格式（设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md
// §7.2、§3.2）。它不懂分享语义：这个里程碑只做探测与读取，写入在后面的里程碑。
package agentcfg

import (
	"errors"
	"os"
	"path/filepath"

	"lumen/internal/share"
)

// Config 是各家目录的显式配置。全留空时按家目录推导，规则与 watcher 采集用的
// 是同一条（fillHomeDirs），不读 CLAUDE_CONFIG_DIR 与 CODEX_HOME。
type Config struct {
	ClaudeDir  string // ~/.claude
	ClaudeJSON string // ~/.claude.json：用户级 MCP 配置在家目录下，不在 ~/.claude 里
	CodexDir   string // ~/.codex
	AgentsDir  string // ~/.agents/skills：Codex 直接读的共享目录
}

// Fill 给留空的目录补默认值。
func (c *Config) Fill() error {
	if c.ClaudeDir != "" && c.ClaudeJSON != "" && c.CodexDir != "" && c.AgentsDir != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if c.ClaudeDir == "" {
		c.ClaudeDir = filepath.Join(home, ".claude")
	}
	if c.ClaudeJSON == "" {
		c.ClaudeJSON = filepath.Join(home, ".claude.json")
	}
	if c.CodexDir == "" {
		c.CodexDir = filepath.Join(home, ".codex")
	}
	if c.AgentsDir == "" {
		c.AgentsDir = filepath.Join(home, ".agents", "skills")
	}
	return nil
}

// Supported 是受支持的 agent，以 share 包为准。
var Supported = share.SupportedAgents

// Detected 返回本机检测到的受支持 agent。目录存在即视为已安装：lumen 不会去
// 创建一个不存在的 agent 目录，也就不往里写任何东西。
func (c Config) Detected() []string {
	var out []string
	for _, a := range Supported {
		if isDir(c.agentDir(a)) {
			out = append(out, a)
		}
	}
	return out
}

// SkillsDir 返回 agent 的用户级 skills 目录。
func (c Config) SkillsDir(agent string) string { return filepath.Join(c.agentDir(agent), "skills") }

// ReadsSharedSkills 报告 agent 是否直接读 AgentsDir 这个共享目录。Claude Code
// 是否读它没有确认，所以只有 Codex 算。
func ReadsSharedSkills(agent string) bool { return agent == share.AgentCodex }

// SupportsSSE 报告 agent 能否连上 sse 传输的 MCP。Codex 只有 streamable HTTP。
func SupportsSSE(agent string) bool { return agent == share.AgentClaude }

func (c Config) agentDir(agent string) string {
	if agent == share.AgentClaude {
		return c.ClaudeDir
	}
	return c.CodexDir
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// ErrUnsupported 是不认识的 agent。
var ErrUnsupported = errors.New("agentcfg: unsupported agent")

// ReadMCP 读取 agent 的用户级 MCP 配置，转成中立定义，按名字排序。配置文件
// 不存在返回空切片：这台机器没装或没配过，不是错误。解析失败返回错误，调用方
// 把它记成"这个 agent 的 MCP 读不了"，不影响别的。
//
// 读出来的定义里，值都还是原样（含密钥）；换成密钥槽是调用方的事
// （share.ExtractSecrets）。
func (c Config) ReadMCP(agent string) ([]share.MCPSpec, error) {
	switch agent {
	case share.AgentClaude:
		return readClaudeMCP(c.ClaudeJSON)
	case share.AgentCodex:
		return readCodexMCP(filepath.Join(c.CodexDir, "config.toml"))
	}
	return nil, ErrUnsupported
}
