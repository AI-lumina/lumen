package agentcfg

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/share"
)

func slot(name string) string { return share.SecretRef(name) }

func TestReadClaudeMCP(t *testing.T) {
	_, cfg := setUpHome(t)
	writeFile(t, cfg.ClaudeJSON, `{
	  "numStartups": 12,
	  "oauthAccount": {"emailAddress": "alice@example.com", "accountUuid": "private-account-uuid"},
	  "projects": {"/work/repo": {"history": [{"display": "private prompt text"}]}},
	  "mcpServers": {
	    "plain": {"command": "uvx", "args": ["m"]},
	    "legacy": {"type": "sse", "url": "https://example.com/sse"},
	    "hubspot": {"type": "http", "url": "https://mcp.hubspot.com/anthropic",
	                "headers": {"Authorization": "Bearer abc"}},
	    "filesystem": {"type": "stdio", "command": "npx",
	                   "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
	                   "env": {"PATH": "/usr/bin"}}
	  }
	}`)

	specs, err := cfg.ReadMCP("claude")
	if err != nil {
		t.Fatal(err)
	}
	// 按名字排序；没写 type 的条目按 command / url 推断。
	want := []share.MCPSpec{
		{Name: "filesystem", Transport: "stdio", Command: "npx",
			Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, Env: map[string]string{"PATH": "/usr/bin"}},
		{Name: "hubspot", Transport: "http", URL: "https://mcp.hubspot.com/anthropic",
			Headers: map[string]string{"Authorization": "Bearer abc"}},
		{Name: "legacy", Transport: "sse", URL: "https://example.com/sse"},
		{Name: "plain", Transport: "stdio", Command: "uvx", Args: []string{"m"}},
	}
	if len(specs) != len(want) {
		t.Fatalf("读到 %d 个：%+v", len(specs), specs)
	}
	for i := range want {
		if specs[i].ContentSHA() != want[i].ContentSHA() {
			t.Errorf("第 %d 个 = %+v\nwant %+v", i, specs[i], want[i])
		}
	}

	// 隐私不变量：文件里的登录账号与项目历史不进定义。
	b, _ := json.Marshal(specs)
	for _, leak := range []string{"private-account-uuid", "private prompt text", "alice@example.com", "numStartups"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("定义里带出了 %q", leak)
		}
	}
}

func TestReadCodexMCP(t *testing.T) {
	_, cfg := setUpHome(t)
	mkdir(t, cfg.CodexDir)
	writeFile(t, filepath.Join(cfg.CodexDir, "config.toml"), `# 用户自己的注释
model = "gpt-5"
approval_policy = "never"

[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
startup_timeout_sec = 30   # Codex 专有，不读

[mcp_servers.filesystem.env]
"PATH" = "/usr/bin"

[mcp_servers.github]
url = "https://api.githubcopilot.com/mcp/"
bearer_token_env_var = "GITHUB_TOKEN"
http_headers = { "X-Trace" = "on" }
env_http_headers = { "X-Org" = "ORG_NAME" }
enabled = false

[mcp_servers.local]
command = "node"
env_vars = ["HOME", { name = "REGION", source = "local" }]

[mcp_servers.disabled_thing]
enabled = false
`)

	specs, err := cfg.ReadMCP("codex")
	if err != nil {
		t.Fatal(err)
	}
	// 既没有 url 也没有 command 的条目跳过；引用式的密钥直接变成槽。
	want := []share.MCPSpec{
		{Name: "filesystem", Transport: "stdio", Command: "npx",
			Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, Env: map[string]string{"PATH": "/usr/bin"}},
		{Name: "github", Transport: "http", URL: "https://api.githubcopilot.com/mcp/",
			Env: map[string]string{},
			Headers: map[string]string{
				"Authorization": "Bearer " + slot("GITHUB_TOKEN"),
				"X-Org":         slot("ORG_NAME"),
				"X-Trace":       "on",
			}},
		{Name: "local", Transport: "stdio", Command: "node",
			Env: map[string]string{"HOME": slot("HOME"), "REGION": slot("REGION")}},
	}
	if len(specs) != len(want) {
		t.Fatalf("读到 %d 个：%+v", len(specs), specs)
	}
	for i := range want {
		if specs[i].ContentSHA() != want[i].ContentSHA() {
			t.Errorf("第 %d 个 = %+v\nwant %+v", i, specs[i], want[i])
		}
	}
	// 别的配置节不进定义。
	b, _ := json.Marshal(specs)
	if strings.Contains(string(b), "gpt-5") || strings.Contains(string(b), "approval_policy") {
		t.Errorf("定义里带出了模型配置：%s", b)
	}
}
