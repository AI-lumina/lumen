package agentcfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lumen/internal/configedit"
	"lumen/internal/share"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// isBlankJSON 报告字节切片（去掉可选 UTF-8 BOM 后）是否为空或仅含空白字符。
// 空配置文件按空对象 "{}" 处理；非空但语法损坏的文件仍由上层报错并原样保留。
func isBlankJSON(raw []byte) bool {
	return len(bytes.TrimSpace(bytes.TrimPrefix(raw, utf8BOM))) == 0
}

// MCP 的格式族渲染与读回（计划 §3）。13 个族共用一套 JSON/YAML/TOML 机制：
// 族内差异用 AgentSpec.MCP 的开关表达，不给 25 家各写一份。

const dshPlugin = "@deepseek-ai/dsh-mcp-client"

// mcpKey 返回服务器映射所在的键路径。族默认值集中在这里，描述表只写例外。
func mcpKey(ms MCPSpec) []string {
	if len(ms.Key) > 0 {
		return ms.Key
	}
	switch ms.Format {
	case MCPOpenCode:
		return []string{"mcp"}
	case MCPOpenClaw, MCPZCode:
		return []string{"mcp", "servers"}
	default:
		return []string{"mcpServers"}
	}
}

// renderMCPEntry 把一份中立定义渲染成格式族的 JSON 条目。
func renderMCPEntry(format MCPFormat, spec share.MCPSpec) (map[string]any, error) {
	switch format {
	case MCPOpenCode:
		e := map[string]any{"type": "local", "enabled": true}
		if spec.Transport == share.TransportStdio {
			cmd := make([]any, 0, 1+len(spec.Args))
			cmd = append(cmd, spec.Command)
			for _, a := range spec.Args {
				cmd = append(cmd, a)
			}
			e["command"] = cmd
			if len(spec.Env) > 0 {
				e["environment"] = stringMapAny(spec.Env)
			}
			return e, nil
		}
		e["type"] = "remote"
		e["url"] = spec.URL
		if len(spec.Headers) > 0 {
			e["headers"] = stringMapAny(spec.Headers)
		}
		return e, nil
	case MCPCopilot:
		e := map[string]any{"tools": []any{"*"}}
		if spec.Transport == share.TransportStdio {
			e["type"] = "local"
			e["command"] = spec.Command
			args := make([]any, 0, len(spec.Args))
			for _, a := range spec.Args {
				args = append(args, a)
			}
			e["args"] = args
			if len(spec.Env) > 0 {
				e["env"] = stringMapAny(spec.Env)
			}
			return e, nil
		}
		e["type"] = spec.Transport
		e["url"] = spec.URL
		if len(spec.Headers) > 0 {
			e["headers"] = stringMapAny(spec.Headers)
		}
		return e, nil
	case MCPOpenClaw:
		transport := spec.Transport
		if transport == share.TransportHTTP {
			transport = "streamable-http"
		}
		e := map[string]any{"transport": transport}
		if spec.Transport == share.TransportStdio {
			e["command"] = spec.Command
			if len(spec.Args) > 0 {
				e["args"] = stringSliceAny(spec.Args)
			}
			if len(spec.Env) > 0 {
				e["env"] = stringMapAny(spec.Env)
			}
			return e, nil
		}
		e["url"] = spec.URL
		if len(spec.Headers) > 0 {
			e["headers"] = stringMapAny(spec.Headers)
		}
		return e, nil
	}
	e := claudeEntry(spec)
	if format == MCPAntigravity {
		delete(e, "type")
	}
	return e, nil
}

// claudeEntry 是 claude 族的条目形状：stdio 不写 type，http/sse 写 type。
func claudeEntry(spec share.MCPSpec) map[string]any {
	e := map[string]any{}
	if spec.Transport == share.TransportStdio {
		e["command"] = spec.Command
		if len(spec.Args) > 0 {
			e["args"] = stringSliceAny(spec.Args)
		}
		if len(spec.Env) > 0 {
			e["env"] = stringMapAny(spec.Env)
		}
		return e
	}
	e["type"] = spec.Transport
	e["url"] = spec.URL
	if len(spec.Headers) > 0 {
		e["headers"] = stringMapAny(spec.Headers)
	}
	return e
}

func writeJSONMCP(path string, ms MCPSpec, agent, name string, spec share.MCPSpec, backupDir string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) || isBlankJSON(raw) {
		raw = []byte("{}")
	} else {
		raw = bytes.TrimPrefix(raw, utf8BOM)
	}
	if ms.JSONC || ms.JSON5 {
		raw, err = configedit.SanitizeJSONC(raw)
		if err != nil {
			return fmt.Errorf("%s：%w", filepath.Base(path), err)
		}
		if isBlankJSON(raw) {
			raw = []byte("{}")
		}
	}
	entry, err := renderMCPEntry(ms.Format, spec)
	if err != nil {
		return err
	}
	val, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	out, err := configedit.SetJSONMemberAt(raw, mcpKey(ms), name, val)
	if err != nil {
		return err
	}
	return backupAndWrite(path, out, agent, backupDir)
}

func deleteJSONMCP(path string, ms MCPSpec, agent, name string, backupDir string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if isBlankJSON(raw) {
		return false, nil
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	if ms.JSONC || ms.JSON5 {
		raw, err = configedit.SanitizeJSONC(raw)
		if err != nil {
			return false, fmt.Errorf("%s：%w", filepath.Base(path), err)
		}
		if isBlankJSON(raw) {
			return false, nil
		}
	}
	out, changed, err := configedit.DelJSONMemberAt(raw, mcpKey(ms), name)
	if err != nil || !changed {
		return false, err
	}
	return true, backupAndWrite(path, out, agent, backupDir)
}

func readJSONMCP(path string, ms MCPSpec) ([]share.MCPSpec, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	if isBlankJSON(raw) {
		return []share.MCPSpec{}, nil
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	if ms.JSONC || ms.JSON5 {
		raw, err = configedit.SanitizeJSONC(raw)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", filepath.Base(path), err)
		}
		if isBlankJSON(raw) {
			return []share.MCPSpec{}, nil
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	table := navigate(doc, mcpKey(ms))
	if table == nil {
		return []share.MCPSpec{}, nil
	}
	out := make([]share.MCPSpec, 0, len(table))
	for name, v := range table {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, parseMCPEntry(ms.Format, name, m))
	}
	return out, nil
}

func navigate(doc map[string]any, path []string) map[string]any {
	cur := doc
	for _, p := range path {
		next, ok := cur[p].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func parseMCPEntry(format MCPFormat, name string, m map[string]any) share.MCPSpec {
	p := share.MCPSpec{
		Name:     name,
		Disabled: isDisabledMap(m),
	}
	switch format {
	case MCPOpenCode:
		switch str(m["type"]) {
		case "remote":
			p.Transport = share.TransportHTTP
			p.URL = str(m["url"])
			p.Headers = stringMap(m["headers"])
		default:
			p.Transport = share.TransportStdio
			cmd := stringSlice(m["command"])
			if len(cmd) > 0 {
				p.Command = cmd[0]
				p.Args = cmd[1:]
			}
			p.Env = stringMap(m["environment"])
		}
		return p
	case MCPCopilot:
		if str(m["type"]) == "local" {
			p.Transport = share.TransportStdio
		} else {
			p.Transport = str(m["type"])
		}
	case MCPOpenClaw:
		switch str(m["transport"]) {
		case "streamable-http":
			p.Transport = share.TransportHTTP
		case "sse":
			p.Transport = share.TransportSSE
		default:
			p.Transport = share.TransportStdio
		}
	default:
		p.Transport = str(m["type"])
		if p.Transport == "" {
			if str(m["command"]) != "" {
				p.Transport = share.TransportStdio
			} else {
				p.Transport = share.TransportHTTP
			}
		}
	}
	if p.Transport == share.TransportStdio {
		p.Command = str(m["command"])
		p.Args = stringSlice(m["args"])
		p.Env = stringMap(m["env"])
		return p
	}
	p.URL = str(m["url"])
	p.Headers = stringMap(m["headers"])
	return p
}

// ─── Hermes：YAML mcp_servers ───────────────────────────────

func writeHermesMCP(path, agent, name string, spec share.MCPSpec, backupDir string) error {
	lines, err := hermesLines(name, spec)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := configedit.SetYAMLMapEntry(raw, "mcp_servers", name, lines)
	if err != nil {
		return err
	}
	return backupAndWrite(path, out, agent, backupDir)
}

func hermesLines(name string, spec share.MCPSpec) ([]string, error) {
	lines := []string{"  " + name + ":"}
	if spec.Transport == share.TransportStdio {
		lines = append(lines, "    command: "+yamlQuote(spec.Command))
		if len(spec.Args) > 0 {
			lines = append(lines, "    args: "+yamlFlow(spec.Args))
		}
		lines = appendEnvLines(lines, "    env:", spec.Env)
		return lines, nil
	}
	if spec.Transport == share.TransportSSE {
		lines = append(lines, "    transport: \"sse\"")
	}
	lines = append(lines, "    url: "+yamlQuote(spec.URL))
	lines = appendEnvLines(lines, "    headers:", spec.Headers)
	return lines, nil
}

func readHermesMCP(path string) ([]share.MCPSpec, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []share.MCPSpec
	for _, name := range configedit.YAMLMapEntryNames(raw, "mcp_servers") {
		block, ok := configedit.YAMLMapEntryBlock(raw, "mcp_servers", name)
		if !ok {
			continue
		}
		fields := parseYAMLBlock(block)
		out = append(out, yamlMCP(name, fields))
	}
	return out, nil
}

// ─── DSH：cordis.patch.yml 的 insert 列表 ───────────────────

func writeDSHMCP(path, agent, name string, spec share.MCPSpec, backupDir string) error {
	if !dshNameOK(name) {
		return fmt.Errorf("agentcfg: DeepSeek Harness 的服务器名只收 1-32 位 [A-Za-z0-9_-]：%q", name)
	}
	lines := []string{"  - id: " + dshPatchID(name), "    name: " + yamlQuote(dshPlugin), "    config:"}
	transport := "stdio"
	if spec.Transport != share.TransportStdio {
		transport = "streamable-http"
	}
	lines = append(lines, "      transport: "+yamlQuote(transport), "      serverName: "+yamlQuote(name))
	if spec.Transport == share.TransportStdio {
		lines = append(lines, "      command: "+yamlQuote(spec.Command))
		if len(spec.Args) > 0 {
			lines = append(lines, "      args: "+yamlFlow(spec.Args))
		}
		lines = appendEnvLines(lines, "      env:", spec.Env)
	} else {
		lines = append(lines, "      url: "+yamlQuote(spec.URL))
		lines = appendEnvLines(lines, "      headers:", spec.Headers)
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := configedit.SetYAMLListEntry(raw, "insert", "id", dshPatchID(name), lines)
	if err != nil {
		return err
	}
	return backupAndWrite(path, out, agent, backupDir)
}

func readDSHMCP(path string) ([]share.MCPSpec, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []share.MCPSpec
	for _, id := range configedit.YAMLListEntryIDs(raw, "insert", "id") {
		if !strings.HasPrefix(id, "lumen-mcp-") {
			continue
		}
		block, ok := configedit.YAMLListEntryBlock(raw, "insert", "id", id)
		if !ok {
			continue
		}
		root := parseYAMLBlock(block)
		cfg, _ := root["config"].(map[string]any)
		if cfg == nil {
			continue
		}
		name := str(cfg["serverName"])
		if name == "" {
			name = strings.TrimPrefix(id, "lumen-mcp-")
		}
		out = append(out, yamlMCP(name, cfg))
	}
	return out, nil
}

// deleteYAMLEntry 删 Hermes 的映射项或 DSH 的列表项。
func deleteYAMLEntry(path, agent, name string, dsh bool, backupDir string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var out []byte
	var changed bool
	if dsh {
		out, changed, err = configedit.DelYAMLListEntry(raw, "insert", "id", dshPatchID(name))
	} else {
		out, changed, err = configedit.DelYAMLMapEntry(raw, "mcp_servers", name)
	}
	if err != nil || !changed {
		return false, err
	}
	return true, backupAndWrite(path, out, agent, backupDir)
}

func dshPatchID(name string) string { return "lumen-mcp-" + name }

func dshNameOK(name string) bool {
	if len(name) < 1 || len(name) > 32 {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// yamlMCP 把 YAML 块解析出的字段转成中立定义。
func yamlMCP(name string, fields map[string]any) share.MCPSpec {
	p := share.MCPSpec{
		Name:     name,
		Disabled: isDisabledMap(fields),
	}
	switch str(fields["transport"]) {
	case "sse":
		p.Transport = share.TransportSSE
	case "streamable-http":
		p.Transport = share.TransportHTTP
	default:
		if str(fields["command"]) != "" {
			p.Transport = share.TransportStdio
		} else {
			p.Transport = share.TransportHTTP
		}
	}
	if p.Transport == share.TransportStdio {
		p.Command = str(fields["command"])
		p.Args = stringSlice(fields["args"])
		p.Env = stringMap(fields["env"])
		return p
	}
	p.URL = str(fields["url"])
	p.Headers = stringMap(fields["headers"])
	return p
}

// ─── YAML 渲染与解析的最小实现 ──────────────────────────────

func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func yamlFlow(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = yamlQuote(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func appendEnvLines(lines []string, header string, m map[string]string) []string {
	if len(m) == 0 {
		return lines
	}
	lines = append(lines, header)
	indent := 0
	for indent < len(header) && header[indent] == ' ' {
		indent++
	}
	child := strings.Repeat(" ", indent+2)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines = append(lines, child+k+": "+yamlQuote(m[k]))
	}
	return lines
}

// parseYAMLBlock 只解析 lumen 自己写出的形状：`key: "标量"`、`key: [..]`、
// `key:` + 更深缩进的子映射。读到别的写法返回空字段，不猜。
func parseYAMLBlock(lines []string) map[string]any {
	root := map[string]any{}
	type frame struct {
		indent int
		m      map[string]any
	}
	stack := []frame{{-1, root}}
	for _, line := range lines[1:] {
		content := strings.TrimSpace(line)
		if content == "" || strings.HasPrefix(content, "#") {
			continue
		}
		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}
		key, rest, ok := strings.Cut(content, ":")
		if !ok {
			continue
		}
		key = strings.Trim(strings.TrimSpace(key), `"'`)
		for len(stack) > 1 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].m
		rest = strings.TrimSpace(rest)
		if rest == "" {
			child := map[string]any{}
			parent[key] = child
			stack = append(stack, frame{indent, child})
			continue
		}
		parent[key] = parseYAMLScalar(rest)
	}
	return root
}

func parseYAMLScalar(s string) any {
	switch {
	case s == "true":
		return true
	case s == "false":
		return false
	case strings.HasPrefix(s, `"`):
		var v string
		if err := json.Unmarshal([]byte(s), &v); err == nil {
			return v
		}
	case strings.HasPrefix(s, "["):
		var v []any
		if err := json.Unmarshal([]byte(s), &v); err == nil {
			return v
		}
	}
	return s
}

// isDisabledMap 识别常见禁用写法：disabled=true 或 enabled=false。
func isDisabledMap(m map[string]any) bool {
	if b, ok := m["disabled"].(bool); ok && b {
		return true
	}
	if b, ok := m["enabled"].(bool); ok && !b {
		return true
	}
	return false
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			out = append(out, str(x))
		}
		return out
	case []string:
		return append([]string{}, t...)
	}
	return nil
}

func stringMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		out[k] = str(x)
	}
	return out
}

func stringSliceAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func stringMapAny(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
