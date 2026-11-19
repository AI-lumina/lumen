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
	if usd <= 0 {
		t.Fatalf("cost %v", usd) // sonnet-4-5: 3/15 per Mtok → 期望 10.5
	}
}

func TestCostUnknownModelIsZero(t *testing.T) {
	if usd := CostUSD([]ModelUsage{{Model: "nope/x", Usage: TokenUsage{TotalTokens: 9}}}); usd != 0 {
		t.Fatal(usd)
	}
}
