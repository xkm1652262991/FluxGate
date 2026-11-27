package proxy

import (
	"encoding/json"
	"math"
	"strings"
	"unicode"

	"github.com/xukunming/fluxgate/internal/domain"
)

const (
	// Baseline micro_quota per 1,000 tokens (1 USD = 500,000 micro_quota).
	basePromptPer1K     = 500.0
	baseCompletionPer1K = 1500.0
	defaultMaxEstTokens = 4096
)

// estimateTextTokens provides a lightweight CJK + ASCII-aware token estimate (~2.8 chars/ASCII word, ~0.65 tok/CJK rune).
func estimateTextTokens(text string) int {
	if text == "" {
		return 0
	}
	var cjkCount, otherCount int
	for _, r := range text {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			cjkCount++
		} else {
			otherCount++
		}
	}
	toks := float64(cjkCount)*0.75 + float64(otherCount)/3.5
	return int(math.Ceil(toks))
}

// EstimatePromptTokens computes an accurate CJK/vision/tool-aware prompt token estimate.
func EstimatePromptTokens(messages []domain.ChatMessage, tools ...[]domain.Tool) int {
	total := 3 // assistant priming tokens
	for _, m := range messages {
		total += 4 // per-message role/delimiter overhead
		total += estimateTextTokens(m.Role)
		if len(m.ContentParts) > 0 {
			for _, part := range m.ContentParts {
				switch part.Type {
				case "text":
					total += estimateTextTokens(part.Text)
				case "image_url":
					if part.ImageURL != nil && strings.EqualFold(part.ImageURL.Detail, "low") {
						total += 85
					} else {
						total += 255
					}
				}
			}
		} else {
			total += estimateTextTokens(m.Content)
		}
		for _, tc := range m.ToolCalls {
			total += estimateTextTokens(tc.Function.Name) + estimateTextTokens(tc.Function.Arguments) + 6
		}
		if m.ToolCallID != "" {
			total += 4
		}
	}
	for _, toolSlice := range tools {
		if len(toolSlice) > 0 {
			if raw, err := json.Marshal(toolSlice); err == nil {
				total += max(8, len(raw)/3)
			}
		}
	}
	return max(4, total)
}

// EstimateEmbeddingTokens estimates input tokens for /v1/embeddings requests.
func EstimateEmbeddingTokens(input any) int {
	req := domain.EmbeddingRequest{Input: input}
	inputs := req.ParseInputs()
	if len(inputs) == 0 {
		if b, err := json.Marshal(input); err == nil {
			return max(4, estimateTextTokens(string(b)))
		}
		return 4
	}
	total := 0
	for _, s := range inputs {
		total += max(1, estimateTextTokens(s))
	}
	return max(4, total)
}

// EstimateRerankTokens estimates input tokens across query and candidate documents for /v1/rerank.
func EstimateRerankTokens(query string, documents []any) int {
	total := max(2, estimateTextTokens(query))
	for _, doc := range documents {
		switch v := doc.(type) {
		case string:
			total += max(1, estimateTextTokens(v))
		case map[string]any:
			if txt, ok := v["text"].(string); ok {
				total += max(1, estimateTextTokens(txt))
			} else if b, err := json.Marshal(v); err == nil {
				total += max(1, estimateTextTokens(string(b)))
			}
		default:
			if b, err := json.Marshal(v); err == nil {
				total += max(1, estimateTextTokens(string(b)))
			}
		}
	}
	return max(4, total)
}

func modelPriceMultiplier(model string) float64 {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude-3-5-sonnet"), strings.Contains(m, "claude-3-7-sonnet"):
		return 3.0
	case strings.Contains(m, "gpt-4o-mini"), strings.Contains(m, "deepseek"), strings.Contains(m, "flash"):
		return 0.5
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4"):
		return 2.5
	default:
		return 1.0
	}
}

func groupDiscountMultiplier(tierGroup string) float64 {
	switch strings.ToLower(strings.TrimSpace(tierGroup)) {
	case "enterprise":
		return 0.8
	case "vip":
		return 0.9
	default:
		return 1.0
	}
}

// CalculateQuota computes exact integer micro_quota cost using baseline tier multipliers.
func CalculateQuota(model, tierGroup string, promptTokens, completionTokens int) int64 {
	return CalculateQuotaWithPricing(nil, model, tierGroup, promptTokens, completionTokens, 0)
}

// CalculateQuotaWithPricing computes integer micro_quota using dynamic ModelPricing when present,
// supporting cached input discounts and per-call fees, with fallback to baseline model multipliers.
func CalculateQuotaWithPricing(
	mp *domain.ModelPricing,
	model, tierGroup string,
	promptTokens, completionTokens, cachedTokens int,
) int64 {
	if promptTokens <= 0 && completionTokens <= 0 && (mp == nil || mp.PerCallMicro <= 0) {
		return 0
	}
	groupMult := groupDiscountMultiplier(tierGroup)

	if mp != nil && mp.Status == 1 {
		if cachedTokens < 0 {
			cachedTokens = 0
		}
		if cachedTokens > promptTokens {
			cachedTokens = promptTokens
		}
		uncachedPrompt := promptTokens - cachedTokens
		cachedRate := mp.CachedInputMicro1K
		if cachedRate <= 0 {
			cachedRate = mp.InputMicroPer1K
		}
		raw := (float64(uncachedPrompt)*float64(mp.InputMicroPer1K)/1000.0 +
			float64(cachedTokens)*float64(cachedRate)/1000.0 +
			float64(completionTokens)*float64(mp.OutputMicroPer1K)/1000.0 +
			float64(mp.PerCallMicro)) * groupMult
		cost := int64(math.Ceil(raw))
		if cost < 1 {
			cost = 1
		}
		return cost
	}

	modelMult := modelPriceMultiplier(model)
	raw := (float64(promptTokens)*basePromptPer1K/1000.0 +
		float64(completionTokens)*baseCompletionPer1K/1000.0) * modelMult * groupMult

	cost := int64(math.Ceil(raw))
	if cost < 1 {
		cost = 1
	}
	return cost
}

// EstimateReserveQuota computes the upper-bound micro_quota to freeze before streaming begins.
func EstimateReserveQuota(req *domain.ChatCompletionRequest, tierGroup string, estPromptTokens int, pricings ...*domain.ModelPricing) int64 {
	maxComp := defaultMaxEstTokens
	if req != nil && req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxComp = *req.MaxTokens
	}
	model := ""
	if req != nil {
		model = req.Model
	}
	var mp *domain.ModelPricing
	if len(pricings) > 0 {
		mp = pricings[0]
	}
	return CalculateQuotaWithPricing(mp, model, tierGroup, estPromptTokens, maxComp, 0)
}
