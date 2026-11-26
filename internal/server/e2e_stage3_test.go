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
	"sync"
	"sync/atomic"
	"testing"

	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage3ConcurrentQuotaBurstZeroOverdraftAndLedgerSync(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockSrv := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-burst",
		BaseTTFTMs:              15,
		BaseTPOTMs:              2,
		DefaultCompletionTokens: 6,
	})
	tsMock := httptest.NewServer(mockSrv)
	defer tsMock.Close()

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
	_ = mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "burst-openai",
		"provider_type": "openai",
		"base_url":      tsMock.URL,
		"api_key":       "sk-up-burst",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})

	// Create tight-quota tenant: 800 micro_quota; max_tokens=20 reserves 80 per call (at most 10 concurrent reservations).
	tenantID := mustCreateTenant(t, gw.URL, adminTok, map[string]any{
		"name":         "tight-burst-tenant",
		"tier_group":   "default",
		"total_quota":  800,
		"rpm_limit":    500,
		"tpm_limit":    500000,
		"max_inflight": 50,
	})
	_, rawKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id":    tenantID,
		"name":         "burst-key",
		"rpm_limit":    500,
		"tpm_limit":    500000,
		"max_inflight": 50,
	})

	const concurrency = 30
	var ok200 atomic.Int64
	var err402 atomic.Int64
	var otherErr atomic.Int64

	var wg sync.WaitGroup
	wg.Add(concurrency)
	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(
				http.MethodPost,
				gw.URL+"/v1/chat/completions",
				strings.NewReader(`{"model":"gpt-4o","stream":true,"max_tokens":20,"messages":[{"role":"user","content":"hi"}]}`),
			)
			req.Header.Set("Authorization", "Bearer "+rawKey)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				otherErr.Add(1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()

			switch resp.StatusCode {
			case http.StatusOK:
				ok200.Add(1)
			case http.StatusPaymentRequired:
				err402.Add(1)
			default:
				otherErr.Add(1)
			}
		}()
	}
	wg.Wait()

	if otherErr.Load() != 0 {
		t.Fatalf("unexpected non-200/402 errors: %d", otherErr.Load())
	}
	if ok200.Load() == 0 || ok200.Load() > 10 || err402.Load() < 20 {
		t.Fatalf("expected 1..10 concurrent admissions and >=20 402 rejections, got ok=%d err402=%d", ok200.Load(), err402.Load())
	}

	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}

	redisAvail, redisFrozen, exists, err := app.QuotaMgr.GetTenantRuntimeQuota(ctx, tenantID)
	if err != nil || !exists {
		t.Fatalf("GetTenantRuntimeQuota failed: exists=%v err=%v", exists, err)
	}
	if redisFrozen != 0 || redisAvail < 0 {
		t.Fatalf("expected zero frozen and non-negative avail, got avail=%d frozen=%d", redisAvail, redisFrozen)
	}

	dbTenant, err := app.TenantRepo.GetByID(ctx, tenantID)
	if err != nil || dbTenant == nil {
		t.Fatalf("GetByID tenant failed: %v", err)
	}
	if redisAvail != dbTenant.AvailableQuota() {
		t.Fatalf("Redis avail (%d) != DB AvailableQuota (%d); used=%d", redisAvail, dbTenant.AvailableQuota(), dbTenant.UsedQuota)
	}
}

func TestStage3RateLimiterRPMAndL2CooldownFailover(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// mock1 always returns 429 Retry-After: 4
	mock1 := mockupstream.NewServer(mockupstream.ChaosProfile{
		BaseTTFTMs:    1,
		BaseTPOTMs:    1,
		Rate429:       1.0,
		RetryAfterSec: 4,
	})
	tsMock1 := httptest.NewServer(mock1)
	defer tsMock1.Close()

	// mock2 healthy Anthropic backup
	mock2 := mockupstream.NewServer(mockupstream.ChaosProfile{
		BaseTTFTMs:              1,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 4,
	})
	tsMock2 := httptest.NewServer(mock2)
	defer tsMock2.Close()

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
		"name":          "rate-limited-primary",
		"provider_type": "openai",
		"base_url":      tsMock1.URL,
		"api_key":       "sk-p1",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})
	ch2ID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "healthy-backup",
		"provider_type": "anthropic",
		"base_url":      tsMock2.URL,
		"api_key":       "sk-p2",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      5,
	})

	// 1. Trigger L2 429 cooldown on primary -> seamless failover to backup -> runtime-stats reflects cooling_429
	_, fastKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id":    1,
		"name":         "l2-test-key",
		"rpm_limit":    100,
		"tpm_limit":    100000,
		"max_inflight": 10,
	})

	req1, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"hello"}]}`))
	req1.Header.Set("Authorization", "Bearer "+fastKey)
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("req1 failed: %v", err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || resp1.Header.Get("X-FluxGate-Channel-Id") != fmt.Sprintf("%d", ch2ID) {
		t.Fatalf("expected failover 200 via ch2=%d, got status=%d ch=%q", ch2ID, resp1.StatusCode, resp1.Header.Get("X-FluxGate-Channel-Id"))
	}

	stats := mustGetChannelRuntimeStats(t, gw.URL, adminTok)
	var ch1Stat *balancer.ChannelRuntimeStat
	for i := range stats {
		if stats[i].ChannelID == ch1ID {
			ch1Stat = &stats[i]
			break
		}
	}
	if ch1Stat == nil || ch1Stat.BreakerState != "cooling_429" || ch1Stat.CooldownRemainingMs <= 0 {
		t.Fatalf("expected ch1 in cooling_429 with positive cooldown, got %+v", ch1Stat)
	}

	// 2. Distributed RPM limiter enforcement (rpm_limit = 2)
	_, rpmKey := mustCreateAPIKeyWithOpts(t, gw.URL, adminTok, map[string]any{
		"tenant_id":    1,
		"name":         "rpm-capped-key",
		"rpm_limit":    2,
		"tpm_limit":    100000,
		"max_inflight": 10,
	})
	for i := 0; i < 3; i++ {
		r, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"rpm test"}]}`))
		r.Header.Set("Authorization", "Bearer "+rpmKey)
		r.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("rpm req %d failed: %v", i, err)
		}
		_ = resp.Body.Close()
		if i < 2 && resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on request %d, got %d", i+1, resp.StatusCode)
		}
		if i == 2 && (resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "") {
			t.Fatalf("expected 429 with Retry-After on 3rd request, got status=%d retryAfter=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
		}
	}
}

func mustCreateTenant(t *testing.T, baseURL, token string, payload map[string]any) uint64 {
	t.Helper()
	b, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/admin/tenants", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create tenant failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create tenant status=%d body=%s", resp.StatusCode, string(raw))
	}
	var out domain.Tenant
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.ID
}

func mustCreateAPIKeyWithOpts(t *testing.T, baseURL, token string, payload map[string]any) (uint64, string) {
	t.Helper()
	b, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/admin/api-keys", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create key failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create key status=%d body=%s", resp.StatusCode, string(raw))
	}
	var out struct {
		RawKey string        `json:"raw_key"`
		APIKey domain.APIKey `json:"api_key"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.APIKey.ID, out.RawKey
}

func mustGetChannelRuntimeStats(t *testing.T, baseURL, token string) []balancer.ChannelRuntimeStat {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/admin/channels/runtime-stats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get runtime-stats failed: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Items []balancer.ChannelRuntimeStat `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Items
}
