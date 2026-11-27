package proxy

import (
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestCalculateQuotaAndEstimatePrompt(t *testing.T) {
	// Short ASCII prompt includes ChatML framing overhead (3 priming + 4 header + role + text).
	estASCII := EstimatePromptTokens([]domain.ChatMessage{{Role: "user", Content: "Hello world!"}})
	if estASCII != 13 {
		t.Fatalf("expected 13 tokens for 'Hello world!' with ChatML framing, got %d", estASCII)
	}

	// CJK runes carry higher token density than same-length ASCII runes.
	estCJK := EstimatePromptTokens([]domain.ChatMessage{{Role: "user", Content: "你好世界测试提示词内容"}})
	if estCJK <= estASCII {
		t.Fatalf("expected CJK prompt estimate (%d) > ASCII estimate (%d)", estCJK, estASCII)
	}

	// Multimodal image_url & tools definitions add structured overhead.
	estVisionLow := EstimatePromptTokens([]domain.ChatMessage{{
		Role: "user",
		ContentParts: []domain.ContentPart{
			{Type: "text", Text: "describe"},
			{Type: "image_url", ImageURL: &domain.ImageURL{URL: "https://example.com/a.png", Detail: "low"}},
		},
	}})
	estVisionHigh := EstimatePromptTokens([]domain.ChatMessage{{
		Role: "user",
		ContentParts: []domain.ContentPart{
			{Type: "text", Text: "describe"},
			{Type: "image_url", ImageURL: &domain.ImageURL{URL: "https://example.com/a.png", Detail: "high"}},
		},
	}}, []domain.Tool{{
		Type:     "function",
		Function: domain.ToolFunction{Name: "get_weather", Parameters: map[string]any{"type": "object"}},
	}})
	if estVisionLow < 90 || estVisionHigh <= estVisionLow+170 {
		t.Fatalf("unexpected multimodal/tools estimates: low=%d high=%d", estVisionLow, estVisionHigh)
	}

	costDefault := CalculateQuota("gpt-4o", "default", 1000, 1000)
	// (500 + 1500) * 2.5 * 1.0 = 5000
	if costDefault != 5000 {
		t.Fatalf("expected cost 5000, got %d", costDefault)
	}

	costEnt := CalculateQuota("gpt-4o", "enterprise", 1000, 1000)
	if costEnt != 4000 {
		t.Fatalf("expected enterprise discounted cost 4000, got %d", costEnt)
	}

	if zero := CalculateQuota("gpt-4o", "default", 0, 0); zero != 0 {
		t.Fatalf("expected 0 quota for 0 tokens, got %d", zero)
	}

	// Dynamic ModelPricing with prompt cache discount + per_call_micro fee.
	mp := &domain.ModelPricing{
		Model:              "gpt-4o",
		ModelType:          "chat",
		InputMicroPer1K:    1000,
		OutputMicroPer1K:   4000,
		CachedInputMicro1K: 200,
		PerCallMicro:       50,
		Status:             1,
	}
	// uncached 500 * 1.0 = 500, cached 500 * 0.2 = 100, output 1000 * 4.0 = 4000, per_call = 50 -> 4650
	dynCost := CalculateQuotaWithPricing(mp, "gpt-4o", "default", 1000, 1000, 500)
	if dynCost != 4650 {
		t.Fatalf("expected dynamic cached pricing cost 4650, got %d", dynCost)
	}
}
