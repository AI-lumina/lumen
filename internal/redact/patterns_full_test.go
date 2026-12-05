package redact

import (
	"regexp"
	"strings"
	"testing"
)

// —— Task 5 计划内测试（patterns_full 合并加载） ——

// 全量长尾集必须生成且基本全部可编译：源条目 >= 1500，运行时编译失败 <= 100
// （生成器在 compiled < 1500 时已拒绝产出；此处对产物本身再作一道闸）。
func TestFullPatternsCompileAndCount(t *testing.T) {
	parsed := compileFullPatterns()
	if len(fullPatternsSrc) < 1500 {
		t.Fatalf("generated too few: %d", len(fullPatternsSrc))
	}
	if len(parsed) < len(fullPatternsSrc)-100 {
		t.Fatalf("too many skipped: %d/%d", len(fullPatternsSrc)-len(parsed), len(fullPatternsSrc))
	}
}

// TestFullPatternsCatchLongtail 抽查两条仅全量集有的长尾模式
// （从生成报告的编译成功条目中选取），断言其原样正则文本（经生成器
// JS 反转义 + strconv.Quote 往返后逐字节不变）命中对应构造的字符串；
// 同时确认精选表不命中这两条样本——长尾集是唯一贡献者。
func TestFullPatternsCatchLongtail(t *testing.T) {
	samples := []struct {
		name   string // TS 源条目名
		raw    string // 原样正则文本（用于在 fullPatternsSrc 中精确定位）
		sample string
	}{
		{"twilio_api_key", `twilio[_-]?api[_-]?key(=| =|:| :)`, "twilio_api_key: SK9abc"},
		{"Sendbird - 1", `(?:sendbird).{0,40}\b([0-9a-f]{40})\b`,
			"sendbird: deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	}
	for _, s := range samples {
		var src string
		found := false
		for _, p := range fullPatternsSrc {
			if p == s.raw {
				src, found = p, true
				break
			}
		}
		if !found {
			t.Fatalf("longtail pattern %s (%s) not preserved verbatim in fullPatternsSrc", s.name, s.raw)
		}
		re, err := regexp.Compile(src)
		if err != nil {
			t.Fatalf("compile %s: %v", s.name, err)
		}
		if !re.MatchString(s.sample) {
			t.Fatalf("longtail %s did not match sample %q (pattern %s)", s.name, s.sample, src)
		}
		for _, cur := range curatedSecretPatterns {
			if cur.MatchString(s.sample) {
				t.Fatalf("sample %q already matched by curated set — not longtail-only", s.sample)
			}
		}
	}
}

// 合并加载：精选 27 条仍然优先生效，且完整表 = 精选 + 编译成功的长尾。
// 既有断言不回归由本包全部测试共同保证。
func TestRedactStillUsesCuratedFirst(t *testing.T) {
	if !ContainsSecret("sk-ant-api03-abcdefghij1234567890") {
		t.Fatal("anthropic key missed after full-set merge")
	}
	merged, longtail := secretPatterns(), compileFullPatterns()
	if len(merged) != len(curatedSecretPatterns)+len(longtail) {
		t.Fatalf("merged list mismatch: %d != curated %d + longtail %d",
			len(merged), len(curatedSecretPatterns), len(longtail))
	}
}

// 合并后的完整表对 ContainsSecret/RedactString 语义仍成立：
// 命中等长替换、JSON 结构字符保留（以一条仅长尾集才有的模式为例）。
func TestRedactStringMergedLongtail(t *testing.T) {
	in := `{"cfg":"twilio_api_key: SK9abc"}`
	if !ContainsSecret(in) {
		t.Fatal("merged set missed longtail-only pattern")
	}
	out := RedactString(in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}
	// 长尾键名模式（twilio[_-]?api[_-]?key(=| =|:| :)）命中键名+分隔符：
	// 键名区域等长掩码；SK9abc 非 token 形状、无对应值模式，按设计保留。
	if strings.Contains(out, "api_key") {
		t.Fatalf("key region not masked: %s", out)
	}
	if out == in {
		t.Fatal("redaction did not change anything")
	}
	if !strings.Contains(out, `{"cfg":"`) || !strings.Contains(out, `"}`) {
		t.Fatalf("JSON structure altered: %s", out)
	}
}
