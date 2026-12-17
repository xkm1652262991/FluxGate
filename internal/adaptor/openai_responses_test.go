package adaptor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestOpenAIResponsesAdaptorBuildRequest(t *testing.T) {
	adp := NewOpenAIResponsesAdaptor()
	maxTok := 256
	temp := 0.2
	ch := &domain.Channel{
		ID:           7,
		ProviderType: "openai",
		BaseURL:      "https://relay.example.com/v1",
		ModelMapping: map[string]string{"gpt-6.2-sol": "gpt-6.2-sol-upstream"},
		ExtraHeaders: map[string]string{"X-Tenant": "acme"},
	}

	req := &domain.ChatCompletionRequest{
		Model:       "gpt-6.2-sol",
		Stream:      true,
		MaxTokens:   &maxTok,
		Temperature: &temp,
		Messages: []domain.ChatMessage{
			{Role: "system", Content: "Be concise."},
			{
				Role: "user",
				ContentParts: []domain.ContentPart{
					{Type: "text", Text: "What is in this image?"},
					{Type: "image_url", ImageURL: &domain.ImageURL{URL: "https://img.example.com/a.png", Detail: "high"}},
				},
			},
			{
				Role: "assistant",
				ToolCalls: []domain.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: domain.FunctionCall{
							Name:      "get_weather",
							Arguments: `{"city":"Shanghai"}`,
						},
					},
				},
			},
			{Role: "tool", ToolCallID: "call_1", Content: `{"temp":24}`},
		},
		Tools: []domain.Tool{
			{
				Type: "function",
				Function: domain.ToolFunction{
					Name:        "get_weather",
					Description: "Get weather by city",
					Parameters:  map[string]any{"type": "object"},
				},
			},
		},
		ToolChoice: map[string]any{
			"type":     "function",
			"function": map[string]any{"name": "get_weather"},
		},
		ResponseFormat: &domain.ResponseFormat{Type: "json_object"},
	}

	httpReq, actualModel, err := adp.BuildRequest(context.Background(), ch, "sk-test-123", req)
	if err != nil {
		t.Fatalf("BuildRequest failed: %v", err)
	}
	if actualModel != "gpt-6.2-sol-upstream" {
		t.Fatalf("expected mapped model gpt-6.2-sol-upstream, got %q", actualModel)
	}
	if httpReq.URL.String() != "https://relay.example.com/v1/responses" {
		t.Fatalf("unexpected URL: %s", httpReq.URL.String())
	}
	if got := httpReq.Header.Get("Authorization"); got != "Bearer sk-test-123" {
		t.Fatalf("unexpected Authorization header: %q", got)
	}
	if got := httpReq.Header.Get("X-Tenant"); got != "acme" {
		t.Fatalf("expected custom header X-Tenant=acme, got %q", got)
	}

	rawBody, err := io.ReadAll(httpReq.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}

	if payload["model"] != "gpt-6.2-sol-upstream" {
		t.Fatalf("unexpected payload.model: %v", payload["model"])
	}
	if payload["instructions"] != "Be concise." {
		t.Fatalf("unexpected instructions: %v", payload["instructions"])
	}
	if payload["store"] != false {
		t.Fatalf("expected store=false, got %v", payload["store"])
	}
	if payload["max_output_tokens"] != float64(256) {
		t.Fatalf("expected max_output_tokens=256, got %v", payload["max_output_tokens"])
	}

	inputs, ok := payload["input"].([]any)
	if !ok || len(inputs) != 3 {
		t.Fatalf("expected 3 input items (user msg, function_call, function_call_output), got %d: %s", len(inputs), string(rawBody))
	}
	if inputs[1].(map[string]any)["type"] != "function_call" {
		t.Fatalf("expected item[1] to be function_call, got %v", inputs[1])
	}
	if inputs[2].(map[string]any)["type"] != "function_call_output" {
		t.Fatalf("expected item[2] to be function_call_output, got %v", inputs[2])
	}

	tools, ok := payload["tools"].([]any)
	if !ok || len(tools) != 1 || tools[0].(map[string]any)["name"] != "get_weather" {
		t.Fatalf("expected flattened function tool, got %v", payload["tools"])
	}
	tc := payload["tool_choice"].(map[string]any)
	if tc["type"] != "function" || tc["name"] != "get_weather" {
		t.Fatalf("expected flattened tool_choice, got %v", tc)
	}

	// Verify Azure OpenAI channel routes to /openai/responses?api-version=... with api-key header.
	azureCh := &domain.Channel{
		ID:           8,
		ProviderType: "azure_openai",
		BaseURL:      "https://my-res.openai.azure.com",
		APIVersion:   "2025-03-01-preview",
	}
	azReq, _, err := adp.BuildRequest(context.Background(), azureCh, "az-key", &domain.ChatCompletionRequest{
		Model:    "gpt-6.2-sol",
		Messages: []domain.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Azure BuildRequest failed: %v", err)
	}
	if azReq.URL.String() != "https://my-res.openai.azure.com/openai/responses?api-version=2025-03-01-preview" {
		t.Fatalf("unexpected Azure responses URL: %s", azReq.URL.String())
	}
	if azReq.Header.Get("api-key") != "az-key" || azReq.Header.Get("Authorization") != "" {
		t.Fatalf("unexpected Azure auth headers: api-key=%q auth=%q", azReq.Header.Get("api-key"), azReq.Header.Get("Authorization"))
	}
}

func TestOpenAIResponsesAdaptorParseNonStream(t *testing.T) {
	adp := NewOpenAIResponsesAdaptor()
	body := `{
		"id": "resp_abc123",
		"object": "response",
		"created_at": 1760000000,
		"status": "completed",
		"model": "gpt-6.2-sol",
		"output": [
			{
				"type": "reasoning",
				"id": "rs_1",
				"summary": [{"type": "summary_text", "text": "Plan step 1."}]
			},
			{
				"type": "message",
				"id": "msg_1",
				"role": "assistant",
				"content": [{"type": "output_text", "text": "Checking weather now."}]
			},
			{
				"type": "function_call",
				"id": "fc_1",
				"call_id": "call_weather_1",
				"name": "get_weather",
				"arguments": "{\"city\":\"Beijing\"}"
			}
		],
		"usage": {
			"input_tokens": 120,
			"input_tokens_details": {"cached_tokens": 40},
			"output_tokens": 35,
			"total_tokens": 155
		}
	}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	parsed, err := adp.ParseNonStream(resp)
	if err != nil {
		t.Fatalf("ParseNonStream failed: %v", err)
	}
	if parsed.ID != "resp_abc123" || parsed.Object != "chat.completion" || parsed.Model != "gpt-6.2-sol" {
		t.Fatalf("unexpected metadata: %+v", parsed)
	}
	if len(parsed.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %d", len(parsed.Choices))
	}
	ch := parsed.Choices[0]
	if ch.Message.Content != "Checking weather now." {
		t.Fatalf("unexpected content: %q", ch.Message.Content)
	}
	if ch.Message.ReasoningContent != "Plan step 1." {
		t.Fatalf("unexpected reasoning: %q", ch.Message.ReasoningContent)
	}
	if len(ch.Message.ToolCalls) != 1 || ch.Message.ToolCalls[0].ID != "call_weather_1" || ch.Message.ToolCalls[0].Function.Name != "get_weather" {
		t.Fatalf("unexpected tool calls: %+v", ch.Message.ToolCalls)
	}
	if ch.FinishReason == nil || *ch.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason=tool_calls, got %v", ch.FinishReason)
	}
	if parsed.Usage == nil || parsed.Usage.PromptTokens != 120 || parsed.Usage.CompletionTokens != 35 || parsed.Usage.PromptTokensDetails == nil || parsed.Usage.PromptTokensDetails.CachedTokens != 40 {
		t.Fatalf("unexpected usage: %+v", parsed.Usage)
	}
}

func TestOpenAIResponsesAdaptorParseStreamLine(t *testing.T) {
	adp := NewOpenAIResponsesAdaptor()
	lines := []string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_s1","model":"gpt-6.2-sol","created_at":1760000001}}`,
		`data: {"type":"response.reasoning_summary_text.delta","item_id":"rs_1","delta":"thinking..."}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_1","delta":"Hello "}`,
		`data: {"type":"response.output_text.delta","item_id":"msg_1","delta":"world!"}`,
		`data: {"type":"response.output_text.done","item_id":"msg_1","text":"Hello world!"}`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"call_9","name":"lookup","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"k\":1}"}`,
		`data: {"type":"response.completed","response":{"id":"resp_s1","status":"completed","model":"gpt-6.2-sol","output":[{"type":"function_call","call_id":"call_9"}],"usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70,"input_tokens_details":{"cached_tokens":10}}}}`,
		`data: [DONE]`,
	}

	var gotText, gotReasoning, gotToolArgs, gotToolName, gotFinish string
	var gotUsage *domain.TokenUsage
	var sawRole, sawDone bool

	for _, line := range lines {
		ev, err := adp.ParseStreamLine([]byte(line), "gpt-6.2-sol")
		if err != nil {
			t.Fatalf("ParseStreamLine(%q) error: %v", line, err)
		}
		if ev == nil {
			continue
		}
		if ev.Done {
			sawDone = true
			continue
		}
		if ev.Usage != nil {
			gotUsage = ev.Usage
		}
		if ev.Chunk != nil && len(ev.Chunk.Choices) > 0 {
			c := ev.Chunk.Choices[0]
			if c.Delta.Role == "assistant" {
				sawRole = true
			}
			gotText += c.Delta.Content
			gotReasoning += c.Delta.ReasoningContent
			for _, tc := range c.Delta.ToolCalls {
				if tc.Function.Name != "" {
					gotToolName = tc.Function.Name
				}
				gotToolArgs += tc.Function.Arguments
			}
			if c.FinishReason != nil {
				gotFinish = *c.FinishReason
			}
		}
	}

	if !sawRole || !sawDone {
		t.Fatalf("expected sawRole=true and sawDone=true, got role=%v done=%v", sawRole, sawDone)
	}
	if gotText != "Hello world!" {
		t.Fatalf("expected non-duplicated text 'Hello world!', got %q", gotText)
	}
	if gotReasoning != "thinking..." {
		t.Fatalf("expected reasoning 'thinking...', got %q", gotReasoning)
	}
	if gotToolName != "lookup" || gotToolArgs != `{"k":1}` {
		t.Fatalf("unexpected tool call stream: name=%q args=%q", gotToolName, gotToolArgs)
	}
	if gotFinish != "tool_calls" {
		t.Fatalf("expected finish_reason=tool_calls, got %q", gotFinish)
	}
	if gotUsage == nil || gotUsage.PromptTokens != 50 || gotUsage.CompletionTokens != 20 || gotUsage.PromptTokensDetails == nil || gotUsage.PromptTokensDetails.CachedTokens != 10 {
		t.Fatalf("unexpected usage: %+v", gotUsage)
	}

	// Verify response.failed propagates error cleanly.
	if _, err := adp.ParseStreamLine([]byte(`data: {"type":"response.failed","response":{"error":{"message":"context window exceeded"}}}`), "gpt-6.2-sol"); err == nil {
		t.Fatalf("expected error for response.failed")
	}
}
