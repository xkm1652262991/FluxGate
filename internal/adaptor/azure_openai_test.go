package adaptor

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestAzureOpenAIAdaptorBuildAndParse(t *testing.T) {
	reg := NewRegistry()
	adp, err := reg.Get("azure_openai")
	if err != nil {
		t.Fatalf("registry Get azure_openai failed: %v", err)
	}

	ch := &domain.Channel{
		Name:         "azure-eastasia",
		Vendor:       domain.VendorAzure,
		Region:       "eastasia",
		APIVersion:   "2024-10-21",
		ProviderType: "azure_openai",
		BaseURL:      "https://contoso.openai.azure.com/",
		ModelMapping: map[string]string{"gpt-4o": "gpt-4o-eastasia-deploy"},
	}
	req := &domain.ChatCompletionRequest{
		Model:    "gpt-4o",
		Stream:   true,
		Messages: []domain.ChatMessage{{Role: "user", Content: "hello azure"}},
	}

	httpReq, actualModel, err := adp.BuildRequest(context.Background(), ch, "az-secret-123", req)
	if err != nil {
		t.Fatalf("Azure BuildRequest failed: %v", err)
	}
	if actualModel != "gpt-4o-eastasia-deploy" {
		t.Fatalf("actualModel=%q, want gpt-4o-eastasia-deploy", actualModel)
	}
	wantURL := "https://contoso.openai.azure.com/openai/deployments/gpt-4o-eastasia-deploy/chat/completions?api-version=2024-10-21"
	if httpReq.URL.String() != wantURL {
		t.Fatalf("URL=%q, want %q", httpReq.URL.String(), wantURL)
	}
	if got := httpReq.Header.Get("api-key"); got != "az-secret-123" {
		t.Fatalf("api-key=%q, want az-secret-123", got)
	}
	if got := httpReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("unexpected Authorization header on azure_openai request: %q", got)
	}

	var sent domain.ChatCompletionRequest
	if err := json.NewDecoder(httpReq.Body).Decode(&sent); err != nil {
		t.Fatalf("decode sent body failed: %v", err)
	}
	if sent.Model != "gpt-4o-eastasia-deploy" {
		t.Fatalf("sent.Model=%q, want gpt-4o-eastasia-deploy", sent.Model)
	}
	if sent.StreamOptions == nil || !sent.StreamOptions.IncludeUsage {
		t.Fatalf("expected StreamOptions.IncludeUsage=true on azure stream")
	}

	// Verify helper URL builders across multimodal and model discovery paths.
	if got := BuildUpstreamURL(ch, "text-embedding-3-small", "/v1/embeddings"); got != "https://contoso.openai.azure.com/openai/deployments/text-embedding-3-small/embeddings?api-version=2024-10-21" {
		t.Fatalf("unexpected Azure embeddings URL %q", got)
	}
	if got := BuildUpstreamURL(ch, "", "/v1/models"); got != "https://contoso.openai.azure.com/openai/models?api-version=2024-10-21" {
		t.Fatalf("unexpected Azure models URL %q", got)
	}

	// Private vLLM / CMCC base URLs ending with /v1 should not double-prefix /v1/v1.
	vllm := &domain.Channel{
		ProviderType: "openai",
		Vendor:       domain.VendorPrivate,
		BaseURL:      "http://10.0.1.8:8000/v1/",
	}
	if got := BuildUpstreamURL(vllm, "qwen2.5-72b-instruct", "/v1/embeddings"); got != "http://10.0.1.8:8000/v1/embeddings" {
		t.Fatalf("unexpected vLLM embeddings URL %q", got)
	}
	dummyReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/test", nil)
	ApplyUpstreamAuth(dummyReq, vllm, "vllm-token")
	if got := dummyReq.Header.Get("Authorization"); got != "Bearer vllm-token" {
		t.Fatalf("unexpected Authorization %q", got)
	}
}
