package adaptor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

const defaultAnthropicMaxTokens = 4096

// AnthropicAdaptor translates OpenAI chat completion requests/responses into Anthropic Messages format.
type AnthropicAdaptor struct{}

// NewAnthropicAdaptor constructs an Anthropic Messages protocol adaptor.
func NewAnthropicAdaptor() *AnthropicAdaptor {
	return &AnthropicAdaptor{}
}

func (a *AnthropicAdaptor) ProviderType() string {
	return "anthropic"
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	MaxTokens   int                `json:"max_tokens"`
	Stream      bool               `json:"stream,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	TopP        *float64           `json:"top_p,omitempty"`
}

type anthropicResponse struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Role       string `json:"role"`
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *AnthropicAdaptor) BuildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *ChatReqAlias) (*http.Request, string, error) {
	return a.buildRequest(ctx, ch, plainAPIKey, req)
}

type ChatReqAlias = domain.ChatCompletionRequest

func (a *AnthropicAdaptor) buildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *domain.ChatCompletionRequest) (*http.Request, string, error) {
	actualModel := ResolveModel(ch, req.Model)

	var sysParts []string
	msgs := make([]anthropicMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		if strings.EqualFold(m.Role, "system") {
			if strings.TrimSpace(m.Content) != "" {
				sysParts = append(sysParts, m.Content)
			}
			continue
		}
		role := m.Role
		if role != "assistant" {
			role = "user"
		}
		msgs = append(msgs, anthropicMessage{
			Role:    role,
			Content: m.Content,
		})
	}

	maxTokens := defaultAnthropicMaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}

	outReq := anthropicRequest{
		Model:       actualModel,
		System:      strings.Join(sysParts, "\n\n"),
		Messages:    msgs,
		MaxTokens:   maxTokens,
		Stream:      req.Stream,
		Temperature: req.Temperature,
		TopP:        req.TopP,
	}
	payload, err := json.Marshal(&outReq)
	if err != nil {
		return nil, "", fmt.Errorf("marshal anthropic request: %w", err)
	}

	endpoint := strings.TrimRight(ch.BaseURL, "/") + "/v1/messages"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", fmt.Errorf("build anthropic http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if strings.TrimSpace(plainAPIKey) != "" {
		httpReq.Header.Set("x-api-key", plainAPIKey)
	}
	return httpReq, actualModel, nil
}

func (a *AnthropicAdaptor) ParseNonStream(resp *http.Response) (*domain.ChatCompletionResponse, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read anthropic response: %w", err)
	}
	var raw anthropicResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode anthropic response: %w", err)
	}

	var text strings.Builder
	for _, block := range raw.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	finishReason := mapAnthropicStopReason(raw.StopReason)
	id := raw.ID
	if id == "" {
		id = "chatcmpl-" + idgen.NewUUIDv7()
	}

	return &domain.ChatCompletionResponse{
		ID:      id,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   raw.Model,
		Choices: []domain.ChatChoice{
			{
				Index: 0,
				Message: domain.ChatMessage{
					Role:    "assistant",
					Content: text.String(),
				},
				FinishReason: &finishReason,
			},
		},
		Usage: &domain.TokenUsage{
			PromptTokens:     raw.Usage.InputTokens,
			CompletionTokens: raw.Usage.OutputTokens,
			TotalTokens:      raw.Usage.InputTokens + raw.Usage.OutputTokens,
		},
	}, nil
}

type anthropicStreamEnvelope struct {
	Type    string `json:"type"`
	Message *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Delta *struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Usage *struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (a *AnthropicAdaptor) ParseStreamLine(line []byte, model string) (*domain.StreamChunkEvent, error) {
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

	var env anthropicStreamEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("decode anthropic sse event: %w", err)
	}

	now := time.Now().Unix()
	switch env.Type {
	case "message_start":
		chunkID := "chatcmpl-" + idgen.NewUUIDv7()
		chunkModel := model
		var usage *domain.TokenUsage
		if env.Message != nil {
			if env.Message.ID != "" {
				chunkID = env.Message.ID
			}
			if env.Message.Model != "" {
				chunkModel = env.Message.Model
			}
			if env.Message.Usage != nil {
				usage = &domain.TokenUsage{PromptTokens: env.Message.Usage.InputTokens}
			}
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   chunkModel,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{Role: "assistant"}},
				},
			},
			Usage: usage,
		}, nil

	case "content_block_delta":
		if env.Delta == nil || env.Delta.Type != "text_delta" || env.Delta.Text == "" {
			return nil, nil
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      "chatcmpl-" + idgen.NewUUIDv7(),
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{Content: env.Delta.Text}},
				},
			},
			DeltaText: env.Delta.Text,
		}, nil

	case "message_delta":
		var finishPtr *string
		if env.Delta != nil && env.Delta.StopReason != "" {
			mapped := mapAnthropicStopReason(env.Delta.StopReason)
			finishPtr = &mapped
		}
		var usage *domain.TokenUsage
		if env.Usage != nil {
			usage = &domain.TokenUsage{CompletionTokens: env.Usage.OutputTokens}
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      "chatcmpl-" + idgen.NewUUIDv7(),
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{}, FinishReason: finishPtr},
				},
			},
			Usage: usage,
		}, nil

	case "message_stop":
		return &domain.StreamChunkEvent{Done: true}, nil

	case "error":
		msg := "anthropic stream error"
		if env.Error != nil && env.Error.Message != "" {
			msg = env.Error.Message
		}
		return nil, fmt.Errorf("anthropic upstream stream error: %s", msg)

	default:
		// Ignore content_block_start, content_block_stop, ping.
		return nil, nil
	}
}

func mapAnthropicStopReason(reason string) string {
	switch reason {
	case "", "end_turn", "stop_sequence":
		return "stop"
	case "max_tokens":
		return "length"
	default:
		return reason
	}
}
