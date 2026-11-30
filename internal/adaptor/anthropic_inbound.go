package adaptor

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

type anthropicInboundRequest struct {
	Model         string          `json:"model"`
	System        json.RawMessage `json:"system,omitempty"`
	Messages      []json.RawMessage `json:"messages"`
	MaxTokens     int             `json:"max_tokens,omitempty"`
	Stream        bool            `json:"stream,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	StopSequences []string        `json:"stop_sequences,omitempty"`
	Tools         []struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		InputSchema any    `json:"input_schema,omitempty"`
	} `json:"tools,omitempty"`
	ToolChoice any `json:"tool_choice,omitempty"`
}

type anthropicInboundBlock struct {
	Type      string                `json:"type"`
	Text      string                `json:"text,omitempty"`
	Thinking  string                `json:"thinking,omitempty"`
	Source    *anthropicImageSource `json:"source,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     any                   `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   json.RawMessage       `json:"content,omitempty"`
}

// ParseAnthropicInboundRequest translates a native POST /v1/messages Anthropic payload
// into FluxGate's unified OpenAI-compatible ChatCompletionRequest IR.
func ParseAnthropicInboundRequest(rawBody []byte) (*domain.ChatCompletionRequest, error) {
	var in anthropicInboundRequest
	if err := json.Unmarshal(rawBody, &in); err != nil {
		return nil, fmt.Errorf("invalid JSON request body: %w", err)
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		return nil, fmt.Errorf("model field is required")
	}
	if len(in.Messages) == 0 {
		return nil, fmt.Errorf("messages field must not be empty")
	}

	out := &domain.ChatCompletionRequest{
		Model:       model,
		Stream:      in.Stream,
		Temperature: in.Temperature,
		TopP:        in.TopP,
	}
	if in.MaxTokens > 0 {
		maxTok := in.MaxTokens
		out.MaxTokens = &maxTok
	}
	if len(in.StopSequences) > 0 {
		out.Stop = in.StopSequences
	}

	var msgs []domain.ChatMessage
	if sysText := extractAnthropicTextPayload(in.System); sysText != "" {
		msgs = append(msgs, domain.ChatMessage{
			Role:    "system",
			Content: sysText,
		})
	}

	for _, rawMsg := range in.Messages {
		var msgEnv struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(rawMsg, &msgEnv); err != nil {
			return nil, fmt.Errorf("invalid anthropic message entry: %w", err)
		}
		role := strings.ToLower(strings.TrimSpace(msgEnv.Role))
		if role == "" {
			role = "user"
		}

		trimmedContent := strings.TrimSpace(string(msgEnv.Content))
		if trimmedContent == "" || trimmedContent == "null" {
			msgs = append(msgs, domain.ChatMessage{Role: role})
			continue
		}
		if strings.HasPrefix(trimmedContent, `"`) {
			var txt string
			if err := json.Unmarshal(msgEnv.Content, &txt); err != nil {
				return nil, fmt.Errorf("decode message string content: %w", err)
			}
			msgs = append(msgs, domain.ChatMessage{Role: role, Content: txt})
			continue
		}
		if !strings.HasPrefix(trimmedContent, "[") {
			msgs = append(msgs, domain.ChatMessage{Role: role, Content: extractAnthropicTextPayload(msgEnv.Content)})
			continue
		}

		var blocks []anthropicInboundBlock
		if err := json.Unmarshal(msgEnv.Content, &blocks); err != nil {
			return nil, fmt.Errorf("decode message content blocks: %w", err)
		}

		var (
			parts     []domain.ContentPart
			textOnly  strings.Builder
			hasImages bool
			toolCalls []domain.ToolCall
			toolMsgs  []domain.ChatMessage
		)
		for _, blk := range blocks {
			switch blk.Type {
			case "text":
				if blk.Text != "" {
					parts = append(parts, domain.ContentPart{Type: "text", Text: blk.Text})
					textOnly.WriteString(blk.Text)
				}
			case "image":
				if blk.Source != nil {
					var url string
					switch blk.Source.Type {
					case "url":
						url = blk.Source.URL
					case "base64":
						mt := blk.Source.MediaType
						if mt == "" {
							mt = "image/png"
						}
						if blk.Source.Data != "" {
							url = fmt.Sprintf("data:%s;base64,%s", mt, blk.Source.Data)
						}
					}
					if url != "" {
						hasImages = true
						parts = append(parts, domain.ContentPart{
							Type:     "image_url",
							ImageURL: &domain.ImageURL{URL: url},
						})
					}
				}
			case "tool_use":
				argsJSON := "{}"
				if blk.Input != nil {
					if b, err := json.Marshal(blk.Input); err == nil {
						argsJSON = string(b)
					}
				}
				idx := len(toolCalls)
				toolCalls = append(toolCalls, domain.ToolCall{
					Index: &idx,
					ID:    blk.ID,
					Type:  "function",
					Function: domain.FunctionCall{
						Name:      blk.Name,
						Arguments: argsJSON,
					},
				})
			case "tool_result":
				toolMsgs = append(toolMsgs, domain.ChatMessage{
					Role:       "tool",
					ToolCallID: blk.ToolUseID,
					Content:    extractAnthropicTextPayload(blk.Content),
				})
			}
		}

		if role == "user" {
			msgs = append(msgs, toolMsgs...)
		}
		if len(parts) > 0 || len(toolCalls) > 0 {
			cm := domain.ChatMessage{
				Role:      role,
				Content:   textOnly.String(),
				ToolCalls: toolCalls,
			}
			if hasImages {
				cm.ContentParts = parts
			}
			msgs = append(msgs, cm)
		}
		if role != "user" {
			msgs = append(msgs, toolMsgs...)
		}
	}

	if len(in.Tools) > 0 {
		tools := make([]domain.Tool, 0, len(in.Tools))
		for _, t := range in.Tools {
			tools = append(tools, domain.Tool{
				Type: "function",
				Function: domain.ToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.InputSchema,
				},
			})
		}
		out.Tools = tools
	}

	if in.ToolChoice != nil {
		if m, ok := in.ToolChoice.(map[string]any); ok {
			tcType, _ := m["type"].(string)
			switch strings.ToLower(tcType) {
			case "auto":
				out.ToolChoice = "auto"
			case "any":
				out.ToolChoice = "required"
			case "tool":
				if name, ok := m["name"].(string); ok && name != "" {
					out.ToolChoice = map[string]any{
						"type": "function",
						"function": map[string]any{
							"name": name,
						},
					}
				}
			}
		}
	}

	out.Messages = msgs
	return out, nil
}

func extractAnthropicTextPayload(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
		return ""
	}
	if strings.HasPrefix(trimmed, "[") {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &blocks); err == nil {
			var parts []string
			for _, b := range blocks {
				if b.Text != "" {
					parts = append(parts, b.Text)
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return trimmed
}

// FormatAnthropicNonStreamResponse converts unified ChatCompletionResponse back into Anthropic Messages JSON.
func FormatAnthropicNonStreamResponse(resp *domain.ChatCompletionResponse, requestedModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("nil response")
	}
	id := resp.ID
	if !strings.HasPrefix(id, "msg_") {
		id = "msg_" + strings.TrimPrefix(id, "chatcmpl-")
		if id == "msg_" {
			id = "msg_" + idgen.NewUUIDv7()
		}
	}
	model := strings.TrimSpace(resp.Model)
	if model == "" {
		model = requestedModel
	}

	var blocks []anthropicContent
	stopReason := "end_turn"
	if len(resp.Choices) > 0 {
		ch := resp.Choices[0]
		if ch.Message.ReasoningContent != "" {
			blocks = append(blocks, anthropicContent{
				Type:     "thinking",
				Thinking: ch.Message.ReasoningContent,
			})
		}
		if ch.Message.Content != "" {
			blocks = append(blocks, anthropicContent{
				Type: "text",
				Text: ch.Message.Content,
			})
		}
		for _, tc := range ch.Message.ToolCalls {
			var inputObj any = map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				var parsed any
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &parsed); err == nil {
					inputObj = parsed
				}
			}
			tcID := tc.ID
			if tcID == "" {
				tcID = "toolu_" + idgen.NewUUIDv7()[:12]
			}
			blocks = append(blocks, anthropicContent{
				Type:  "tool_use",
				ID:    tcID,
				Name:  tc.Function.Name,
				Input: inputObj,
			})
		}
		if ch.FinishReason != nil {
			stopReason = openAIFinishToAnthropicStopReason(*ch.FinishReason)
		} else if len(ch.Message.ToolCalls) > 0 {
			stopReason = "tool_use"
		}
	}
	if len(blocks) == 0 {
		blocks = []anthropicContent{{Type: "text", Text: ""}}
	}

	var usage anthropicUsage
	if resp.Usage != nil {
		usage.InputTokens = resp.Usage.PromptTokens
		usage.OutputTokens = resp.Usage.CompletionTokens
		if resp.Usage.PromptTokensDetails != nil {
			usage.CacheReadInputTokens = resp.Usage.PromptTokensDetails.CachedTokens
		}
	}

	out := anthropicResponse{
		ID:         id,
		Type:       "message",
		Role:       "assistant",
		Model:      model,
		StopReason: stopReason,
		Content:    blocks,
		Usage:      usage,
	}
	return json.Marshal(out)
}

func openAIFinishToAnthropicStopReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "", "stop":
		return "end_turn"
	case "length":
		return "max_tokens"
	case "tool_calls":
		return "tool_use"
	default:
		return reason
	}
}

// AnthropicSSEWriter converts normalized OpenAI-style ChatStreamChunk events
// into standard Anthropic Messages Server-Sent Events frames.
type AnthropicSSEWriter struct {
	w               io.Writer
	msgID           string
	model           string
	inputTokens     int
	nextBlockIdx    int
	activeBlockIdx  int
	activeBlockType string
	activeToolIdx   int
	activeToolID    string
	hasOpenBlock    bool
	everOpenedBlock bool
	sawToolUse      bool
	stopReason      string
}

// NewAnthropicSSEWriter creates a stateful Anthropic SSE stream encoder.
func NewAnthropicSSEWriter(w io.Writer, msgID, model string, inputTokens int) *AnthropicSSEWriter {
	if msgID == "" {
		msgID = "msg_" + idgen.NewUUIDv7()
	} else if !strings.HasPrefix(msgID, "msg_") {
		msgID = "msg_" + strings.TrimPrefix(msgID, "chatcmpl-")
	}
	return &AnthropicSSEWriter{
		w:             w,
		msgID:         msgID,
		model:         model,
		inputTokens:   inputTokens,
		activeToolIdx: -1,
	}
}

// WriteMessageStart emits the initial Anthropic message_start event.
func (s *AnthropicSSEWriter) WriteMessageStart() {
	s.emit("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            s.msgID,
			"type":          "message",
			"role":          "assistant",
			"content":       []any{},
			"model":         s.model,
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]int{
				"input_tokens":  s.inputTokens,
				"output_tokens": 0,
			},
		},
	})
}

// WriteChunk translates incremental reasoning, text, and tool call deltas into Anthropic SSE block events.
func (s *AnthropicSSEWriter) WriteChunk(chunk *domain.ChatStreamChunk) {
	if chunk == nil || len(chunk.Choices) == 0 {
		return
	}
	choice := chunk.Choices[0]
	delta := choice.Delta

	if delta.ReasoningContent != "" {
		s.ensureBlock("thinking", nil)
		s.emit("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.activeBlockIdx,
			"delta": map[string]string{
				"type":     "thinking_delta",
				"thinking": delta.ReasoningContent,
			},
		})
	}

	if delta.Content != "" {
		s.ensureBlock("text", nil)
		s.emit("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.activeBlockIdx,
			"delta": map[string]string{
				"type": "text_delta",
				"text": delta.Content,
			},
		})
	}

	for _, tc := range delta.ToolCalls {
		s.sawToolUse = true
		tcIdx := 0
		if tc.Index != nil {
			tcIdx = *tc.Index
		}
		needNewBlock := !s.hasOpenBlock || s.activeBlockType != "tool_use" || tcIdx != s.activeToolIdx || (tc.ID != "" && s.activeToolID != "" && tc.ID != s.activeToolID)
		if needNewBlock {
			tcID := tc.ID
			if tcID == "" {
				tcID = "toolu_" + idgen.NewUUIDv7()[:12]
			}
			s.closeOpenBlock()
			s.activeBlockIdx = s.nextBlockIdx
			s.nextBlockIdx++
			s.activeBlockType = "tool_use"
			s.activeToolIdx = tcIdx
			s.activeToolID = tcID
			s.hasOpenBlock = true
			s.everOpenedBlock = true
			s.emit("content_block_start", map[string]any{
				"type":  "content_block_start",
				"index": s.activeBlockIdx,
				"content_block": map[string]any{
					"type":  "tool_use",
					"id":    tcID,
					"name":  tc.Function.Name,
					"input": map[string]any{},
				},
			})
		}
		if tc.Function.Arguments != "" {
			s.emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": s.activeBlockIdx,
				"delta": map[string]string{
					"type":         "input_json_delta",
					"partial_json": tc.Function.Arguments,
				},
			})
		}
	}

	if choice.FinishReason != nil && *choice.FinishReason != "" {
		s.stopReason = openAIFinishToAnthropicStopReason(*choice.FinishReason)
	}
}

// WriteError emits an Anthropic-formatted SSE error frame on mid-stream interruption.
func (s *AnthropicSSEWriter) WriteError(errType, message string) {
	if errType == "" {
		errType = "api_error"
	}
	s.emit("error", map[string]any{
		"type": "error",
		"error": map[string]string{
			"type":    errType,
			"message": message,
		},
	})
}

// Close finalizes any open content block and emits message_delta and message_stop events.
func (s *AnthropicSSEWriter) Close(outputTokens int) {
	if !s.everOpenedBlock {
		s.ensureBlock("text", nil)
	}
	s.closeOpenBlock()

	stopReason := s.stopReason
	if stopReason == "" {
		if s.sawToolUse {
			stopReason = "tool_use"
		} else {
			stopReason = "end_turn"
		}
	}

	s.emit("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": map[string]int{
			"output_tokens": outputTokens,
		},
	})
	s.emit("message_stop", map[string]any{
		"type": "message_stop",
	})
}

func (s *AnthropicSSEWriter) ensureBlock(blockType string, extra map[string]any) {
	if s.hasOpenBlock && s.activeBlockType == blockType {
		return
	}
	s.closeOpenBlock()
	s.activeBlockIdx = s.nextBlockIdx
	s.nextBlockIdx++
	s.activeBlockType = blockType
	s.hasOpenBlock = true
	s.everOpenedBlock = true

	cb := map[string]any{"type": blockType}
	switch blockType {
	case "thinking":
		cb["thinking"] = ""
	case "text":
		cb["text"] = ""
	}
	for k, v := range extra {
		cb[k] = v
	}
	s.emit("content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         s.activeBlockIdx,
		"content_block": cb,
	})
}

func (s *AnthropicSSEWriter) closeOpenBlock() {
	if !s.hasOpenBlock {
		return
	}
	s.emit("content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": s.activeBlockIdx,
	})
	s.hasOpenBlock = false
}

func (s *AnthropicSSEWriter) emit(event string, payload any) {
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, b)
}
