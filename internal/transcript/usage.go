package transcript

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ModelUsage 记录单个模型的 token 用量；聚合与计价的输入单元。
type ModelUsage struct {
	Model string     `json:"model"`
	Usage TokenUsage `json:"usage"`
}

// Aggregate 将逐模型用量合并为总量（逐字段求和）。
// 全仓库只有一个聚合点：解析器各自收集 ModelUsage，汇总语义统一在此。
func Aggregate(usages []ModelUsage) TokenUsage {
	var total TokenUsage
	for _, u := range usages {
		total.InputTokens += u.Usage.InputTokens
		total.CachedInputTokens += u.Usage.CachedInputTokens
		total.OutputTokens += u.Usage.OutputTokens
		total.ReasoningOutputTokens += u.Usage.ReasoningOutputTokens
		total.TotalTokens += u.Usage.TotalTokens
	}
	return total
}

// modelPrice 是单模型费率，单位 $/Mtok。
type modelPrice struct {
	Input       float64 `json:"input"`
	Output      float64 `json:"output"`
	CachedInput float64 `json:"cachedInput"`
}

//go:embed pricing.json
var pricingJSON []byte

var pricing struct {
	once  sync.Once
	table map[string]modelPrice
	keys  []string // 升序排列，保证模糊匹配结果确定
}

func loadPricing() (map[string]modelPrice, []string) {
	pricing.once.Do(func() {
		if err := json.Unmarshal(pricingJSON, &pricing.table); err != nil {
			// 内嵌静态数据损坏属于程序错误，直接 panic 暴露。
			panic(fmt.Sprintf("transcript: embedded pricing.json invalid: %v", err))
		}
		pricing.keys = make([]string, 0, len(pricing.table))
		for k := range pricing.table {
			pricing.keys = append(pricing.keys, k)
		}
		sort.Strings(pricing.keys)
	})
	return pricing.table, pricing.keys
}

// dateSuffixRe 匹配模型名尾部的日期后缀（-YYYYMMDD 或 -YYYY-MM-DD）。
var dateSuffixRe = regexp.MustCompile(`-(?:\d{8}|\d{4}-\d{2}-\d{2})$`)

// normalizeModelName 把原始模型名归一到价表键空间：
// 去尾部日期后缀 → 小写 → 无 vendor 前缀时按名称猜（claude*→anthropic/，gpt|o1|o3|o4→openai/）。
// 只影响查价；ModelUsage.Model 保留解析器给出的原值。
func normalizeModelName(model string) string {
	lower := strings.ToLower(strings.TrimSpace(dateSuffixRe.ReplaceAllString(strings.TrimSpace(model), "")))
	if strings.Contains(lower, "/") {
		return lower
	}
	switch {
	case strings.HasPrefix(lower, "claude"):
		return "anthropic/" + lower
	case strings.HasPrefix(lower, "gpt"),
		strings.HasPrefix(lower, "o1"), strings.HasPrefix(lower, "o3"), strings.HasPrefix(lower, "o4"):
		return "openai/" + lower
	}
	return lower
}

// priceFor 匹配模型费率：原值精确 → 归一后精确 → 双向 includes 模糊（原值、归一值各扫一遍，
// 键升序取首个命中）；未命中返回 false。
func priceFor(model string) (modelPrice, bool) {
	table, keys := loadPricing()
	if table == nil || len(keys) == 0 {
		return modelPrice{}, false
	}
	if p, ok := table[model]; ok {
		return p, true
	}
	norm := normalizeModelName(model)
	if norm != model {
		if p, ok := table[norm]; ok {
			return p, true
		}
	}
	for _, candidate := range []string{model, norm} {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if lower == "" {
			continue
		}
		for _, k := range keys {
			kl := strings.ToLower(k)
			if strings.Contains(lower, kl) || strings.Contains(kl, lower) {
				return table[k], true
			}
		}
	}
	return modelPrice{}, false
}

// CostUSD 按静态价表估算美元成本；未知模型的条目跳过（计 0）。
// 缓存输入单独计价；reasoning 输出与 output 同价（fork codex 计价语义，
// codex.ts calculateCostFromUsage 把 output_tokens+reasoning_output_tokens
// 一起按 output 价计；Anthropic 的 reasoning 字段实际不出现，恒为 0）。
func CostUSD(usages []ModelUsage) float64 {
	var total float64
	for _, u := range usages {
		p, ok := priceFor(u.Model)
		if !ok {
			continue
		}
		total += (float64(u.Usage.InputTokens)*p.Input +
			float64(u.Usage.CachedInputTokens)*p.CachedInput +
			float64(u.Usage.OutputTokens)*p.Output +
			float64(u.Usage.ReasoningOutputTokens)*p.Output) / 1_000_000
	}
	return total
}

// BlendedTokens 是「实际消耗」口径：非缓存输入 + 输出 + reasoning。
// 约定：解析器构造 TokenUsage 时 InputTokens 与 CachedInputTokens 互斥
// （Input 只装按全价计费的输入），blended 因此直接三项相加；
// 数值与 agentlogs fork 的 blendedTokenTotal（(in-cached)+out+reasoning）一致。
func BlendedTokens(u TokenUsage) int64 {
	return u.InputTokens + u.OutputTokens + u.ReasoningOutputTokens
}
