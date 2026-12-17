package domain

import (
	"context"
	"net/http"
	"time"
)

// RateLimitResult captures the outcome of an atomic distributed rate limit acquisition.
type RateLimitResult struct {
	Allowed         bool   `json:"allowed"`
	RejectReason    string `json:"reject_reason,omitempty"` // INFLIGHT_EXCEEDED | RPM_EXCEEDED | TPM_EXCEEDED
	RetryAfterSec   int    `json:"retry_after_sec,omitempty"`
	CurrentInflight int    `json:"current_inflight"`
}

// QuotaReservation holds the state returned by a two-phase Reserve call.
type QuotaReservation struct {
	RequestID     string `json:"request_id"`
	TenantID      uint64 `json:"tenant_id"`
	APIKeyID      uint64 `json:"api_key_id"`
	ReservedQuota int64  `json:"reserved_quota"`
}

// StreamChunkEvent represents a normalized streaming token delta or usage event emitted by an Adaptor.
type StreamChunkEvent struct {
	Chunk     *ChatStreamChunk
	DeltaText string
	Usage     *TokenUsage
	Done      bool
}

// Adaptor translates unified OpenAI chat requests and responses to/from an upstream provider protocol.
type Adaptor interface {
	ProviderType() string
	BuildRequest(ctx context.Context, ch *Channel, plainAPIKey string, req *ChatCompletionRequest) (*http.Request, string, error)
	ParseNonStream(resp *http.Response) (*ChatCompletionResponse, error)
	ParseStreamLine(line []byte, model string) (*StreamChunkEvent, error)
}

// RateLimiter enforces distributed In-flight, RPM, and delayed-refill TPM limits.
type RateLimiter interface {
	Acquire(ctx context.Context, reqID string, tenant *Tenant, key *APIKey, estPromptTokens int) (*RateLimitResult, error)
	Complete(ctx context.Context, reqID string, tenantID, keyID uint64, actualCompletionTokens int) error
}

// QuotaManager enforces atomic Reserve-Settle/Release quota accounting.
type QuotaManager interface {
	Reserve(ctx context.Context, reqID string, tenantID, keyID uint64, reserveQuota int64) (*QuotaReservation, error)
	Settle(ctx context.Context, reqID string, tenantID, keyID uint64, actualQuota int64) error
	Release(ctx context.Context, reqID string, tenantID, keyID uint64) error
}

// LoadBalancer selects healthy upstream channels and tracks streaming EWMA + circuit-breaker states.
type LoadBalancer interface {
	SelectChannel(ctx context.Context, tierGroup, model string, excluded map[uint64]struct{}) (*Channel, error)
	AcquireInflight(channelID uint64)
	ReleaseInflight(channelID uint64)
	ReportSuccess(channelID uint64, ttftMs, tpotMs float64)
	ReportFailure(channelID uint64, statusCode int, retryAfterSec int, slowTTFT bool)
	ReportModelSuccess(channelID uint64, model string, ttftMs, tpotMs float64)
	ReportModelFailure(channelID uint64, model string, statusCode int, retryAfterSec int, slowTTFT bool)
}

// UsageEventSink publishes settled usage events asynchronously (Kafka + WAL fallback).
type UsageEventSink interface {
	Publish(ctx context.Context, ev *UsageSettledEvent) error
	Close() error
}

// TenantRepo manages persistence of tenant records.
type TenantRepo interface {
	GetByID(ctx context.Context, id uint64) (*Tenant, error)
	List(ctx context.Context) ([]Tenant, error)
	Create(ctx context.Context, t *Tenant) error
	Update(ctx context.Context, t *Tenant) error
	GrantQuota(ctx context.Context, tenantID uint64, requestID string, deltaQuota int64) error
}

// APIKeyRepo manages persistence of API key records.
type APIKeyRepo interface {
	GetByID(ctx context.Context, id uint64) (*APIKey, error)
	GetByHash(ctx context.Context, keyHash string) (*APIKey, error)
	List(ctx context.Context, tenantID uint64) ([]APIKey, error)
	Create(ctx context.Context, k *APIKey) error
	Update(ctx context.Context, k *APIKey) error
	Delete(ctx context.Context, id uint64) error
}

// ChannelRepo manages persistence of upstream channels and routing abilities.
type ChannelRepo interface {
	GetByID(ctx context.Context, id uint64) (*Channel, error)
	List(ctx context.Context) ([]Channel, error)
	ListEnabledAbilities(ctx context.Context) ([]ChannelAbility, error)
	Create(ctx context.Context, ch *Channel) error
	Update(ctx context.Context, ch *Channel) error
	Delete(ctx context.Context, id uint64) error
	MarkHardTripped(ctx context.Context, channelID uint64, reason string) error
	ResetBreaker(ctx context.Context, channelID uint64) error
}

// CredentialRepo manages reusable centralized external cloud provider credentials.
type CredentialRepo interface {
	GetByID(ctx context.Context, id uint64) (*ProviderCredential, error)
	List(ctx context.Context) ([]ProviderCredential, error)
	Create(ctx context.Context, c *ProviderCredential) error
	Update(ctx context.Context, c *ProviderCredential) error
	Delete(ctx context.Context, id uint64) error
}

// LedgerRepo persists immutable ledger entries and observable usage audit logs.
type LedgerRepo interface {
	BatchPersistUsage(ctx context.Context, events []UsageSettledEvent) error
	HasUsageLog(ctx context.Context, requestID string) (bool, error)
	GetUsageLogByRequestID(ctx context.Context, requestID string) (*UsageLog, error)
	ListUsageLogs(ctx context.Context, filter UsageLogFilter) ([]UsageLog, error)
	ListLedgerEntries(ctx context.Context, tenantID uint64, limit int) ([]QuotaLedgerEntry, error)
	AggregateOverview(ctx context.Context, since time.Time) (*MetricsOverview, error)
}

// ModelPricingRepo manages dynamic per-model pricing rates.
type ModelPricingRepo interface {
	List(ctx context.Context) ([]ModelPricing, error)
	GetByModel(ctx context.Context, model string) (*ModelPricing, error)
	Upsert(ctx context.Context, p *ModelPricing) error
	Delete(ctx context.Context, id uint64) error
}

// AlertRepo manages persisted alerting rules and emitted alert events.
type AlertRepo interface {
	ListRules(ctx context.Context) ([]AlertRule, error)
	GetRuleByID(ctx context.Context, id uint64) (*AlertRule, error)
	SaveRule(ctx context.Context, r *AlertRule) error
	DeleteRule(ctx context.Context, id uint64) error
	CreateEvent(ctx context.Context, ev *AlertEvent) error
	ListEvents(ctx context.Context, limit int) ([]AlertEvent, error)
}
