// Package mockupstream implements a programmable OpenAI and Anthropic compatible
// mock LLM upstream server with SSE streaming, latency simulation, and chaos injection.
package mockupstream

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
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
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleOpenAIChat)
	s.mux.HandleFunc("POST /v1/messages", s.handleAnthropicMessages)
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

func (s *Server) handleOpenAIChat(w http.ResponseWriter, r *http.Request) {
	s.totalRequests.Add(1)

	var req domain.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "gpt-4o-mini"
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
						Role:    "assistant",
						Content: content,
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
		writeSSEData(w, domain.ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []domain.ChatStreamChoice{},
			Usage: &domain.TokenUsage{
				PromptTokens:     promptTokens,
				CompletionTokens: plan.tokens,
				TotalTokens:      promptTokens + plan.tokens,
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

type anthropicRequest struct {
	Model     string             `json:"model"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	MaxTokens int                `json:"max_tokens"`
	Stream    bool               `json:"stream,omitempty"`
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

	msgID := "msg_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")
	if !req.Stream {
		totalGenWait := time.Duration(plan.tpotMs*plan.tokens) * time.Millisecond
		if !cancellableSleep(r.Context(), totalGenWait) {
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
