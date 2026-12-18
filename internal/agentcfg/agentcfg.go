// Package agentcfg 知道每个受支持的 agent 把用户级的 skill 与 MCP 配置放在
// 哪里、是什么格式（设计补遗
// docs/superpowers/plans/2026-12-07-lumen-all-agent-distribution.md）。
// 它不懂分享语义：探测、读取、写入各自分层，表在 agents.go。
package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/share"
)

// Config 是各家的目录解析。全留空时按用户家目录推导；Homes 可按 agent 覆盖
// （测试与「本机」页用），旧字段 ClaudeDir/ClaudeJSON/CodexDir/AgentsDir 保留
// 一个版本作为兼容入口。
type Config struct {
	// UserHome 是用户家目录；空时按旧字段推断，再退回 os.UserHomeDir。
	UserHome string
	// Homes 是 agent id → 解析后的工具家目录；Fill 会补齐全部 25 家。
	Homes map[string]string

	ClaudeDir  string // 兼容：等价于 Homes["claude"]
	ClaudeJSON string // ~/.claude.json：Claude 的 MCP 在用户家目录根上
	CodexDir   string // 兼容：等价于 Homes["codex"]
	AgentsDir  string // ~/.agents/skills：Codex/Muse/AGY 的共享目录
	// Skipped 是用户显式关掉的 agent（LUMEN_AGENTS_SKIP=a,b）：探测、扫描、
	// 安装都不碰它们。A 级路径的最后一道退出开关。
	Skipped map[string]bool
}

// Fill 补齐 UserHome、Homes 与兼容字段。HomeEnv（工具自己的配置变量）优先，
// 其次 HomeRel，最后用户家目录。
func (c *Config) Fill() error {
	if c.UserHome == "" {
		switch {
		case c.ClaudeDir != "":
			c.UserHome = filepath.Dir(c.ClaudeDir)
		case c.CodexDir != "":
			c.UserHome = filepath.Dir(c.CodexDir)
		}
	}
	if c.UserHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		c.UserHome = home
	}
	if c.ClaudeJSON == "" {
		c.ClaudeJSON = filepath.Join(c.UserHome, ".claude.json")
	}
	if c.AgentsDir == "" {
		c.AgentsDir = filepath.Join(c.UserHome, ".agents", "skills")
	}
	if c.Homes == nil {
		c.Homes = make(map[string]string, len(Agents))
	}
	if c.Skipped == nil {
		c.Skipped = map[string]bool{}
	}
	if raw := os.Getenv("LUMEN_AGENTS_SKIP"); raw != "" {
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id != "" {
				c.Skipped[id] = true
			}
		}
	}
	if c.ClaudeDir != "" {
		c.Homes["claude"] = c.ClaudeDir
	}
	if c.CodexDir != "" {
		c.Homes["codex"] = c.CodexDir
	}
	for _, a := range Agents {
		if c.Homes[a.ID] != "" {
			continue
		}
		if a.HomeEnv != "" {
			if v := strings.TrimSpace(os.Getenv(a.HomeEnv)); v != "" {
				c.Homes[a.ID] = v
				continue
			}
		}
		c.Homes[a.ID] = filepath.Join(c.UserHome, filepath.FromSlash(a.HomeRel))
	}
	// 旧字段填回默认值：调用方（测试、本机页）仍可能直接读 ClaudeDir/CodexDir。
	if c.ClaudeDir == "" {
		c.ClaudeDir = c.Homes["claude"]
	}
	if c.CodexDir == "" {
		c.CodexDir = c.Homes["codex"]
	}
	return nil
}

// Supported 是受支持的 agent，以 share 包为准。
var Supported = share.SupportedAgents

// Detected 返回本机检测到的受支持 agent。家目录存在即视为已安装：lumen 不会
// 创建一个不存在的 agent 目录，也就不往里写任何东西。
func (c Config) Detected() []string {
	out := make([]string, 0, len(Agents))
	for _, a := range Agents {
		if c.Skipped[a.ID] {
			continue
		}
		if isDir(c.homeOf(a.ID)) {
			out = append(out, a.ID)
		}
	}
	return out
}

// Home 返回解析后的工具家目录（网页与 CLI 展示用）。
func (c Config) Home(agent string) string { return c.homeOf(agent) }

// SkillsDirs 返回 agent 能看到的所有 skills 目录（自有 + 共享），绝对路径、
// 去重。清单扫描用它；安装只用 OwnSkillsDirs。
func (c Config) SkillsDirs(agent string) []string {
	spec, ok := Spec(agent)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(spec.Skills.Own)+len(spec.Skills.Shared))
	for _, p := range spec.Skills.Own {
		out = append(out, filepath.Join(c.homeOf(agent), filepath.FromSlash(p)))
	}
	for _, p := range spec.Skills.Shared {
		out = append(out, c.userPath(p))
	}
	return dedupeStrings(out)
}

// OwnSkillsDirs 返回 agent 自己的 skills 目录（安装落点），不含共享目录。
func (c Config) OwnSkillsDirs(agent string) []string {
	spec, ok := Spec(agent)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(spec.Skills.Own))
	for _, p := range spec.Skills.Own {
		out = append(out, filepath.Join(c.homeOf(agent), filepath.FromSlash(p)))
	}
	return dedupeStrings(out)
}

// SkillsDir 是第一个自有 skills 目录（兼容旧调用）。
func (c Config) SkillsDir(agent string) string {
	dirs := c.OwnSkillsDirs(agent)
	if len(dirs) == 0 {
		return ""
	}
	return dirs[0]
}

// MCMPaths 返回 agent 的 MCP 配置文件，绝对路径。多于一个时按「第一个存在的」
// 语义挑一个；都不存在时返回第一个（新建落点）。
func (c Config) MCMPaths(agent string) []string {
	spec, ok := Spec(agent)
	if !ok || len(spec.MCP.Paths) == 0 {
		return nil
	}
	// Claude 的配置文件在用户家目录根上，旧字段是显式覆盖（测试与迁移用）。
	if agent == "claude" && c.ClaudeJSON != "" {
		return []string{c.ClaudeJSON}
	}
	all := make([]string, 0, len(spec.MCP.Paths))
	for _, p := range spec.MCP.Paths {
		if p == "~/.codebuddy.json" {
			// CodeBuddy 的家目录被 CODEBUDDY_CONFIG_DIR 顶替时，.codebuddy.json
			// 跟着搬进那个目录（描述表里写的是默认位置）。
			if v := os.Getenv("CODEBUDDY_CONFIG_DIR"); v != "" {
				all = append(all, filepath.Join(v, ".codebuddy.json"))
				continue
			}
		}
		if strings.HasPrefix(p, "~/") {
			all = append(all, c.userPath(p))
			continue
		}
		all = append(all, filepath.Join(c.homeOf(agent), filepath.FromSlash(p)))
	}
	for _, p := range all {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return []string{p}
		}
	}
	return all[:1]
}

// ReadsSharedSkills 报告 agent 是否读共享 skills 目录。
func ReadsSharedSkills(agent string) bool {
	spec, ok := Spec(agent)
	return ok && len(spec.Skills.Shared) > 0
}

// SupportsSSE 报告 agent 能否连上 sse 传输的 MCP。
func SupportsSSE(agent string) bool {
	spec, ok := Spec(agent)
	return ok && spec.Supports(share.TransportSSE)
}

// ErrUnsupported 是不认识的 agent。
var ErrUnsupported = errors.New("agentcfg: unsupported agent")

// ErrUnsupportedTransport 是工具表达不了的 MCP 传输；安装按终态 unsupported
// 处理，不静默降级。
var ErrUnsupportedTransport = errors.New("agentcfg: unsupported transport")

// homeOf 返回工具家目录。未 Fill 时按 HomeEnv / HomeRel 现算，绝不返回空。
func (c Config) homeOf(agent string) string {
	if v := c.Homes[agent]; v != "" {
		return v
	}
	// 旧字段是显式覆盖，优先于 HomeRel（测试与迁移期不 Fill 也能用）。
	if agent == "claude" && c.ClaudeDir != "" {
		return c.ClaudeDir
	}
	if agent == "codex" && c.CodexDir != "" {
		return c.CodexDir
	}
	spec, ok := Spec(agent)
	if !ok {
		return ""
	}
	if spec.HomeEnv != "" {
		if v := strings.TrimSpace(os.Getenv(spec.HomeEnv)); v != "" {
			return v
		}
	}
	base := c.UserHome
	if base == "" {
		base = c.userHome()
	}
	return filepath.Join(base, filepath.FromSlash(spec.HomeRel))
}

// userPath 解析 "~/" 前缀；其余按用户家目录下的相对路径（共享目录的约定）。
func (c Config) userPath(p string) string {
	return filepath.Join(c.userHome(), filepath.FromSlash(strings.TrimPrefix(p, "~/")))
}

// userHome 返回用户家目录：显式值优先，其次旧字段反推（测试的临时 home），
// 最后 os.UserHomeDir。绝不返回空串导致的相对路径。
func (c Config) userHome() string {
	if c.UserHome != "" {
		return c.UserHome
	}
	if c.ClaudeDir != "" {
		return filepath.Dir(c.ClaudeDir)
	}
	if c.CodexDir != "" {
		return filepath.Dir(c.CodexDir)
	}
	if v := c.Homes["claude"]; v != "" {
		return filepath.Dir(v)
	}
	if v := c.Homes["codex"]; v != "" {
		return filepath.Dir(v)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func isDir(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		key := s
		if abs, err := filepath.Abs(s); err == nil {
			key = abs
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}
