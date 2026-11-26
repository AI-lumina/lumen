package redact

import (
	"encoding/json"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

func ptrString(s string) *string { return &s }

// 回归测试（2026-11-27 全链路验收抓到的真故障）：对原始 JSON 文本应用密钥
// 正则时，宽跨度模式（如 (webhook).+(secret|token|key).+）会吞掉数字值
// （"numLines":170 → "********":***），RawMessage 变非法 JSON，上传整体失败。
// Redact 必须做值级脱敏：数字/键/字面量原样保留，只有字符串值参与匹配。
func TestRedactJSONOutputKeepsNumbersValid(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{{
		Type:     transcript.MsgToolCall,
		ToolName: ptrString("Bash"),
		Output:   json.RawMessage(`{"stdout":"webhookEventParser\", new ChatwootWebhookEventParser()); agent-token platform-api key","numLines":170,"startLine":1,"totalLines":2133}`),
	}}}
	Redact(tr)

	got := tr.Messages[0].Output
	if !json.Valid(got) {
		t.Fatalf("Output is not valid JSON after Redact:\n%s", got)
	}
	for _, want := range []string{`"numLines":170`, `"startLine":1`, `"totalLines":2133`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("numeric field damaged, missing %s in:\n%s", want, got)
		}
	}
	// 字符串值仍要被脱敏（宽模式命中 stdout 全串遮蔽）
	if !strings.Contains(string(got), `"stdout":"*`) {
		t.Errorf("stdout value not masked:\n%s", got)
	}
}

func TestRedactJSONNestedStructureSurvives(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{{
		Type:     transcript.MsgToolCall,
		ToolName: ptrString("Read"),
		Output:   json.RawMessage(`{"file":{"content":"token sk-ant-abcdefghijklmnopqrst"},"n":170,"nested":{"deep":[1,true,null,{"k":"v"}],"flag":false}}`),
	}}}
	Redact(tr)

	got := tr.Messages[0].Output
	if !json.Valid(got) {
		t.Fatalf("Output is not valid JSON after Redact:\n%s", got)
	}
	// 用原文包含断言而非解码后的接口比较：jsonv2 下数字解码类型不定，
	// 字符串断言对任何实现都成立。
	for _, want := range []string{
		`"n":170`, `"flag":false`, `"deep":[1,true,null,{"k":"v"}]`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("numbers/literals damaged, missing %s in:\n%s", want, got)
		}
	}
	// 字符串里的密钥仍被脱敏（sk-ant 头部模式）
	if strings.Contains(string(got), "sk-ant-abcdefghijklmnopqrst") {
		t.Errorf("secret survived in string value:\n%s", got)
	}
}

// 输入侧（Input 字段）走同一条值级脱敏路径。
func TestRedactJSONInputKeepsStructure(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{{
		Type:     transcript.MsgToolCall,
		ToolName: ptrString("Edit"),
		Input:    json.RawMessage(`{"file_path":"a.go","old_string":"webhook parser key here","line":42,"ratio":1.5}`),
	}}}
	Redact(tr)

	got := tr.Messages[0].Input
	if !json.Valid(got) {
		t.Fatalf("Input is not valid JSON after Redact:\n%s", got)
	}
	if !strings.Contains(string(got), `"line":42`) || !strings.Contains(string(got), `"ratio":1.5`) {
		t.Errorf("numbers damaged in Input:\n%s", got)
	}
}
