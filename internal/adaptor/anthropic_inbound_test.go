package adaptor

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestParseAnthropicInboundRequest_FullFeatures(t *testing.T) {
	raw := []byte(`{
		"model": "claude-3-5-sonnet",
		"max_tokens": 1024,
		"stream": true,
		"system": [{"type": "text", "text": "You are a helpful architect."}],
		"tools": [{
			"name": "get_metrics",
			"description": "Fetch metrics",
			"input_schema": {"type": "object", "properties": {"svc": {"type": "string"}}}
		}],
		"tool_choice": {"type": "tool", "name": "get_metrics"},
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Inspect this architecture:"},
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBOR"}}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "toolu_01", "name": "get_metrics", "input": {"svc": "gateway"}}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "tool_result", "tool_use_id": "toolu_01", "content": [{"type": "text", "text": "{\"p95\": 42}"}]},
					{"type": "text", "text": "Summarize now."}
				]
			}
		]
	}`)

	req, err := ParseAnthropicInboundRequest(raw)
	if err != nil {
		t.Fatalf("ParseAnthropicInboundRequest failed: %v", err)
	}
	if req.Model != "claude-3-5-sonnet" || !req.Stream || req.MaxTokens == nil || *req.MaxTokens != 1024 {
		t.Fatalf("unexpected header fields: %+v", req)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "get_metrics" {
		t.Fatalf("expected converted tool, got %+v", req.Tools)
	}
	if len(req.Messages) != 5 {
		t.Fatalf("expected 5 messages (system, user+image, assistant+tool_calls, tool_result, user_text), got %d", len(req.Messages))
	}
	if req.Messages[0].Role != "system" || !strings.Contains(req.Messages[0].Content, "architect") {
		t.Fatalf("unexpected system message: %+v", req.Messages[0])
	}
	if len(req.Messages[1].ContentParts) != 2 || req.Messages[1].ContentParts[1].ImageURL.URL != "data:image/png;base64,iVBOR" {
		t.Fatalf("expected converted image_url data URI, got %+v", req.Messages[1].ContentParts)
	}
	if len(req.Messages[2].ToolCalls) != 1 || req.Messages[2].ToolCalls[0].ID != "toolu_01" {
		t.Fatalf("expected converted tool_call, got %+v", req.Messages[2].ToolCalls)
	}
	if req.Messages[3].Role != "tool" || req.Messages[3].ToolCallID != "toolu_01" {
		t.Fatalf("expected tool_result before trailing user text, got %+v", req.Messages[3])
	}
	if req.Messages[4].Role != "user" || req.Messages[4].Content != "Summarize now." {
		t.Fatalf("expected trailing user text, got %+v", req.Messages[4])
	}
}

func TestFormatAnthropicNonStreamResponse(t *testing.T) {
	finish := "tool_calls"
	idx := 0
	resp := &domain.ChatCompletionResponse{
		ID:    "chatcmpl-123",
		Model: "gpt-4o",
		Choices: []domain.ChatChoice{{
			Message: domain.ChatMessage{
				Role:             "assistant",
				ReasoningContent: "Checking metrics first.",
				Content:          "Calling tool.",
				ToolCalls: []domain.ToolCall{{
					Index: &idx,
					ID:    "call_abc",
					Type:  "function",
					Function: domain.FunctionCall{
						Name:      "get_metrics",
						Arguments: `{"svc":"gateway"}`,
					},
				}},
			},
			FinishReason: &finish,
		}},
		Usage: &domain.TokenUsage{
			PromptTokens:        120,
			CompletionTokens:    30,
			PromptTokensDetails: &domain.PromptTokensDetails{CachedTokens: 40},
		},
	}

	raw, err := FormatAnthropicNonStreamResponse(resp, "claude-3-5-sonnet")
	if err != nil {
		t.Fatalf("FormatAnthropicNonStreamResponse failed: %v", err)
	}
	var decoded anthropicResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if decoded.Type != "message" || decoded.StopReason != "tool_use" || len(decoded.Content) != 3 {
		t.Fatalf("unexpected decoded anthropic response: %+v", decoded)
	}
	if decoded.Content[0].Type != "thinking" || decoded.Content[1].Type != "text" || decoded.Content[2].Type != "tool_use" {
		t.Fatalf("unexpected content block sequence: %+v", decoded.Content)
	}
	if decoded.Usage.InputTokens != 120 || decoded.Usage.OutputTokens != 30 || decoded.Usage.CacheReadInputTokens != 40 {
		t.Fatalf("unexpected usage: %+v", decoded.Usage)
	}
}

func TestAnthropicSSEWriter_Transitions(t *testing.T) {
	var buf bytes.Buffer
	w := NewAnthropicSSEWriter(&buf, "msg_test_01", "claude-3-5-sonnet", 50)
	w.WriteMessageStart()

	idx := 0
	finishTool := "tool_calls"
	w.WriteChunk(&domain.ChatStreamChunk{
		Choices: []domain.ChatStreamChoice{{
			Delta: domain.ChatStreamDelta{ReasoningContent: "step 1"},
		}},
	})
	w.WriteChunk(&domain.ChatStreamChunk{
		Choices: []domain.ChatStreamChoice{{
			Delta: domain.ChatStreamDelta{Content: "hello "},
		}},
	})
	w.WriteChunk(&domain.ChatStreamChunk{
		Choices: []domain.ChatStreamChoice{{
			Delta: domain.ChatStreamDelta{Content: "world"},
		}},
	})
	w.WriteChunk(&domain.ChatStreamChunk{
		Choices: []domain.ChatStreamChoice{{
			Delta: domain.ChatStreamDelta{
				ToolCalls: []domain.ToolCall{{
					Index:    &idx,
					ID:       "toolu_99",
					Type:     "function",
					Function: domain.FunctionCall{Name: "lookup", Arguments: `{"q":`},
				}},
			},
		}},
	})
	w.WriteChunk(&domain.ChatStreamChunk{
		Choices: []domain.ChatStreamChoice{{
			Delta: domain.ChatStreamDelta{
				ToolCalls: []domain.ToolCall{{
					Index:    &idx,
					Function: domain.FunctionCall{Arguments: `"fg"}`},
				}},
			},
			FinishReason: &finishTool,
		}},
	})
	w.Close(18)

	out := buf.String()
	for _, want := range []string{
		"event: message_start",
		`"type":"thinking_delta"`,
		`"type":"text_delta"`,
		`"type":"tool_use"`,
		`"type":"input_json_delta"`,
		"event: content_block_stop",
		"event: message_delta",
		`"stop_reason":"tool_use"`,
		"event: message_stop",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected SSE output to contain %q, got:\n%s", want, out)
		}
	}
}
