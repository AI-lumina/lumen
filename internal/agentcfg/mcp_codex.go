package agentcfg

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"lumen/internal/share"
)

// codexMCP 是 config.toml 里 [mcp_servers.<name>] 的一个条目。Codex 专有的字段
// （cwd、各类超时与工具开关）不读；enabled/disabled 用于状态检测识别禁用项。
type codexMCP struct {
	Command           string            `toml:"command"`
	Args              []string          `toml:"args"`
	Env               map[string]string `toml:"env"`
	EnvVars           []any             `toml:"env_vars"` // 每项是变量名，或 {name = "...", source = "..."}
	URL               string            `toml:"url"`
	BearerTokenEnvVar string            `toml:"bearer_token_env_var"`
	HTTPHeaders       map[string]string `toml:"http_headers"`
	EnvHTTPHeaders    map[string]string `toml:"env_http_headers"`
	Enabled           *bool             `toml:"enabled"`
	Disabled          *bool             `toml:"disabled"`
}

// readCodexMCP 读取 ~/.codex/config.toml 的 [mcp_servers.*]（设计文档 §3.2）。
//
// Codex 有三种按名引用自己环境的密钥写法：env_vars、bearer_token_env_var、
// env_http_headers。它们在文件里没有值可读，本来就是"这是密钥"的声明，所以直接
// 变成密钥槽；接收者录入值之后，装回去的是静态值。
func readCodexMCP(path string) ([]share.MCPSpec, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		MCPServers map[string]codexMCP `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out := []share.MCPSpec{}
	for _, name := range slices.Sorted(maps.Keys(cfg.MCPServers)) {
		m := cfg.MCPServers[name]
		spec := share.MCPSpec{
			Name:     name,
			Args:     slices.Clone(m.Args),
			Env:      maps.Clone(m.Env),
			Headers:  maps.Clone(m.HTTPHeaders),
			URL:      m.URL,
			Disabled: (m.Enabled != nil && !*m.Enabled) || (m.Disabled != nil && *m.Disabled),
		}
		// 有 url 是 streamable HTTP，有 command 是 stdio；都没有的条目跳过。
		switch {
		case m.URL != "":
			spec.Transport = share.TransportHTTP
		case m.Command != "":
			spec.Transport = share.TransportStdio
			spec.Command = m.Command
		default:
			continue
		}
		if spec.Env == nil {
			spec.Env = map[string]string{}
		}
		if spec.Headers == nil {
			spec.Headers = map[string]string{}
		}
		for _, v := range m.EnvVars {
			if n := envVarName(v); n != "" {
				spec.Env[n] = share.SecretRef(share.SlotName(n))
			}
		}
		if m.BearerTokenEnvVar != "" {
			spec.Headers["Authorization"] = "Bearer " + share.SecretRef(share.SlotName(m.BearerTokenEnvVar))
		}
		for k, v := range m.EnvHTTPHeaders {
			spec.Headers[k] = share.SecretRef(share.SlotName(v))
		}
		out = append(out, spec)
	}
	return out, nil
}

// envVarName 取 env_vars 一项里的变量名。
func envVarName(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		n, _ := x["name"].(string)
		return n
	}
	return ""
}
