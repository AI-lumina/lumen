package agentcfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"lumen/internal/share"
)

// claudeMCP 是 ~/.claude.json 顶层 mcpServers 里的一个条目。只认两个 agent
// 共有的字段；Claude Code 专有的键不读。
type claudeMCP struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// readClaudeMCP 读取 ~/.claude.json 的用户级 MCP（设计文档 §3.2）。那个文件里
// 还有登录账号与项目历史，只解析 mcpServers 这一个键，别的内容不进任何结构。
func readClaudeMCP(path string) ([]share.MCPSpec, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	if isBlankJSON(data) {
		return []share.MCPSpec{}, nil
	}
	data = bytes.TrimPrefix(data, utf8BOM)
	var top struct {
		MCPServers map[string]claudeMCP `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out := []share.MCPSpec{}
	for _, name := range slices.Sorted(maps.Keys(top.MCPServers)) {
		m := top.MCPServers[name]
		// 没写 type 的旧条目：有 command 是 stdio，有 url 是 http。
		transport := m.Type
		if transport == "" {
			transport = share.TransportStdio
			if m.URL != "" {
				transport = share.TransportHTTP
			}
		}
		out = append(out, share.MCPSpec{
			Name:      name,
			Transport: transport,
			Command:   m.Command,
			Args:      slices.Clone(m.Args),
			Env:       cloneStringMap(m.Env),
			URL:       m.URL,
			Headers:   cloneStringMap(m.Headers),
		})
	}
	return out, nil
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	return maps.Clone(m)
}
