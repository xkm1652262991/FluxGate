// Package domain defines core business entities, wire DTOs, error types, and subsystem contracts.
package domain

import "time"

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
)

// Tenant represents an isolated enterprise workspace or department.
type Tenant struct {
	ID          uint64    `json:"id"`
	Name        string    `json:"name"`
	TierGroup   string    `json:"tier_group"`
	Status      int8      `json:"status"`
	TotalQuota  int64     `json:"total_quota"`
	UsedQuota   int64     `json:"used_quota"`
	RPMLimit    int       `json:"rpm_limit"`
	TPMLimit    int       `json:"tpm_limit"`
	MaxInflight int       `json:"max_inflight"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AvailableQuota returns the remaining MySQL-settled quota for the tenant.
func (t *Tenant) AvailableQuota() int64 {
	return t.TotalQuota - t.UsedQuota
}

// APIKey represents a client credential bound to a Tenant.
type APIKey struct {
	ID            uint64     `json:"id"`
	TenantID      uint64     `json:"tenant_id"`
	Name          string     `json:"name"`
	KeyPrefix     string     `json:"key_prefix"`
	KeyHash       string     `json:"-"`
	Status        int8       `json:"status"`
	QuotaLimit    int64      `json:"quota_limit"`
	UsedQuota     int64      `json:"used_quota"`
	AllowedModels []string   `json:"allowed_models,omitempty"`
	RPMLimit      int        `json:"rpm_limit"`
	TPMLimit      int        `json:"tpm_limit"`
	MaxInflight   int        `json:"max_inflight"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// IsUnlimited returns true when the key shares the parent tenant quota pool without a sub-cap.
func (k *APIKey) IsUnlimited() bool {
	return k.QuotaLimit < 0
}

// Channel represents an upstream LLM provider credential and routing endpoint.
type Channel struct {
	ID           uint64            `json:"id"`
	Name         string            `json:"name"`
	ProviderType string            `json:"provider_type"` // openai | anthropic | mock
	BaseURL      string            `json:"base_url"`
	APIKeyCipher string            `json:"-"`
	Models       []string          `json:"models"`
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

// UsageLog represents an observable request record persisted to usage_logs.
type UsageLog struct {
	ID               uint64    `json:"id"`
	RequestID        string    `json:"request_id"`
	TenantID         uint64    `json:"tenant_id"`
	APIKeyID         uint64    `json:"api_key_id"`
	ChannelID        uint64    `json:"channel_id"`
	ProviderType     string    `json:"provider_type"`
	RequestedModel   string    `json:"requested_model"`
	ActualModel      string    `json:"actual_model"`
	IsStream         bool      `json:"is_stream"`
	StatusCode       int       `json:"status_code"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	ReservedQuota    int64     `json:"reserved_quota"`
	CostQuota        int64     `json:"cost_quota"`
	TTFTMs           int       `json:"ttft_ms"`
	TotalLatencyMs   int       `json:"total_latency_ms"`
	RetryCount       int       `json:"retry_count"`
	FinishStatus     string    `json:"finish_status"` // ok | client_canceled | upstream_error | reconciled
	ErrorCode        string    `json:"error_code"`
	CreatedAt        time.Time `json:"created_at"`
}

// UsageSettledEvent is the Kafka payload emitted after a request settles.
type UsageSettledEvent struct {
	RequestID        string    `json:"request_id"`
	TenantID         uint64    `json:"tenant_id"`
	APIKeyID         uint64    `json:"api_key_id"`
	ChannelID        uint64    `json:"channel_id"`
	ProviderType     string    `json:"provider_type"`
	RequestedModel   string    `json:"requested_model"`
	ActualModel      string    `json:"actual_model"`
	IsStream         bool      `json:"is_stream"`
	StatusCode       int       `json:"status_code"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	ReservedQuota    int64     `json:"reserved_quota"`
	CostQuota        int64     `json:"cost_quota"`
	TTFTMs           int       `json:"ttft_ms"`
	TotalLatencyMs   int       `json:"total_latency_ms"`
	RetryCount       int       `json:"retry_count"`
	FinishStatus     string    `json:"finish_status"`
	ErrorCode        string    `json:"error_code"`
	CreatedAt        time.Time `json:"created_at"`
}

// TokenUsage mirrors OpenAI's token usage object.
type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatMessage represents a single message in an OpenAI chat completion request/response.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// StreamOptions mirrors OpenAI's stream_options field.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatCompletionRequest models an OpenAI-compatible chat completion payload.
type ChatCompletionRequest struct {
	Model         string         `json:"model"`
	Messages      []ChatMessage  `json:"messages"`
	Stream        bool           `json:"stream,omitempty"`
	MaxTokens     *int           `json:"max_tokens,omitempty"`
	Temperature   *float64       `json:"temperature,omitempty"`
	TopP          *float64       `json:"top_p,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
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

// ChatStreamDelta holds incremental token text in an SSE chunk.
type ChatStreamDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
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

// UsageLogFilter narrows audit log queries in the control plane.
type UsageLogFilter struct {
	TenantID  uint64 `json:"tenant_id,omitempty"`
	ChannelID uint64 `json:"channel_id,omitempty"`
	Limit     int    `json:"limit,omitempty"`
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
