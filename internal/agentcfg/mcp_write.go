// MCP 配置写入与删除的入口（主设计 §7.6 的"三件保障"与 §7.7）。
// 具体形状按 agent 描述表的格式族分派（mcp_formats.go）；这里只做入口校验、
// 码表与 Codex 的 TOML 族，以及备份/原子写。
package agentcfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"lumen/internal/configedit"
	"lumen/internal/share"
)

// WriteMCP 把 spec 写进 agent 的用户级 MCP 配置，条目名 name。backupDir 非空
// 时先把原文件备份进去（三件套之二）。不支持的传输返回
// ErrUnsupportedTransport，由调用方按终态 unsupported 处理。
func WriteMCP(c Config, agent, name string, spec share.MCPSpec, backupDir string) error {
	if !share.ValidName(name) {
		return fmt.Errorf("agentcfg: 条目名不合法：%q", name)
	}
	as, ok := Spec(agent)
	if !ok || !as.HasMCP() {
		return ErrUnsupported
	}
	if !as.Supports(spec.Transport) {
		return fmt.Errorf("%w: %s 不支持 %s", ErrUnsupportedTransport, agent, spec.Transport)
	}
	if err := validateMCPSpec(spec); err != nil {
		return err
	}
	path := ""
	if paths := c.MCMPaths(agent); len(paths) > 0 {
		path = paths[0]
	}
	if path == "" {
		return ErrUnsupported
	}
	switch as.MCP.Format {
	case MCPCodex:
		return writeCodexPath(path, agent, name, spec, backupDir)
	case MCPHermes:
		return writeHermesMCP(path, agent, name, spec, backupDir)
	case MCPDSH:
		return writeDSHMCP(path, agent, name, spec, backupDir)
	case MCPNone:
		return ErrUnsupported
	default:
		return writeJSONMCP(path, as.MCP, agent, name, spec, backupDir)
	}
}

// DeleteMCP 从 agent 配置删条目。changed=false 表示本来就没有（§7.5：目标
// 已不存在，直接成功）。
func DeleteMCP(c Config, agent, name string, backupDir string) (bool, error) {
	if !share.ValidName(name) {
		return false, fmt.Errorf("agentcfg: 条目名不合法：%q", name)
	}
	as, ok := Spec(agent)
	if !ok || !as.HasMCP() {
		return false, ErrUnsupported
	}
	path := ""
	if paths := c.MCMPaths(agent); len(paths) > 0 {
		path = paths[0]
	}
	if path == "" {
		return false, ErrUnsupported
	}
	switch as.MCP.Format {
	case MCPCodex:
		return deleteCodexPath(path, agent, name, backupDir)
	case MCPHermes:
		return deleteYAMLEntry(path, agent, name, false, backupDir)
	case MCPDSH:
		return deleteYAMLEntry(path, agent, name, true, backupDir)
	case MCPNone:
		return false, ErrUnsupported
	default:
		return deleteJSONMCP(path, as.MCP, agent, name, backupDir)
	}
}

// ReadMCP 读取 agent 的用户级 MCP 配置，转成中立定义，按名字排序。配置文件
// 不存在返回空切片：这台机器没装或没配过，不是错误。解析失败返回错误，调用方
// 把它记成"这个 agent 的 MCP 读不了"，不影响别的。
//
// 读出来的定义里，值都还是原样（含密钥）；换成密钥槽是调用方的事
// （share.ExtractSecrets）。
func (c Config) ReadMCP(agent string) ([]share.MCPSpec, error) {
	as, ok := Spec(agent)
	if !ok {
		return nil, ErrUnsupported
	}
	if !as.HasMCP() {
		return []share.MCPSpec{}, nil
	}
	paths := c.MCMPaths(agent)
	if len(paths) == 0 {
		return []share.MCPSpec{}, nil
	}
	path := paths[0]
	var out []share.MCPSpec
	var err error
	switch as.MCP.Format {
	case MCPCodex:
		out, err = readCodexMCP(path)
	case MCPHermes:
		out, err = readHermesMCP(path)
	case MCPDSH:
		out, err = readDSHMCP(path)
	case MCPNone:
		return []share.MCPSpec{}, nil
	default:
		out, err = readJSONMCP(path, as.MCP)
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func validateMCPSpec(spec share.MCPSpec) error {
	switch spec.Transport {
	case share.TransportStdio:
		if spec.Command == "" {
			return fmt.Errorf("agentcfg: stdio 缺 command")
		}
	case share.TransportHTTP, share.TransportSSE:
		if spec.URL == "" {
			return fmt.Errorf("agentcfg: %s 缺 url", spec.Transport)
		}
	default:
		return fmt.Errorf("agentcfg: 未知传输 %q", spec.Transport)
	}
	return nil
}

// writeCodexPath 写 [mcp_servers.<name>]。env/headers 写成子表（Codex 文档的
// 惯用形）；transport 分流：stdio 写 command/args/env，http 写
// url/http_headers。表头行必须带方括号（TOMLTableKey 的契约是无括号点分键）。
func writeCodexPath(path, agent, name string, spec share.MCPSpec, backupDir string) error {
	table := configedit.TOMLTableKey([]string{"mcp_servers", name})
	lines := []string{"[" + table + "]"}
	envName := configedit.TOMLTableKey([]string{"mcp_servers", name, "env"})
	hdrName := configedit.TOMLTableKey([]string{"mcp_servers", name, "http_headers"})
	switch spec.Transport {
	case share.TransportStdio:
		lines = append(lines, "command = "+configedit.TOMLQuoteString(spec.Command))
		if len(spec.Args) > 0 {
			args := make([]string, len(spec.Args))
			for i, a := range spec.Args {
				args[i] = configedit.TOMLQuoteString(a)
			}
			lines = append(lines, "args = ["+strings.Join(args, ", ")+"]")
		}
		if len(spec.Env) > 0 {
			lines = append(lines, "", "["+envName+"]")
			lines = append(lines, tomlKVLines(spec.Env)...)
		}
	case share.TransportHTTP:
		lines = append(lines, "url = "+configedit.TOMLQuoteString(spec.URL))
		if len(spec.Headers) > 0 {
			lines = append(lines, "", "["+hdrName+"]")
			lines = append(lines, tomlKVLines(spec.Headers)...)
		}
	default:
		return fmt.Errorf("%w: codex 不支持 %s", ErrUnsupportedTransport, spec.Transport)
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		raw = nil
	}
	out, err := configedit.SetTOMLTable(raw, []string{"mcp_servers", name}, lines)
	if err != nil {
		return err
	}
	return backupAndWrite(path, out, agent, backupDir)
}

func deleteCodexPath(path, agent, name string, backupDir string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out, changed, err := configedit.DelTOMLTable(raw, []string{"mcp_servers", name})
	if err != nil || !changed {
		return false, err
	}
	return true, backupAndWrite(path, out, agent, backupDir)
}

func tomlKVLines(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(m))
	for _, k := range keys {
		lines = append(lines, configedit.TOMLTableKey([]string{k})+" = "+configedit.TOMLQuoteString(m[k]))
	}
	return lines
}

// backupAndWrite 是写入的收尾：先备份（backupDir 非空），再原子替换。
func backupAndWrite(path string, out []byte, agent, backupDir string) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := backupFile(path, backupDir, agent); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return configedit.WriteAtomic(path, out, mode)
}

// backupFile 把 path 复制进 backupDir/<unixmilli>/<agent>-<文件名>。backupDir
// 为空跳过。复制失败返回错误（三件套之二不是可选项）。
func backupFile(path, backupDir, agent string) error {
	if backupDir == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil // 原文件不存在，没有可备份的
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(backupDir, fmt.Sprint(time.Now().UnixMilli()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, agent+"-"+filepath.Base(path))
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(dir, fmt.Sprintf("%s-%d-%s", agent, time.Now().UnixNano(), filepath.Base(path)))
	}
	return os.WriteFile(dst, raw, 0o644)
}
