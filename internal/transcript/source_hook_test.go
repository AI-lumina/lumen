package transcript

import "testing"

// hook 会话来源的模式校验（设计 §5.3 / T6）：合法 id 是 `hook-` + kebab 工具名，
// 具体工具名单由 internal/hookcap 的描述表定义，这里只认模式。
func TestSourceHookPattern(t *testing.T) {
	valid := []Source{
		SourceClaudeCode, SourceCodex, SourceZcode, // 内置三值不回归
		"hook-cursor", "hook-copilot", "hook-kiro", "hook-opencode",
		"hook-a", // 单字符
	}
	for _, s := range valid {
		if !s.Valid() {
			t.Errorf("source %q must be valid", s)
		}
	}
	invalid := []Source{
		"hook-",        // 空名
		"hook-",        // 同上（显式列出）
		"HOOK-claude",  // 大写
		"hook-Cursor",  // 混大小写
		"hook-工具",      // 非 ASCII
		"hook--",       // 首段为连字符
		"hook-claude/", // 路径注入
		"hookclaude",   // 没有连字符
		"claude-code2", // 不是 hook 前缀也不是内置值
		"",
	}
	for _, s := range invalid {
		if s.Valid() {
			t.Errorf("source %q must be invalid", s)
		}
	}
	// JSON 反序列化同样走 Valid（宁可失败不可静默丢语义）
	var tr UnifiedTranscript
	if err := tr.Source.UnmarshalJSON([]byte(`"hook-"`)); err == nil {
		t.Error("unmarshal of invalid hook source must fail")
	}
}
