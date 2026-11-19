package transcript

import "testing"

func TestAggregateUsage(t *testing.T) {
	u := Aggregate([]ModelUsage{
		{Model: "anthropic/claude-sonnet-4-5", Usage: TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}},
		{Model: "anthropic/claude-sonnet-4-5", Usage: TokenUsage{InputTokens: 20, CachedInputTokens: 3, OutputTokens: 7, TotalTokens: 30}},
	})
	if u.InputTokens != 30 || u.CachedInputTokens != 3 || u.OutputTokens != 12 || u.TotalTokens != 45 {
		t.Fatalf("%+v", u)
	}
}

func TestCostFromStaticPricing(t *testing.T) {
	usd := CostUSD([]ModelUsage{{Model: "anthropic/claude-sonnet-4-5",
		Usage: TokenUsage{InputTokens: 1_000_000, OutputTokens: 500_000, TotalTokens: 1_500_000}}})
	// sonnet-4-5: input 3 / output 15 per Mtok → 3×1M + 15×0.5M = 10.5
	if usd != 10.5 {
		t.Fatalf("cost %v, want 10.5", usd)
	}
}

func TestCostUnknownModelIsZero(t *testing.T) {
	if usd := CostUSD([]ModelUsage{{Model: "nope/x", Usage: TokenUsage{TotalTokens: 9}}}); usd != 0 {
		t.Fatal(usd)
	}
}

// fork codex 计价把 reasoning 与 output 同价（codex.ts calculateCostFromUsage）。
func TestCostIncludesReasoningTokens(t *testing.T) {
	usd := CostUSD([]ModelUsage{{Model: "openai/gpt-5-codex",
		Usage: TokenUsage{ReasoningOutputTokens: 1_000_000, TotalTokens: 1_000_000}}})
	if usd != 10.0 {
		t.Fatalf("cost %v, want 10 (reasoning at output rate)", usd)
	}
}

// Claude Code 记录的原始 model 无 vendor 前缀且常带 8 位日期后缀
// （claude-sonnet-4-5-20250929）；查价前必须归一，否则计价恒为 0。
func TestCostNormalizesModelNames(t *testing.T) {
	cases := []string{
		"claude-sonnet-4-5-20250929",
		"anthropic/claude-sonnet-4-5-20250929",
		"Claude-Sonnet-4-5",
		"gpt-5-codex-2026-01-14",
	}
	for _, model := range cases {
		usd := CostUSD([]ModelUsage{{Model: model,
			Usage: TokenUsage{InputTokens: 100_000, OutputTokens: 50_000, TotalTokens: 150_000}}})
		if usd <= 0 {
			t.Errorf("model %q: cost %v, want > 0", model, usd)
		}
	}
}

func TestAggregateUsageReasoning(t *testing.T) {
	u := Aggregate([]ModelUsage{
		{Model: "m", Usage: TokenUsage{InputTokens: 4, CachedInputTokens: 2,
			OutputTokens: 3, ReasoningOutputTokens: 2, TotalTokens: 9}},
		{Model: "m2", Usage: TokenUsage{ReasoningOutputTokens: 5, TotalTokens: 5}},
	})
	if u.InputTokens != 4 || u.CachedInputTokens != 2 || u.OutputTokens != 3 ||
		u.ReasoningOutputTokens != 7 || u.TotalTokens != 14 {
		t.Fatalf("%+v", u)
	}
}
