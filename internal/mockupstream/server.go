// Package mockupstream implements a programmable OpenAI and Anthropic compatible
// mock LLM upstream server with SSE streaming, latency simulation, and chaos injection.
package mockupstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

// ChaosProfile configures latency and probabilistic error injection for the mock server.
type ChaosProfile struct {
	ProviderName            string  `json:"provider_name"`
	BaseTTFTMs              int     `json:"base_ttft_ms"`
	BaseTPOTMs              int     `json:"base_tpot_ms"`
	DefaultCompletionTokens int     `json:"default_completion_tokens"`
	Rate429                 float64 `json:"rate_429"`
	RetryAfterSec           int     `json:"retry_after_sec"`
	Rate503                 float64 `json:"rate_503"`
	MidStreamDropRate       float64 `json:"mid_stream_drop_rate"`
}

// DefaultChaosProfile returns safe baseline latency and zero fault injection.
func DefaultChaosProfile() ChaosProfile {
	return ChaosProfile{
		ProviderName:            "mock-upstream",
		BaseTTFTMs:              80,
		BaseTPOTMs:              15,
		DefaultCompletionTokens: 24,
		RetryAfterSec:           5,
	}
}

// Stats exposes runtime counters for tests and k6 load verification.
type Stats struct {
	TotalRequests   int64 `json:"total_requests"`
	ActiveStreams   int64 `json:"active_streams"`
	CanceledStreams int64 `json:"canceled_streams"`
	InjectedErrors  int64 `json:"injected_errors"`
	DroppedStreams  int64 `json:"dropped_streams"`
}

// Server serves OpenAI, Anthropic, and admin chaos/stats endpoints over HTTP.
type Server struct {
	mu      sync.RWMutex
	profile ChaosProfile
	mux     *http.ServeMux

	totalRequests   atomic.Int64
	activeStreams   atomic.Int64
	canceledStreams atomic.Int64
	injectedErrors  atomic.Int64
	droppedStreams  atomic.Int64
}

// NewServer constructs a mock upstream HTTP handler initialized with profile.
func NewServer(profile ChaosProfile) *Server {
	if profile.ProviderName == "" {
		profile.ProviderName = "mock-upstream"
	}
	if profile.DefaultCompletionTokens <= 0 {
		profile.DefaultCompletionTokens = 24
	}
	if profile.RetryAfterSec <= 0 {
		profile.RetryAfterSec = 5
	}

	s := &Server{
		profile: profile,
		mux:     http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /admin/stats", s.handleStats)
	s.mux.HandleFunc("GET /admin/chaos", s.handleGetChaos)
	s.mux.HandleFunc("PUT /admin/chaos", s.handlePutChaos)
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
	s.mux.HandleFunc("GET /openai/models", s.handleModels)
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleOpenAIChat)
	s.mux.HandleFunc("POST /v1/messages", s.handleAnthropicMessages)
	s.mux.HandleFunc("POST /v1/embeddings", s.handleEmbeddings)
	s.mux.HandleFunc("POST /v1/rerank", s.handleRerank)
	s.mux.HandleFunc("POST /v1/images/generations", s.handleImageGenerations)
	s.mux.HandleFunc("POST /v1/audio/speech", s.handleAudioSpeech)
	s.mux.HandleFunc("POST /v1/audio/transcriptions", s.handleAudioTranscriptions)
	// Azure OpenAI deployment routes
	s.mux.HandleFunc("POST /openai/deployments/{deployment}/chat/completions", s.handleOpenAIChat)
	s.mux.HandleFunc("POST /openai/deployments/{deployment}/embeddings", s.handleEmbeddings)
	s.mux.HandleFunc("POST /openai/deployments/{deployment}/images/generations", s.handleImageGenerations)
	s.mux.HandleFunc("POST /openai/deployments/{deployment}/audio/speech", s.handleAudioSpeech)
	s.mux.HandleFunc("POST /openai/deployments/{deployment}/audio/transcriptions", s.handleAudioTranscriptions)
	return s
}

// ServeHTTP dispatches incoming requests through the internal ServeMux.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// Stats returns a snapshot of current runtime counters.
func (s *Server) Stats() Stats {
	return Stats{
		TotalRequests:   s.totalRequests.Load(),
		ActiveStreams:   s.activeStreams.Load(),
		CanceledStreams: s.canceledStreams.Load(),
		InjectedErrors:  s.injectedErrors.Load(),
		DroppedStreams:  s.droppedStreams.Load(),
	}
}

// Profile returns a thread-safe copy of the active chaos configuration.
func (s *Server) Profile() ChaosProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.profile
}

// SetProfile updates the active chaos configuration at runtime.
func (s *Server) SetProfile(p ChaosProfile) {
	if p.DefaultCompletionTokens <= 0 {
		p.DefaultCompletionTokens = 24
	}
	if p.RetryAfterSec <= 0 {
		p.RetryAfterSec = 5
	}
	s.mu.Lock()
	s.profile = p
	s.mu.Unlock()
}

type requestPlan struct {
	ttftMs          int
	tpotMs          int
	tokens          int
	forceStatus     int
	retryAfterSec   int
	dropAfterChunks int
}

func (s *Server) buildRequestPlan(r *http.Request, maxTokens *int) requestPlan {
	p := s.Profile()
	plan := requestPlan{
		ttftMs:        p.BaseTTFTMs,
		tpotMs:        p.BaseTPOTMs,
		tokens:        p.DefaultCompletionTokens,
		retryAfterSec: p.RetryAfterSec,
	}

	if v, ok := parseNonNegIntHeader(r, "X-Mock-TTFT-Ms"); ok {
		plan.ttftMs = v
	}
	if v, ok := parseNonNegIntHeader(r, "X-Mock-TPOT-Ms"); ok {
		plan.tpotMs = v
	}
	if v, ok := parseNonNegIntHeader(r, "X-Mock-Tokens"); ok && v > 0 {
		plan.tokens = v
	}
	if maxTokens != nil && *maxTokens > 0 && *maxTokens < plan.tokens {
		plan.tokens = *maxTokens
	}
	if v, ok := parseNonNegIntHeader(r, "X-Mock-Retry-After"); ok && v > 0 {
		plan.retryAfterSec = v
	}
	if v, ok := parseNonNegIntHeader(r, "X-Mock-Drop-After-Chunks"); ok && v > 0 {
		plan.dropAfterChunks = v
	}

	// Deterministic API key triggers for L1 circuit-breaker testing.
	cred := extractCredential(r)
	switch {
	case strings.Contains(cred, "invalid-key"):
		plan.forceStatus = http.StatusUnauthorized
	case strings.Contains(cred, "exhausted-key"):
		plan.forceStatus = http.StatusPaymentRequired
	}

	if v, ok := parseNonNegIntHeader(r, "X-Mock-Force-Status"); ok && v >= 400 {
		plan.forceStatus = v
	}

	// Probabilistic fault injection if no deterministic status override was supplied.
	if plan.forceStatus == 0 && (p.Rate429 > 0 || p.Rate503 > 0) {
		roll := rand.Float64()
		if roll < p.Rate429 {
			plan.forceStatus = http.StatusTooManyRequests
		} else if roll < p.Rate429+p.Rate503 {
			plan.forceStatus = http.StatusServiceUnavailable
		}
	}

	if plan.forceStatus == 0 && plan.dropAfterChunks == 0 && p.MidStreamDropRate > 0 {
		if rand.Float64() < p.MidStreamDropRate {
			plan.dropAfterChunks = max(1, plan.tokens/2)
		}
	}

	return plan
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"service": "mock-upstream",
	})
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Stats())
}

func (s *Server) handleGetChaos(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Profile())
}

func (s *Server) handlePutChaos(w http.ResponseWriter, r *http.Request) {
	var p ChaosProfile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if p.Rate429 < 0 || p.Rate503 < 0 || p.Rate429+p.Rate503 > 1.0 || p.MidStreamDropRate < 0 || p.MidStreamDropRate > 1.0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_chaos_rates", "chaos error rates must be in [0, 1] and rate_429 + rate_503 <= 1")
		return
	}
	if p.ProviderName == "" {
		p.ProviderName = s.Profile().ProviderName
	}
	s.SetProfile(p)
	writeJSON(w, http.StatusOK, s.Profile())
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	catalog := []struct {
		ID    string `json:"id"`
		Owner string `json:"owned_by"`
	}{
		{"gpt-4o", "openai"},
		{"gpt-4o-mini", "openai"},
		{"deepseek-chat", "deepseek"},
		{"deepseek-reasoner", "deepseek"},
		{"deepseek-v3", "deepseek"},
		{"deepseek-r1", "deepseek"},
		{"qwen-max", "qwen"},
		{"qwen2.5-72b-instruct", "qwen"},
		{"glm-4-plus", "zhipu"},
		{"claude-3-5-sonnet", "anthropic"},
		{"text-embedding-3-small", "openai"},
		{"bge-m3", "baai"},
		{"bge-reranker-v2-m3", "baai"},
		{"dall-e-3", "openai"},
		{"gpt-image-1", "openai"},
		{"tts-1", "openai"},
		{"tts-1-hd", "openai"},
		{"whisper-1", "openai"},
	}
	now := time.Now().Unix()
	data := make([]map[string]any, 0, len(catalog))
	for _, m := range catalog {
		item := map[string]any{
			"id":       m.ID,
			"object":   "model",
			"created":  now,
			"owned_by": m.Owner,
		}
		if strings.HasPrefix(r.URL.Path, "/openai/") {
			item["model"] = m.ID
			item["status"] = "succeeded"
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

func (s *Server) handleOpenAIChat(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	var req domain.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		if dep := strings.TrimSpace(r.PathValue("deployment")); dep != "" {
			req.Model = dep
		} else {
			req.Model = "gpt-4o-mini"
		}
	}

	plan := s.buildRequestPlan(r, req.MaxTokens)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}

	promptTokens := estimatePromptTokens(req.Messages)
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		if req.Stream {
			s.canceledStreams.Add(1)
		}
		return
	}

	if !req.Stream {
		totalGenWait := time.Duration(plan.tpotMs*plan.tokens) * time.Millisecond
		if !cancellableSleep(r.Context(), totalGenWait) {
			return
		}
		if shouldReturnToolCall(req.Tools, req.Messages) {
			tc := buildMockToolCall(req.Tools[0])
			finish := "tool_calls"
			writeJSON(w, http.StatusOK, domain.ChatCompletionResponse{
				ID:      "chatcmpl-" + idgen.NewUUIDv7(),
				Object:  "chat.completion",
				Created: time.Now().Unix(),
				Model:   req.Model,
				Choices: []domain.ChatChoice{
					{
						Index: 0,
						Message: domain.ChatMessage{
							Role:      "assistant",
							ToolCalls: []domain.ToolCall{tc},
						},
						FinishReason: &finish,
					},
				},
				Usage: &domain.TokenUsage{
					PromptTokens:     promptTokens,
					CompletionTokens: 16,
					TotalTokens:      promptTokens + 16,
				},
			})
			return
		}
		var reasoning string
		if shouldEmitReasoning(r, req.Model) {
			reasoning = "1. 分析请求上下文与用户意图。\n2. 核对 FluxGate 配额预冻结与渠道延迟指标。\n3. 组织简洁准确的技术结论。"
		}
		content := buildMockText(plan.tokens)
		stopReason := "stop"
		writeJSON(w, http.StatusOK, domain.ChatCompletionResponse{
			ID:      "chatcmpl-" + idgen.NewUUIDv7(),
			Object:  "chat.completion",
			Created: time.Now().Unix(),
			Model:   req.Model,
			Choices: []domain.ChatChoice{
				{
					Index: 0,
					Message: domain.ChatMessage{
						Role:             "assistant",
						ReasoningContent: reasoning,
						Content:          content,
					},
					FinishReason: &stopReason,
				},
			},
			Usage: &domain.TokenUsage{
				PromptTokens:     promptTokens,
				CompletionTokens: plan.tokens,
				TotalTokens:      promptTokens + plan.tokens,
			},
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "streaming_unsupported", "response writer does not support flushing")
		return
	}

	prepareSSEHeaders(w)
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	streamID := "chatcmpl-" + idgen.NewUUIDv7()
	created := time.Now().Unix()

	// Emit initial assistant role chunk immediately after TTFT delay.
	writeSSEData(w, domain.ChatStreamChunk{
		ID:      streamID,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   req.Model,
		Choices: []domain.ChatStreamChoice{
			{
				Index: 0,
				Delta: domain.ChatStreamDelta{Role: "assistant"},
			},
		},
	})
	flusher.Flush()

	if shouldReturnToolCall(req.Tools, req.Messages) {
		tc := buildMockToolCall(req.Tools[0])
		idx := 0
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{
				{
					Index: 0,
					Delta: domain.ChatStreamDelta{
						ToolCalls: []domain.ToolCall{{
							Index:    &idx,
							ID:       tc.ID,
							Type:     "function",
							Function: domain.FunctionCall{Name: tc.Function.Name, Arguments: ""},
						}},
					},
				},
			},
		})
		flusher.Flush()
		_ = cancellableSleep(r.Context(), time.Duration(plan.tpotMs)*time.Millisecond)
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{
				{
					Index: 0,
					Delta: domain.ChatStreamDelta{
						ToolCalls: []domain.ToolCall{{
							Index:    &idx,
							Function: domain.FunctionCall{Arguments: tc.Function.Arguments},
						}},
					},
				},
			},
		})
		finish := "tool_calls"
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{
				{Index: 0, Delta: domain.ChatStreamDelta{}, FinishReason: &finish},
			},
		})
		if req.StreamOptions == nil || req.StreamOptions.IncludeUsage {
			writeSSEData(w, domain.ChatStreamChunk{
				ID:      streamID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   req.Model,
				Choices: []domain.ChatStreamChoice{},
				Usage: &domain.TokenUsage{
					PromptTokens:     promptTokens,
					CompletionTokens: 16,
					TotalTokens:      promptTokens + 16,
				},
			})
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}

	reasoningTokens := 0
	if shouldEmitReasoning(r, req.Model) {
		thoughts := []string{
			"正在分析请求参数与上下文语义；",
			"检查分布式限流与 Lua 预扣状态；",
			"评估上游通道 TTFT/TPOT 负载评分；",
			"开始流式输出最终回答。",
		}
		for _, th := range thoughts {
			if !cancellableSleep(r.Context(), time.Duration(plan.tpotMs)*time.Millisecond) {
				s.canceledStreams.Add(1)
				return
			}
			reasoningTokens += 4
			writeSSEData(w, domain.ChatStreamChunk{
				ID:      streamID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   req.Model,
				Choices: []domain.ChatStreamChoice{
					{Index: 0, Delta: domain.ChatStreamDelta{ReasoningContent: th}},
				},
			})
			flusher.Flush()
		}
	}

	for i := 0; i < plan.tokens; i++ {
		if plan.dropAfterChunks > 0 && i >= plan.dropAfterChunks {
			s.abortMidStream(w)
			return
		}
		if !cancellableSleep(r.Context(), time.Duration(plan.tpotMs)*time.Millisecond) {
			s.canceledStreams.Add(1)
			return
		}
		tok := tokenWord(i)
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{
				{
					Index: 0,
					Delta: domain.ChatStreamDelta{Content: tok},
				},
			},
		})
		flusher.Flush()
	}

	stopReason := "stop"
	writeSSEData(w, domain.ChatStreamChunk{
		ID:      streamID,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   req.Model,
		Choices: []domain.ChatStreamChoice{
			{
				Index:        0,
				Delta:        domain.ChatStreamDelta{},
				FinishReason: &stopReason,
			},
		},
	})
	if req.StreamOptions == nil || req.StreamOptions.IncludeUsage {
		totalComp := plan.tokens + reasoningTokens
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{},
			Usage: &domain.TokenUsage{
				PromptTokens:     promptTokens,
				CompletionTokens: totalComp,
				TotalTokens:      promptTokens + totalComp,
			},
		})
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	MaxTokens int                `json:"max_tokens"`
	Stream    bool               `json:"stream,omitempty"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
}

func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	var req anthropicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "claude-3-5-sonnet-latest"
	}

	var maxTokPtr *int
	if req.MaxTokens > 0 {
		maxTokPtr = &req.MaxTokens
	}
	plan := s.buildRequestPlan(r, maxTokPtr)
	if s.maybeWriteInjectedError(w, plan, true) {
		return
	}

	inputTokens := estimateAnthropicInputTokens(req)
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		if req.Stream {
			s.canceledStreams.Add(1)
		}
		return
	}

	wantToolUse := len(req.Tools) > 0 && !anthropicHasTrailingToolResult(req.Messages)

	msgID := "msg_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")
	if !req.Stream {
		totalGenWait := time.Duration(plan.tpotMs*plan.tokens) * time.Millisecond
		if !cancellableSleep(r.Context(), totalGenWait) {
			return
		}
		if wantToolUse {
			toolInput := buildMockToolArgsMap(req.Tools[0].Name, req.Tools[0].InputSchema)
			writeJSON(w, http.StatusOK, map[string]any{
				"id":          msgID,
				"type":        "message",
				"role":        "assistant",
				"model":       req.Model,
				"stop_reason": "tool_use",
				"content": []map[string]any{
					{
						"type":  "tool_use",
						"id":    "toolu_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")[:12],
						"name":  req.Tools[0].Name,
						"input": toolInput,
					},
				},
				"usage": map[string]int{
					"input_tokens":  inputTokens,
					"output_tokens": 16,
				},
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          msgID,
			"type":        "message",
			"role":        "assistant",
			"model":       req.Model,
			"stop_reason": "end_turn",
			"content": []map[string]string{
				{"type": "text", "text": buildMockText(plan.tokens)},
			},
			"usage": map[string]int{
				"input_tokens":  inputTokens,
				"output_tokens": plan.tokens,
			},
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAnthropicError(w, http.StatusInternalServerError, "api_error", "streaming unsupported")
		return
	}

	prepareSSEHeaders(w)
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	writeNamedSSE(w, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":      msgID,
			"type":    "message",
			"role":    "assistant",
			"model":   req.Model,
			"content": []any{},
			"usage": map[string]int{
				"input_tokens":  inputTokens,
				"output_tokens": 0,
			},
		},
	})

	if wantToolUse {
		toolID := "toolu_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")[:12]
		argsBytes, _ := json.Marshal(buildMockToolArgsMap(req.Tools[0].Name, req.Tools[0].InputSchema))
		writeNamedSSE(w, "content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": 0,
			"content_block": map[string]any{
				"type":  "tool_use",
				"id":    toolID,
				"name":  req.Tools[0].Name,
				"input": map[string]any{},
			},
		})
		flusher.Flush()
		_ = cancellableSleep(r.Context(), time.Duration(plan.tpotMs)*time.Millisecond)
		writeNamedSSE(w, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]string{
				"type":         "input_json_delta",
				"partial_json": string(argsBytes),
			},
		})
		writeNamedSSE(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		writeNamedSSE(w, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil},
			"usage": map[string]int{"output_tokens": 16},
		})
		writeNamedSSE(w, "message_stop", map[string]string{"type": "message_stop"})
		flusher.Flush()
		return
	}

	writeNamedSSE(w, "content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         0,
		"content_block": map[string]string{"type": "text", "text": ""},
	})
	flusher.Flush()

	for i := 0; i < plan.tokens; i++ {
		if plan.dropAfterChunks > 0 && i >= plan.dropAfterChunks {
			s.abortMidStream(w)
			return
		}
		if !cancellableSleep(r.Context(), time.Duration(plan.tpotMs)*time.Millisecond) {
			s.canceledStreams.Add(1)
			return
		}
		writeNamedSSE(w, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]string{
				"type": "text_delta",
				"text": tokenWord(i),
			},
		})
		flusher.Flush()
	}

	writeNamedSSE(w, "content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": 0,
	})
	writeNamedSSE(w, "message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   "end_turn",
			"stop_sequence": nil,
		},
		"usage": map[string]int{
			"output_tokens": plan.tokens,
		},
	})
	writeNamedSSE(w, "message_stop", map[string]string{
		"type": "message_stop",
	})
	flusher.Flush()
}

func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)
	var req domain.EmbeddingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "text-embedding-3-small"
	}
	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		return
	}

	inputs := req.ParseInputs()
	if len(inputs) == 0 {
		inputs = []string{"empty"}
	}
	dims := 16
	if req.Dimensions != nil && *req.Dimensions > 0 && *req.Dimensions <= 64 {
		dims = *req.Dimensions
	}

	data := make([]domain.EmbeddingData, 0, len(inputs))
	promptTokens := 0
	for idx, text := range inputs {
		promptTokens += max(2, utf8.RuneCountInString(text)/3)
		vec := make([]float64, dims)
		var norm float64
		for j := 0; j < dims; j++ {
			val := math.Sin(float64(idx+1)*0.7+float64(len(text)+j)*0.31) + math.Cos(float64(j)*0.19)
			vec[j] = val
			norm += val * val
		}
		inv := 1.0 / math.Sqrt(max(norm, 1e-9))
		for j := range vec {
			vec[j] = math.Round(vec[j]*inv*10000) / 10000
		}
		data = append(data, domain.EmbeddingData{
			Object:    "embedding",
			Index:     idx,
			Embedding: vec,
		})
	}

	writeJSON(w, http.StatusOK, domain.EmbeddingResponse{
		Object: "list",
		Data:   data,
		Model:  req.Model,
		Usage: &domain.TokenUsage{
			PromptTokens: promptTokens,
			TotalTokens:  promptTokens,
		},
	})
}

func (s *Server) handleRerank(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)
	var req domain.RerankRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "bge-reranker-v2-m3"
	}
	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		return
	}

	queryRunes := []rune(strings.ToLower(req.Query))
	results := make([]domain.RerankResultItem, 0, len(req.Documents))
	totalTokens := max(2, utf8.RuneCountInString(req.Query)/3)

	returnDocs := req.ReturnDocuments == nil || *req.ReturnDocuments
	for idx, rawDoc := range req.Documents {
		docText := stringifyRerankDoc(rawDoc)
		totalTokens += max(2, utf8.RuneCountInString(docText)/3)
		score := scoreOverlap(queryRunes, strings.ToLower(docText), idx)
		item := domain.RerankResultItem{
			Index:          idx,
			RelevanceScore: score,
		}
		if returnDocs {
			item.Document = rawDoc
		}
		results = append(results, item)
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].RelevanceScore != results[j].RelevanceScore {
			return results[i].RelevanceScore > results[j].RelevanceScore
		}
		return results[i].Index < results[j].Index
	})
	if req.TopN != nil && *req.TopN > 0 && *req.TopN < len(results) {
		results = results[:*req.TopN]
	}

	writeJSON(w, http.StatusOK, domain.RerankResponse{
		ID:      "rerank-" + idgen.NewUUIDv7(),
		Model:   req.Model,
		Results: results,
		Usage: &domain.TokenUsage{
			PromptTokens: totalTokens,
			TotalTokens:  totalTokens,
		},
	})
}

func (s *Server) handleImageGenerations(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	var req domain.ImageGenerationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "dall-e-3"
	}
	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		return
	}

	n := req.N
	if n <= 0 {
		n = 1
	} else if n > 4 {
		n = 4
	}
	size := strings.TrimSpace(req.Size)
	if size == "" {
		size = "1024x1024"
	}
	quality := strings.TrimSpace(req.Quality)
	if quality == "" {
		quality = "standard"
	}

	data := make([]domain.ImageGenerationData, 0, n)
	for i := 0; i < n; i++ {
		svg := buildMockSVGCard(req.Model, size, quality, req.Prompt, i+1)
		b64 := base64.StdEncoding.EncodeToString([]byte(svg))
		item := domain.ImageGenerationData{
			RevisedPrompt: fmt.Sprintf("[%s | %s | %s] %s", req.Model, size, quality, req.Prompt),
		}
		if strings.EqualFold(req.ResponseFormat, "b64_json") {
			item.B64JSON = b64
		} else {
			item.URL = "data:image/svg+xml;base64," + b64
		}
		data = append(data, item)
	}

	writeJSON(w, http.StatusOK, domain.ImageGenerationResponse{
		Created: time.Now().Unix(),
		Data:    data,
	})
}

func (s *Server) handleAudioSpeech(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	var req domain.AudioSpeechRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "tts-1"
	}
	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		return
	}

	wav := buildMockChimeWAV(req.Input)
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(wav)
}

func (s *Server) handleAudioTranscriptions(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	plan := s.buildRequestPlan(r, nil)
	if s.maybeWriteInjectedError(w, plan, false) {
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_multipart", err.Error())
		return
	}
	model := strings.TrimSpace(r.FormValue("model"))
	if model == "" {
		model = "whisper-1"
	}
	respFormat := strings.TrimSpace(r.FormValue("response_format"))
	fileName := "audio.wav"
	var fileBytes int64
	if f, hdr, err := r.FormFile("file"); err == nil {
		if hdr != nil && hdr.Filename != "" {
			fileName = hdr.Filename
		}
		n, _ := io.Copy(io.Discard, f)
		fileBytes = n
		_ = f.Close()
	}
	if !cancellableSleep(r.Context(), time.Duration(plan.ttftMs)*time.Millisecond) {
		return
	}

	duration := math.Max(1.2, math.Round(float64(fileBytes)/16000.0*10)/10)
	text := fmt.Sprintf("【FluxGate Mock STT 转写】已成功识别音频文件 %s（%d 字节，模型 %s，估算时长 %.1fs）", fileName, fileBytes, model, duration)
	if strings.EqualFold(respFormat, "text") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, text)
		return
	}

	writeJSON(w, http.StatusOK, domain.AudioTranscriptionResponse{
		Text:     text,
		Language: "zh",
		Duration: duration,
	})
}

func buildMockSVGCard(model, size, quality, prompt string, index int) string {
	excerpt := domain.SanitizeTraceText(prompt, 48)
	palettes := [][2]string{
		{"#312e81", "#0f766e"},
		{"#1e3a8a", "#6d28d9"},
		{"#7c2d12", "#be123c"},
		{"#064e3b", "#0369a1"},
	}
	pal := palettes[(index-1)%len(palettes)]
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="400" viewBox="0 0 640 400">
  <defs>
    <linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%%" stop-color="%s"/>
      <stop offset="100%%" stop-color="%s"/>
    </linearGradient>
  </defs>
  <rect width="640" height="400" rx="20" fill="url(#bg)"/>
  <circle cx="520" cy="95" r="70" fill="rgba(255,255,255,0.12)"/>
  <circle cx="110" cy="320" r="95" fill="rgba(255,255,255,0.08)"/>
  <text x="36" y="54" fill="#e2e8f0" font-family="sans-serif" font-size="16" font-weight="bold">FluxGate Mock Image #%d · %s</text>
  <text x="36" y="84" fill="#cbd5e1" font-family="monospace" font-size="13">size=%s · quality=%s</text>
  <rect x="36" y="128" width="568" height="210" rx="14" fill="rgba(15,23,42,0.55)" stroke="rgba(255,255,255,0.18)"/>
  <text x="58" y="185" fill="#f8fafc" font-family="sans-serif" font-size="20" font-weight="600">%s</text>
  <text x="58" y="310" fill="#94a3b8" font-family="sans-serif" font-size="12">Generated locally by FluxGate Programmable Mock Upstream</text>
</svg>`, pal[0], pal[1], index, html.EscapeString(model), html.EscapeString(size), html.EscapeString(quality), html.EscapeString(excerpt))
}

func buildMockChimeWAV(input string) []byte {
	const sampleRate = 8000
	runes := utf8.RuneCountInString(input)
	durSec := math.Min(1.5, math.Max(0.5, float64(runes)*0.04))
	numSamples := int(float64(sampleRate) * durSec)
	dataBytes := uint32(numSamples * 2)

	var buf bytes.Buffer
	buf.Grow(44 + int(dataBytes))
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36)+dataBytes)
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, dataBytes)

	half := numSamples / 2
	for i := 0; i < numSamples; i++ {
		freq := 523.25 // C5
		if i >= half {
			freq = 659.25 // E5
		}
		t := float64(i) / float64(sampleRate)
		env := 1.0
		if i < 200 {
			env = float64(i) / 200.0
		} else if i > numSamples-400 {
			env = float64(numSamples-i) / 400.0
		}
		sample := int16(9000.0 * env * math.Sin(2*math.Pi*freq*t))
		_ = binary.Write(&buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func shouldReturnToolCall(tools []domain.Tool, msgs []domain.ChatMessage) bool {
	if len(tools) == 0 || len(msgs) == 0 {
		return false
	}
	return !strings.EqualFold(msgs[len(msgs)-1].Role, "tool")
}

func anthropicHasTrailingToolResult(msgs []anthropicMessage) bool {
	if len(msgs) == 0 {
		return false
	}
	last := msgs[len(msgs)-1]
	arr, ok := last.Content.([]any)
	if !ok {
		return false
	}
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok && m["type"] == "tool_result" {
			return true
		}
	}
	return false
}

func shouldEmitReasoning(r *http.Request, model string) bool {
	if v, ok := parseNonNegIntHeader(r, "X-Mock-Reasoning-Tokens"); ok && v > 0 {
		return true
	}
	m := strings.ToLower(model)
	return strings.Contains(m, "reasoner") || strings.Contains(m, "-r1")
}

func buildMockToolCall(tool domain.Tool) domain.ToolCall {
	argsMap := buildMockToolArgsMap(tool.Function.Name, tool.Function.Parameters)
	b, _ := json.Marshal(argsMap)
	return domain.ToolCall{
		ID:   "call_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")[:12],
		Type: "function",
		Function: domain.FunctionCall{
			Name:      tool.Function.Name,
			Arguments: string(b),
		},
	}
}

func buildMockToolArgsMap(toolName string, schema any) map[string]any {
	out := map[string]any{}
	if m, ok := schema.(map[string]any); ok {
		if props, ok := m["properties"].(map[string]any); ok {
			for k, rawProp := range props {
				pMap, _ := rawProp.(map[string]any)
				pType, _ := pMap["type"].(string)
				switch pType {
				case "integer", "number":
					out[k] = 24
				case "boolean":
					out[k] = true
				default:
					switch strings.ToLower(k) {
					case "city", "location":
						out[k] = "深圳"
					case "service", "target":
						out[k] = "fluxgate-gateway"
					default:
						out[k] = toolName + "-sample"
					}
				}
			}
		}
	}
	if len(out) == 0 {
		out["query"] = "default"
	}
	return out
}

func stringifyRerankDoc(doc any) string {
	switch v := doc.(type) {
	case string:
		return v
	case map[string]any:
		if txt, ok := v["text"].(string); ok {
			return txt
		}
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func scoreOverlap(queryRunes []rune, lowerDoc string, idx int) float64 {
	if len(queryRunes) == 0 || lowerDoc == "" {
		return 0.1
	}
	hits := 0
	for _, r := range queryRunes {
		if r > ' ' && strings.ContainsRune(lowerDoc, r) {
			hits++
		}
	}
	base := float64(hits) / float64(len(queryRunes))
	bonus := 0.0
	if strings.Contains(lowerDoc, strings.ToLower(string(queryRunes))) {
		bonus = 0.25
	}
	score := math.Min(0.9999, base*0.7+bonus+0.05-float64(idx)*0.005)
	if score < 0.01 {
		score = 0.01
	}
	return math.Round(score*10000) / 10000
}

func (s *Server) maybeWriteInjectedError(w http.ResponseWriter, plan requestPlan, anthropic bool) bool {
	if plan.forceStatus == 0 {
		return false
	}
	s.injectedErrors.Add(1)

	errType, errCode, msg := errorDetailsForStatus(plan.forceStatus)
	if plan.forceStatus == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(plan.retryAfterSec))
	}
	if anthropic {
		writeAnthropicError(w, plan.forceStatus, errType, msg)
	} else {
		writeOpenAIError(w, plan.forceStatus, errType, errCode, msg)
	}
	return true
}

func (s *Server) abortMidStream(w http.ResponseWriter) {
	s.injectedErrors.Add(1)
	s.droppedStreams.Add(1)
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			_ = conn.Close()
		}
	}
}

func errorDetailsForStatus(status int) (errType, errCode, msg string) {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error", "invalid_api_key", "mock upstream: invalid api key"
	case http.StatusPaymentRequired:
		return "insufficient_quota", "billing_hard_limit_reached", "mock upstream: upstream account exhausted"
	case http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded", "mock upstream: simulated 429 rate limit"
	case http.StatusInternalServerError:
		return "server_error", "internal_error", "mock upstream: simulated 500 internal error"
	default:
		return "service_unavailable", "upstream_unavailable", fmt.Sprintf("mock upstream: simulated %d error", status)
	}
}

func extractCredential(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	if key := strings.TrimSpace(r.Header.Get("api-key")); key != "" {
		return key
	}
	return auth
}

func parseNonNegIntHeader(r *http.Request, name string) (int, bool) {
	raw := strings.TrimSpace(r.Header.Get(name))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

func estimatePromptTokens(messages []domain.ChatMessage) int {
	totalRunes := 0
	for _, m := range messages {
		totalRunes += utf8.RuneCountInString(m.Content)
	}
	return max(4, totalRunes/3)
}

func estimateAnthropicInputTokens(req anthropicRequest) int {
	totalRunes := utf8.RuneCountInString(req.System)
	for _, m := range req.Messages {
		switch v := m.Content.(type) {
		case string:
			totalRunes += utf8.RuneCountInString(v)
		case []any:
			for _, item := range v {
				if block, ok := item.(map[string]any); ok {
					if txt, ok := block["text"].(string); ok {
						totalRunes += utf8.RuneCountInString(txt)
					}
				}
			}
		}
	}
	return max(4, totalRunes/3)
}

func tokenWord(idx int) string {
	if idx == 0 {
		return "tok0"
	}
	return fmt.Sprintf(" tok%d", idx)
}

func buildMockText(tokens int) string {
	var b strings.Builder
	for i := 0; i < tokens; i++ {
		b.WriteString(tokenWord(i))
	}
	return b.String()
}

func cancellableSleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func prepareSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
}

func writeSSEData(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

func writeNamedSSE(w http.ResponseWriter, event string, v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, errCode, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"message": msg,
			"type":    errType,
			"code":    errCode,
		},
	})
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, msg string) {
	writeJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]string{
			"type":    errType,
			"message": msg,
		},
	})
}
