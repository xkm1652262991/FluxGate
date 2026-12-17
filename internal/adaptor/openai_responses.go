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

const ProviderTypeOpenAIResponses = "openai_responses"

// OpenAIResponsesAdaptor translates unified OpenAI Chat Completions requests/responses
// to and from the OpenAI Responses API (`/v1/responses`), supporting streaming SSE,
// reasoning deltas, multimodal image inputs, tool calls, and cached token usage reporting.
type OpenAIResponsesAdaptor struct{}

// NewOpenAIResponsesAdaptor constructs a stateless OpenAI Responses API protocol adaptor.
func NewOpenAIResponsesAdaptor() *OpenAIResponsesAdaptor {
	return &OpenAIResponsesAdaptor{}
}

func (a *OpenAIResponsesAdaptor) ProviderType() string {
	return ProviderTypeOpenAIResponses
}

type responsesRequest struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions,omitempty"`
	Input             []any           `json:"input"`
	Stream            bool            `json:"stream,omitempty"`
	Store             bool            `json:"store"`
	MaxOutputTokens   *int            `json:"max_output_tokens,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	Tools             []responsesTool `json:"tools,omitempty"`
	ToolChoice        any             `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	Text              *responsesText  `json:"text,omitempty"`
}

type responsesInputMessage struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type responsesInputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesInputImage struct {
	Type     string `json:"type"`
	ImageURL string `json:"image_url"`
	Detail   string `json:"detail,omitempty"`
}

type responsesFunctionCallItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type responsesFunctionCallOutputItem struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

type responsesTool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type responsesText struct {
	Format any `json:"format,omitempty"`
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens,omitempty"`
	} `json:"output_tokens_details,omitempty"`
}

type responsesOutputContent struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type responsesOutputItem struct {
	Type      string                   `json:"type"`
	ID        string                   `json:"id,omitempty"`
	Status    string                   `json:"status,omitempty"`
	Role      string                   `json:"role,omitempty"`
	CallID    string                   `json:"call_id,omitempty"`
	Name      string                   `json:"name,omitempty"`
	Arguments string                   `json:"arguments,omitempty"`
	Content   []responsesOutputContent `json:"content,omitempty"`
	Summary   []responsesOutputContent `json:"summary,omitempty"`
}

type responsesErrorObj struct {
	Code    string `json:"code,omitempty"`
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type responsesIncompleteDetails struct {
	Reason string `json:"reason,omitempty"`
}

type responsesObject struct {
	ID                string                      `json:"id"`
	Object            string                      `json:"object"`
	CreatedAt         int64                       `json:"created_at"`
	Status            string                      `json:"status"`
	Model             string                      `json:"model"`
	Output            []responsesOutputItem       `json:"output"`
	OutputText        string                      `json:"output_text,omitempty"`
	Usage             *responsesUsage             `json:"usage,omitempty"`
	Error             *responsesErrorObj          `json:"error,omitempty"`
	IncompleteDetails *responsesIncompleteDetails `json:"incomplete_details,omitempty"`
}

type responsesStreamEnvelope struct {
	Type        string               `json:"type"`
	ItemID      string               `json:"item_id,omitempty"`
	OutputIndex int                  `json:"output_index,omitempty"`
	Delta       string               `json:"delta,omitempty"`
	Item        *responsesOutputItem `json:"item,omitempty"`
	Response    *responsesObject     `json:"response,omitempty"`
	Error       *responsesErrorObj   `json:"error,omitempty"`
	Message     string               `json:"message,omitempty"`
}

func (a *OpenAIResponsesAdaptor) BuildRequest(ctx context.Context, ch *domain.Channel, plainAPIKey string, req *domain.ChatCompletionRequest) (*http.Request, string, error) {
	actualModel := ResolveModel(ch, req.Model)

	var sysParts []string
	inputItems := make([]any, 0, len(req.Messages))

	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system", "developer":
			if text := strings.TrimSpace(extractMessagePlainText(m)); text != "" {
				sysParts = append(sysParts, text)
			}

		case "tool":
			callID := strings.TrimSpace(m.ToolCallID)
			if callID == "" {
				callID = "call_" + idgen.NewUUIDv7()
			}
			inputItems = append(inputItems, responsesFunctionCallOutputItem{
				Type:   "function_call_output",
				CallID: callID,
				Output: extractMessagePlainText(m),
			})

		case "assistant":
			parts := buildResponsesMessageParts(m, "output_text")
			if len(parts) > 0 {
				inputItems = append(inputItems, responsesInputMessage{
					Type:    "message",
					Role:    "assistant",
					Content: parts,
				})
			}
			for _, tc := range m.ToolCalls {
				callID := strings.TrimSpace(tc.ID)
				if callID == "" {
					callID = "call_" + idgen.NewUUIDv7()
				}
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				inputItems = append(inputItems, responsesFunctionCallItem{
					Type:      "function_call",
					CallID:    callID,
					Name:      tc.Function.Name,
					Arguments: args,
				})
			}

		default:
			parts := buildResponsesMessageParts(m, "input_text")
			if len(parts) == 0 {
				parts = []any{responsesInputText{Type: "input_text", Text: ""}}
			}
			inputItems = append(inputItems, responsesInputMessage{
				Type:    "message",
				Role:    "user",
				Content: parts,
			})
		}
	}

	var maxOut *int
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		v := *req.MaxTokens
		maxOut = &v
	}

	out := responsesRequest{
		Model:             actualModel,
		Instructions:      strings.Join(sysParts, "\n\n"),
		Input:             inputItems,
		Stream:            req.Stream,
		Store:             false,
		MaxOutputTokens:   maxOut,
		Temperature:       req.Temperature,
		TopP:              req.TopP,
		Tools:             convertChatToolsToResponses(req.Tools),
		ToolChoice:        convertChatToolChoiceToResponses(req.ToolChoice),
		ParallelToolCalls: req.ParallelToolCalls,
		Text:              convertResponseFormatToResponsesText(req.ResponseFormat),
	}

	payload, err := json.Marshal(&out)
	if err != nil {
		return nil, "", fmt.Errorf("marshal openai responses request: %w", err)
	}

	endpoint := BuildUpstreamURL(ch, actualModel, "/v1/responses")
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", fmt.Errorf("build openai responses http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	ApplyUpstreamAuth(httpReq, ch, plainAPIKey)
	return httpReq, actualModel, nil
}

func extractMessagePlainText(m domain.ChatMessage) string {
	if len(m.ContentParts) == 0 {
		return m.Content
	}
	var sb strings.Builder
	for _, p := range m.ContentParts {
		if p.Type == "text" && p.Text != "" {
			sb.WriteString(p.Text)
		}
	}
	if sb.Len() > 0 {
		return sb.String()
	}
	return m.Content
}

func buildResponsesMessageParts(m domain.ChatMessage, textType string) []any {
	parts := make([]any, 0, max(1, len(m.ContentParts)))
	if len(m.ContentParts) > 0 {
		for _, p := range m.ContentParts {
			switch p.Type {
			case "text":
				if p.Text != "" {
					parts = append(parts, responsesInputText{Type: textType, Text: p.Text})
				}
			case "image_url":
				if p.ImageURL != nil && strings.TrimSpace(p.ImageURL.URL) != "" {
					parts = append(parts, responsesInputImage{
						Type:     "input_image",
						ImageURL: p.ImageURL.URL,
						Detail:   p.ImageURL.Detail,
					})
				}
			}
		}
		return parts
	}
	if m.Content != "" {
		parts = append(parts, responsesInputText{Type: textType, Text: m.Content})
	}
	return parts
}

func convertChatToolsToResponses(tools []domain.Tool) []responsesTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]responsesTool, 0, len(tools))
	for _, t := range tools {
		name := strings.TrimSpace(t.Function.Name)
		if name == "" {
			continue
		}
		params := t.Function.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, responsesTool{
			Type:        "function",
			Name:        name,
			Description: t.Function.Description,
			Parameters:  params,
		})
	}
	return out
}

func convertChatToolChoiceToResponses(tc any) any {
	if tc == nil {
		return nil
	}
	switch v := tc.(type) {
	case string:
		return v
	case map[string]any:
		if fn, ok := v["function"].(map[string]any); ok {
			if name, ok := fn["name"].(string); ok && strings.TrimSpace(name) != "" {
				return map[string]any{
					"type": "function",
					"name": name,
				}
			}
		}
		return v
	default:
		return tc
	}
}

func convertResponseFormatToResponsesText(rf *domain.ResponseFormat) *responsesText {
	if rf == nil || strings.TrimSpace(rf.Type) == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(rf.Type)) {
	case "text":
		return &responsesText{Format: map[string]any{"type": "text"}}
	case "json_object":
		return &responsesText{Format: map[string]any{"type": "json_object"}}
	case "json_schema":
		if js, ok := rf.JSONSchema.(map[string]any); ok {
			format := map[string]any{"type": "json_schema"}
			for k, v := range js {
				format[k] = v
			}
			return &responsesText{Format: format}
		}
		return &responsesText{Format: map[string]any{"type": "json_object"}}
	default:
		return nil
	}
}

func (a *OpenAIResponsesAdaptor) ParseNonStream(resp *http.Response) (*domain.ChatCompletionResponse, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read openai responses body: %w", err)
	}
	var raw responsesObject
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode openai responses json: %w", err)
	}
	if strings.EqualFold(raw.Status, "failed") || raw.Error != nil {
		msg := "upstream responses request failed"
		if raw.Error != nil && strings.TrimSpace(raw.Error.Message) != "" {
			msg = raw.Error.Message
		}
		return nil, fmt.Errorf("openai responses error: %s", msg)
	}

	var text, reasoning strings.Builder
	var toolCalls []domain.ToolCall

	for _, item := range raw.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				switch part.Type {
				case "output_text", "text":
					text.WriteString(part.Text)
				case "refusal":
					if part.Refusal != "" {
						text.WriteString(part.Refusal)
					} else if part.Text != "" {
						text.WriteString(part.Text)
					}
				}
			}
		case "reasoning":
			for _, part := range item.Summary {
				if part.Text != "" {
					reasoning.WriteString(part.Text)
				}
			}
			for _, part := range item.Content {
				if part.Text != "" {
					reasoning.WriteString(part.Text)
				}
			}
		case "function_call":
			idx := len(toolCalls)
			callID := strings.TrimSpace(item.CallID)
			if callID == "" {
				callID = strings.TrimSpace(item.ID)
			}
			if callID == "" {
				callID = "call_" + idgen.NewUUIDv7()
			}
			toolCalls = append(toolCalls, domain.ToolCall{
				Index: &idx,
				ID:    callID,
				Type:  "function",
				Function: domain.FunctionCall{
					Name:      item.Name,
					Arguments: item.Arguments,
				},
			})
		}
	}

	if text.Len() == 0 && raw.OutputText != "" {
		text.WriteString(raw.OutputText)
	}

	finishReason := resolveResponsesFinishReason(&raw, len(toolCalls) > 0)
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		id = "chatcmpl-" + idgen.NewUUIDv7()
	}
	created := raw.CreatedAt
	if created <= 0 {
		created = time.Now().Unix()
	}

	return &domain.ChatCompletionResponse{
		ID:      id,
		Object:  "chat.completion",
		Created: created,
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
		Usage: convertResponsesUsage(raw.Usage),
	}, nil
}

func (a *OpenAIResponsesAdaptor) ParseStreamLine(line []byte, model string) (*domain.StreamChunkEvent, error) {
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

	var env responsesStreamEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("decode openai responses sse event: %w", err)
	}

	now := time.Now().Unix()
	chunkID := "chatcmpl-" + idgen.NewUUIDv7()
	if strings.TrimSpace(env.ItemID) != "" {
		chunkID = "chatcmpl-" + strings.TrimSpace(env.ItemID)
	}

	switch env.Type {
	case "response.created":
		chunkModel := model
		if env.Response != nil {
			if strings.TrimSpace(env.Response.ID) != "" {
				chunkID = env.Response.ID
			}
			if strings.TrimSpace(env.Response.Model) != "" {
				chunkModel = env.Response.Model
			}
			if env.Response.CreatedAt > 0 {
				now = env.Response.CreatedAt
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
		}, nil

	case "response.output_text.delta", "response.refusal.delta":
		if env.Delta == "" {
			return nil, nil
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{Content: env.Delta}},
				},
			},
			DeltaText: env.Delta,
		}, nil

	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
		if env.Delta == "" {
			return nil, nil
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{ReasoningContent: env.Delta}},
				},
			},
			DeltaText: env.Delta,
		}, nil

	case "response.output_item.added":
		if env.Item == nil || env.Item.Type != "function_call" {
			return nil, nil
		}
		idx := env.OutputIndex
		callID := strings.TrimSpace(env.Item.CallID)
		if callID == "" {
			callID = strings.TrimSpace(env.Item.ID)
		}
		if callID == "" {
			callID = "call_" + idgen.NewUUIDv7()
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{
						Index: 0,
						Delta: domain.ChatStreamDelta{
							ToolCalls: []domain.ToolCall{
								{
									Index: &idx,
									ID:    callID,
									Type:  "function",
									Function: domain.FunctionCall{
										Name:      env.Item.Name,
										Arguments: env.Item.Arguments,
									},
								},
							},
						},
					},
				},
			},
			DeltaText: env.Item.Name + env.Item.Arguments,
		}, nil

	case "response.function_call_arguments.delta":
		if env.Delta == "" {
			return nil, nil
		}
		idx := env.OutputIndex
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   model,
				Choices: []domain.ChatStreamChoice{
					{
						Index: 0,
						Delta: domain.ChatStreamDelta{
							ToolCalls: []domain.ToolCall{
								{
									Index:    &idx,
									Function: domain.FunctionCall{Arguments: env.Delta},
								},
							},
						},
					},
				},
			},
			DeltaText: env.Delta,
		}, nil

	case "response.completed", "response.incomplete":
		chunkModel := model
		var usage *domain.TokenUsage
		hasToolCall := false
		if env.Response != nil {
			if strings.TrimSpace(env.Response.ID) != "" {
				chunkID = env.Response.ID
			}
			if strings.TrimSpace(env.Response.Model) != "" {
				chunkModel = env.Response.Model
			}
			if env.Response.CreatedAt > 0 {
				now = env.Response.CreatedAt
			}
			usage = convertResponsesUsage(env.Response.Usage)
			for _, item := range env.Response.Output {
				if item.Type == "function_call" {
					hasToolCall = true
					break
				}
			}
		}
		finishReason := resolveResponsesFinishReason(env.Response, hasToolCall)
		if env.Type == "response.incomplete" && finishReason == "stop" {
			finishReason = "length"
		}
		return &domain.StreamChunkEvent{
			Chunk: &domain.ChatStreamChunk{
				ID:      chunkID,
				Object:  "chat.completion.chunk",
				Created: now,
				Model:   chunkModel,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, FinishReason: &finishReason},
				},
				Usage: usage,
			},
			Usage: usage,
		}, nil

	case "response.failed", "error":
		msg := strings.TrimSpace(env.Message)
		if env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
			msg = strings.TrimSpace(env.Error.Message)
		} else if env.Response != nil && env.Response.Error != nil && strings.TrimSpace(env.Response.Error.Message) != "" {
			msg = strings.TrimSpace(env.Response.Error.Message)
		}
		if msg == "" {
			msg = "upstream responses stream failed"
		}
		return nil, fmt.Errorf("openai responses stream error: %s", msg)

	default:
		// Ignore lifecycle and duplicate summary events (e.g., response.in_progress,
		// response.output_text.done, response.content_part.added, response.output_item.done).
		return nil, nil
	}
}

func resolveResponsesFinishReason(resp *responsesObject, hasToolCall bool) string {
	if hasToolCall {
		return "tool_calls"
	}
	if resp != nil && strings.EqualFold(resp.Status, "incomplete") {
		if resp.IncompleteDetails != nil {
			switch strings.ToLower(strings.TrimSpace(resp.IncompleteDetails.Reason)) {
			case "content_filter":
				return "content_filter"
			case "max_output_tokens":
				return "length"
			}
		}
		return "length"
	}
	return "stop"
}

func convertResponsesUsage(u *responsesUsage) *domain.TokenUsage {
	if u == nil {
		return nil
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.InputTokens + u.OutputTokens
	}
	var details *domain.PromptTokensDetails
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens > 0 {
		details = &domain.PromptTokensDetails{CachedTokens: u.InputTokensDetails.CachedTokens}
	}
	return &domain.TokenUsage{
		PromptTokens:        u.InputTokens,
		CompletionTokens:    u.OutputTokens,
		TotalTokens:         total,
		PromptTokensDetails: details,
	}
}
