package redact

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"lumen/internal/transcript"
)

// 敏感文件规则：逐条照抄 agentlogs fork redact-sensitive-files.ts 的
// SENSITIVE_FILE_PATTERNS（36 条精确名 + 6 条正则；原库即如此，
// .env.example/sample/template 因精确名匹配语义天然不在命中范围）。
var sensitiveFileNames = []string{
	// Environment files
	".env",
	".env.local",
	".env.development",
	".env.production",
	".env.test",
	".env.staging",

	// Shell configuration
	".zshrc",
	".bashrc",
	".bash_profile",
	".profile",
	".zprofile",
	".zshenv",
	".zsh_history",
	".bash_history",

	// SSH and GPG
	"id_rsa",
	"id_ed25519",
	"id_ecdsa",
	"id_dsa",

	// AWS credentials
	".aws/credentials",
	".aws/config",

	// Docker secrets
	".docker/config.json",

	// NPM/Yarn tokens
	".npmrc",
	".yarnrc",
	".yarnrc.yml",

	// Git credentials
	".git-credentials",
	".netrc",

	// Kubernetes
	".kube/config",
	"kubeconfig",

	// Database configurations often contain secrets
	"database.yml",
	"secrets.yml",
	"secrets.yaml",

	// Application secrets
	"master.key",
	"credentials.yml.enc",

	// Cloud provider configs
	".gcloud/credentials",
	"service-account.json",
	"service_account.json",
}

var sensitiveFileRegexps = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\.env\.(dev|prod|stage|preview|ci|build|docker)$`),
	regexp.MustCompile(`(?i)^id_[a-z0-9]+$`),
	regexp.MustCompile(`(?i)\.pem$`),
	regexp.MustCompile(`(?i)\.key$`),
	regexp.MustCompile(`(?i)gcp.*credentials.*\.json$`),
	regexp.MustCompile(`(?i)firebase.*\.json$`),
}

// IsSensitiveFile 报告路径是否命中敏感文件规则。
// 文件名做精确名匹配（同名或路径以 /<pattern> 结尾或整体相等），
// 正则同时试文件名与完整路径——与 fork isSensitiveFile 语义一致。
func IsSensitiveFile(filePath string) bool {
	normalized := strings.ReplaceAll(filePath, "\\", "/")
	filename := normalized
	if i := strings.LastIndexByte(normalized, '/'); i >= 0 {
		filename = normalized[i+1:]
	}
	for _, p := range sensitiveFileNames {
		if filename == p || strings.HasSuffix(normalized, "/"+p) || normalized == p {
			return true
		}
	}
	for _, re := range sensitiveFileRegexps {
		if re.MatchString(filename) || re.MatchString(normalized) {
			return true
		}
	}
	return false
}

// commandTouchesSensitiveFile 检查 shell 命令的任一 token 是否触及敏感文件
// （如 `cat .env`、`less ~/.aws/credentials`、`echo x >> .env`）。
// 剥掉 shell 引号与尾部标点后再做路径匹配。
func commandTouchesSensitiveFile(command string) bool {
	for _, rawToken := range strings.Fields(command) {
		token := strings.TrimLeft(rawToken, "`'\"")
		token = strings.TrimRight(token, "`'\".,;:")
		if token != "" && IsSensitiveFile(token) {
			return true
		}
	}
	return false
}

// redactContent 整段遮蔽：非空白逐字节改写为 '*'，保留空白维持结构。
func redactContent(content string) string {
	out := make([]byte, len(content))
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case ' ', '\t', '\n', '\v', '\f', '\r':
			out[i] = content[i]
		default:
			out[i] = '*'
		}
	}
	return string(out)
}

// Redact 原地脱敏整份 transcript（调用方持有副本，可放心变异）：
//
//  1. 工具调用消息——Read/Write/Edit 按 file_path 命中敏感文件时，
//     Read 的 output（字符串或 file.content）、Write 的 input.content、
//     Edit 的 diff/old_string/new_string/oldText/newText 整段遮蔽；
//     Bash 按 command 逐 token 触及敏感文件时遮蔽 output 的 stdout/stderr
//     （output 为纯字符串时整段遮蔽）；
//  2. Input/Output（json.RawMessage）做值级脱敏：解码后只对字符串值应用
//     密钥正则，数字/键/字面量/结构原样（见 redactJSONValue）。
//     Text/Error 是纯字符串，直接 RedactString。
//
// 历史教训（2026-11-27 全链路验收）：第 2 步曾对原始 JSON 文本直接应用正则，
// 宽跨度长尾模式（如 (webhook).+(secret|token|key).+，1873 字节巨匹配）把
// 数字值一并掩码（"numLines":170 → "********":***），RawMessage 变非法
// JSON，上传整体失败。值级脱敏对任意模式都结构安全。
func Redact(tr *transcript.UnifiedTranscript) {
	if tr == nil {
		return
	}
	for i := range tr.Messages {
		m := &tr.Messages[i]
		if m.Type == transcript.MsgToolCall && m.ToolName != nil {
			redactToolCall(m)
		}
		if m.Text != "" {
			m.Text = RedactString(m.Text)
		}
		if len(m.Input) > 0 {
			if b, ok := redactJSONValue(m.Input); ok {
				m.Input = b
			}
		}
		if len(m.Output) > 0 {
			if b, ok := redactJSONValue(m.Output); ok {
				m.Output = b
			}
		}
		if m.Error != nil && *m.Error != "" {
			redacted := RedactString(*m.Error)
			m.Error = &redacted
		}
	}
}

// redactJSONValue 把 RawMessage 解码为 JSON 值，仅对字符串值应用 RedactString
// 后重新编码。若没有任何字符串发生变化则返回 ok=false 保留原 raw，免去整棵树重编码。
func redactJSONValue(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	// 纯 JSON 字符串快路径（Read/Grep/Bash 输出绝大多数是纯字符串），免去 any 装箱与 Decoder 开销。
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, false
		}
		ns := RedactString(s)
		if ns == s {
			return nil, false
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(ns); err != nil {
			return nil, false
		}
		return json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n")), true
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber() // 保真：大整数经 float64 会丢精度
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	out, changed := redactJSONStrings(v)
	if !changed {
		return nil, false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // 与原始 JSON 的字面量保持一致
	if err := enc.Encode(out); err != nil {
		return nil, false
	}
	return json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n")), true
}

// redactJSONStrings 递归把容器中的字符串值替换为 RedactString 结果，并报告是否发生过实际变更；
// 数字/布尔/null/键名不参与匹配（值级脱敏的结构安全保证）。
func redactJSONStrings(v any) (any, bool) {
	switch t := v.(type) {
	case string:
		r := RedactString(t)
		return r, r != t
	case map[string]any:
		changed := false
		for k, val := range t {
			nv, c := redactJSONStrings(val)
			if c {
				t[k] = nv
				changed = true
			}
		}
		return t, changed
	case []any:
		changed := false
		for i, val := range t {
			nv, c := redactJSONStrings(val)
			if c {
				t[i] = nv
				changed = true
			}
		}
		return t, changed
	default:
		return v, false
	}
}

// redactToolCall 按工具名做敏感文件整段遮蔽（第一阶段；密钥正则由 Redact 统一做）。
func redactToolCall(m *transcript.Message) {
	switch *m.ToolName {
	case "Bash":
		if command, ok := inputString(m.Input, "command"); ok && commandTouchesSensitiveFile(command) {
			maskBashOutput(m)
		}
	case "Read", "Write", "Edit":
		filePath, ok := inputString(m.Input, "file_path")
		if !ok || !IsSensitiveFile(filePath) {
			return
		}
		switch *m.ToolName {
		case "Write":
			maskInputKeys(m, "content")
		case "Edit":
			maskInputKeys(m, "diff", "old_string", "new_string", "oldText", "newText")
		case "Read":
			maskReadOutput(m)
		}
	}
}

// inputString 从 input JSON 对象中取一个字符串字段。
func inputString(input json.RawMessage, key string) (string, bool) {
	if len(input) == 0 {
		return "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(input, &obj); err != nil {
		return "", false
	}
	v, ok := obj[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", false
	}
	return s, true
}

// maskInputKeys 把 input 对象中指定字段的字符串值整段遮蔽后写回。
// 键序在重序列化后变为字母序——JSON 对象键序无语义，可接受。
func maskInputKeys(m *transcript.Message, keys ...string) {
	obj, ok := parseObject(m.Input)
	if !ok {
		return
	}
	changed := false
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}
	for name, v := range obj {
		if !want[name] {
			continue
		}
		if masked, ok := marshalMasked(v); ok {
			obj[name] = masked
			changed = true
		}
	}
	if !changed {
		return
	}
	if b, err := json.Marshal(obj); err == nil {
		m.Input = b
	}
}

// maskReadOutput 遮蔽 Read 的 output：字符串 output 整段遮蔽；
// 结构化 output 遮蔽 file.content。
func maskReadOutput(m *transcript.Message) {
	if len(m.Output) == 0 {
		return
	}
	if masked, ok := marshalMasked(m.Output); ok {
		m.Output = masked
		return
	}
	obj, ok := parseObject(m.Output)
	if !ok {
		return
	}
	fileRaw, ok := obj["file"]
	if !ok {
		return
	}
	file, ok := parseObject(fileRaw)
	if !ok {
		return
	}
	contentRaw, ok := file["content"]
	if !ok {
		return
	}
	masked, ok := marshalMasked(contentRaw)
	if !ok {
		return
	}
	file["content"] = masked
	fileB, err := json.Marshal(file)
	if err != nil {
		return
	}
	obj["file"] = fileB
	outB, err := json.Marshal(obj)
	if err != nil {
		return
	}
	m.Output = outB
}

// maskBashOutput 遮蔽 Bash 的 output：对象时遮蔽 stdout/stderr，
// 纯字符串时整段遮蔽。
func maskBashOutput(m *transcript.Message) {
	if len(m.Output) == 0 {
		return
	}
	if obj, ok := parseObject(m.Output); ok {
		changed := false
		for _, key := range []string{"stdout", "stderr"} {
			v, ok := obj[key]
			if !ok {
				continue
			}
			if masked, ok := marshalMasked(v); ok {
				obj[key] = masked
				changed = true
			}
		}
		if !changed {
			return
		}
		if b, err := json.Marshal(obj); err == nil {
			m.Output = b
		}
		return
	}
	if masked, ok := marshalMasked(m.Output); ok {
		m.Output = masked
	}
}

// parseObject 把 raw 解析为 JSON 对象；非对象（如 JSON 字符串）返回 false。
func parseObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

// marshalMasked 把 raw 反序列化为字符串、整段遮蔽后再序列化为 JSON 字符串。
func marshalMasked(raw json.RawMessage) (json.RawMessage, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, false
	}
	b, err := json.Marshal(redactContent(s))
	if err != nil {
		return nil, false
	}
	return b, true
}
