package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestOpenAIResponsesAutoFallbackAndCacheE2E(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var chatHits atomic.Int32
	var responsesHits atomic.Int32

	// Mock upstream emulating New-API / OpenAI Responses-only models:
	// - gpt-6.2-sol & gpt-6.2-direct reject /v1/chat/completions with a 400 pointing to /v1/responses.
	// - bad-param-model returns a generic 400 (must NOT trigger fallback).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatHits.Add(1)
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			model, _ := req["model"].(string)
			w.Header().Set("Content-Type", "application/json")
			if model == "bad-param-model" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{
						"message": "temperature must be between 0 and 2",
						"type":    "invalid_request_error",
					},
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": fmt.Sprintf("模型 %s 不支持 /v1/chat/completions 接口，请改用 /v1/responses (OpenAI Responses API)。Model %s does not support /v1/chat/completions, please use /v1/responses instead.", model, model),
					"type":    "new_api_error",
				},
			})

		case "/v1/responses":
			responsesHits.Add(1)
			var req struct {
				Model        string `json:"model"`
				Instructions string `json:"instructions"`
				Stream       bool   `json:"stream"`
				Store        bool   `json:"store"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Store {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"store must be false"}}`))
				return
			}
			if req.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher, _ := w.(http.Flusher)
				frames := []string{
					fmt.Sprintf("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_1\",\"model\":%q,\"created_at\":1760000100}}\n\n", req.Model),
					"event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_1\",\"delta\":\"analyzing\"}\n\n",
					"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"delta\":\"Reserve-\"}\n\n",
					"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"delta\":\"Settle OK\"}\n\n",
					fmt.Sprintf("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream_1\",\"status\":\"completed\",\"model\":%q,\"output\":[{\"type\":\"message\"}],\"usage\":{\"input_tokens\":30,\"output_tokens\":12,\"total_tokens\":42,\"input_tokens_details\":{\"cached_tokens\":5}}}}\n\n", req.Model),
				}
				for _, f := range frames {
					_, _ = w.Write([]byte(f))
					if flusher != nil {
						flusher.Flush()
					}
				}
				return
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "resp_sync_1",
				"object":     "response",
				"created_at": 1760000200,
				"status":     "completed",
				"model":      req.Model,
				"output": []map[string]any{
					{
						"type": "message",
						"role": "assistant",
						"content": []map[string]any{
							{"type": "output_text", "text": "Direct responses reply!"},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":         25,
					"output_tokens":        10,
					"total_tokens":         35,
					"input_tokens_details": map[string]any{"cached_tokens": 8},
				},
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("error", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	// Seed tenant + API key + Responses-only upstream channel via Admin API.
	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)

	st, tenantResp := doAdminJSON[domain.Tenant](t, http.MethodPost, gw.URL+"/api/admin/tenants", adminTok, map[string]any{
		"name":        "resp-tenant",
		"tier_group":  "vip",
		"total_quota": 10_000_000,
		"rpm_limit":   100,
		"tpm_limit":   100_000,
	})
	if st != http.StatusCreated {
		t.Fatalf("create tenant failed: %d", st)
	}
	st, keyResp := doAdminJSON[struct {
		RawKey string `json:"raw_key"`
	}](t, http.MethodPost, gw.URL+"/api/admin/api-keys", adminTok, map[string]any{
		"tenant_id":   tenantResp.ID,
		"name":        "resp-key",
		"quota_limit": -1,
	})
	if st != http.StatusCreated || keyResp.RawKey == "" {
		t.Fatalf("create key failed: %d", st)
	}

	st, _ = doAdminJSON[domain.Channel](t, http.MethodPost, gw.URL+"/api/admin/channels", adminTok, map[string]any{
		"name":          "newapi-responses-ch",
		"provider_type": "openai",
		"vendor":        "openai",
		"base_url":      upstream.URL + "/v1",
		"api_key":       "sk-upstream",
		"models":        []string{"gpt-6.2-sol", "gpt-6.2-direct", "bad-param-model"},
		"tier_groups":   []string{"vip"},
		"priority":      10,
		"weight":        100,
	})
	if st != http.StatusCreated {
		t.Fatalf("create channel failed: %d", st)
	}

	// Mark gpt-6.2-direct with explicit "responses" capability so it bypasses /v1/chat/completions immediately.
	st, _ = doAdminJSON[domain.ModelPricing](t, http.MethodPost, gw.URL+"/api/admin/pricings", adminTok, map[string]any{
		"model":        "gpt-6.2-direct",
		"display_name": "GPT 6.2 Direct",
		"model_type":   "chat",
		"capabilities": []string{"chat", "stream", "responses"},
		"input_price":  500,
		"output_price": 1500,
	})
	if st != http.StatusOK && st != http.StatusCreated {
		t.Fatalf("upsert pricing failed: %d", st)
	}

	// 1) Streaming request to gpt-6.2-sol: probes chat/completions (400) -> auto-switches to /v1/responses -> streams OpenAI SSE!
	req1, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-6.2-sol",
		"stream":true,
		"max_tokens":256,
		"messages":[{"role":"system","content":"sys"},{"role":"user","content":"explain reserve-settle"}]
	}`))
	req1.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("stream request failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after auto-fallback, got %d", resp1.StatusCode)
	}
	if got := resp1.Header.Get("X-FluxGate-Upstream-API"); got != "responses" {
		t.Fatalf("expected X-FluxGate-Upstream-API=responses, got %q", got)
	}

	var streamedContent, streamedReasoning string
	var sawDone bool
	scanner := bufio.NewScanner(resp1.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			sawDone = true
			continue
		}
		var chunk domain.ChatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatalf("invalid SSE chunk %q: %v", data, err)
		}
		if len(chunk.Choices) > 0 {
			streamedContent += chunk.Choices[0].Delta.Content
			streamedReasoning += chunk.Choices[0].Delta.ReasoningContent
		}
	}
	if !sawDone || streamedContent != "Reserve-Settle OK" || streamedReasoning != "analyzing" {
		t.Fatalf("unexpected SSE output: done=%v content=%q reasoning=%q", sawDone, streamedContent, streamedReasoning)
	}
	if chatHits.Load() != 1 || responsesHits.Load() != 1 {
		t.Fatalf("expected 1 chat probe + 1 responses hit, got chat=%d responses=%d", chatHits.Load(), responsesHits.Load())
	}

	// 2) Second request to gpt-6.2-sol (non-stream): MUST hit cache and go straight to /v1/responses with zero chat probe!
	req2, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-6.2-sol",
		"stream":false,
		"messages":[{"role":"user","content":"second call"}]
	}`))
	req2.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("non-stream cached request failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cached responses call, got %d", resp2.StatusCode)
	}
	var out2 domain.ChatCompletionResponse
	if err := json.NewDecoder(resp2.Body).Decode(&out2); err != nil {
		t.Fatalf("decode non-stream response: %v", err)
	}
	if len(out2.Choices) != 1 || out2.Choices[0].Message.Content != "Direct responses reply!" {
		t.Fatalf("unexpected non-stream content: %+v", out2.Choices)
	}
	if out2.Usage == nil || out2.Usage.PromptTokens != 25 || out2.Usage.CompletionTokens != 10 {
		t.Fatalf("unexpected non-stream usage: %+v", out2.Usage)
	}
	if chatHits.Load() != 1 || responsesHits.Load() != 2 {
		t.Fatalf("expected cache hit (chatHits=1, responsesHits=2), got chat=%d responses=%d", chatHits.Load(), responsesHits.Load())
	}

	// 3) Explicit "responses" capability on gpt-6.2-direct: zero chat probe even on very first request!
	req3, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-6.2-direct",
		"stream":false,
		"messages":[{"role":"user","content":"hello direct"}]
	}`))
	req3.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
	req3.Header.Set("Content-Type", "application/json")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatalf("explicit responses request failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for explicit responses capability, got %d", resp3.StatusCode)
	}
	if chatHits.Load() != 1 || responsesHits.Load() != 3 {
		t.Fatalf("expected explicit responses fast-path (chatHits=1, responsesHits=3), got chat=%d responses=%d", chatHits.Load(), responsesHits.Load())
	}

	// 4) Ordinary 400 error (not mentioning responses) must NOT fallback to /v1/responses.
	req4, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"bad-param-model",
		"stream":false,
		"messages":[{"role":"user","content":"trigger generic 400"}]
	}`))
	req4.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
	req4.Header.Set("Content-Type", "application/json")
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatalf("generic 400 request failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for generic invalid_request_error, got %d", resp4.StatusCode)
	}
	if chatHits.Load() != 2 || responsesHits.Load() != 3 {
		t.Fatalf("generic 400 must not trigger responses fallback: chat=%d responses=%d", chatHits.Load(), responsesHits.Load())
	}
}
