package redact

import (
	"strings"
	"testing"
)

func TestCheckAttachment(t *testing.T) {
	if r := CheckAttachment("prod/.env", []byte("x\n")); r == nil || r.Line != 0 {
		t.Fatalf("sensitive file name: %+v", r)
	}
	r := CheckAttachment("notes.md", []byte("line1\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\n"))
	if r == nil || r.Line != 2 {
		t.Fatalf("secret pattern: %+v", r)
	}
	if strings.Contains(r.Reason, "sk-ant") {
		t.Fatalf("reason leaks the secret value: %q", r.Reason)
	}
	// 两处命中时报告第一处
	r = CheckAttachment("notes.md", []byte("api_key = \"sk-ant-abcdefghijklmnopqrst\"\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\n"))
	if r == nil || r.Line != 1 {
		t.Fatalf("first hit wins: %+v", r)
	}
	if r := CheckAttachment("main.go", []byte("package main\n")); r != nil {
		t.Fatalf("clean file rejected: %+v", r)
	}
}
