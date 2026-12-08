package agentcfg

import (
	"slices"
	"strings"
	"testing"

	"lumen/internal/hookcap"
	"lumen/internal/share"
)

// TestAgentsMatchHookcapTools 是两张表的双向锁定：hookcap 的采集工具表与本
// 描述表必须同时增删。少一家意味着新工具只能采集、不能收资源；多一家意味着
// 安装会往一个采集侧不认识的目录写东西。
func TestAgentsMatchHookcapTools(t *testing.T) {
	if len(Agents) != len(hookcap.Tools) {
		t.Fatalf("描述表 %d 家，hookcap %d 家", len(Agents), len(hookcap.Tools))
	}
	byID := make(map[string]hookcap.ToolSpec, len(hookcap.Tools))
	for _, tool := range hookcap.Tools {
		byID[tool.ID] = tool
	}
	seen := make(map[string]bool, len(Agents))
	for _, a := range Agents {
		if seen[a.ID] {
			t.Fatalf("ID 重复：%s", a.ID)
		}
		seen[a.ID] = true
		tool, ok := byID[a.ID]
		if !ok {
			t.Fatalf("描述表有、hookcap 没有：%s", a.ID)
		}
		if tool.Name != a.Name {
			t.Fatalf("%s 的展示名不一致：描述表 %q，hookcap %q", a.ID, a.Name, tool.Name)
		}
	}
	for id := range byID {
		if !seen[id] {
			t.Fatalf("hookcap 有、描述表没有：%s", id)
		}
	}
}

// TestAgentsMatchShare 锁住 share 包的受支持名单：服务端校验、设备登记与
// 描述表必须同步，不能一边 25 家一边 2 家。
func TestAgentsMatchShare(t *testing.T) {
	if !slices.Equal(share.SupportedAgents, AgentIDs()) {
		t.Fatalf("share.SupportedAgents 与描述表不一致：\nshare=%v\nagents=%v",
			share.SupportedAgents, AgentIDs())
	}
}

// TestAgentsSorted 锁住顺序：AgentIDs 与网页展示都按 ID 排序，新增条目不能
// 随手插在末尾。
func TestAgentsSorted(t *testing.T) {
	if !slices.IsSorted(AgentIDs()) {
		t.Fatalf("Agents 未按 ID 排序：%v", AgentIDs())
	}
}

// TestAgentSpecPaths 检查路径基准：不带前缀的相对工具家目录，带 "~/" 的相对
// 用户家目录；两种都不许出现反斜杠、绝对路径或 ..。Own 必须相对工具家目录
// （跟随 HomeEnv 搬迁），Shared 必须相对用户家目录（跨工具共享）。
func TestAgentSpecPaths(t *testing.T) {
	check := func(agent, field, p string) {
		t.Helper()
		rel := strings.TrimPrefix(p, "~/")
		switch {
		case rel == "":
			t.Fatalf("%s 的 %s 为空", agent, field)
		case strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "~/"):
			t.Fatalf("%s 的 %s 只支持 ~/ 前缀：%q", agent, field, p)
		case strings.HasPrefix(rel, "/"), strings.Contains(rel, "\\"):
			t.Fatalf("%s 的 %s 不是 / 分隔的相对路径：%q", agent, field, p)
		case slices.Contains(strings.Split(rel, "/"), ".."):
			t.Fatalf("%s 的 %s 含 ..：%q", agent, field, p)
		}
	}
	for _, a := range Agents {
		check(a.ID, "HomeRel", a.HomeRel)
		for _, p := range a.Skills.Own {
			if strings.HasPrefix(p, "~/") {
				t.Fatalf("%s 的 skills.own 必须相对工具家目录，不能写 %q", a.ID, p)
			}
			check(a.ID, "skills.own", p)
		}
		for _, p := range a.Skills.Shared {
			if !strings.HasPrefix(p, "~/") {
				t.Fatalf("%s 的 skills.shared 必须相对用户家目录（~/ 前缀），得到 %q", a.ID, p)
			}
			check(a.ID, "skills.shared", p)
		}
		for _, p := range a.MCP.Paths {
			check(a.ID, "mcp.path", p)
		}
	}
}

// TestAgentSpecChannels 把「有通道 / 没通道」的字段一致性钉死：没通道时不许
// 留路径或传输，有通道时必须有证据级别且不能是 none。
func TestAgentSpecChannels(t *testing.T) {
	for _, a := range Agents {
		if a.ID == "" || a.Name == "" {
			t.Fatalf("ID/Name 为空：%+v", a)
		}
		if !a.Skills.Evidence.Valid() || !a.MCP.Evidence.Valid() {
			t.Fatalf("%s 的证据级别不合法：skills=%q mcp=%q", a.ID, a.Skills.Evidence, a.MCP.Evidence)
		}
		if a.HasSkills() {
			if a.Skills.Evidence == EvidenceNone {
				t.Fatalf("%s 有 skills 路径却是 none 证据", a.ID)
			}
		} else if a.Skills.Evidence != EvidenceNone {
			t.Fatalf("%s 没有 skills 路径，证据却是 %q", a.ID, a.Skills.Evidence)
		}
		if a.HasMCP() {
			if a.MCP.Evidence == EvidenceNone {
				t.Fatalf("%s 有 MCP 通道却是 none 证据", a.ID)
			}
			if len(a.MCP.Paths) == 0 || len(a.Transports) == 0 {
				t.Fatalf("%s 的 MCP 通道缺路径或传输：%+v", a.ID, a.MCP)
			}
		} else if a.MCP.Evidence != EvidenceNone || len(a.MCP.Paths) != 0 || len(a.Transports) != 0 {
			t.Fatalf("%s 没有 MCP 通道，却留了路径/传输/证据：%+v", a.ID, a.MCP)
		}
		for _, tr := range a.Transports {
			if tr != share.TransportStdio && tr != share.TransportHTTP && tr != share.TransportSSE {
				t.Fatalf("%s 的传输不合法：%q", a.ID, tr)
			}
		}
	}
}

// TestMCPFormatKeys 锁住几个非默认键路径与文件形状；这些是写错就静默不生效
// 的那类事实，不能只靠注释。
func TestMCPFormatKeys(t *testing.T) {
	cases := map[string][2]any{
		"zcode":    {[]string{"mcp", "servers"}, MCPZCode},
		"openclaw": {[]string{"mcp", "servers"}, MCPOpenClaw},
		"hermes":   {[]string{"mcp_servers"}, MCPHermes},
		"dsh":      {[]string{"insert"}, MCPDSH},
		"opencode": {[]string{"mcp"}, MCPOpenCode},
	}
	for id, want := range cases {
		spec, ok := Spec(id)
		if !ok {
			t.Fatalf("缺描述：%s", id)
		}
		if !slices.Equal(spec.MCP.Key, want[0].([]string)) {
			t.Fatalf("%s 的 MCP 键路径：want %v，got %v", id, want[0], spec.MCP.Key)
		}
		if spec.MCP.Format != want[1].(MCPFormat) {
			t.Fatalf("%s 的 MCP 格式：want %v，got %v", id, want[1], spec.MCP.Format)
		}
	}
	// Claude 与 Codex 用族默认键，表里必须留空。
	for _, id := range []string{"claude", "codex"} {
		spec, _ := Spec(id)
		if len(spec.MCP.Key) != 0 {
			t.Fatalf("%s 应使用族默认键，却写了 %v", id, spec.MCP.Key)
		}
	}
}

// TestSupportsTransport 固定每家的传输能力，尤其是「不支持 sse」的几家：
// 静默降级成 http 会让工具鉴权失败，必须显式 unsupported。
func TestSupportsTransport(t *testing.T) {
	cases := []struct {
		id    string
		sse   bool
		stdio bool
	}{
		{"claude", true, true},
		{"codex", false, true},
		{"muse", false, true},
		{"dsh", false, true},
		{"agy", false, true},
		{"pi", false, true},
		{"opencode", true, true},
		{"openclaw", true, true},
	}
	for _, c := range cases {
		spec, ok := Spec(c.id)
		if !ok {
			t.Fatalf("缺描述：%s", c.id)
		}
		if got := spec.Supports(share.TransportSSE); got != c.sse {
			t.Fatalf("%s 的 sse 支持：want %v，got %v", c.id, c.sse, got)
		}
		if got := spec.Supports(share.TransportStdio); got != c.stdio {
			t.Fatalf("%s 的 stdio 支持：want %v，got %v", c.id, c.stdio, got)
		}
	}
}

// TestSkillsSharedDirs 锁住共享读取关系：Codex/Muse/AGY 读 ~/.agents/skills，
// OpenCode/Muse 读 ~/.claude/skills。安装侧据此去重，写错会重复建链接。
func TestSkillsSharedDirs(t *testing.T) {
	want := map[string][]string{
		"codex":    {"~/.agents/skills"},
		"muse":     {"~/.agents/skills", "~/.claude/skills"},
		"agy":      {"~/.agents/skills"},
		"opencode": {"~/.claude/skills"},
	}
	for id, shared := range want {
		spec, ok := Spec(id)
		if !ok {
			t.Fatalf("缺描述：%s", id)
		}
		if !slices.Equal(spec.Skills.Shared, shared) {
			t.Fatalf("%s 的共享目录：want %v，got %v", id, shared, spec.Skills.Shared)
		}
	}
	if spec, _ := Spec("joycode"); len(spec.Skills.Shared) != 0 {
		t.Fatalf("joycode 不该有共享目录：%v", spec.Skills.Shared)
	}
}

// TestMCPHomeRootPaths 锁住家目录根上的配置文件：Claude 的 ~/.claude.json 与
// CodeBuddy/WorkBuddy 的 ~/.codebuddy.json 不在工具目录里，必须用 ~/ 前缀，
// 否则会被解析成 <home>/.claude.json。
func TestMCPHomeRootPaths(t *testing.T) {
	cases := map[string][]string{
		"claude":          {"~/.claude.json"},
		"claude-internal": {"~/.claude-internal.json"},
		"codebuddy":       {".mcp.json", "mcp.json", "~/.codebuddy.json"},
		"workbuddy":       {".mcp.json", "mcp.json", "~/.codebuddy.json"},
	}
	for id, want := range cases {
		spec, ok := Spec(id)
		if !ok {
			t.Fatalf("缺描述：%s", id)
		}
		if !slices.Equal(spec.MCP.Paths, want) {
			t.Fatalf("%s 的 MCP 路径：want %v，got %v", id, want, spec.MCP.Paths)
		}
	}
}

// TestSpecLookup 是查表的边界。
func TestSpecLookup(t *testing.T) {
	if _, ok := Spec("claude"); !ok {
		t.Fatal("claude 查不到")
	}
	if _, ok := Spec("nope"); ok {
		t.Fatal("未知 ID 应查不到")
	}
	ids := AgentIDs()
	ids[0] = "mutated"
	if Agents[0].ID == "mutated" {
		t.Fatal("AgentIDs 返回了底层切片")
	}
}
