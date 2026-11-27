package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage6AProtocolsDynamicPricingEmbeddingsAndRerank(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Mock1: primary OpenAI channel (supports chat/reasoning/embeddings/rerank)
	mock1 := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-openai",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 6,
	})
	tsMock1 := httptest.NewServer(mock1)
	defer tsMock1.Close()

	// Mock2: backup Anthropic channel (/v1/messages)
	mock2 := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-anthropic",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 5,
	})
	tsMock2 := httptest.NewServer(mock2)
	defer tsMock2.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)
	mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "primary-openai",
		"provider_type": "openai",
		"base_url":      tsMock1.URL,
		"api_key":       "sk-up-openai-1",
		"models":        []string{"gpt-4o", "deepseek-reasoner", "text-embedding-3-small", "bge-reranker-v2-m3"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})
	ch2ID := mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "backup-anthropic",
		"provider_type": "anthropic",
		"base_url":      tsMock2.URL,
		"api_key":       "sk-up-anthropic-2",
		"models":        []string{"gpt-4o"},
		"model_mapping": map[string]string{"gpt-4o": "claude-3-5-sonnet-latest"},
		"tier_groups":   []string{"default"},
		"priority":      5,
	})
	_, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "stage6a-key")

	// 1. Embeddings request
	embBody := `{"model":"text-embedding-3-small","input":["FluxGate gateway","Redis Lua quota"]}`
	embReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/embeddings", strings.NewReader(embBody))
	embReq.Header.Set("Authorization", "Bearer "+rawKey)
	embReq.Header.Set("Content-Type", "application/json")
	embResp, err := http.DefaultClient.Do(embReq)
	if err != nil || embResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/embeddings failed: resp=%+v err=%v", embResp, err)
	}
	var embOut domain.EmbeddingResponse
	_ = json.NewDecoder(embResp.Body).Decode(&embOut)
	_ = embResp.Body.Close()
	if len(embOut.Data) != 2 {
		t.Fatalf("expected 2 embeddings, got %+v", embOut)
	}

	// 2. Rerank request after dynamically updating bge-reranker-v2-m3 price (per_call_micro = 777)
	upsertBody := `{"model":"bge-reranker-v2-m3","model_type":"rerank","input_micro_per_1k":100,"output_micro_per_1k":0,"per_call_micro":777,"status":1}`
	upReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/pricings", strings.NewReader(upsertBody))
	upReq.Header.Set("Authorization", "Bearer "+adminTok)
	upReq.Header.Set("Content-Type", "application/json")
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil || upResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/pricings failed: resp=%+v err=%v", upResp, err)
	}
	_ = upResp.Body.Close()

	rrBody := `{"model":"bge-reranker-v2-m3","query":"FluxGate Lua","documents":["Python sync proxy","FluxGate Lua two-phase reserve","Random note"],"top_n":2}`
	rrReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/rerank", strings.NewReader(rrBody))
	rrReq.Header.Set("Authorization", "Bearer "+rawKey)
	rrReq.Header.Set("Content-Type", "application/json")
	rrResp, err := http.DefaultClient.Do(rrReq)
	if err != nil || rrResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/rerank failed: resp=%+v err=%v", rrResp, err)
	}
	var rrOut domain.RerankResponse
	_ = json.NewDecoder(rrResp.Body).Decode(&rrOut)
	_ = rrResp.Body.Close()
	if len(rrOut.Results) != 2 || rrOut.Results[0].Index != 1 {
		t.Fatalf("expected document #1 ranked first with top_n=2, got %+v", rrOut.Results)
	}

	// 3. Reasoning model streaming (deepseek-reasoner -> emits reasoning_content deltas)
	reasonReqBody := `{"model":"deepseek-reasoner","stream":true,"messages":[{"role":"user","content":"Why two phase reserve?"}]}`
	rReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(reasonReqBody))
	rReq.Header.Set("Authorization", "Bearer "+rawKey)
	rReq.Header.Set("Content-Type", "application/json")
	rResp, err := http.DefaultClient.Do(rReq)
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/chat/completions deepseek-reasoner failed: resp=%+v err=%v", rResp, err)
	}
	var gotReasoning, gotAnswer strings.Builder
	sc := bufio.NewScanner(rResp.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}
		var chunk domain.ChatStreamChunk
		_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk)
		if len(chunk.Choices) > 0 {
			gotReasoning.WriteString(chunk.Choices[0].Delta.ReasoningContent)
			gotAnswer.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	_ = rResp.Body.Close()
	if gotReasoning.Len() == 0 || gotAnswer.Len() == 0 {
		t.Fatalf("expected both reasoning_content and content from deepseek-reasoner, got reasoning=%q answer=%q", gotReasoning.String(), gotAnswer.String())
	}

	// 4. Function calling failover: force 503 on OpenAI mock1 -> fails over to Anthropic mock2 and translates tool_use -> tool_calls!
	p := mock1.Profile()
	p.Rate503 = 1.0
	mock1.SetProfile(p)

	toolReqBody, _ := json.Marshal(map[string]any{
		"model":  "gpt-4o",
		"stream": false,
		"tools": []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":        "get_gateway_health",
				"description": "Inspect live gateway metrics",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"service": map[string]any{"type": "string"},
					},
					"required": []string{"service"},
				},
			},
		}},
		"messages": []map[string]any{{
			"role":    "user",
			"content": "Check gateway health",
		}},
	})
	tReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", bytes.NewReader(toolReqBody))
	tReq.Header.Set("Authorization", "Bearer "+rawKey)
	tReq.Header.Set("Content-Type", "application/json")
	tResp, err := http.DefaultClient.Do(tReq)
	if err != nil {
		t.Fatalf("tool failover request failed: %v", err)
	}
	rawToolResp, _ := io.ReadAll(tResp.Body)
	_ = tResp.Body.Close()
	if tResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after tool failover to anthropic, got %d body=%s", tResp.StatusCode, string(rawToolResp))
	}
	if tResp.Header.Get("X-FluxGate-Channel-Id") != "2" || ch2ID != 2 {
		t.Fatalf("expected failover to ch2 (%d), got %q", ch2ID, tResp.Header.Get("X-FluxGate-Channel-Id"))
	}
	var parsedToolResp domain.ChatCompletionResponse
	if err := json.Unmarshal(rawToolResp, &parsedToolResp); err != nil {
		t.Fatalf("decode tool response: %v", err)
	}
	if len(parsedToolResp.Choices) == 0 || len(parsedToolResp.Choices[0].Message.ToolCalls) != 1 || parsedToolResp.Choices[0].Message.ToolCalls[0].Function.Name != "get_gateway_health" {
		t.Fatalf("expected translated tool_calls from anthropic backup, got %+v", parsedToolResp)
	}

	// Verify dynamic pricing billed >= per_call_micro (777) on the rerank audit log.
	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}
	logs := mustGetLogs(t, gw.URL, adminTok)
	var foundRerankLog bool
	for _, lg := range logs {
		if lg.RequestedModel == "bge-reranker-v2-m3" {
			foundRerankLog = true
			if lg.CostQuota < 777 {
				t.Fatalf("expected rerank cost_quota >= 777 from dynamic pricing, got %d", lg.CostQuota)
			}
		}
	}
	if !foundRerankLog {
		t.Fatalf("rerank usage log not found among %d logs", len(logs))
	}
}
