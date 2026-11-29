// MCP 配置写入与删除（主设计 §7.6 步骤 3 的"三件保障"与 §7.7）。
// Claude 的 ~/.claude.json 全程（读-改-写）在 Claude Code 自己的锁内；
// 备份先于写入；替换经 configedit 的原子最小改动。spec 必须已经把密钥槽
// 解析成真实值（library 层负责）——这里原样写入。
package agentcfg

import (
	"encoding/json"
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
// 时先把原文件备份进去（三件套之二）。只支持 stdio/http；sse 的分流在调用方
// （SupportsSSE）。
func WriteMCP(c Config, agent, name string, spec share.MCPSpec, backupDir string) error {
	if !share.ValidName(name) {
		return fmt.Errorf("agentcfg: 条目名不合法：%q", name)
	}
	switch agent {
	case share.AgentClaude:
		return writeClaudeMCP(c, agent, name, spec, backupDir)
	case share.AgentCodex:
		return writeCodexMCP(c, agent, name, spec, backupDir)
	default:
		return ErrUnsupported
	}
}

// claudeEntry 是写入 ~/.claude.json 的条目形状。stdio 不写 type（Claude Code
// 的缺省就是 stdio）；http/sse 写 type——sse 不写的话读端会按"有 url 即
// http"推断，传输语义就丢了。空字段省略。
type claudeEntry struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func claudeEntryOf(spec share.MCPSpec) claudeEntry {
	e := claudeEntry{Command: spec.Command, Args: spec.Args, Env: spec.Env,
		URL: spec.URL, Headers: spec.Headers}
	switch spec.Transport {
	case share.TransportHTTP:
		e.Type = share.TransportHTTP
	case share.TransportSSE:
		e.Type = share.TransportSSE
	}
	return e
}

func writeClaudeMCP(c Config, agent, name string, spec share.MCPSpec, backupDir string) error {
	if err := c.Fill(); err != nil {
		return err
	}
	val, err := json.Marshal(claudeEntryOf(spec))
	if err != nil {
		return err
	}
	release, err := configedit.ConfigLock(c.ClaudeJSON)
	if err != nil {
		return err // ErrHeld：调用方按环境级失败处理，下一轮重试
	}
	defer release()
	raw, err := os.ReadFile(c.ClaudeJSON)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		raw = []byte("{}")
	}
	out, err := configedit.SetJSONMember(raw, "mcpServers", name, val)
	if err != nil {
		return err
	}
	if err := backupFile(c.ClaudeJSON, backupDir, agent); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(c.ClaudeJSON); err == nil {
		mode = fi.Mode().Perm()
	}
	return configedit.WriteAtomic(c.ClaudeJSON, out, mode)
}

// writeCodexMCP 写 ~/.codex/config.toml 的 [mcp_servers.<name>]。env/headers
// 写成子表（Codex 文档的惯用形）；transport 分流：stdio 写 command/args/env，
// http 写 url/http_headers。表头行必须带方括号（TOMLTableKey 的契约是无括号
// 点分键，供 kv 裸键与表头拼装共用）；kv 行保持无括号。
func writeCodexMCP(c Config, agent, name string, spec share.MCPSpec, backupDir string) error {
	if err := c.Fill(); err != nil {
		return err
	}
	path := filepath.Join(c.CodexDir, "config.toml")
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
		return fmt.Errorf("agentcfg: codex 不支持 %s 传输", spec.Transport)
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
	if err := backupFile(path, backupDir, agent); err != nil {
		return err
	}
	return configedit.WriteAtomic(path, out, 0o644)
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

// DeleteMCP 从 agent 配置删条目。changed=false 表示本来就没有（§7.5：目标
// 已不存在，直接成功）。
func DeleteMCP(c Config, agent, name string, backupDir string) (bool, error) {
	// 与 WriteMCP 对齐的入口校验（纵深防御）：名字不合法就不该碰任何文件。
	if !share.ValidName(name) {
		return false, fmt.Errorf("agentcfg: 条目名不合法：%q", name)
	}
	switch agent {
	case share.AgentClaude:
		if err := c.Fill(); err != nil {
			return false, err
		}
		release, err := configedit.ConfigLock(c.ClaudeJSON)
		if err != nil {
			return false, err
		}
		defer release()
		raw, err := os.ReadFile(c.ClaudeJSON)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		out, changed, err := configedit.DelJSONMember(raw, "mcpServers", name)
		if err != nil || !changed {
			return false, err
		}
		if err := backupFile(c.ClaudeJSON, backupDir, agent); err != nil {
			return false, err
		}
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(c.ClaudeJSON); err == nil {
			mode = fi.Mode().Perm()
		}
		return true, configedit.WriteAtomic(c.ClaudeJSON, out, mode)
	case share.AgentCodex:
		if err := c.Fill(); err != nil {
			return false, err
		}
		path := filepath.Join(c.CodexDir, "config.toml")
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
		if err := backupFile(path, backupDir, agent); err != nil {
			return false, err
		}
		return true, configedit.WriteAtomic(path, out, 0o644)
	default:
		return false, ErrUnsupported
	}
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
