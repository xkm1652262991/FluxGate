package alert

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/observability"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestAlertEngineCooldownAndWebhookDispatch(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()

	var mu sync.Mutex
	var received []map[string]any
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		received = append(received, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer webhookSrv.Close()

	// Point built-in breaker rule #1 to mock Feishu webhook.
	rule1, err := st.AlertRepo().GetRuleByID(ctx, 1)
	if err != nil || rule1 == nil {
		t.Fatalf("expected seeded rule #1: %v", err)
	}
	rule1.WebhookType = "feishu"
	rule1.WebhookURL = webhookSrv.URL
	rule1.CooldownSec = 300
	if err := st.AlertRepo().SaveRule(ctx, rule1); err != nil {
		t.Fatalf("save rule #1: %v", err)
	}

	ch := &domain.Channel{
		Name: "faulty-openai", ProviderType: "openai", BaseURL: "http://bad", APIKeyCipher: "c",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
	}
	_ = st.ChannelRepo().Create(ctx, ch)

	log := logger.New("warn", "text")
	cacheMgr := cache.NewManager(nil, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), log)
	cfg := balancer.DefaultRouterConfig()
	cfg.MinSamples = 3
	cfg.FailureRatioThreshold = 0.5
	router := balancer.NewRouterWithConfig(cacheMgr, cfg)
	router.ReportFailure(ch.ID, 503, 0, false)
	router.ReportFailure(ch.ID, 503, 0, false)
	router.ReportFailure(ch.ID, 503, 0, false)

	metrics := observability.NewRegistry()
	eng := NewEngine(st.AlertRepo(), st.TenantRepo(), st.LedgerRepo(), router, nil, nil, metrics, log)

	// 1st evaluation fires breaker_open alert to Feishu webhook.
	events1, err := eng.EvaluateNow(ctx)
	if err != nil {
		t.Fatalf("EvaluateNow 1 failed: %v", err)
	}
	if len(events1) != 1 || events1[0].WebhookStatus != "sent" {
		t.Fatalf("expected 1 sent breaker alert, got %+v", events1)
	}

	// 2nd immediate evaluation within 300s cooldown must be deduplicated!
	events2, err := eng.EvaluateNow(ctx)
	if err != nil {
		t.Fatalf("EvaluateNow 2 failed: %v", err)
	}
	if len(events2) != 0 {
		t.Fatalf("expected 0 events inside cooldown window, got %+v", events2)
	}

	// Verify tenant budget threshold rule #3 (>80%).
	tightTenant := &domain.Tenant{Name: "nearly-full", TotalQuota: 1000, BudgetPeriod: domain.BudgetPeriodNone}
	_ = st.TenantRepo().Create(ctx, tightTenant)
	_ = st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{{
		RequestID:    "usage-budget-hit",
		TenantID:     tightTenant.ID,
		APIKeyID:     1,
		StatusCode:   200,
		CostQuota:    850,
		FinishStatus: "ok",
		CreatedAt:    time.Now().UTC(),
	}})
	events3, err := eng.EvaluateNow(ctx)
	if err != nil {
		t.Fatalf("EvaluateNow 3 failed: %v", err)
	}
	if len(events3) != 1 || events3[0].RuleType != "budget_threshold" {
		t.Fatalf("expected budget_threshold alert, got %+v", events3)
	}

	// Manual test alert bypasses cooldown and delivers JSON to webhook.
	testEv, err := eng.SendTestAlert(ctx, rule1)
	if err != nil || testEv.WebhookStatus != "sent" {
		t.Fatalf("SendTestAlert failed: ev=%+v err=%v", testEv, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 {
		t.Fatalf("expected 2 webhook calls (1 breaker + 1 test), got %d", len(received))
	}
	if received[0]["msg_type"] != "text" {
		t.Fatalf("expected Feishu msg_type=text payload, got %+v", received[0])
	}
}
