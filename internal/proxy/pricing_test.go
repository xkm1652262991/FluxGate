package proxy

import (
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestCalculateQuotaAndEstimatePrompt(t *testing.T) {
	est := EstimatePromptTokens([]domain.ChatMessage{{Role: "user", Content: "Hello world!"}})
	if est != 4 {
		t.Fatalf("expected min estimate 4, got %d", est)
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
}
