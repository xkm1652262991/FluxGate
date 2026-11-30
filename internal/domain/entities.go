// Package domain defines core business entities, wire DTOs, error types, and subsystem contracts.
package domain

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var secretRedactionRe = regexp.MustCompile(`(?i)\b(sk-[A-Za-z0-9_-]{6,}|Bearer\s+[A-Za-z0-9._-]{8,})`)

// SanitizeTraceText masks inline API keys/Bearer tokens and truncates safely on UTF-8 rune boundaries.
func SanitizeTraceText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = secretRedactionRe.ReplaceAllStringFunc(s, func(match string) string {
		if strings.HasPrefix(strings.ToLower(match), "bearer ") {
			return "Bearer ***REDACTED***"
		}
		return "sk-***REDACTED***"
	})
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "...(truncated)"
}

// MicroQuotaPerUSD defines the integer billing resolution: 1 USD = 500,000 micro_quota.
const MicroQuotaPerUSD int64 = 500_000

const (
	TenantStatusEnabled int8 = 1
	TenantStatusFrozen  int8 = 2

	APIKeyStatusEnabled  int8 = 1
	APIKeyStatusDisabled int8 = 2

	ChannelStatusEnabled     int8 = 1
	ChannelStatusDisabled    int8 = 2
	ChannelStatusHardTripped int8 = 3

	LedgerEventConsume   int8 = 1
	LedgerEventGrant     int8 = 2
	LedgerEventReconcile int8 = 3

	BudgetPeriodNone    = "none"
	BudgetPeriodDaily   = "daily"
	BudgetPeriodMonthly = "monthly"
)

// NormalizeBudgetPeriod canonicalizes budget period strings and returns "" if unsupported.
func NormalizeBudgetPeriod(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", BudgetPeriodNone:
		return BudgetPeriodNone
	case BudgetPeriodDaily:
		return BudgetPeriodDaily
	case BudgetPeriodMonthly:
		return BudgetPeriodMonthly
	default:
		return ""
	}
}

// BudgetWindowKey returns the active UTC natural window identifier for period ("YYYYMMDD" or "YYYYMM").
func BudgetWindowKey(period string, now time.Time) string {
	utc := now.UTC()
	switch NormalizeBudgetPeriod(period) {
	case BudgetPeriodDaily:
		return utc.Format("20060102")
	case BudgetPeriodMonthly:
		return utc.Format("200601")
	default:
		return ""
	}
}

// NextBudgetResetTime computes when the active periodic budget resets in UTC, or nil when period is "none".
func NextBudgetResetTime(period string, now time.Time) *time.Time {
	utc := now.UTC()
	switch NormalizeBudgetPeriod(period) {
	case BudgetPeriodDaily:
		next := time.Date(utc.Year(), utc.Month(), utc.Day()+1, 0, 0, 0, 0, time.UTC)
		return &next
	case BudgetPeriodMonthly:
		next := time.Date(utc.Year(), utc.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		return &next
	default:
		return nil
	}
}

// EffectiveBudgetUsed returns storedUsed if storedKey matches now's active window; otherwise 0 (auto-rolled over).
func EffectiveBudgetUsed(period, storedKey string, storedUsed int64, now time.Time) int64 {
	win := BudgetWindowKey(period, now)
	if win == "" || storedKey != win || storedUsed < 0 {
		return 0
	}
	return storedUsed
}

// Tenant represents an isolated enterprise workspace or department.
type Tenant struct {
	ID               uint64    `json:"id"`
	Name             string    `json:"name"`
	TierGroup        string    `json:"tier_group"`
	Status           int8      `json:"status"`
	TotalQuota       int64     `json:"total_quota"`
	UsedQuota        int64     `json:"used_quota"`
	RPMLimit         int       `json:"rpm_limit"`
	TPMLimit         int       `json:"tpm_limit"`
	MaxInflight      int       `json:"max_inflight"`
	BudgetPeriod     string    `json:"budget_period"`
	BudgetLimitQuota int64     `json:"budget_limit_quota"`
	BudgetUsedQuota  int64     `json:"budget_used_quota"`
	BudgetPeriodKey  string    `json:"budget_period_key,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// AvailableQuota returns the remaining MySQL-settled quota for the tenant.
func (t *Tenant) AvailableQuota() int64 {
	return t.TotalQuota - t.UsedQuota
}

// APIKey represents a client credential bound to a Tenant.
type APIKey struct {
	ID               uint64     `json:"id"`
	TenantID         uint64     `json:"tenant_id"`
	Name             string     `json:"name"`
	KeyPrefix        string     `json:"key_prefix"`
	KeyHash          string     `json:"-"`
	KeyCipher        string     `json:"-"`
	CanReveal        bool       `json:"can_reveal"`
	Status           int8       `json:"status"`
	QuotaLimit       int64      `json:"quota_limit"`
	UsedQuota        int64      `json:"used_quota"`
	AllowedModels    []string   `json:"allowed_models,omitempty"`
	RPMLimit         int        `json:"rpm_limit"`
	TPMLimit         int        `json:"tpm_limit"`
	MaxInflight      int        `json:"max_inflight"`
	BudgetPeriod     string     `json:"budget_period"`
	BudgetLimitQuota int64      `json:"budget_limit_quota"`
	BudgetUsedQuota  int64      `json:"budget_used_quota"`
	BudgetPeriodKey  string     `json:"budget_period_key,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// IsUnlimited returns true when the key shares the parent tenant quota pool without a sub-cap.
func (k *APIKey) IsUnlimited() bool {
	return k.QuotaLimit < 0
}

// Channel represents an upstream LLM provider credential and routing endpoint.
type Channel struct {
	ID             uint64            `json:"id"`
	Name           string            `json:"name"`
	CredentialID   uint64            `json:"credential_id,omitempty"`
	CredentialName string            `json:"credential_name,omitempty"`
	Vendor         string            `json:"vendor"`                // azure | cmcc | private | openai | anthropic | deepseek | openai_compat
	Region         string            `json:"region,omitempty"`      // e.g. eastasia / 呼和浩特池 / 深圳A100
	APIVersion     string            `json:"api_version,omitempty"` // Azure OpenAI api-version e.g. 2024-10-21
	ProviderType   string            `json:"provider_type"`         // openai | azure_openai | anthropic | mock
	BaseURL        string            `json:"base_url"`
	APIKeyCipher   string            `json:"-"`
	ExtraHeaders   map[string]string `json:"extra_headers,omitempty"`
	Models         []string          `json:"models"`
	ModelMapping map[string]string `json:"model_mapping,omitempty"`
	TierGroups   []string          `json:"tier_groups"`
	Priority     int               `json:"priority"`
	Weight       int               `json:"weight"`
	Status       int8              `json:"status"`
	TripReason   string            `json:"trip_reason,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// ChannelAbility represents a flattened (tier_group, model) -> channel routing entry.
type ChannelAbility struct {
	ID        uint64 `json:"id"`
	TierGroup string `json:"tier_group"`
	Model     string `json:"model"`
	ChannelID uint64 `json:"channel_id"`
	Enabled   bool   `json:"enabled"`
	Priority  int    `json:"priority"`
	Weight    int    `json:"weight"`
}

// QuotaLedgerEntry represents an immutable accounting entry in quota_ledger.
type QuotaLedgerEntry struct {
	ID               uint64    `json:"id"`
	RequestID        string    `json:"request_id"`
	TenantID         uint64    `json:"tenant_id"`
	APIKeyID         uint64    `json:"api_key_id"`
	EventType        int8      `json:"event_type"`
	DeltaQuota       int64     `json:"delta_quota"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	CreatedAt        time.Time `json:"created_at"`
}

// AttemptTrace records a single upstream channel routing & execution attempt during failover.
type AttemptTrace struct {
	Attempt    int    `json:"attempt"`
	ChannelID  uint64 `json:"channel_id"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	StatusCode int    `json:"status_code"`
	LatencyMs  int    `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}

// UsageLog represents an observable request record persisted to usage_logs.
type UsageLog struct {
	ID               uint64         `json:"id"`
	RequestID        string         `json:"request_id"`
	TenantID         uint64         `json:"tenant_id"`
	APIKeyID         uint64         `json:"api_key_id"`
	Endpoint         string         `json:"endpoint"`
	ChannelID        uint64         `json:"channel_id"`
	ProviderType     string         `json:"provider_type"`
	RequestedModel   string         `json:"requested_model"`
	ActualModel      string         `json:"actual_model"`
	IsStream         bool           `json:"is_stream"`
	StatusCode       int            `json:"status_code"`
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	ReservedQuota    int64          `json:"reserved_quota"`
	CostQuota        int64          `json:"cost_quota"`
	TTFTMs           int            `json:"ttft_ms"`
	TotalLatencyMs   int            `json:"total_latency_ms"`
	RetryCount       int            `json:"retry_count"`
	FinishStatus     string         `json:"finish_status"` // ok | client_canceled | upstream_error | rejected | reconciled
	ErrorCode        string         `json:"error_code"`
	ErrorDetail      string         `json:"error_detail,omitempty"`
	RequestSummary   string         `json:"request_summary,omitempty"`
	ResponseSummary  string         `json:"response_summary,omitempty"`
	Attempts         []AttemptTrace `json:"attempts,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

// UsageSettledEvent is the Kafka payload emitted after a request settles.
type UsageSettledEvent struct {
	RequestID        string         `json:"request_id"`
	TenantID         uint64         `json:"tenant_id"`
	APIKeyID         uint64         `json:"api_key_id"`
	Endpoint         string         `json:"endpoint"`
	ChannelID        uint64         `json:"channel_id"`
	ProviderType     string         `json:"provider_type"`
	RequestedModel   string         `json:"requested_model"`
	ActualModel      string         `json:"actual_model"`
	IsStream         bool           `json:"is_stream"`
	StatusCode       int            `json:"status_code"`
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	ReservedQuota    int64          `json:"reserved_quota"`
	CostQuota        int64          `json:"cost_quota"`
	TTFTMs           int            `json:"ttft_ms"`
	TotalLatencyMs   int            `json:"total_latency_ms"`
	RetryCount       int            `json:"retry_count"`
	FinishStatus     string         `json:"finish_status"`
	ErrorCode        string         `json:"error_code"`
	ErrorDetail      string         `json:"error_detail,omitempty"`
	RequestSummary   string         `json:"request_summary,omitempty"`
	ResponseSummary  string         `json:"response_summary,omitempty"`
	Attempts         []AttemptTrace `json:"attempts,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

// PromptTokensDetails breaks down cached input token usage.
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

// TokenUsage mirrors OpenAI's token usage object.
type TokenUsage struct {
	PromptTokens        int                  `json:"prompt_tokens"`
	CompletionTokens    int                  `json:"completion_tokens"`
	TotalTokens         int                  `json:"total_tokens"`
	PromptTokensDetails *PromptTokensDetails `json:"prompt_tokens_details,omitempty"`
}

// ImageURL models an OpenAI multimodal image reference (URL or base64 data URI).
type ImageURL struct {
	URL    string `json:"url,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// ContentPart represents a single multimodal content block (text or image_url).
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ToolFunction describes a callable tool/function schema.
type ToolFunction struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

// Tool declares an OpenAI-compatible tool definition.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// FunctionCall holds the function name and serialized JSON arguments of a tool call.
type FunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// ToolCall represents a single model-emitted function/tool invocation (streaming or non-streaming).
type ToolCall struct {
	Index    *int         `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

// ResponseFormat constrains the output structure (e.g., json_object or json_schema).
type ResponseFormat struct {
	Type       string `json:"type,omitempty"`
	JSONSchema any    `json:"json_schema,omitempty"`
}

// ChatMessage represents a single message in an OpenAI chat completion request/response,
// supporting plain text, multimodal content arrays, reasoning tokens, and tool calls.
type ChatMessage struct {
	Role             string        `json:"role"`
	Content          string        `json:"-"`
	ContentParts     []ContentPart `json:"-"`
	ReasoningContent string        `json:"reasoning_content,omitempty"`
	Name             string        `json:"name,omitempty"`
	ToolCalls        []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID       string        `json:"tool_call_id,omitempty"`
}

// MarshalJSON encodes ChatMessage while supporting string, null (for tool_calls), and multimodal array content.
func (m ChatMessage) MarshalJSON() ([]byte, error) {
	var wire struct {
		Role             string     `json:"role"`
		Content          any        `json:"content"`
		ReasoningContent string     `json:"reasoning_content,omitempty"`
		Name             string     `json:"name,omitempty"`
		ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
		ToolCallID       string     `json:"tool_call_id,omitempty"`
	}
	wire.Role = m.Role
	wire.ReasoningContent = m.ReasoningContent
	wire.Name = m.Name
	wire.ToolCalls = m.ToolCalls
	wire.ToolCallID = m.ToolCallID
	switch {
	case len(m.ContentParts) > 0:
		wire.Content = m.ContentParts
	case m.Content == "" && len(m.ToolCalls) > 0 && strings.EqualFold(m.Role, "assistant"):
		wire.Content = nil
	default:
		wire.Content = m.Content
	}
	return json.Marshal(&wire)
}

// UnmarshalJSON decodes ChatMessage accepting string, null, or []ContentPart in the content field.
func (m *ChatMessage) UnmarshalJSON(data []byte) error {
	var wire struct {
		Role             string          `json:"role"`
		Content          json.RawMessage `json:"content"`
		ReasoningContent string          `json:"reasoning_content"`
		Name             string          `json:"name"`
		ToolCalls        []ToolCall      `json:"tool_calls"`
		ToolCallID       string          `json:"tool_call_id"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	m.Role = wire.Role
	m.ReasoningContent = wire.ReasoningContent
	m.Name = wire.Name
	m.ToolCalls = wire.ToolCalls
	m.ToolCallID = wire.ToolCallID
	m.Content = ""
	m.ContentParts = nil

	trimmed := strings.TrimSpace(string(wire.Content))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(wire.Content, &s); err != nil {
			return err
		}
		m.Content = s
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var parts []ContentPart
		if err := json.Unmarshal(wire.Content, &parts); err != nil {
			return err
		}
		m.ContentParts = parts
		var sb strings.Builder
		for _, p := range parts {
			if p.Type == "text" && p.Text != "" {
				sb.WriteString(p.Text)
			}
		}
		m.Content = sb.String()
		return nil
	}
	return nil
}

// StreamOptions mirrors OpenAI's stream_options field.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatCompletionRequest models an OpenAI-compatible chat completion payload.
type ChatCompletionRequest struct {
	Model             string          `json:"model"`
	Messages          []ChatMessage   `json:"messages"`
	Stream            bool            `json:"stream,omitempty"`
	MaxTokens         *int            `json:"max_tokens,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	StreamOptions     *StreamOptions  `json:"stream_options,omitempty"`
	Tools             []Tool          `json:"tools,omitempty"`
	ToolChoice        any             `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	ResponseFormat    *ResponseFormat `json:"response_format,omitempty"`
	Stop              any             `json:"stop,omitempty"`
}

// ChatChoice represents a single completion choice in a non-streaming response.
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason *string     `json:"finish_reason"`
}

// ChatCompletionResponse models an OpenAI-compatible non-streaming chat response.
type ChatCompletionResponse struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	Created int64        `json:"created"`
	Model   string       `json:"model"`
	Choices []ChatChoice `json:"choices"`
	Usage   *TokenUsage  `json:"usage,omitempty"`
}

// ChatStreamDelta holds incremental token text, reasoning text, or tool call arguments in an SSE chunk.
type ChatStreamDelta struct {
	Role             string     `json:"role,omitempty"`
	Content          string     `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
}

// ChatStreamChoice holds one choice delta inside a streaming chunk.
type ChatStreamChoice struct {
	Index        int             `json:"index"`
	Delta        ChatStreamDelta `json:"delta"`
	FinishReason *string         `json:"finish_reason"`
}

// ChatStreamChunk models an OpenAI-compatible SSE data payload.
type ChatStreamChunk struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []ChatStreamChoice `json:"choices"`
	Usage   *TokenUsage        `json:"usage,omitempty"`
}

// EmbeddingRequest models an OpenAI-compatible POST /v1/embeddings payload.
type EmbeddingRequest struct {
	Model          string `json:"model"`
	Input          any    `json:"input"`
	EncodingFormat string `json:"encoding_format,omitempty"`
	Dimensions     *int   `json:"dimensions,omitempty"`
	User           string `json:"user,omitempty"`
}

// ParseInputInputs extracts string inputs from an EmbeddingRequest regardless of string or []string encoding.
func (r EmbeddingRequest) ParseInputs() []string {
	return extractStringSlice(r.Input)
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// EmbeddingData represents one embedding vector in an EmbeddingResponse.
type EmbeddingData struct {
	Object    string `json:"object"`
	Index     int    `json:"index"`
	Embedding any    `json:"embedding"`
}

// EmbeddingResponse models an OpenAI-compatible POST /v1/embeddings response.
type EmbeddingResponse struct {
	Object string          `json:"object"`
	Data   []EmbeddingData `json:"data"`
	Model  string          `json:"model"`
	Usage  *TokenUsage     `json:"usage,omitempty"`
}

// RerankRequest models a Cohere/BGE-compatible POST /v1/rerank request.
type RerankRequest struct {
	Model           string `json:"model"`
	Query           string `json:"query"`
	Documents       []any  `json:"documents"`
	TopN            *int   `json:"top_n,omitempty"`
	ReturnDocuments *bool  `json:"return_documents,omitempty"`
}

// RerankResultItem represents a ranked document entry returned by /v1/rerank.
type RerankResultItem struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
	Document       any     `json:"document,omitempty"`
}

// RerankResponse models a unified POST /v1/rerank response.
type RerankResponse struct {
	ID      string             `json:"id,omitempty"`
	Model   string             `json:"model"`
	Results []RerankResultItem `json:"results"`
	Usage   *TokenUsage        `json:"usage,omitempty"`
}

// ImageGenerationRequest models an OpenAI-compatible POST /v1/images/generations request.
type ImageGenerationRequest struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	N              int    `json:"n,omitempty"`
	Size           string `json:"size,omitempty"`
	Quality        string `json:"quality,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
	Style          string `json:"style,omitempty"`
	User           string `json:"user,omitempty"`
}

// ImageGenerationData represents a single generated image payload (URL or base64).
type ImageGenerationData struct {
	URL           string `json:"url,omitempty"`
	B64JSON       string `json:"b64_json,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

// ImageGenerationResponse models an OpenAI-compatible POST /v1/images/generations response.
type ImageGenerationResponse struct {
	Created int64                 `json:"created"`
	Data    []ImageGenerationData `json:"data"`
}

// AudioSpeechRequest models an OpenAI-compatible POST /v1/audio/speech (TTS) request.
type AudioSpeechRequest struct {
	Model          string   `json:"model"`
	Input          string   `json:"input"`
	Voice          string   `json:"voice,omitempty"`
	ResponseFormat string   `json:"response_format,omitempty"`
	Speed          *float64 `json:"speed,omitempty"`
}

// AudioTranscriptionResponse models a Whisper-compatible POST /v1/audio/transcriptions response.
type AudioTranscriptionResponse struct {
	Text     string  `json:"text"`
	Language string  `json:"language,omitempty"`
	Duration float64 `json:"duration,omitempty"`
}

// ModelPricing stores dynamic per-model billing rates in micro_quota (1 USD = 500,000 micro_quota).
type ModelPricing struct {
	ID                 uint64    `json:"id"`
	Model              string    `json:"model"`
	ModelType          string    `json:"model_type"` // chat | embedding | rerank | image | audio_tts | audio_stt
	DisplayName        string    `json:"display_name,omitempty"`
	ProviderOwner      string    `json:"provider_owner,omitempty"`
	ContextWindow      int       `json:"context_window,omitempty"`
	Capabilities       []string  `json:"capabilities,omitempty"`
	Description        string    `json:"description,omitempty"`
	InputMicroPer1K    int64     `json:"input_micro_per_1k"`
	OutputMicroPer1K   int64     `json:"output_micro_per_1k"`
	CachedInputMicro1K int64     `json:"cached_input_micro_1k"`
	PerCallMicro       int64     `json:"per_call_micro"`
	Status             int8      `json:"status"` // 1 enabled, 2 disabled
	UpdatedAt          time.Time `json:"updated_at"`
}

// DefaultModelPricings returns standard seed model pricing rows for embedded and initial DB setups.
func DefaultModelPricings() []ModelPricing {
	now := time.Now().UTC()
	return []ModelPricing{
		{ID: 1, Model: "gpt-4o", ModelType: "chat", InputMicroPer1K: 1250, OutputMicroPer1K: 5000, CachedInputMicro1K: 625, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 2, Model: "gpt-4o-mini", ModelType: "chat", InputMicroPer1K: 75, OutputMicroPer1K: 300, CachedInputMicro1K: 38, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 3, Model: "deepseek-chat", ModelType: "chat", InputMicroPer1K: 135, OutputMicroPer1K: 550, CachedInputMicro1K: 35, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 4, Model: "deepseek-reasoner", ModelType: "chat", InputMicroPer1K: 275, OutputMicroPer1K: 1100, CachedInputMicro1K: 70, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 5, Model: "claude-3-5-sonnet", ModelType: "chat", InputMicroPer1K: 1500, OutputMicroPer1K: 7500, CachedInputMicro1K: 150, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 6, Model: "text-embedding-3-small", ModelType: "embedding", InputMicroPer1K: 10, OutputMicroPer1K: 0, CachedInputMicro1K: 10, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 7, Model: "bge-reranker-v2-m3", ModelType: "rerank", InputMicroPer1K: 25, OutputMicroPer1K: 0, CachedInputMicro1K: 25, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 8, Model: "dall-e-3", ModelType: "image", InputMicroPer1K: 0, OutputMicroPer1K: 0, CachedInputMicro1K: 0, PerCallMicro: 20000, Status: 1, UpdatedAt: now},
		{ID: 9, Model: "gpt-image-1", ModelType: "image", InputMicroPer1K: 0, OutputMicroPer1K: 0, CachedInputMicro1K: 0, PerCallMicro: 20000, Status: 1, UpdatedAt: now},
		{ID: 10, Model: "tts-1", ModelType: "audio_tts", InputMicroPer1K: 7500, OutputMicroPer1K: 0, CachedInputMicro1K: 7500, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 11, Model: "tts-1-hd", ModelType: "audio_tts", InputMicroPer1K: 15000, OutputMicroPer1K: 0, CachedInputMicro1K: 15000, PerCallMicro: 0, Status: 1, UpdatedAt: now},
		{ID: 12, Model: "whisper-1", ModelType: "audio_stt", InputMicroPer1K: 50000, OutputMicroPer1K: 0, CachedInputMicro1K: 50000, PerCallMicro: 0, Status: 1, UpdatedAt: now},
	}
}

// UsageLogFilter narrows audit log queries in the control plane.
type UsageLogFilter struct {
	TenantID    uint64 `json:"tenant_id,omitempty"`
	ChannelID   uint64 `json:"channel_id,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	Model       string `json:"model,omitempty"`
	StatusClass string `json:"status_class,omitempty"` // ""|"all"|"error"|"slow"|"retried"
	Limit       int    `json:"limit,omitempty"`
}

// AlertRule defines an automated monitoring alert rule and optional Webhook target.
type AlertRule struct {
	ID             uint64    `json:"id"`
	Name           string    `json:"name"`
	RuleType       string    `json:"rule_type"`    // breaker_open | error_rate | budget_threshold
	ThresholdValue int       `json:"threshold_value"`
	CooldownSec    int       `json:"cooldown_sec"`
	WebhookType    string    `json:"webhook_type"` // feishu | dingtalk | wecom | generic
	WebhookURL     string    `json:"webhook_url"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// AlertEvent records an emitted monitoring alert and its webhook delivery status.
type AlertEvent struct {
	ID            uint64    `json:"id"`
	RuleID        uint64    `json:"rule_id"`
	RuleName      string    `json:"rule_name"`
	RuleType      string    `json:"rule_type"`
	Severity      string    `json:"severity"` // info | warning | critical
	DedupKey      string    `json:"dedup_key,omitempty"`
	Title         string    `json:"title"`
	Message       string    `json:"message"`
	WebhookStatus string    `json:"webhook_status"` // skipped | sent | failed
	WebhookError  string    `json:"webhook_error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// DefaultAlertRules returns built-in monitoring rules seeded in embedded mode and initial SQL.
func DefaultAlertRules() []AlertRule {
	now := time.Now().UTC()
	return []AlertRule{
		{ID: 1, Name: "渠道熔断与限流隔离告警", RuleType: "breaker_open", ThresholdValue: 1, CooldownSec: 300, WebhookType: "feishu", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: 2, Name: "全局上游 5xx 错误率告警", RuleType: "error_rate", ThresholdValue: 20, CooldownSec: 300, WebhookType: "generic", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: 3, Name: "租户配额或周期预算超 80% 预警", RuleType: "budget_threshold", ThresholdValue: 80, CooldownSec: 600, WebhookType: "feishu", Enabled: true, CreatedAt: now, UpdatedAt: now},
	}
}

// TimeSeriesPoint aggregates throughput and latency within one chronological time bucket.
type TimeSeriesPoint struct {
	Bucket    string  `json:"bucket"`
	Requests  int64   `json:"requests"`
	Tokens    int64   `json:"tokens"`
	AvgTTFTMs float64 `json:"avg_ttft_ms"`
	P95TTFTMs int     `json:"p95_ttft_ms"`
}

// ChannelShare aggregates request and token distribution for one upstream channel.
type ChannelShare struct {
	ChannelID    uint64 `json:"channel_id"`
	ProviderType string `json:"provider_type"`
	Requests     int64  `json:"requests"`
	Tokens       int64  `json:"tokens"`
}

// MetricsOverview holds aggregated gateway observability statistics.
type MetricsOverview struct {
	TotalRequests         int64             `json:"total_requests"`
	SuccessRequests       int64             `json:"success_requests"`
	TotalPromptTokens     int64             `json:"total_prompt_tokens"`
	TotalCompletionTokens int64             `json:"total_completion_tokens"`
	TotalCostQuota        int64             `json:"total_cost_quota"`
	AvgTTFTMs             float64           `json:"avg_ttft_ms"`
	P50TTFTMs             int               `json:"p50_ttft_ms"`
	P95TTFTMs             int               `json:"p95_ttft_ms"`
	P99TTFTMs             int               `json:"p99_ttft_ms"`
	TimeSeries            []TimeSeriesPoint `json:"timeseries"`
	ChannelDistribution   []ChannelShare    `json:"channel_distribution"`
}
