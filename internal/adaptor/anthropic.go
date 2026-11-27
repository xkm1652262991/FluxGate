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

// AnthropicAdaptor translates OpenAI chat completion requests/responses into Anthropic Messages format,
// supporting multimodal images, thinking deltas, and bidirectional tool_calls/tool_use translation.
type AnthropicAdaptor struct{}

// NewAnthropicAdaptor constructs an Anthropic Messages protocol adaptor.
func NewAnthropicAdaptor() *AnthropicAdaptor {
	return &AnthropicAdaptor{}
}

func (a *AnthropicAdaptor) ProviderType() string {
	return "anthropic"
}

type anthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

type anthropicContent struct {
	Type      string                `json:"type"`
	Text      string                `json:"text,omitempty"`
	Thinking  string                `json:"thinking,omitempty"`
	Source    *anthropicImageSource `json:"source,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     any                   `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   string                `json:"content,omitempty"`
}

type anthropicMessage struct {
	Role    string             `json:"role"`
	Content []anthropicContent `json:"content"`
}

type anthropicTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema"`
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	MaxTokens   int                `json:"max_tokens"`
	Stream      bool               `json:"stream,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	TopP        *float64           `json:"top_p,omitempty"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	ToolChoice  any                `json:"tool_choice,omitempty"`
}

type anthropicUsage struct {
	InputTokens          int `json:"input_tokens"`
	OutputTokens         int `json:"output_tokens"`
	CacheReadInputTokens int `json:"cache_read_input_tokens,omitempty"`
}

type anthropicResponse struct {
	ID         string             `json:"id"`
	Type       string             `json:"type"`
	Role       string             `json:"role"`
	Model      string             `json:"model"`
	StopReason string             `json:"stop_reason"`
	Content    []anthropicContent `json:"content"`
	Usage      anthropicUsage     `json:"usage"`
}

func (a *AnthropicAdaptor) BuildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *domain.ChatCompletionRequest) (*http.Request, string, error) {
	actualModel := ResolveModel(ch, req.Model)

	var sysParts []string
	msgs := make([]anthropicMessage, 0, len(req.Messages))
	appendMsg := func(role string, blocks []anthropicContent) {
		if len(blocks) == 0 {
			return
		}
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == role {
			msgs[len(msgs)-1].Content = append(msgs[len(msgs)-1].Content, blocks...)
			return
		}
		msgs = append(msgs, anthropicMessage{Role: role, Content: blocks})
	}

	for _, m := range req.Messages {
		if strings.EqualFold(m.Role, "system") {
			if strings.TrimSpace(m.Content) != "" {
				sysParts = append(sysParts, m.Content)
			}
			continue
		}
		if strings.EqualFold(m.Role, "tool") {
			appendMsg("user", []anthropicContent{{
				Type:      "tool_result",
				ToolUseID: m.ToolCallID,
				Content:   m.Content,
			}})
			continue
		}

		role := "user"
		if strings.EqualFold(m.Role, "assistant") {
			role = "assistant"
		}

		var blocks []anthropicContent
		if len(m.ContentParts) > 0 {
			for _, part := range m.ContentParts {
				switch part.Type {
				case "text":
					if part.Text != "" {
						blocks = append(blocks, anthropicContent{Type: "text", Text: part.Text})
					}
				case "image_url":
					if part.ImageURL != nil && part.ImageURL.URL != "" {
						blocks = append(blocks, anthropicContent{
							Type:   "image",
							Source: parseAnthropicImageSource(part.ImageURL.URL),
						})
					}
				}
			}
		} else if m.Content != "" || len(m.ToolCalls) == 0 {
			blocks = append(blocks, anthropicContent{Type: "text", Text: m.Content})
		}

		for _, tc := range m.ToolCalls {
			inputObj := map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				_ = json.Unmarshal([]byte(tc.Function.Arguments), &inputObj)
			}
			blocks = append(blocks, anthropicContent{
				Type:  "tool_use",
				ID:    tc.ID,
				Name:  tc.Function.Name,
				Input: inputObj,
			})
		}
		appendMsg(role, blocks)
	}

	claudeTools := make([]anthropicTool, 0, len(req.Tools))
	for _, t := range req.Tools {
		schema := t.Function.Parameters
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		claudeTools = append(claudeTools, anthropicTool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			InputSchema: schema,
		})
	}

	var toolChoice any
	if len(claudeTools) > 0 {
		tc := struct {
			Type string `json:"type"`
			Name string `json:"name,omitempty"`
		}{Type: "auto"}
		switch v := req.ToolChoice.(type) {
		case string:
			switch strings.ToLower(v) {
			case "required", "any":
				tc.Type = "any"
			case "auto":
				tc.Type = "auto"
			}
		case map[string]any:
			if fn, ok := v["function"].(map[string]any); ok {
				if fnName, ok := fn["name"].(string); ok && fnName != "" {
					tc.Type = "tool"
					tc.Name = fnName
				}
			}
		}
		toolChoice = tc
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
		Tools:       claudeTools,
		ToolChoice:  toolChoice,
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

func parseAnthropicImageSource(rawURL string) *anthropicImageSource {
	if strings.HasPrefix(rawURL, "data:") {
		trimmed := strings.TrimPrefix(rawURL, "data:")
		if meta, data, ok := strings.Cut(trimmed, ","); ok {
			mimeType := strings.TrimSuffix(meta, ";base64")
			if mimeType == "" {
				mimeType = "image/png"
			}
			return &anthropicImageSource{
				Type:      "base64",
				MediaType: mimeType,
				Data:      data,
			}
		}
	}
	return &anthropicImageSource{
		Type: "url",
		URL:  rawURL,
	}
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

	var text, reasoning strings.Builder
	var toolCalls []domain.ToolCall
	for _, block := range raw.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			if block.Thinking != "" {
				reasoning.WriteString(block.Thinking)
			} else {
				reasoning.WriteString(block.Text)
			}
		case "tool_use":
			argsB, _ := json.Marshal(block.Input)
			idx := len(toolCalls)
			toolCalls = append(toolCalls, domain.ToolCall{
				Index: &idx,
				ID:    block.ID,
				Type:  "function",
				Function: domain.FunctionCall{
					Name:      block.Name,
					Arguments: string(argsB),
				},
			})
		}
	}
	finishReason := mapAnthropicStopReason(raw.StopReason)
	id := raw.ID
	if id == "" {
		id = "chatcmpl-" + idgen.NewUUIDv7()
	}

	var details *domain.PromptTokensDetails
	if raw.Usage.CacheReadInputTokens > 0 {
		details = &domain.PromptTokensDetails{CachedTokens: raw.Usage.CacheReadInputTokens}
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
					Role:             "assistant",
					Content:          text.String(),
					ReasoningContent: reasoning.String(),
					ToolCalls:        toolCalls,
				},
				FinishReason: &finishReason,
			},
		},
		Usage: &domain.TokenUsage{
			PromptTokens:        raw.Usage.InputTokens,
			CompletionTokens:    raw.Usage.OutputTokens,
			TotalTokens:         raw.Usage.InputTokens + raw.Usage.OutputTokens,
			PromptTokensDetails: details,
		},
	}, nil
}

type anthropicStreamEnvelope struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		ID    string          `json:"id"`
		Model string          `json:"model"`
		Usage *anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock *anthropicContent `json:"content_block"`
	Delta        *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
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
				var details *domain.PromptTokensDetails
				if env.Message.Usage.CacheReadInputTokens > 0 {
					details = &domain.PromptTokensDetails{CachedTokens: env.Message.Usage.CacheReadInputTokens}
				}
				usage = &domain.TokenUsage{
					PromptTokens:        env.Message.Usage.InputTokens,
					PromptTokensDetails: details,
				}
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

	case "content_block_start":
		if env.ContentBlock == nil {
			return nil, nil
		}
		if env.ContentBlock.Type == "tool_use" {
			idx := env.Index
			return &domain.StreamChunkEvent{
				Chunk: &domain.ChatStreamChunk{
					ID:      "chatcmpl-" + idgen.NewUUIDv7(),
					Object:  "chat.completion.chunk",
					Created: now,
					Model:   model,
					Choices: []domain.ChatStreamChoice{
						{
							Index: 0,
							Delta: domain.ChatStreamDelta{
								ToolCalls: []domain.ToolCall{{
									Index: &idx,
									ID:    env.ContentBlock.ID,
									Type:  "function",
									Function: domain.FunctionCall{
										Name:      env.ContentBlock.Name,
										Arguments: "",
									},
								}},
							},
						},
					},
				},
				DeltaText: env.ContentBlock.Name,
			}, nil
		}
		if env.ContentBlock.Type == "text" && env.ContentBlock.Text != "" {
			return &domain.StreamChunkEvent{
				Chunk: &domain.ChatStreamChunk{
					ID:      "chatcmpl-" + idgen.NewUUIDv7(),
					Object:  "chat.completion.chunk",
					Created: now,
					Model:   model,
					Choices: []domain.ChatStreamChoice{
						{Index: 0, Delta: domain.ChatStreamDelta{Content: env.ContentBlock.Text}},
					},
				},
				DeltaText: env.ContentBlock.Text,
			}, nil
		}
		return nil, nil

	case "content_block_delta":
		if env.Delta == nil {
			return nil, nil
		}
		switch env.Delta.Type {
		case "text_delta":
			if env.Delta.Text == "" {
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
		case "thinking_delta":
			thinking := env.Delta.Thinking
			if thinking == "" {
				thinking = env.Delta.Text
			}
			if thinking == "" {
				return nil, nil
			}
			return &domain.StreamChunkEvent{
				Chunk: &domain.ChatStreamChunk{
					ID:      "chatcmpl-" + idgen.NewUUIDv7(),
					Object:  "chat.completion.chunk",
					Created: now,
					Model:   model,
					Choices: []domain.ChatStreamChoice{
						{Index: 0, Delta: domain.ChatStreamDelta{ReasoningContent: thinking}},
					},
				},
				DeltaText: thinking,
			}, nil
		case "input_json_delta":
			if env.Delta.PartialJSON == "" {
				return nil, nil
			}
			idx := env.Index
			return &domain.StreamChunkEvent{
				Chunk: &domain.ChatStreamChunk{
					ID:      "chatcmpl-" + idgen.NewUUIDv7(),
					Object:  "chat.completion.chunk",
					Created: now,
					Model:   model,
					Choices: []domain.ChatStreamChoice{
						{
							Index: 0,
							Delta: domain.ChatStreamDelta{
								ToolCalls: []domain.ToolCall{{
									Index:    &idx,
									Function: domain.FunctionCall{Arguments: env.Delta.PartialJSON},
								}},
							},
						},
					},
				},
				DeltaText: env.Delta.PartialJSON,
			}, nil
		default:
			return nil, nil
		}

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
		// Ignore content_block_stop, signature_delta, ping.
		return nil, nil
	}
}

func mapAnthropicStopReason(reason string) string {
	switch reason {
	case "", "end_turn", "stop_sequence":
		return "stop"
	case "max_tokens":
		return "length"
	case "tool_use":
		return "tool_calls"
	default:
		return reason
	}
}
