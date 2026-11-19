package transcript

import (
	_ "embed"
	"encoding/json"
	"fmt"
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

// priceFor 匹配模型费率：先全名精确匹配；否则小写化后双向 includes，
// 按键升序取首个命中；未命中返回 false。
func priceFor(model string) (modelPrice, bool) {
	table, keys := loadPricing()
	if p, ok := table[model]; ok {
		return p, true
	}
	lower := strings.ToLower(model)
	if lower == "" {
		return modelPrice{}, false
	}
	for _, k := range keys {
		kl := strings.ToLower(k)
		if strings.Contains(lower, kl) || strings.Contains(kl, lower) {
			return table[k], true
		}
	}
	return modelPrice{}, false
}

// CostUSD 按静态价表估算美元成本；未知模型的条目跳过（计 0）。
// 缓存输入单独计价；reasoning 输出已含在 output 计费内，不另计。
func CostUSD(usages []ModelUsage) float64 {
	var total float64
	for _, u := range usages {
		p, ok := priceFor(u.Model)
		if !ok {
			continue
		}
		total += (float64(u.Usage.InputTokens)*p.Input +
			float64(u.Usage.CachedInputTokens)*p.CachedInput +
			float64(u.Usage.OutputTokens)*p.Output) / 1_000_000
	}
	return total
}
