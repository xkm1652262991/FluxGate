package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage7APeriodicBudgetControlAndDataPlaneEnforcement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockUp := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-openai",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 4,
	})
	tsMock := httptest.NewServer(mockUp)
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
	mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "stage7a-openai",
		"provider_type": "openai",
		"base_url":      tsMock.URL,
		"api_key":       "sk-up-stage7a",
		"models":        []string{"gpt-4o-mini"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})

	// 1. Verify runtime stats reports cluster_synced = true.
	rtReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/channels/runtime-stats", nil)
	rtReq.Header.Set("Authorization", "Bearer "+adminTok)
	rtResp, err := http.DefaultClient.Do(rtReq)
	if err != nil || rtResp.StatusCode != http.StatusOK {
		t.Fatalf("GET runtime-stats failed: resp=%+v err=%v", rtResp, err)
	}
	var rtOut struct {
		Items []struct {
			ClusterSynced bool `json:"cluster_synced"`
		} `json:"items"`
	}
	_ = json.NewDecoder(rtResp.Body).Decode(&rtOut)
	_ = rtResp.Body.Close()
	if len(rtOut.Items) == 0 || !rtOut.Items[0].ClusterSynced {
		t.Fatalf("expected cluster_synced=true in runtime-stats, got %+v", rtOut.Items)
	}

	// 2. Create a tenant with daily budget = 500 mq.
	createTenantBody, _ := json.Marshal(map[string]any{
		"name":               "DailyBudgetTeam",
		"tier_group":         "default",
		"total_quota":        5_000_000,
		"rpm_limit":          600,
		"tpm_limit":          500000,
		"max_inflight":       20,
		"budget_period":      "daily",
		"budget_limit_quota": 500,
	})
	tReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/tenants", bytes.NewReader(createTenantBody))
	tReq.Header.Set("Authorization", "Bearer "+adminTok)
	tReq.Header.Set("Content-Type", "application/json")
	tResp, err := http.DefaultClient.Do(tReq)
	if err != nil || tResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/admin/tenants failed: resp=%+v err=%v", tResp, err)
	}
	var createdTenant domain.Tenant
	_ = json.NewDecoder(tResp.Body).Decode(&createdTenant)
	_ = tResp.Body.Close()
	if createdTenant.BudgetPeriod != "daily" || createdTenant.BudgetLimitQuota != 500 {
		t.Fatalf("unexpected created tenant periodic budget: %+v", createdTenant)
	}

	keyID, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, createdTenant.ID, "budget-key")

	// 3. First small request fits within daily 500 mq budget (max_tokens=100).
	chatSmall := `{"model":"gpt-4o-mini","max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`
	cReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(chatSmall))
	cReq.Header.Set("Authorization", "Bearer "+rawKey)
	cReq.Header.Set("Content-Type", "application/json")
	cResp, err := http.DefaultClient.Do(cReq)
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("expected small chat request 200, got resp=%+v err=%v", cResp, err)
	}
	_ = cResp.Body.Close()

	// 4. Request with max_tokens=4000 exceeds remaining daily budget (500 mq) -> HTTP 402 TENANT_BUDGET_EXCEEDED.
	chatLarge := `{"model":"gpt-4o-mini","max_tokens":4000,"messages":[{"role":"user","content":"hi"}]}`
	lReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(chatLarge))
	lReq.Header.Set("Authorization", "Bearer "+rawKey)
	lReq.Header.Set("Content-Type", "application/json")
	lResp, err := http.DefaultClient.Do(lReq)
	if err != nil {
		t.Fatalf("large chat request failed: %v", err)
	}
	var errBuf bytes.Buffer
	_, _ = errBuf.ReadFrom(lResp.Body)
	_ = lResp.Body.Close()
	if lResp.StatusCode != http.StatusPaymentRequired || !strings.Contains(errBuf.String(), "TENANT_BUDGET_EXCEEDED") {
		t.Fatalf("expected 402 TENANT_BUDGET_EXCEEDED, got status=%d body=%s", lResp.StatusCode, errBuf.String())
	}

	// 5. Raise tenant budget high, enforce tight key daily budget (20 mq) -> HTTP 402 KEY_BUDGET_EXCEEDED.
	patchTBody, _ := json.Marshal(map[string]any{
		"budget_period":      "monthly",
		"budget_limit_quota": 5_000_000,
	})
	ptReq, _ := http.NewRequest(http.MethodPatch, gw.URL+"/api/admin/tenants/"+strconv.FormatUint(createdTenant.ID, 10), bytes.NewReader(patchTBody))
	ptReq.Header.Set("Authorization", "Bearer "+adminTok)
	ptReq.Header.Set("Content-Type", "application/json")
	ptResp, _ := http.DefaultClient.Do(ptReq)
	_ = ptResp.Body.Close()

	patchKBody, _ := json.Marshal(map[string]any{
		"budget_period":      "daily",
		"budget_limit_quota": 20,
	})
	pkReq, _ := http.NewRequest(http.MethodPatch, gw.URL+"/api/admin/api-keys/"+strconv.FormatUint(keyID, 10), bytes.NewReader(patchKBody))
	pkReq.Header.Set("Authorization", "Bearer "+adminTok)
	pkReq.Header.Set("Content-Type", "application/json")
	pkResp, _ := http.DefaultClient.Do(pkReq)
	_ = pkResp.Body.Close()

	kReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(chatLarge))
	kReq.Header.Set("Authorization", "Bearer "+rawKey)
	kReq.Header.Set("Content-Type", "application/json")
	kResp, err := http.DefaultClient.Do(kReq)
	if err != nil {
		t.Fatalf("key budget check failed: %v", err)
	}
	errBuf.Reset()
	_, _ = errBuf.ReadFrom(kResp.Body)
	_ = kResp.Body.Close()
	if kResp.StatusCode != http.StatusPaymentRequired || !strings.Contains(errBuf.String(), "KEY_BUDGET_EXCEEDED") {
		t.Fatalf("expected 402 KEY_BUDGET_EXCEEDED, got status=%d body=%s", kResp.StatusCode, errBuf.String())
	}

	// 6. Raise key budget to monthly 500,000 mq -> immediately allowed and returns 200.
	patchK2, _ := json.Marshal(map[string]any{
		"budget_period":      "monthly",
		"budget_limit_quota": 500_000,
	})
	pk2Req, _ := http.NewRequest(http.MethodPatch, gw.URL+"/api/admin/api-keys/"+strconv.FormatUint(keyID, 10), bytes.NewReader(patchK2))
	pk2Req.Header.Set("Authorization", "Bearer "+adminTok)
	pk2Req.Header.Set("Content-Type", "application/json")
	pk2Resp, _ := http.DefaultClient.Do(pk2Req)
	_ = pk2Resp.Body.Close()

	okReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(chatSmall))
	okReq.Header.Set("Authorization", "Bearer "+rawKey)
	okReq.Header.Set("Content-Type", "application/json")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil || okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after raising key budget, got resp=%+v err=%v", okResp, err)
	}
	_ = okResp.Body.Close()
}
