package adaptor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/xukunming/fluxgate/internal/domain"
)

// OpenAIAdaptor implements domain.Adaptor for OpenAI-compatible and Mock upstreams.
type OpenAIAdaptor struct {
	providerType string
}

// NewOpenAIAdaptor constructs an OpenAI-compatible protocol adaptor under providerType ("openai" or "mock").
func NewOpenAIAdaptor(providerType string) *OpenAIAdaptor {
	if providerType == "" {
		providerType = "openai"
	}
	return &OpenAIAdaptor{providerType: providerType}
}

func (a *OpenAIAdaptor) ProviderType() string {
	return a.providerType
}

func (a *OpenAIAdaptor) BuildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *domain.ChatCompletionRequest) (*http.Request, string, error) {
	actualModel := ResolveModel(ch, req.Model)

	outbound := *req
	outbound.Model = actualModel
	if outbound.Stream {
		// Ensure OpenAI-compatible upstreams include token usage on the trailing SSE chunk.
		outbound.StreamOptions = &domain.StreamOptions{IncludeUsage: true}
	}

	payload, err := json.Marshal(&outbound)
	if err != nil {
		return nil, "", fmt.Errorf("marshal openai request: %w", err)
	}

	endpoint := strings.TrimRight(ch.BaseURL, "/") + "/v1/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", fmt.Errorf("build openai http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(plainAPIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+plainAPIKey)
	}
	return httpReq, actualModel, nil
}

func (a *OpenAIAdaptor) ParseNonStream(resp *http.Response) (*domain.ChatCompletionResponse, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read openai response body: %w", err)
	}
	var out domain.ChatCompletionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode openai response json: %w", err)
	}
	return &out, nil
}

func (a *OpenAIAdaptor) ParseStreamLine(line []byte, model string) (*domain.StreamChunkEvent, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] == ':' || bytes.HasPrefix(trimmed, []byte("event:")) {
		return nil, nil
	}
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return nil, nil
	}

	data := bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte("data:")))
	if len(data) == 0 {
		return nil, nil
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		return &domain.StreamChunkEvent{Done: true}, nil
	}

	var chunk domain.ChatStreamChunk
	if err := json.Unmarshal(data, &chunk); err != nil {
		return nil, fmt.Errorf("decode openai sse chunk: %w", err)
	}
	if chunk.Model == "" {
		chunk.Model = model
	}

	var deltaText strings.Builder
	for _, c := range chunk.Choices {
		deltaText.WriteString(c.Delta.Content)
		deltaText.WriteString(c.Delta.ReasoningContent)
		for _, tc := range c.Delta.ToolCalls {
			deltaText.WriteString(tc.Function.Name)
			deltaText.WriteString(tc.Function.Arguments)
		}
	}

	return &domain.StreamChunkEvent{
		Chunk:     &chunk,
		DeltaText: deltaText.String(),
		Usage:     chunk.Usage,
	}, nil
}
