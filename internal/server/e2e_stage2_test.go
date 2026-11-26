package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage2EndToEndProxyFailoverAndHotInvalidation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Start two programmable mock upstreams:
	// mock1 = high-priority OpenAI channel
	// mock2 = backup Anthropic channel (/v1/messages)
	mock1 := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-openai",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 6,
	})
	tsMock1 := httptest.NewServer(mock1)
	defer tsMock1.Close()

	mock2 := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-anthropic",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 5,
	})
	tsMock2 := httptest.NewServer(mock2)
	defer tsMock2.Close()

	// 2. Start FluxGate in embedded mode
	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	// 3. Admin Login
	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)

	// 4. Register Primary OpenAI Channel (priority 10) & Backup Anthropic Channel (priority 5)
	ch1ID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "primary-openai",
		"provider_type": "openai",
		"base_url":      tsMock1.URL,
		"api_key":       "sk-up-openai-1",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
		"priority":      10,
		"weight":        100,
	})
	ch2ID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "backup-anthropic",
		"provider_type": "anthropic",
		"base_url":      tsMock2.URL,
		"api_key":       "sk-up-anthropic-2",
		"models":        []string{"gpt-4o"},
		"model_mapping": map[string]string{"gpt-4o": "claude-3-5-sonnet-latest"},
		"tier_groups":   []string{"default"},
		"priority":      5,
		"weight":        100,
	})

	// 5. Create API Key under Default Workspace (tenant_id = 1)
	keyID, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "e2e-test-key")

	// 6. Check GET /v1/models
	modelsReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+rawKey)
	modelsResp, err := http.DefaultClient.Do(modelsReq)
	if err != nil || modelsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/models failed: resp=%+v err=%v", modelsResp, err)
	}
	var modelsBody struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(modelsResp.Body).Decode(&modelsBody)
	_ = modelsResp.Body.Close()
	if len(modelsBody.Data) != 1 || modelsBody.Data[0].ID != "gpt-4o" {
		t.Fatalf("unexpected /v1/models response: %+v", modelsBody)
	}

	// 7. Non-streaming completion via Primary OpenAI Channel
	nonStreamReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"Hello FluxGate"}]}`))
	nonStreamReq.Header.Set("Authorization", "Bearer "+rawKey)
	nonStreamReq.Header.Set("Content-Type", "application/json")
	nsResp, err := http.DefaultClient.Do(nonStreamReq)
	if err != nil {
		t.Fatalf("non-stream chat failed: %v", err)
	}
	defer nsResp.Body.Close()
	if nsResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(nsResp.Body)
		t.Fatalf("non-stream status=%d body=%s", nsResp.StatusCode, string(b))
	}
	if gotCh := nsResp.Header.Get("X-FluxGate-Channel-Id"); gotCh != fmt.Sprintf("%d", ch1ID) {
		t.Fatalf("expected primary channel %d, got %q", ch1ID, gotCh)
	}

	// 8. Inject 100% 503 failure on Mock1 -> verify transparent heterogeneous failover to Anthropic Mock2 on SSE stream!
	p := mock1.Profile()
	p.Rate503 = 1.0
	mock1.SetProfile(p)

	streamReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Trigger failover stream"}]}`))
	streamReq.Header.Set("Authorization", "Bearer "+rawKey)
	streamReq.Header.Set("Content-Type", "application/json")
	sResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatalf("stream failover request failed: %v", err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sResp.Body)
		t.Fatalf("expected failover 200 OK, got %d body=%s", sResp.StatusCode, string(b))
	}
	if gotCh := sResp.Header.Get("X-FluxGate-Channel-Id"); gotCh != fmt.Sprintf("%d", ch2ID) {
		t.Fatalf("expected failover to backup anthropic channel %d, got %q", ch2ID, gotCh)
	}

	scanner := bufio.NewScanner(sResp.Body)
	var content strings.Builder
	var sawUsage, sawDone bool
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			sawDone = true
			break
		}
		var chunk domain.ChatStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("decode stream chunk %q: %v", payload, err)
		}
		for _, c := range chunk.Choices {
			content.WriteString(c.Delta.Content)
		}
		if chunk.Usage != nil && chunk.Usage.CompletionTokens == 5 && chunk.Usage.TotalTokens > 5 {
			sawUsage = true
		}
	}
	if !sawDone || !sawUsage || content.String() == "" {
		t.Fatalf("unexpected failover SSE output: content=%q sawUsage=%v sawDone=%v", content.String(), sawUsage, sawDone)
	}

	// 9. Flush async billing pipeline and verify audit logs recorded retry_count == 1 and cost_quota > 0
	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}
	logs := mustGetLogs(t, gw.URL, adminTok)
	if len(logs) != 2 {
		t.Fatalf("expected 2 usage logs, got %d", len(logs))
	}
	// Newest log first
	if logs[0].ChannelID != ch2ID || logs[0].RetryCount != 1 || logs[0].CostQuota <= 0 || logs[0].FinishStatus != "ok" {
		t.Fatalf("unexpected failover audit log: %+v", logs[0])
	}

	// 10. Hot-disable API key via control plane -> verify immediate 401
	patchBody := `{"status":2}`
	patchReq, _ := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/admin/api-keys/%d", gw.URL, keyID), strings.NewReader(patchBody))
	patchReq.Header.Set("Authorization", "Bearer "+adminTok)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH api-key failed: resp=%+v err=%v", patchResp, err)
	}
	_ = patchResp.Body.Close()

	blockedReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"blocked"}]}`))
	blockedReq.Header.Set("Authorization", "Bearer "+rawKey)
	blockedReq.Header.Set("Content-Type", "application/json")
	bResp, err := http.DefaultClient.Do(blockedReq)
	if err != nil {
		t.Fatalf("blocked request failed: %v", err)
	}
	_ = bResp.Body.Close()
	if bResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 immediately after key disable, got %d", bResp.StatusCode)
	}
}

func mustAdminLogin(t *testing.T, baseURL, user, pass string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	resp, err := http.Post(baseURL+"/api/admin/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Token
}

func mustCreateChannel(t *testing.T, baseURL, token string, payload map[string]any) uint64 {
	t.Helper()
	b, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/admin/channels", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create channel failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create channel status=%d body=%s", resp.StatusCode, string(raw))
	}
	var ch domain.Channel
	_ = json.NewDecoder(resp.Body).Decode(&ch)
	return ch.ID
}

func mustCreateAPIKey(t *testing.T, baseURL, token string, tenantID uint64, name string) (uint64, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"tenant_id": tenantID, "name": name})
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

func mustGetLogs(t *testing.T, baseURL, token string) []domain.UsageLog {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/admin/logs?limit=20", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get logs failed: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Items []domain.UsageLog `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Items
}
