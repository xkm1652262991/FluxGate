package proxy

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/domain"
)

const (
	// Baseline micro_quota per 1,000 tokens (1 USD = 500,000 micro_quota).
	basePromptPer1K     = 500.0
	baseCompletionPer1K = 1500.0
	defaultMaxEstTokens = 4096
)

// EstimatePromptTokens computes a fast conservative token estimate from message contents.
func EstimatePromptTokens(messages []domain.ChatMessage) int {
	totalRunes := 0
	for _, m := range messages {
		totalRunes += utf8.RuneCountInString(m.Content)
	}
	return max(4, totalRunes/3)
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

// CalculateQuota computes exact integer micro_quota cost for a settled request.
func CalculateQuota(model, tierGroup string, promptTokens, completionTokens int) int64 {
	if promptTokens <= 0 && completionTokens <= 0 {
		return 0
	}
	modelMult := modelPriceMultiplier(model)
	groupMult := groupDiscountMultiplier(tierGroup)

	raw := (float64(promptTokens)*basePromptPer1K/1000.0 +
		float64(completionTokens)*baseCompletionPer1K/1000.0) * modelMult * groupMult

	cost := int64(math.Ceil(raw))
	if cost < 1 {
		cost = 1
	}
	return cost
}

// EstimateReserveQuota computes the upper-bound micro_quota to freeze before streaming begins.
func EstimateReserveQuota(req *domain.ChatCompletionRequest, tierGroup string, estPromptTokens int) int64 {
	maxComp := defaultMaxEstTokens
	if req != nil && req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxComp = *req.MaxTokens
	}
	model := ""
	if req != nil {
		model = req.Model
	}
	return CalculateQuota(model, tierGroup, estPromptTokens, maxComp)
}
