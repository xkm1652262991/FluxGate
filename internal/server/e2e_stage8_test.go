package server

import (
	"bufio"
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

func TestStage8MultiCloudChannelsAndModelCatalog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockUp := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-multicloud",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 6,
	})
	tsUp := httptest.NewServer(mockUp)
	defer tsUp.Close()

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

	// 0. Invalid provider_type must be rejected cleanly with HTTP 400.
	badReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/channels", strings.NewReader(`{
		"name":"bad-proto","provider_type":"unknown_proto","base_url":"http://127.0.0.1:19090","api_key":"sk-1","models":["gpt-4o"]
	}`))
	badReq.Header.Set("Authorization", "Bearer "+adminTok)
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("invalid provider request failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported provider_type, got %d", badResp.StatusCode)
	}

	// 1. Create 3 enterprise multi-cloud channels: Azure OpenAI, CMCC, Private vLLM.
	azureID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "微软云 Azure-东亚池",
		"vendor":        "azure",
		"region":        "eastasia",
		"api_version":   "2024-10-21",
		"provider_type": "azure_openai",
		"base_url":      tsUp.URL,
		"api_key":       "az-eastasia-secret",
		"models":        []string{"gpt-4o", "text-embedding-3-small"},
		"model_mapping": map[string]string{
			"gpt-4o":                 "gpt-4o-eastasia-deploy",
			"text-embedding-3-small": "embed-small-deploy",
		},
		"tier_groups": []string{"default"},
		"priority":    20,
		"weight":      100,
	})

	cmccID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "中国移动云-呼和浩特池",
		"vendor":        "cmcc",
		"region":        "呼和浩特池",
		"provider_type": "openai",
		"base_url":      tsUp.URL + "/v1",
		"api_key":       "cmcc-maas-secret",
		"models":        []string{"deepseek-r1", "qwen-max"},
		"model_mapping": map[string]string{
			"deepseek-r1": "DeepSeek-R1-Distill-671B",
			"qwen-max":    "Qwen2.5-Max-Prod",
		},
		"tier_groups": []string{"default"},
		"priority":    15,
		"weight":      100,
	})

	privID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "私有云 vLLM-深圳A100",
		"vendor":        "private",
		"region":        "深圳A100",
		"provider_type": "openai",
		"base_url":      tsUp.URL + "/v1/",
		"api_key":       "vllm-local-token",
		"models":        []string{"qwen2.5-72b-instruct"},
		"model_mapping": map[string]string{
			"qwen2.5-72b-instruct": "Qwen/Qwen2.5-72B-Instruct-AWQ",
		},
		"tier_groups": []string{"default"},
		"priority":    10,
		"weight":      100,
	})

	_, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "stage8-multicloud-key")

	// 2. Active health checks against Azure & CMCC channels.
	azTestReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/channels/%d/test", gw.URL, azureID), strings.NewReader(`{"model":"gpt-4o"}`))
	azTestReq.Header.Set("Authorization", "Bearer "+adminTok)
	azTestReq.Header.Set("Content-Type", "application/json")
	azTestResp, err := http.DefaultClient.Do(azTestReq)
	if err != nil || azTestResp.StatusCode != http.StatusOK {
		t.Fatalf("Azure channel test failed: resp=%+v err=%v", azTestResp, err)
	}
	var azTest domain.ChannelTestResult
	_ = json.NewDecoder(azTestResp.Body).Decode(&azTest)
	_ = azTestResp.Body.Close()
	if !azTest.Success || azTest.Vendor != "azure" || azTest.TestedModel != "gpt-4o-eastasia-deploy" || !strings.Contains(azTest.ProbeTarget, "/openai/deployments/gpt-4o-eastasia-deploy/chat/completions?api-version=2024-10-21") {
		t.Fatalf("unexpected Azure test result: %+v", azTest)
	}

	cmccTestReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/channels/%d/test", gw.URL, cmccID), nil)
	cmccTestReq.Header.Set("Authorization", "Bearer "+adminTok)
	cmccTestResp, err := http.DefaultClient.Do(cmccTestReq)
	if err != nil || cmccTestResp.StatusCode != http.StatusOK {
		t.Fatalf("CMCC channel test failed: resp=%+v err=%v", cmccTestResp, err)
	}
	var cmccTest domain.ChannelTestResult
	_ = json.NewDecoder(cmccTestResp.Body).Decode(&cmccTest)
	_ = cmccTestResp.Body.Close()
	if !cmccTest.Success || cmccTest.Vendor != "cmcc" || len(cmccTest.ModelsFound) == 0 {
		t.Fatalf("unexpected CMCC test result: %+v", cmccTest)
	}

	// 3. Upstream /v1/models discovery preview (apply=false) and apply (apply=true) on private vLLM channel.
	previewReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/channels/%d/fetch-models", gw.URL, privID), strings.NewReader(`{"apply":false}`))
	previewReq.Header.Set("Authorization", "Bearer "+adminTok)
	previewReq.Header.Set("Content-Type", "application/json")
	previewResp, err := http.DefaultClient.Do(previewReq)
	if err != nil || previewResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch-models preview failed: resp=%+v err=%v", previewResp, err)
	}
	var previewOut domain.ChannelModelsDiscoverResult
	_ = json.NewDecoder(previewResp.Body).Decode(&previewOut)
	_ = previewResp.Body.Close()
	if previewOut.Applied || len(previewOut.Models) < 10 || len(previewOut.AddedModels) == 0 {
		t.Fatalf("unexpected fetch-models preview: %+v", previewOut)
	}

	// Verify channel before apply still only has qwen2.5-72b-instruct.
	chBefore, err := app.ChannelRepo.GetByID(ctx, privID)
	if err != nil || len(chBefore.Models) != 1 {
		t.Fatalf("preview mutated models unexpectedly: ch=%+v err=%v", chBefore, err)
	}

	applyReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/channels/%d/fetch-models", gw.URL, privID), strings.NewReader(`{"apply":true}`))
	applyReq.Header.Set("Authorization", "Bearer "+adminTok)
	applyReq.Header.Set("Content-Type", "application/json")
	applyResp, err := http.DefaultClient.Do(applyReq)
	if err != nil || applyResp.StatusCode != http.StatusOK {
		t.Fatalf("fetch-models apply failed: resp=%+v err=%v", applyResp, err)
	}
	var applyOut domain.ChannelModelsDiscoverResult
	_ = json.NewDecoder(applyResp.Body).Decode(&applyOut)
	_ = applyResp.Body.Close()
	if !applyOut.Applied || len(applyOut.AddedModels) == 0 {
		t.Fatalf("expected apply=true to merge models, got %+v", applyOut)
	}

	// 4. Unified Model Catalog API checks (full, vendor=azure, bound=unbound).
	catReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/models", nil)
	catReq.Header.Set("Authorization", "Bearer "+adminTok)
	catResp, err := http.DefaultClient.Do(catReq)
	if err != nil || catResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/models failed: resp=%+v err=%v", catResp, err)
	}
	var catBody struct {
		Items   []domain.ModelCatalogItem `json:"items"`
		Summary map[string]int            `json:"summary"`
	}
	_ = json.NewDecoder(catResp.Body).Decode(&catBody)
	_ = catResp.Body.Close()
	if catBody.Summary["total_channels"] != 3 || catBody.Summary["total_models"] < 18 {
		t.Fatalf("unexpected model catalog summary: %+v", catBody.Summary)
	}
	var foundGPT4o *domain.ModelCatalogItem
	for i := range catBody.Items {
		if catBody.Items[i].Model == "gpt-4o" {
			foundGPT4o = &catBody.Items[i]
			break
		}
	}
	if foundGPT4o == nil || foundGPT4o.ChannelCount < 1 {
		t.Fatalf("expected gpt-4o with channel bindings in catalog: %+v", foundGPT4o)
	}
	var sawAzureBinding bool
	for _, b := range foundGPT4o.Bindings {
		if b.ChannelID == azureID {
			sawAzureBinding = true
			if b.Vendor != "azure" || b.Region != "eastasia" || !b.Mapped || b.UpstreamModel != "gpt-4o-eastasia-deploy" || b.BreakerState != "closed" {
				t.Fatalf("unexpected Azure binding metadata: %+v", b)
			}
		}
	}
	if !sawAzureBinding {
		t.Fatalf("expected Azure binding on gpt-4o, got %+v", foundGPT4o.Bindings)
	}

	azFilterReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/models?vendor=azure", nil)
	azFilterReq.Header.Set("Authorization", "Bearer "+adminTok)
	azFilterResp, err := http.DefaultClient.Do(azFilterReq)
	if err != nil || azFilterResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/models?vendor=azure failed: resp=%+v err=%v", azFilterResp, err)
	}
	var azFilterBody struct {
		Items []domain.ModelCatalogItem `json:"items"`
	}
	_ = json.NewDecoder(azFilterResp.Body).Decode(&azFilterBody)
	_ = azFilterResp.Body.Close()
	if len(azFilterBody.Items) != 2 {
		t.Fatalf("expected 2 models bound to Azure vendor, got %d", len(azFilterBody.Items))
	}

	// 5. Data-plane inference routing through Azure OpenAI channel: Chat (non-stream + SSE) & Embeddings.
	chatReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":"Hello Azure deployment"}]
	}`))
	chatReq.Header.Set("Authorization", "Bearer "+rawKey)
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp, err := http.DefaultClient.Do(chatReq)
	if err != nil || chatResp.StatusCode != http.StatusOK {
		t.Fatalf("Azure chat non-stream failed: resp=%+v err=%v", chatResp, err)
	}
	if gotProv := chatResp.Header.Get("X-FluxGate-Provider"); gotProv != "azure_openai" {
		t.Fatalf("expected X-FluxGate-Provider=azure_openai, got %q", gotProv)
	}
	_ = chatResp.Body.Close()

	streamReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"Stream Azure deployment"}]
	}`))
	streamReq.Header.Set("Authorization", "Bearer "+rawKey)
	streamReq.Header.Set("Content-Type", "application/json")
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil || streamResp.StatusCode != http.StatusOK {
		t.Fatalf("Azure chat stream failed: resp=%+v err=%v", streamResp, err)
	}
	scanner := bufio.NewScanner(streamResp.Body)
	sawDone := false
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "data: [DONE]" {
			sawDone = true
		}
	}
	_ = streamResp.Body.Close()
	if !sawDone {
		t.Fatalf("expected data: [DONE] in Azure SSE stream")
	}

	embReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/embeddings", strings.NewReader(`{
		"model":"text-embedding-3-small","input":"multi-cloud enterprise gateway"
	}`))
	embReq.Header.Set("Authorization", "Bearer "+rawKey)
	embReq.Header.Set("Content-Type", "application/json")
	embResp, err := http.DefaultClient.Do(embReq)
	if err != nil || embResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(embResp.Body)
		_ = embResp.Body.Close()
		t.Fatalf("Azure embeddings failed: status=%d body=%s err=%v", embResp.StatusCode, string(b), err)
	}
	_ = embResp.Body.Close()

	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}
	logs, err := app.LedgerRepo.ListUsageLogs(ctx, domain.UsageLogFilter{Limit: 10})
	if err != nil || len(logs) < 3 {
		t.Fatalf("expected >= 3 usage logs, got %d err=%v", len(logs), err)
	}
	var sawAzureLog bool
	for _, lg := range logs {
		if lg.ProviderType == "azure_openai" && lg.RequestedModel == "gpt-4o" && lg.ActualModel == "gpt-4o-eastasia-deploy" {
			sawAzureLog = true
			break
		}
	}
	if !sawAzureLog {
		t.Fatalf("expected audit log recording azure_openai mapped actual_model=gpt-4o-eastasia-deploy, got %+v", logs)
	}
}

func TestStage8SecretRevealAndRotate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
	chID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "azure-reveal-test",
		"vendor":        "azure",
		"provider_type": "azure_openai",
		"base_url":      "http://127.0.0.1:19090",
		"api_key":       "az-secret-plain-9988",
		"models":        []string{"gpt-4o"},
		"tier_groups":   []string{"default"},
	})
	keyID, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "revealable-key")

	// 1. Reveal upstream channel secret.
	revChReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/channels/%d/reveal-key", gw.URL, chID), nil)
	revChReq.Header.Set("Authorization", "Bearer "+adminTok)
	revChResp, err := http.DefaultClient.Do(revChReq)
	if err != nil || revChResp.StatusCode != http.StatusOK {
		t.Fatalf("reveal-key failed: resp=%+v err=%v", revChResp, err)
	}
	var chSecret struct {
		APIKey    string `json:"api_key"`
		MaskedKey string `json:"masked_key"`
	}
	_ = json.NewDecoder(revChResp.Body).Decode(&chSecret)
	_ = revChResp.Body.Close()
	if chSecret.APIKey != "az-secret-plain-9988" || chSecret.MaskedKey == "" {
		t.Fatalf("unexpected reveal-key output: %+v", chSecret)
	}

	// 2. Reveal newly issued tenant API key.
	revKeyReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/api-keys/%d/reveal", gw.URL, keyID), nil)
	revKeyReq.Header.Set("Authorization", "Bearer "+adminTok)
	revKeyResp, err := http.DefaultClient.Do(revKeyReq)
	if err != nil || revKeyResp.StatusCode != http.StatusOK {
		t.Fatalf("api-key reveal failed: resp=%+v err=%v", revKeyResp, err)
	}
	var keySecret struct {
		RawKey string `json:"raw_key"`
	}
	_ = json.NewDecoder(revKeyResp.Body).Decode(&keySecret)
	_ = revKeyResp.Body.Close()
	if keySecret.RawKey != rawKey {
		t.Fatalf("revealed raw_key=%q, want %q", keySecret.RawKey, rawKey)
	}

	// 3. Rotate API key: old key fails with 401, new key works with 200, and reveal returns new key.
	rotReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/api-keys/%d/rotate", gw.URL, keyID), nil)
	rotReq.Header.Set("Authorization", "Bearer "+adminTok)
	rotResp, err := http.DefaultClient.Do(rotReq)
	if err != nil || rotResp.StatusCode != http.StatusOK {
		t.Fatalf("api-key rotate failed: resp=%+v err=%v", rotResp, err)
	}
	var rotBody struct {
		RawKey string        `json:"raw_key"`
		APIKey domain.APIKey `json:"api_key"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&rotBody)
	_ = rotResp.Body.Close()
	if rotBody.RawKey == "" || rotBody.RawKey == rawKey || !rotBody.APIKey.CanReveal {
		t.Fatalf("unexpected rotate response: %+v", rotBody)
	}

	oldModelsReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1/models", nil)
	oldModelsReq.Header.Set("Authorization", "Bearer "+rawKey)
	oldModelsResp, err := http.DefaultClient.Do(oldModelsReq)
	if err != nil {
		t.Fatalf("old key call failed: %v", err)
	}
	_ = oldModelsResp.Body.Close()
	if oldModelsResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old key to return 401 after rotation, got %d", oldModelsResp.StatusCode)
	}

	newModelsReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1/models", nil)
	newModelsReq.Header.Set("Authorization", "Bearer "+rotBody.RawKey)
	newModelsResp, err := http.DefaultClient.Do(newModelsReq)
	if err != nil {
		t.Fatalf("new key call failed: %v", err)
	}
	_ = newModelsResp.Body.Close()
	if newModelsResp.StatusCode != http.StatusOK {
		t.Fatalf("expected rotated key to return 200, got %d", newModelsResp.StatusCode)
	}
}
