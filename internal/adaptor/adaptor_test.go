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

func TestOpenAIAdaptorBuildAndParse(t *testing.T) {
	reg := NewRegistry()
	adp, err := reg.Get("openai")
	if err != nil {
		t.Fatalf("registry Get openai failed: %v", err)
	}

	ch := &domain.Channel{
		ProviderType: "openai",
		BaseURL:      "https://api.example.com/",
		ModelMapping: map[string]string{"gpt-4o": "gpt-4o-2024-11-20"},
	}
	req := &domain.ChatCompletionRequest{
		Model:    "gpt-4o",
		Stream:   true,
		Messages: []domain.ChatMessage{{Role: "user", Content: "hello"}},
	}

	httpReq, actualModel, err := adp.BuildRequest(context.Background(), ch, "sk-upstream", req)
	if err != nil {
		t.Fatalf("BuildRequest failed: %v", err)
	}
	if actualModel != "gpt-4o-2024-11-20" {
		t.Fatalf("actualModel=%q, want gpt-4o-2024-11-20", actualModel)
	}
	if httpReq.URL.String() != "https://api.example.com/v1/chat/completions" {
		t.Fatalf("unexpected URL %q", httpReq.URL.String())
	}
	if got := httpReq.Header.Get("Authorization"); got != "Bearer sk-upstream" {
		t.Fatalf("unexpected Authorization header %q", got)
	}

	var sent domain.ChatCompletionRequest
	_ = json.NewDecoder(httpReq.Body).Decode(&sent)
	if sent.StreamOptions == nil || !sent.StreamOptions.IncludeUsage {
		t.Fatalf("expected StreamOptions.IncludeUsage=true on stream request")
	}

	// Stream parsing
	ev, err := adp.ParseStreamLine([]byte(`data: {"id":"1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`), "gpt-4o")
	if err != nil || ev == nil || ev.DeltaText != "Hi" || ev.Usage == nil || ev.Usage.TotalTokens != 7 {
		t.Fatalf("unexpected parsed SSE chunk: ev=%+v err=%v", ev, err)
	}
	doneEv, err := adp.ParseStreamLine([]byte(`data: [DONE]`), "gpt-4o")
	if err != nil || doneEv == nil || !doneEv.Done {
		t.Fatalf("expected Done=true for [DONE], got %+v err=%v", doneEv, err)
	}
}

func TestAnthropicAdaptorBuildNonStreamAndStream(t *testing.T) {
	reg := NewRegistry()
	adp, err := reg.Get("anthropic")
	if err != nil {
		t.Fatalf("registry Get anthropic failed: %v", err)
	}

	ch := &domain.Channel{
		ProviderType: "anthropic",
		BaseURL:      "http://127.0.0.1:19090",
	}
	req := &domain.ChatCompletionRequest{
		Model:  "claude-3-5-sonnet",
		Stream: true,
		Messages: []domain.ChatMessage{
			{Role: "system", Content: "Be concise."},
			{Role: "user", Content: "Say hi"},
		},
	}

	httpReq, _, err := adp.BuildRequest(context.Background(), ch, "sk-ant-123", req)
	if err != nil {
		t.Fatalf("BuildRequest failed: %v", err)
	}
	if httpReq.URL.String() != "http://127.0.0.1:19090/v1/messages" {
		t.Fatalf("unexpected URL %q", httpReq.URL.String())
	}
	if httpReq.Header.Get("x-api-key") != "sk-ant-123" || httpReq.Header.Get("anthropic-version") == "" {
		t.Fatalf("missing Anthropic auth/version headers: %+v", httpReq.Header)
	}

	var sent map[string]any
	_ = json.NewDecoder(httpReq.Body).Decode(&sent)
	if sent["system"] != "Be concise." {
		t.Fatalf("expected extracted system prompt, got %+v", sent["system"])
	}
	if int(sent["max_tokens"].(float64)) != defaultAnthropicMaxTokens {
		t.Fatalf("expected default max_tokens=%d, got %+v", defaultAnthropicMaxTokens, sent["max_tokens"])
	}

	// Non-stream response conversion
	nonStreamResp := &http.Response{
		StatusCode: 200,
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_1","type":"message","role":"assistant","model":"claude-3-5-sonnet",
			"stop_reason":"end_turn",
			"content":[{"type":"text","text":"Hello from Claude"}],
			"usage":{"input_tokens":12,"output_tokens":4}
		}`)),
	}
	parsedResp, err := adp.ParseNonStream(nonStreamResp)
	if err != nil {
		t.Fatalf("ParseNonStream failed: %v", err)
	}
	if parsedResp.Choices[0].Message.Content != "Hello from Claude" ||
		*parsedResp.Choices[0].FinishReason != "stop" ||
		parsedResp.Usage.TotalTokens != 16 {
		t.Fatalf("unexpected normalized non-stream response: %+v", parsedResp)
	}

	// Stream sequence translation
	lines := []string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-3-5-sonnet","usage":{"input_tokens":10,"output_tokens":0}}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"tok0"}}`,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
	}

	var promptTok, compTok int
	var text strings.Builder
	var sawDone bool
	for _, line := range lines {
		ev, err := adp.ParseStreamLine([]byte(line), "claude-3-5-sonnet")
		if err != nil {
			t.Fatalf("ParseStreamLine(%q) failed: %v", line, err)
		}
		if ev == nil {
			continue
		}
		if ev.Usage != nil {
			if ev.Usage.PromptTokens > 0 {
				promptTok = ev.Usage.PromptTokens
			}
			if ev.Usage.CompletionTokens > 0 {
				compTok = ev.Usage.CompletionTokens
			}
		}
		text.WriteString(ev.DeltaText)
		if ev.Done {
			sawDone = true
		}
	}
	if promptTok != 10 || compTok != 5 || text.String() != "tok0" || !sawDone {
		t.Fatalf("unexpected Anthropic stream translation: prompt=%d comp=%d text=%q done=%v", promptTok, compTok, text.String(), sawDone)
	}
}

func TestAnthropicAdaptorToolsMultimodalAndReasoning(t *testing.T) {
	adp := NewAnthropicAdaptor()
	ch := &domain.Channel{
		ProviderType: "anthropic",
		BaseURL:      "http://127.0.0.1:19090",
	}

	req := &domain.ChatCompletionRequest{
		Model: "claude-3-5-sonnet",
		Tools: []domain.Tool{{
			Type: "function",
			Function: domain.ToolFunction{
				Name:        "query_metrics",
				Description: "Query telemetry metrics",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"service": map[string]any{"type": "string"},
					},
					"required": []string{"service"},
				},
			},
		}},
		ToolChoice: "auto",
		Messages: []domain.ChatMessage{
			{
				Role: "user",
				ContentParts: []domain.ContentPart{
					{Type: "text", Text: "Inspect this dashboard"},
					{Type: "image_url", ImageURL: &domain.ImageURL{URL: "data:image/png;base64,iVBORw0KGgo="}},
				},
			},
			{
				Role: "assistant",
				ToolCalls: []domain.ToolCall{{
					ID:   "call_1",
					Type: "function",
					Function: domain.FunctionCall{
						Name:      "query_metrics",
						Arguments: `{"service":"fluxgate"}`,
					},
				}},
			},
			{
				Role:       "tool",
				ToolCallID: "call_1",
				Content:    `{"p95_ms":16}`,
			},
		},
	}

	httpReq, _, err := adp.BuildRequest(context.Background(), ch, "sk-ant-test", req)
	if err != nil {
		t.Fatalf("BuildRequest multimodal+tools failed: %v", err)
	}

	var sent anthropicRequest
	if err := json.NewDecoder(httpReq.Body).Decode(&sent); err != nil {
		t.Fatalf("decode built anthropic payload: %v", err)
	}
	if len(sent.Tools) != 1 || sent.Tools[0].Name != "query_metrics" {
		t.Fatalf("expected converted anthropic tool, got %+v", sent.Tools)
	}
	if len(sent.Messages) != 3 {
		t.Fatalf("expected 3 anthropic messages, got %d", len(sent.Messages))
	}
	if len(sent.Messages[0].Content) != 2 || sent.Messages[0].Content[1].Type != "image" || sent.Messages[0].Content[1].Source.Data != "iVBORw0KGgo=" {
		t.Fatalf("expected base64 image block, got %+v", sent.Messages[0].Content)
	}
	if sent.Messages[1].Content[0].Type != "tool_use" || sent.Messages[2].Role != "user" || sent.Messages[2].Content[0].Type != "tool_result" {
		t.Fatalf("expected tool_use and tool_result blocks, got msg1=%+v msg2=%+v", sent.Messages[1], sent.Messages[2])
	}

	// Non-stream tool_use + thinking + cached tokens
	resp := &http.Response{
		StatusCode: 200,
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_tools","model":"claude-3-5-sonnet","stop_reason":"tool_use",
			"content":[
				{"type":"thinking","thinking":"Checking metrics first"},
				{"type":"tool_use","id":"toolu_123","name":"query_metrics","input":{"service":"fluxgate"}}
			],
			"usage":{"input_tokens":50,"output_tokens":12,"cache_read_input_tokens":30}
		}`)),
	}
	parsed, err := adp.ParseNonStream(resp)
	if err != nil {
		t.Fatalf("ParseNonStream failed: %v", err)
	}
	if len(parsed.Choices[0].Message.ToolCalls) != 1 || parsed.Choices[0].Message.ToolCalls[0].Function.Name != "query_metrics" {
		t.Fatalf("expected parsed OpenAI ToolCalls, got %+v", parsed.Choices[0].Message)
	}
	if *parsed.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason=tool_calls, got %q", *parsed.Choices[0].FinishReason)
	}
	if parsed.Choices[0].Message.ReasoningContent != "Checking metrics first" {
		t.Fatalf("unexpected reasoning content: %q", parsed.Choices[0].Message.ReasoningContent)
	}
	if parsed.Usage.PromptTokensDetails == nil || parsed.Usage.PromptTokensDetails.CachedTokens != 30 {
		t.Fatalf("expected cached tokens=30, got %+v", parsed.Usage)
	}

	// Stream tool_use + thinking_delta
	streamLines := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_s1","name":"query_metrics","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"service\":\"gw\"}"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"step1"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
	}
	var gotToolName, gotToolArgs, gotThink, gotFinish string
	for _, line := range streamLines {
		ev, err := adp.ParseStreamLine([]byte(line), "claude-3-5-sonnet")
		if err != nil {
			t.Fatalf("ParseStreamLine(%s) failed: %v", line, err)
		}
		if ev == nil || ev.Chunk == nil {
			continue
		}
		d := ev.Chunk.Choices[0].Delta
		if len(d.ToolCalls) > 0 {
			if d.ToolCalls[0].Function.Name != "" {
				gotToolName = d.ToolCalls[0].Function.Name
			}
			gotToolArgs += d.ToolCalls[0].Function.Arguments
		}
		gotThink += d.ReasoningContent
		if ev.Chunk.Choices[0].FinishReason != nil {
			gotFinish = *ev.Chunk.Choices[0].FinishReason
		}
	}
	if gotToolName != "query_metrics" || gotToolArgs != `{"service":"gw"}` || gotThink != "step1" || gotFinish != "tool_calls" {
		t.Fatalf("unexpected stream tool/thinking translation: name=%q args=%q think=%q finish=%q", gotToolName, gotToolArgs, gotThink, gotFinish)
	}
}
