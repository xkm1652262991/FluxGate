package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage7BObservabilityTracesMetricsAndAlerts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Primary fails 100% 503; backup Anthropic succeeds -> produces 2-attempt failover trace!
	mockPrimary := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName: "mock-primary-503",
		Rate503:      1.0,
		BaseTTFTMs:   5,
		BaseTPOTMs:   1,
	})
	tsPrimary := httptest.NewServer(mockPrimary)
	defer tsPrimary.Close()

	mockBackup := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-backup-anthropic",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 5,
	})
	tsBackup := httptest.NewServer(mockBackup)
	defer tsBackup.Close()

	var whMu sync.Mutex
	var whPayloads []map[string]any
	feishuMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		whMu.Lock()
		whPayloads = append(whPayloads, p)
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"StatusCode":0}`))
	}))
	defer feishuMock.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)
	ch1ID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "failover-primary",
		"provider_type": "openai",
		"base_url":      tsPrimary.URL,
		"api_key":       "sk-up-1",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})
	mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "failover-backup",
		"provider_type": "anthropic",
		"base_url":      tsBackup.URL,
		"api_key":       "sk-up-2",
		"models":        []string{"gpt-4o"},
		"model_mapping": map[string]string{"gpt-4o": "claude-3-5-sonnet-latest"},
		"tier_groups":   []string{"default"},
		"priority":      5,
	})
	_, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "stage7b-key")

	// 1. Trigger failover chat request and verify trace details via GET /api/admin/logs/{request_id}.
	chatReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"Check my key sk-secret1234567890"}]}`))
	chatReq.Header.Set("Authorization", "Bearer "+rawKey)
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp, err := http.DefaultClient.Do(chatReq)
	if err != nil || chatResp.StatusCode != http.StatusOK {
		t.Fatalf("chat failover failed: resp=%+v err=%v", chatResp, err)
	}
	reqID := chatResp.Header.Get("X-FluxGate-Request-Id")
	_ = chatResp.Body.Close()

	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}

	detailReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/logs/"+reqID, nil)
	detailReq.Header.Set("Authorization", "Bearer "+adminTok)
	detailResp, err := http.DefaultClient.Do(detailReq)
	if err != nil || detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/logs/%s failed: resp=%+v err=%v", reqID, detailResp, err)
	}
	var detail domain.UsageLog
	_ = json.NewDecoder(detailResp.Body).Decode(&detail)
	_ = detailResp.Body.Close()

	if len(detail.Attempts) != 2 || detail.Attempts[0].StatusCode != 503 || detail.Attempts[1].StatusCode != 200 {
		t.Fatalf("expected 2 attempts (503 -> 200), got %+v", detail.Attempts)
	}
	if !strings.Contains(detail.RequestSummary, "sk-***REDACTED***") || detail.ResponseSummary == "" {
		t.Fatalf("expected sanitized request_summary and non-empty response_summary, got req=%q resp=%q", detail.RequestSummary, detail.ResponseSummary)
	}

	// 2. Save Feishu webhook onto built-in breaker rule #1 & test push.
	saveRuleBody, _ := json.Marshal(map[string]any{
		"id":              1,
		"name":            "飞书渠道熔断告警",
		"rule_type":       "breaker_open",
		"threshold_value": 1,
		"cooldown_sec":    300,
		"webhook_type":    "feishu",
		"webhook_url":     feishuMock.URL,
		"enabled":         true,
	})
	srReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/alerts/rules", bytes.NewReader(saveRuleBody))
	srReq.Header.Set("Authorization", "Bearer "+adminTok)
	srReq.Header.Set("Content-Type", "application/json")
	srResp, _ := http.DefaultClient.Do(srReq)
	if srResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/alerts/rules failed: %d", srResp.StatusCode)
	}
	_ = srResp.Body.Close()

	testRuleReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/alerts/rules/1/test", nil)
	testRuleReq.Header.Set("Authorization", "Bearer "+adminTok)
	testRuleResp, err := http.DefaultClient.Do(testRuleReq)
	if err != nil || testRuleResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/alerts/rules/1/test failed: resp=%+v err=%v", testRuleResp, err)
	}
	var testEv domain.AlertEvent
	_ = json.NewDecoder(testRuleResp.Body).Decode(&testEv)
	_ = testRuleResp.Body.Close()
	if testEv.WebhookStatus != "sent" {
		t.Fatalf("expected test alert webhook_status=sent, got %+v", testEv)
	}

	// 3. Trip primary channel L3 breaker and trigger POST /api/admin/alerts/evaluate -> emits breaker_open event.
	for i := 0; i < 10; i++ {
		app.Balancer.ReportFailure(ch1ID, 503, 0, false)
	}
	evalReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/alerts/evaluate", nil)
	evalReq.Header.Set("Authorization", "Bearer "+adminTok)
	evalResp, err := http.DefaultClient.Do(evalReq)
	if err != nil || evalResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/alerts/evaluate failed: resp=%+v err=%v", evalResp, err)
	}
	_ = evalResp.Body.Close()

	evListReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/alerts/events?limit=20", nil)
	evListReq.Header.Set("Authorization", "Bearer "+adminTok)
	evListResp, _ := http.DefaultClient.Do(evListReq)
	var evOut struct {
		Items []domain.AlertEvent `json:"items"`
	}
	_ = json.NewDecoder(evListResp.Body).Decode(&evOut)
	_ = evListResp.Body.Close()

	var sawBreakerAlert bool
	for _, ev := range evOut.Items {
		if ev.RuleType == "breaker_open" && ev.Severity == "critical" && strings.Contains(ev.Title, "#"+strconv.FormatUint(ch1ID, 10)) {
			sawBreakerAlert = true
		}
	}
	if !sawBreakerAlert {
		t.Fatalf("expected breaker_open critical alert for channel %d, got %+v", ch1ID, evOut.Items)
	}

	whMu.Lock()
	whCount := len(whPayloads)
	whMu.Unlock()
	if whCount < 2 {
		t.Fatalf("expected at least 2 Feishu webhook deliveries (test + breaker_open), got %d", whCount)
	}

	// 4. Scrape GET /metrics and assert expected Prometheus metrics exist.
	mResp, err := http.Get(gw.URL + "/metrics")
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics failed: resp=%+v err=%v", mResp, err)
	}
	mBytes, _ := io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()
	mBody := string(mBytes)
	for _, metric := range []string{
		"fluxgate_requests_total",
		"fluxgate_ttft_milliseconds_bucket",
		"fluxgate_channel_ewma_ttft_ms",
		"fluxgate_failover_retries_total",
		"fluxgate_alerts_fired_total",
	} {
		if !strings.Contains(mBody, metric) {
			t.Fatalf("GET /metrics missing %q:\n%s", metric, mBody)
		}
	}
}
