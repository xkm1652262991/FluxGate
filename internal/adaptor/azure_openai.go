package adaptor

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/xukunming/fluxgate/internal/domain"
)

const DefaultAzureAPIVersion = "2024-10-21"

// AzureOpenAIAdaptor translates OpenAI chat completion requests to Azure OpenAI deployment endpoints
// using `/openai/deployments/{deployment}/chat/completions?api-version=...` and `api-key` authentication.
type AzureOpenAIAdaptor struct {
	*OpenAIAdaptor
}

// NewAzureOpenAIAdaptor constructs an Azure OpenAI deployment protocol adaptor.
func NewAzureOpenAIAdaptor() *AzureOpenAIAdaptor {
	return &AzureOpenAIAdaptor{
		OpenAIAdaptor: NewOpenAIAdaptor("azure_openai"),
	}
}

func (a *AzureOpenAIAdaptor) BuildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *domain.ChatCompletionRequest) (*http.Request, string, error) {
	baseReq, actualModel, err := a.OpenAIAdaptor.BuildRequest(ctx, ch, "", req)
	if err != nil {
		return nil, "", err
	}
	targetURL := BuildUpstreamURL(ch, actualModel, "/v1/chat/completions")
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, baseReq.Body)
	if err != nil {
		return nil, "", fmt.Errorf("build azure openai http request: %w", err)
	}
	upReq.GetBody = baseReq.GetBody
	upReq.ContentLength = baseReq.ContentLength
	for k, vals := range baseReq.Header {
		if strings.EqualFold(k, "Authorization") {
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	ApplyUpstreamAuth(upReq, ch, plainAPIKey)
	return upReq, actualModel, nil
}

// NormalizeBaseURL trims trailing slashes and collapses redundant `/v1` when endpointSuffix already starts with `/v1/`.
func NormalizeBaseURL(rawBaseURL, endpointSuffix string) string {
	base := strings.TrimRight(strings.TrimSpace(rawBaseURL), "/")
	if strings.HasSuffix(base, "/v1") && (strings.HasPrefix(endpointSuffix, "/v1/") || endpointSuffix == "/v1") {
		base = strings.TrimSuffix(base, "/v1")
	}
	return base
}

// BuildUpstreamURL builds the final upstream endpoint URL across OpenAI/compatible, Anthropic, and Azure OpenAI channels.
func BuildUpstreamURL(ch *domain.Channel, actualModel, endpointSuffix string) string {
	if ch == nil {
		return endpointSuffix
	}
	if !strings.HasPrefix(endpointSuffix, "/") {
		endpointSuffix = "/" + endpointSuffix
	}
	if strings.EqualFold(strings.TrimSpace(ch.ProviderType), "azure_openai") {
		base := strings.TrimRight(strings.TrimSpace(ch.BaseURL), "/")
		base = strings.TrimSuffix(base, "/v1")
		apiVer := strings.TrimSpace(ch.APIVersion)
		if apiVer == "" {
			apiVer = DefaultAzureAPIVersion
		}
		if endpointSuffix == "/v1/models" {
			return fmt.Sprintf("%s/openai/models?api-version=%s", base, url.QueryEscape(apiVer))
		}
		if endpointSuffix == "/v1/responses" {
			return fmt.Sprintf("%s/openai/responses?api-version=%s", base, url.QueryEscape(apiVer))
		}
		opPath := strings.TrimPrefix(endpointSuffix, "/v1")
		if opPath == "" {
			opPath = "/chat/completions"
		}
		deployment := strings.TrimSpace(actualModel)
		if deployment == "" {
			deployment = "default"
		}
		return fmt.Sprintf("%s/openai/deployments/%s%s?api-version=%s",
			base,
			url.PathEscape(deployment),
			opPath,
			url.QueryEscape(apiVer),
		)
	}
	return NormalizeBaseURL(ch.BaseURL, endpointSuffix) + endpointSuffix
}

// ApplyUpstreamAuth sets vendor-appropriate authentication headers and custom headers on an outgoing upstream HTTP request.
func ApplyUpstreamAuth(req *http.Request, ch *domain.Channel, plainAPIKey string) {
	if req == nil || ch == nil {
		return
	}
	for k, v := range ch.ExtraHeaders {
		hk := strings.TrimSpace(k)
		hv := strings.TrimSpace(v)
		if hk == "" || hv == "" || strings.EqualFold(hk, "Host") || strings.EqualFold(hk, "Content-Length") {
			continue
		}
		req.Header.Set(hk, hv)
	}
	key := strings.TrimSpace(plainAPIKey)
	switch strings.ToLower(strings.TrimSpace(ch.ProviderType)) {
	case "azure_openai":
		req.Header.Del("Authorization")
		if key != "" {
			req.Header.Set("api-key", key)
		}
	case "anthropic":
		req.Header.Del("Authorization")
		req.Header.Set("anthropic-version", "2023-06-01")
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
	default:
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
}
