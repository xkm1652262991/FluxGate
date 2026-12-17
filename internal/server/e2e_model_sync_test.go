package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func doAdminJSON[T any](t *testing.T, method, url, adminTok string, payload any) (int, T) {
	t.Helper()
	var bodyReader *strings.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		bodyReader = strings.NewReader(string(b))
	} else {
		bodyReader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, url, err)
	}
	req.Header.Set("Authorization", "Bearer "+adminTok)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	var out T
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestModelDiscoveryPreviewDiffSyncAndPricingDefaults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Programmable multi-protocol upstream stub:
	// 1. OpenAI compatible (/v1/models) with custom header echo check
	// 2. Azure OpenAI (/openai/models)
	// 3. Anthropic paginated (/anthropic/v1/models with after_id)
	// 4. Ollama fallback (/ollama/api/tags while /ollama/v1/models returns 404)
	var sawTenantHeader string
	upstreamStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/models":
			if h := r.Header.Get("X-Tenant-Code"); h != "" {
				sawTenantHeader = h
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data": []map[string]string{
					{"id": "DeepSeek-R1-Distill-671B"},
					{"id": "custom-new-model-x"},
					{"id": "custom-new-model-y"},
				},
			})
		case r.URL.Path == "/openai/models":
			if r.Header.Get("api-key") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{
					{"id": "gpt-4o-2024-08-06"},
					{"id": "gpt-4o-mini"},
				},
			})
		case r.URL.Path == "/anthropic/v1/models":
			if r.Header.Get("x-api-key") == "" || r.Header.Get("anthropic-version") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("after_id") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data":     []map[string]string{{"id": "claude-3-5-sonnet"}, {"id": "claude-3-7-sonnet"}},
					"has_more": true,
					"last_id":  "claude-3-7-sonnet",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":     []map[string]string{{"id": "claude-3-5-haiku"}},
				"has_more": false,
				"last_id":  "claude-3-5-haiku",
			})
		case r.URL.Path == "/ollama/v1/models":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		case r.URL.Path == "/ollama/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]string{
					{"name": "qwen2.5:72b"},
					{"name": "bge-m3:latest"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstreamStub.Close()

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

	// 1. Create an external credential with custom header and probe its models directly.
	status, cred := doAdminJSON[domain.ProviderCredential](t, http.MethodPost, gw.URL+"/api/admin/credentials", adminTok, map[string]any{
		"name":          "移动云测试凭证",
		"vendor":        "cmcc",
		"provider_type": "openai",
		"base_url":      upstreamStub.URL,
		"api_key":       "sk-cmcc-test",
		"extra_headers": map[string]string{"X-Tenant-Code": "tenant-alpha"},
	})
	if status != http.StatusCreated || cred.ID == 0 {
		t.Fatalf("create credential failed: status=%d cred=%+v", status, cred)
	}

	status, credModels := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		fmt.Sprintf("%s/api/admin/credentials/%d/fetch-models", gw.URL, cred.ID),
		adminTok,
		map[string]any{},
	)
	if status != http.StatusOK || len(credModels.Models) != 3 || sawTenantHeader != "tenant-alpha" {
		t.Fatalf("credential fetch-models failed: status=%d header=%q res=%+v", status, sawTenantHeader, credModels)
	}

	// 2. Preview endpoint before channel creation: credential mode, Azure warning, Anthropic pagination, Ollama fallback.
	status, prevCred := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		gw.URL+"/api/admin/channels/fetch-models-preview",
		adminTok,
		map[string]any{
			"credential_id":  cred.ID,
			"current_models": []string{"deepseek-r1"},
			"model_mapping":  map[string]string{"deepseek-r1": "DeepSeek-R1-Distill-671B"},
		},
	)
	if status != http.StatusOK || len(prevCred.AddedModels) != 2 || len(prevCred.RemovedModels) != 0 {
		t.Fatalf("expected mapping-aware preview diff (+2/-0), got status=%d res=%+v", status, prevCred)
	}

	status, prevAzure := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		gw.URL+"/api/admin/channels/fetch-models-preview",
		adminTok,
		map[string]any{
			"vendor":        "azure",
			"provider_type": "azure_openai",
			"base_url":      upstreamStub.URL,
			"api_version":   "2024-10-21",
			"api_key":       "az-key-1",
		},
	)
	if status != http.StatusOK || len(prevAzure.Models) != 2 || !strings.Contains(prevAzure.Warning, "Deployment") {
		t.Fatalf("expected azure preview with Deployment warning, got status=%d res=%+v", status, prevAzure)
	}

	status, prevAnth := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		gw.URL+"/api/admin/channels/fetch-models-preview",
		adminTok,
		map[string]any{
			"vendor":        "anthropic",
			"provider_type": "anthropic",
			"base_url":      upstreamStub.URL + "/anthropic",
			"api_key":       "sk-ant-test",
		},
	)
	if status != http.StatusOK || len(prevAnth.Models) != 3 || !slices.Contains(prevAnth.Models, "claude-3-5-haiku") {
		t.Fatalf("expected paginated anthropic models (3 items), got status=%d res=%+v", status, prevAnth)
	}

	status, prevOllama := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		gw.URL+"/api/admin/channels/fetch-models-preview",
		adminTok,
		map[string]any{
			"vendor":        "private",
			"provider_type": "openai",
			"base_url":      upstreamStub.URL + "/ollama",
			"api_key":       "ollama-local",
		},
	)
	if status != http.StatusOK || len(prevOllama.Models) != 2 || !strings.Contains(prevOllama.ProbeTarget, "/api/tags") {
		t.Fatalf("expected ollama /api/tags fallback, got status=%d res=%+v", status, prevOllama)
	}

	// 3. Draft channel creation (status=2, empty models) and enable guard.
	status, draftCh := doAdminJSON[domain.Channel](t, http.MethodPost, gw.URL+"/api/admin/channels", adminTok, map[string]any{
		"name":          "草稿渠道",
		"credential_id": cred.ID,
		"models":        []string{},
		"status":        domain.ChannelStatusDisabled,
	})
	if status != http.StatusCreated || draftCh.ID == 0 || draftCh.Status != domain.ChannelStatusDisabled {
		t.Fatalf("expected draft channel creation to succeed, got status=%d ch=%+v", status, draftCh)
	}
	status, _ = doAdminJSON[map[string]any](t, http.MethodPatch, fmt.Sprintf("%s/api/admin/channels/%d", gw.URL, draftCh.ID), adminTok, map[string]any{
		"status": domain.ChannelStatusEnabled,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("expected enabling empty-model draft channel to return 400, got %d", status)
	}

	// 4. Diff-aware selective sync (merge with mapping + auto_create_pricings) and replace cleanup.
	syncChID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "移动云主通道",
		"credential_id": cred.ID,
		"models":        []string{"deepseek-r1", "legacy-removed-model"},
		"model_mapping": map[string]string{"deepseek-r1": "DeepSeek-R1-Distill-671B"},
		"tier_groups":   []string{"default"},
	})

	status, diffPreview := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		fmt.Sprintf("%s/api/admin/channels/%d/fetch-models", gw.URL, syncChID),
		adminTok,
		map[string]any{"apply": false},
	)
	if status != http.StatusOK ||
		!slices.Equal(diffPreview.RemovedModels, []string{"legacy-removed-model"}) ||
		!slices.Contains(diffPreview.AddedModels, "custom-new-model-x") ||
		slices.Contains(diffPreview.AddedModels, "DeepSeek-R1-Distill-671B") ||
		!slices.Contains(diffPreview.UnpricedModels, "custom-new-model-x") {
		t.Fatalf("unexpected diff preview: status=%d res=%+v", status, diffPreview)
	}

	status, mergeOut := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		fmt.Sprintf("%s/api/admin/channels/%d/fetch-models", gw.URL, syncChID),
		adminTok,
		map[string]any{
			"apply":                   true,
			"mode":                    "merge",
			"selected_models":         []string{"custom-new-model-x"},
			"model_mapping_additions": map[string]string{"std-y": "custom-new-model-y"},
			"auto_create_pricings":    true,
		},
	)
	if status != http.StatusOK || !mergeOut.Applied || len(mergeOut.UnpricedModels) != 0 {
		t.Fatalf("selective merge with auto_create_pricings failed: status=%d res=%+v", status, mergeOut)
	}
	updatedCh, err := app.ChannelRepo.GetByID(ctx, syncChID)
	if err != nil || updatedCh == nil {
		t.Fatalf("load updated channel failed: %v", err)
	}
	if !slices.Contains(updatedCh.Models, "custom-new-model-x") ||
		!slices.Contains(updatedCh.Models, "std-y") ||
		slices.Contains(updatedCh.Models, "custom-new-model-y") ||
		updatedCh.ModelMapping["std-y"] != "custom-new-model-y" {
		t.Fatalf("unexpected merged channel state: models=%v mapping=%v", updatedCh.Models, updatedCh.ModelMapping)
	}

	// Replace mode drops legacy-removed-model cleanly.
	status, replaceOut := doAdminJSON[domain.ChannelModelsDiscoverResult](
		t,
		http.MethodPost,
		fmt.Sprintf("%s/api/admin/channels/%d/fetch-models", gw.URL, syncChID),
		adminTok,
		map[string]any{
			"apply":           true,
			"mode":            "replace",
			"selected_models": []string{"deepseek-r1", "custom-new-model-x"},
		},
	)
	if status != http.StatusOK || !replaceOut.Applied || len(replaceOut.SyncedModels) != 2 || slices.Contains(replaceOut.SyncedModels, "legacy-removed-model") {
		t.Fatalf("replace sync failed: status=%d res=%+v", status, replaceOut)
	}

	// 5. Standalone ensure-defaults pricing endpoint is idempotent and infers model types.
	status, ensureRes := doAdminJSON[struct {
		Created      []domain.ModelPricing `json:"created"`
		CreatedCount int                   `json:"created_count"`
	}](t, http.MethodPost, gw.URL+"/api/admin/pricings/ensure-defaults", adminTok, map[string]any{
		"models": []string{"my-custom-embed-v1", "my-custom-chat-v1"},
	})
	if status != http.StatusOK || ensureRes.CreatedCount != 2 {
		t.Fatalf("ensure-defaults failed: status=%d res=%+v", status, ensureRes)
	}
	var sawEmbed bool
	for _, p := range ensureRes.Created {
		if p.Model == "my-custom-embed-v1" && p.ModelType == "embedding" {
			sawEmbed = true
		}
	}
	if !sawEmbed {
		t.Fatalf("expected my-custom-embed-v1 to be inferred as embedding, got %+v", ensureRes.Created)
	}

	// Second call must be idempotent (0 newly created).
	status, ensureRes2 := doAdminJSON[struct {
		CreatedCount int `json:"created_count"`
	}](t, http.MethodPost, gw.URL+"/api/admin/pricings/ensure-defaults", adminTok, map[string]any{
		"models": []string{"my-custom-embed-v1", "my-custom-chat-v1"},
	})
	if status != http.StatusOK || ensureRes2.CreatedCount != 0 {
		t.Fatalf("expected idempotent ensure-defaults (0 created), got status=%d res=%+v", status, ensureRes2)
	}
}
