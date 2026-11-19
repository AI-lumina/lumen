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
