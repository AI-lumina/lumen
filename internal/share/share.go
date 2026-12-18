package share

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

// Package share 是 skill 分享功能两端共享的 wire 类型与纯函数
// （设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md §4），
// 也包含团队仓库对账共用的 MCP 定义类型与密钥槽写法。
// 这里不碰文件系统、网络和数据库：目录扫描在 internal/library，agent 配置的
// 读写与密钥正则在各自的包里，通过参数注入进来。客户端与服务端只通过这里的
// 类型交换数据。

// Kind 是分享内容的两种类型。
const (
	KindSkill = "skill"
	KindMCP   = "mcp"
)

// Agent 是受支持的 agent。
const (
	AgentClaude = "claude"
	AgentCodex  = "codex"
)

// SupportedAgents 是受支持的 agent，顺序固定（按 ID 排序）。服务端校验登记
// 信息、客户端探测都以它为准；agentcfg 的描述表与它做双向锁定测试。
var SupportedAgents = []string{
	"agy",
	"claude",
	"claude-internal",
	"codebuddy",
	"codex",
	"codex-internal",
	"copilot",
	"cursor",
	"dsh",
	"hermes",
	"joycode",
	"kiro",
	"muse",
	"omp",
	"openclaw",
	"opencode",
	"pi",
	"qoder",
	"qoder-cn",
	"tclaude",
	"tcodex",
	"trae",
	"trae-cn",
	"workbuddy",
	"zcode",
}

// LegacyAgents 是旧服务端认识的两个 agent。客户端上报遇到 400 时降级成这个
// 子集重试：本地仍装全量，只把服务端看不懂的名字藏起来。
var LegacyAgents = []string{AgentClaude, AgentCodex}

// Transport 是 MCP 的传输方式。Codex 不支持 sse（设计文档 §3.2）。
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
	TransportSSE   = "sse"
)

// nameRe 是 skill 名与 MCP 名的合法形式。名字会成为 agent 目录里的目录名和配置
// 里的键名，所以只收两个 agent 都安全的字符；首字符不能是点，也不允许连续的点，
// 否则 ".." 就是一个路径。
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// MaxNameLen 是名字的长度上限。
const MaxNameLen = 100

// winReserved 是 Windows 的保留设备名（大小写不敏感）：名字会成为 agent 目录里
// 的目录名，这些名字 mkdir 直接失败。
var winReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// ValidName 判断名字能否用于分享。
func ValidName(name string) bool {
	if len(name) > MaxNameLen || !nameRe.MatchString(name) || strings.Contains(name, "..") {
		return false
	}
	// Win32 会剥掉尾随点：os.Mkdir("a.") 实际建出 "a"，会与已有 skill 静默冲突。
	if strings.HasSuffix(name, ".") {
		return false
	}
	return !winReserved[strings.ToLower(name)]
}

// MCPSpec 是与 agent 无关的 MCP 定义，也是 wire 上 MCP 的唯一形态。
// 密钥槽以 SecretRef 的写法出现在各个字符串值里；用户定义里原有的 ${NAME}
// 环境变量引用原样保留（设计文档 §7.3）。
type MCPSpec struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	// Disabled 仅反映本机配置里的禁用状态（enabled=false / disabled=true），不参与
	// wire 传输与 Canonical / ContentSHA 计算。
	Disabled bool `json:"-"`
}

// Canonical 返回定义的规范化 JSON：map 的键排序，空字段省略，不转义 HTML 字符。
// content_sha 以它为准。
func (s MCPSpec) Canonical() ([]byte, error) { return canonicalJSON(s) }

// ContentSHA 是定义的内容指纹：规范化 JSON 的 sha256。
func (s MCPSpec) ContentSHA() string {
	b, err := s.Canonical()
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// Clone 返回深拷贝，调用方改动 Args、Env、Headers 不会影响原值。
func (s MCPSpec) Clone() MCPSpec {
	out := s
	out.Args = append([]string(nil), s.Args...)
	out.Env = cloneMap(s.Env)
	out.Headers = cloneMap(s.Headers)
	return out
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// canonicalJSON 是内容指纹的落地形式：json.Marshal 的默认行为（map 的键排序、
// omitempty），但不转义 & < >，人读得到原样。Encoder 会在结尾加一个换行，去掉。
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
