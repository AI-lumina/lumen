package redact

import (
	"encoding/json"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

func str(s string) *string { return &s }

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// —— 计划内行为规格（Task 5 失败测试，逐字） ——

func TestSensitiveFilePatterns(t *testing.T) {
	for _, p := range []string{".env", ".env.production", "/home/u/.env.local", "~/.ssh/id_rsa",
		"server.pem", ".aws/credentials", ".npmrc", "secrets.yml", "service-account.json"} {
		if !IsSensitiveFile(p) {
			t.Errorf("%q should be sensitive", p)
		}
	}
	for _, p := range []string{".env.example", "package.json", "README.md", "environment.ts"} {
		if IsSensitiveFile(p) {
			t.Errorf("%q should NOT be sensitive", p)
		}
	}
}

func TestRedactTranscript(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{
		{Type: transcript.MsgToolCall, ToolName: str("Read"), Input: raw(`{"file_path":".env"}`), Output: raw(`"API_KEY=sk-ant-abc123def456ghi789x"`)},
		{Type: transcript.MsgToolCall, ToolName: str("Bash"), Input: raw(`{"command":"cat .env"}`), Output: raw(`{"stdout":"TOKEN=ghp_abcdefghijklmnopqrstuvwxyz123456"}`)},
	}}
	Redact(tr)
	if !strings.Contains(string(tr.Messages[0].Output), "****") {
		t.Fatal("read output not masked")
	}
	if !strings.Contains(string(tr.Messages[1].Output), "****") {
		t.Fatal("bash stdout not masked")
	}
}

func TestSecretPatterns(t *testing.T) {
	if !ContainsSecret("sk-ant-api03-abcdefghij1234567890") {
		t.Fatal("anthropic key missed")
	}
	if !ContainsSecret("ghp_16C7e42F292c6912E7710c838347Ae178B4a") {
		t.Fatal("github pat missed")
	}
	if ContainsSecret("hello world 12345") {
		t.Fatal("false positive")
	}
}

// —— 补充行为测试 ——

// Edit 对敏感文件的 diff 载荷整段遮蔽。
func TestRedactEditDiffMasked(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{
		{Type: transcript.MsgToolCall, ToolName: str("Edit"),
			Input: raw(`{"file_path":".env","diff":"+SECRET=1"}`)},
	}}
	Redact(tr)
	in := string(tr.Messages[0].Input)
	if strings.Contains(in, "SECRET") {
		t.Fatalf("edit diff not masked: %s", in)
	}
	if !strings.Contains(in, `"diff":"*********"`) {
		t.Fatalf("edit diff not masked to same-length stars: %s", in)
	}
	// file_path 本身保留，便于阅读定位。
	if !strings.Contains(in, `"file_path":".env"`) {
		t.Fatalf("file_path should be preserved: %s", in)
	}
}

// 密钥等长替换：JSON 结构字符（引号/冒号/括号）保留，token 体全部变 *，总长度不变。
func TestRedactStringPreservesJSONStructure(t *testing.T) {
	in := `{"data":"sk-ant-api03-abcdefghij1234567890","note":"keep me"}`
	out := RedactString(in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d\n in: %s\nout: %s", len(in), len(out), in, out)
	}
	if strings.Contains(out, "sk-ant") {
		t.Fatalf("secret survived: %s", out)
	}
	if !strings.Contains(out, `{"data":"`) || !strings.Contains(out, `"}`) {
		t.Fatalf("JSON structure chars not preserved: %s", out)
	}
	if !strings.Contains(out, `"note":"keep me"`) {
		t.Fatalf("non-secret content altered: %s", out)
	}
	if !strings.Contains(out, strings.Repeat("*", 26)) {
		t.Fatalf("token body not fully masked: %s", out)
	}
}

// 匹配跨 JSON 转义序列时必须逐字复制转义序列：指示字节被掩码会产生非法转义
// （\n→\*、\uXXXX→\u****），破坏 JSON 合法性。
func TestRedactStringPreservesEscapes(t *testing.T) {
	for _, in := range []string{
		`{"log":"password=abcdef1234\nmore text here"}`,
		`{"log":"password=abcdef1234\u003ctag\u003e"}`,
		`{"log":"password=abcdef1234\\tail"}`,
	} {
		out := RedactString(in)
		if len(out) != len(in) {
			t.Fatalf("length changed: %d -> %d\n in: %s\nout: %s", len(in), len(out), in, out)
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("not valid JSON after redaction: %v\n in: %s\nout: %s", err, in, out)
		}
		if strings.Contains(out, "abcdef1234") {
			t.Fatalf("secret survived: %s", out)
		}
	}
}

// 回归（Task 11 上传管线的真实形状）：含 \n 转义 stdout 的多行输出经 Redact 后，
// 整份 transcript 必须仍可 json.Marshal 且往返解析成功。
func TestRedactTranscriptMultilineRoundTrip(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Source: transcript.SourceClaudeCode, Messages: []transcript.Message{
		{Type: transcript.MsgToolCall, ToolName: str("Bash"),
			Input:  raw(`{"command":"echo hello"}`),
			Output: raw(`{"stdout":"password=abcdef1234\nmore text here"}`)},
	}}
	Redact(tr)
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatalf("marshal redacted transcript: %v\noutput: %s", err, tr.Messages[0].Output)
	}
	var back transcript.UnifiedTranscript
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("round-trip parse: %v\n%s", err, b)
	}
	out := string(tr.Messages[0].Output)
	if strings.Contains(out, "abcdef1234") {
		t.Fatalf("secret survived: %s", out)
	}
	if !strings.Contains(out, `\n`) {
		t.Fatalf("escape sequence lost: %s", out)
	}
}

// 负例：普通散文不触发密钥模式。
func TestContainsSecretNegatives(t *testing.T) {
	for _, s := range []string{
		"hello world 12345",
		"the password should be strong",
		"rotate your ghp_ style tokens regularly",
		"see docs/token-setup.md for details",
	} {
		if ContainsSecret(s) {
			t.Errorf("%q should not be flagged as secret", s)
		}
	}
}

// Images（内容寻址引用：sha256 + mediaType）不参与密钥遮蔽——blob 地址是
// 随上传自证的字节哈希，遮蔽会破坏引用与服务端 blob 对账（M4 Task 3 回归钉）。
func TestRedactSkipsImages(t *testing.T) {
	refs := []transcript.ImageRef{{Sha256: "6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b", MediaType: "image/png"}}
	tr := &transcript.UnifiedTranscript{
		ID:     "t",
		Source: transcript.SourceClaudeCode,
		Messages: []transcript.Message{
			{Type: transcript.MsgUser, Text: "token ghp_AAAABBBBCCCCDDDDEEEEFFFF11112222 look", Images: refs},
		},
	}
	Redact(tr)
	if len(tr.Messages[0].Images) != 1 ||
		tr.Messages[0].Images[0].Sha256 != refs[0].Sha256 ||
		tr.Messages[0].Images[0].MediaType != refs[0].MediaType {
		t.Fatalf("images mutated by redact: %+v", tr.Messages[0].Images)
	}
	if !strings.Contains(tr.Messages[0].Text, "****") {
		t.Fatalf("text secret not masked: %q", tr.Messages[0].Text)
	}
}
