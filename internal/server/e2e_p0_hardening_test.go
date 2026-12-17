package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestP0SecurityMetricsAuthCORSLoginRateLimitAndSSRF(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	cfg.Security.MetricsToken = "prom-scrape-secret-xyz"
	cfg.Security.AdminCORSOrigins = []string{"https://console.example.com"}

	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	// 1) /metrics must require Bearer auth when MetricsToken is configured.
	resp, err := http.Get(gw.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /metrics, got %d", resp.StatusCode)
	}

	reqMetrics, _ := http.NewRequest(http.MethodGet, gw.URL+"/metrics", nil)
	reqMetrics.Header.Set("Authorization", "Bearer "+cfg.Security.MetricsToken)
	resp, err = http.DefaultClient.Do(reqMetrics)
	if err != nil {
		t.Fatalf("GET /metrics with token failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "fluxgate_requests_total") {
		t.Fatalf("expected 200 prometheus payload with token, got %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// 2) Admin-authenticated /api/admin/metrics/prometheus requires JWT and returns metrics.
	respNoAuth, _ := http.Get(gw.URL + "/api/admin/metrics/prometheus")
	respNoAuth.Body.Close()
	if respNoAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/admin/metrics/prometheus, got %d", respNoAuth.StatusCode)
	}

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)
	reqAdminProm, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/metrics/prometheus", nil)
	reqAdminProm.Header.Set("Authorization", "Bearer "+adminTok)
	respAdminProm, err := http.DefaultClient.Do(reqAdminProm)
	if err != nil {
		t.Fatalf("GET /api/admin/metrics/prometheus failed: %v", err)
	}
	promBody, _ := io.ReadAll(respAdminProm.Body)
	respAdminProm.Body.Close()
	if respAdminProm.StatusCode != http.StatusOK || !strings.Contains(string(promBody), "fluxgate_requests_total") {
		t.Fatalf("expected 200 from admin prometheus endpoint, got %d", respAdminProm.StatusCode)
	}

	// 3) Scoped CORS: untrusted Origin on /api/admin/* gets NO ACAO; whitelisted Origin gets reflected; /v1/* allows *.
	corsReqBad, _ := http.NewRequest(http.MethodOptions, gw.URL+"/api/admin/tenants", nil)
	corsReqBad.Header.Set("Origin", "https://evil.attacker")
	corsRespBad, err := http.DefaultClient.Do(corsReqBad)
	if err != nil {
		t.Fatalf("OPTIONS /api/admin/tenants failed: %v", err)
	}
	corsRespBad.Body.Close()
	if got := corsRespBad.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected empty ACAO for untrusted admin origin, got %q", got)
	}

	corsReqGood, _ := http.NewRequest(http.MethodOptions, gw.URL+"/api/admin/tenants", nil)
	corsReqGood.Header.Set("Origin", "https://console.example.com")
	corsRespGood, err := http.DefaultClient.Do(corsReqGood)
	if err != nil {
		t.Fatalf("OPTIONS allowed admin origin failed: %v", err)
	}
	corsRespGood.Body.Close()
	if got := corsRespGood.Header.Get("Access-Control-Allow-Origin"); got != "https://console.example.com" {
		t.Fatalf("expected reflected allowed admin origin, got %q", got)
	}

	corsReqV1, _ := http.NewRequest(http.MethodOptions, gw.URL+"/v1/chat/completions", nil)
	corsReqV1.Header.Set("Origin", "https://sdk-client.example")
	corsRespV1, err := http.DefaultClient.Do(corsReqV1)
	if err != nil {
		t.Fatalf("OPTIONS /v1/chat/completions failed: %v", err)
	}
	corsRespV1.Body.Close()
	if got := corsRespV1.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("expected '*' ACAO on data-plane /v1/*, got %q", got)
	}

	// 4) Admin login brute-force rate limit: 10 bad attempts -> 11th returns 429 with Retry-After.
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/auth/login", strings.NewReader(`{"username":"admin","password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("login attempt %d error: %v", i, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, r.StatusCode)
		}
	}
	req11, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/auth/login", strings.NewReader(`{"username":"admin","password":"wrong"}`))
	req11.Header.Set("Content-Type", "application/json")
	req11.Header.Set("X-Forwarded-For", "203.0.113.9")
	r11, err := http.DefaultClient.Do(req11)
	if err != nil {
		t.Fatalf("login attempt 11 error: %v", err)
	}
	r11.Body.Close()
	if r11.StatusCode != http.StatusTooManyRequests || r11.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After on 11th login failure, got %d Retry-After=%q", r11.StatusCode, r11.Header.Get("Retry-After"))
	}

	// 5) SSRF protection blocks GCP metadata URL in alert webhook test.
	rulePayload := map[string]any{
		"name":            "ssrf-test-rule",
		"rule_type":       "breaker_open",
		"threshold_value": 1,
		"cooldown_sec":    60,
		"webhook_type":    "generic",
		"webhook_url":     "http://169.254.169.254/computeMetadata/v1/",
		"enabled":         true,
	}
	bRule, _ := json.Marshal(rulePayload)
	reqRule, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/alerts/rules", bytes.NewReader(bRule))
	reqRule.Header.Set("Authorization", "Bearer "+adminTok)
	reqRule.Header.Set("Content-Type", "application/json")
	respRule, err := http.DefaultClient.Do(reqRule)
	if err != nil {
		t.Fatalf("create alert rule failed: %v", err)
	}
	var createdRule struct {
		ID uint64 `json:"id"`
	}
	_ = json.NewDecoder(respRule.Body).Decode(&createdRule)
	respRule.Body.Close()

	reqTestRule, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/alerts/rules/%d/test", gw.URL, createdRule.ID), nil)
	reqTestRule.Header.Set("Authorization", "Bearer "+adminTok)
	respTestRule, err := http.DefaultClient.Do(reqTestRule)
	if err != nil {
		t.Fatalf("test alert rule failed: %v", err)
	}
	var testEv struct {
		WebhookStatus string `json:"webhook_status"`
		WebhookError  string `json:"webhook_error"`
	}
	_ = json.NewDecoder(respTestRule.Body).Decode(&testEv)
	respTestRule.Body.Close()
	if testEv.WebhookStatus != "failed" || !strings.Contains(testEv.WebhookError, "ssrf blocked") {
		t.Fatalf("expected metadata webhook to be SSRF-blocked, got status=%q err=%q", testEv.WebhookStatus, testEv.WebhookError)
	}
}

func TestP0Proxy4xxNoRetryNonStreamTTFTIsolationIdleTimeoutAndDynamicClamp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var primaryHits atomic.Int32
	var backupHits atomic.Int32
	var capturedMaxTokens atomic.Int64

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		var body struct {
			Model     string `json:"model"`
			Stream    bool   `json:"stream"`
			MaxTokens *int   `json:"max_tokens"`
			Messages  []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.MaxTokens != nil {
			capturedMaxTokens.Store(int64(*body.MaxTokens))
		} else {
			capturedMaxTokens.Store(-1)
		}

		prompt := ""
		if len(body.Messages) > 0 {
			prompt = body.Messages[0].Content
		}

		switch prompt {
		case "trigger-400":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid parameter foo","type":"invalid_request_error"}}`))
			return
		case "slow-non-stream":
			time.Sleep(80 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-slow","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`))
			return
		case "stall-stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-stall\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n"))
			fl.Flush()
			// Stall longer than stream idle timeout
			select {
			case <-time.After(600 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":10,"total_tokens":20}}`))
		}
	}))
	defer primarySrv.Close()

	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-backup","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"backup"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":10,"total_tokens":20}}`))
	}))
	defer backupSrv.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	cfg.Server.StreamIdleTimeoutSec = 1
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()
	app.Relay.SetUpstreamTimeouts(10*time.Second, 150*time.Millisecond)

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)
	primaryChID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "p0-primary",
		"provider_type": "openai",
		"base_url":      primarySrv.URL,
		"api_key":       "sk-primary",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      100,
	})
	_ = mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "p0-backup",
		"provider_type": "openai",
		"base_url":      backupSrv.URL,
		"api_key":       "sk-backup",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})
	_, defaultKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id": 1,
		"name":      "p0-default-key",
	})

	// 1) Upstream 400 Bad Request must NOT retry backup channel.
	req400, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"trigger-400"}]}`))
	req400.Header.Set("Authorization", "Bearer "+defaultKey)
	req400.Header.Set("Content-Type", "application/json")
	resp400, err := http.DefaultClient.Do(req400)
	if err != nil {
		t.Fatalf("400 test call failed: %v", err)
	}
	resp400.Body.Close()
	if resp400.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 passthrough, got %d", resp400.StatusCode)
	}
	if primaryHits.Load() != 1 || backupHits.Load() != 0 {
		t.Fatalf("400 must not failover to backup: primaryHits=%d backupHits=%d", primaryHits.Load(), backupHits.Load())
	}

	// 2) Slow non-streaming responses must NOT pollute EWMATTFTMs (remains at default 150ms) or trip breaker.
	for i := 0; i < 3; i++ {
		reqSlow, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"slow-non-stream"}]}`))
		reqSlow.Header.Set("Authorization", "Bearer "+defaultKey)
		reqSlow.Header.Set("Content-Type", "application/json")
		rSlow, err := http.DefaultClient.Do(reqSlow)
		if err != nil {
			t.Fatalf("slow non-stream call %d failed: %v", i, err)
		}
		rSlow.Body.Close()
		if rSlow.StatusCode != http.StatusOK {
			t.Fatalf("slow non-stream call %d expected 200, got %d", i, rSlow.StatusCode)
		}
	}
	stats, err := app.Balancer.RuntimeStats(ctx)
	if err != nil {
		t.Fatalf("RuntimeStats failed: %v", err)
	}
	for _, st := range stats {
		if st.ChannelID == primaryChID {
			if st.BreakerState != "closed" {
				t.Fatalf("expected primary breaker closed after slow non-stream, got %q", st.BreakerState)
			}
			if st.EWMATTFTMs != 150 {
				t.Fatalf("expected non-stream latency not to overwrite EWMATTFTMs (150), got %.2f", st.EWMATTFTMs)
			}
		}
	}

	// 3) Stream inter-chunk idle timeout cuts off stalled SSE promptly (~150ms, well below 600ms server stall).
	stallStart := time.Now()
	reqStall, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"stall-stream"}]}`))
	reqStall.Header.Set("Authorization", "Bearer "+defaultKey)
	reqStall.Header.Set("Content-Type", "application/json")
	respStall, err := http.DefaultClient.Do(reqStall)
	if err != nil {
		t.Fatalf("stall stream request failed: %v", err)
	}
	stallBody, _ := io.ReadAll(respStall.Body)
	respStall.Body.Close()
	stallElapsed := time.Since(stallStart)
	if stallElapsed >= 500*time.Millisecond {
		t.Fatalf("expected idle timeout to abort stalled stream well before 500ms, took %v", stallElapsed)
	}
	if !strings.Contains(string(stallBody), "upstream stream interrupted") {
		t.Fatalf("expected SSE interrupted error frame after idle timeout, got: %s", string(stallBody))
	}

	// 4) Low-balance tenant omitting max_tokens gets dynamically clamped instead of falsely rejected with 402.
	// gpt-4o costs 5000 mq / 1K output tokens; 5000 mq cannot afford default 4096-token reserve (~20,480 mq),
	// but CAN afford ~990 tokens -> dynamically clamped and succeeds 200 OK with zero overdraft!
	lowTenantID := mustCreateTenant(t, gw.URL, adminTok, map[string]any{
		"name":         "low-balance-clamp-tenant",
		"tier_group":   "default",
		"total_quota":  5000,
		"rpm_limit":    100,
		"tpm_limit":    100000,
		"max_inflight": 10,
	})
	_, lowKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id": lowTenantID,
		"name":      "low-balance-key",
	})

	capturedMaxTokens.Store(0)
	reqClamp, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	reqClamp.Header.Set("Authorization", "Bearer "+lowKey)
	reqClamp.Header.Set("Content-Type", "application/json")
	respClamp, err := http.DefaultClient.Do(reqClamp)
	if err != nil {
		t.Fatalf("low-balance clamped call failed: %v", err)
	}
	clampBody, _ := io.ReadAll(respClamp.Body)
	respClamp.Body.Close()
	if respClamp.StatusCode != http.StatusOK {
		t.Fatalf("expected low-balance unbounded call to succeed via dynamic max_tokens clamp, got %d: %s", respClamp.StatusCode, string(clampBody))
	}
	gotMaxTok := capturedMaxTokens.Load()
	if gotMaxTok < 100 || gotMaxTok >= 4096 {
		t.Fatalf("expected upstream max_tokens to be dynamically clamped into [100, 4096), got %d", gotMaxTok)
	}

	// Verify tiny balance (<32 affordable tokens) is still strictly rejected with 402.
	brokeTenantID := mustCreateTenant(t, gw.URL, adminTok, map[string]any{
		"name":         "broke-tenant",
		"tier_group":   "default",
		"total_quota":  50,
		"rpm_limit":    100,
		"tpm_limit":    100000,
		"max_inflight": 10,
	})
	_, brokeKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id": brokeTenantID,
		"name":      "broke-key",
	})
	reqBroke, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	reqBroke.Header.Set("Authorization", "Bearer "+brokeKey)
	reqBroke.Header.Set("Content-Type", "application/json")
	respBroke, err := http.DefaultClient.Do(reqBroke)
	if err != nil {
		t.Fatalf("broke tenant call failed: %v", err)
	}
	respBroke.Body.Close()
	if respBroke.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 for broke tenant, got %d", respBroke.StatusCode)
	}
}
