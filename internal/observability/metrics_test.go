package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestPrometheusMetricsExposition(t *testing.T) {
	reg := NewRegistry()
	reg.ObserveUsageEvent(domain.UsageSettledEvent{
		RequestID:        "r-1",
		TenantID:         1,
		Endpoint:         "/v1/chat/completions",
		RequestedModel:   "gpt-4o",
		StatusCode:       200,
		PromptTokens:     120,
		CompletionTokens: 30,
		CostQuota:        300,
		TTFTMs:           85,
		TotalLatencyMs:   320,
		RetryCount:       1,
		FinishStatus:     "ok",
	})
	reg.IncRejection("TENANT_BUDGET_EXCEEDED")
	reg.IncAlertFired("breaker_open", "critical")
	reg.SetChannelStatsFn(func(_ context.Context) ([]ChannelMetricSnapshot, error) {
		return []ChannelMetricSnapshot{{
			ChannelID:    1,
			Name:         "primary-openai",
			ProviderType: "openai",
			Inflight:     3,
			EWMATTFTMs:   92.5,
			EWMATPOTMs:   12.3,
			BreakerState: "closed",
			Healthy:      true,
		}}, nil
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	reg.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /metrics, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`fluxgate_requests_total{endpoint="/v1/chat/completions",model="gpt-4o",status="200",finish_status="ok"} 1`,
		`fluxgate_tokens_total{direction="prompt",model="gpt-4o"} 120`,
		`fluxgate_tokens_total{direction="completion",model="gpt-4o"} 30`,
		`fluxgate_cost_micro_quota_total{tenant_id="1",model="gpt-4o"} 300`,
		`fluxgate_failover_retries_total{model="gpt-4o"} 1`,
		`fluxgate_rejections_total{reason="TENANT_BUDGET_EXCEEDED"} 1`,
		`fluxgate_alerts_fired_total{rule_type="breaker_open",severity="critical"} 1`,
		`fluxgate_ttft_milliseconds_bucket{le="100"} 1`,
		`fluxgate_channel_ewma_ttft_ms{channel_id="1",name="primary-openai",provider="openai"} 92.500`,
		`fluxgate_channel_breaker_state{channel_id="1",name="primary-openai",provider="openai",state="closed"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q:\n%s", want, body)
		}
	}
}
