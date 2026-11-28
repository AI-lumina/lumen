package redact

import (
	"strings"
	"testing"
)

func TestMatchFileBytes(t *testing.T) {
	// 敏感文件名：整个文件阻断，Line=0
	hits := MatchFileBytes("prod/.env", []byte("DATABASE_URL=postgres://x\n"))
	if len(hits) != 1 || hits[0].Line != 0 {
		t.Fatalf("sensitive file: %+v", hits)
	}
	if !strings.Contains(hits[0].Reason, "敏感文件") {
		t.Fatalf("reason = %q", hits[0].Reason)
	}

	// 密钥正则命中：给出行号，不含值
	src := "line1\nline2\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\nline4\n"
	hits = MatchFileBytes("config.yaml", []byte(src))
	if len(hits) != 1 {
		t.Fatalf("secret: %+v", hits)
	}
	if hits[0].Line != 3 {
		t.Fatalf("line = %d, want 3", hits[0].Line)
	}
	if strings.Contains(hits[0].Reason, "sk-ant") {
		t.Fatalf("reason leaks the secret value: %q", hits[0].Reason)
	}

	// 多行命中：逐行报告
	src2 := "pwd = \"aaaaaaaaaaaaaaaa\"\npassword = \"bbbbbbbbbbbb\"\n"
	hits = MatchFileBytes("config.yaml", []byte(src2))
	if len(hits) != 2 || hits[0].Line != 1 || hits[1].Line != 2 {
		t.Fatalf("multi: %+v", hits)
	}
	// CRLF 行尾不影响检测与行号
	hits = MatchFileBytes("config.yaml", []byte("ok\r\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\r\n"))
	if len(hits) != 1 || hits[0].Line != 2 {
		t.Fatalf("crlf: %+v", hits)
	}

	// 干净文件无命中
	if hits := MatchFileBytes("main.go", []byte("package main\n")); len(hits) != 0 {
		t.Fatalf("clean file: %+v", hits)
	}
}
