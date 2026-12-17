// Package control implements JWT-authenticated management-plane REST APIs.
package control

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/alert"
	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/jwt"
	"github.com/xukunming/fluxgate/internal/pkg/netguard"
	"github.com/xukunming/fluxgate/internal/quota"
)

const (
	adminTokenTTL          = 24 * time.Hour
	loginMaxFailedAttempts = 10
	loginFailureWindow     = 5 * time.Minute
)

type loginFailureBucket struct {
	attempts []time.Time
}

type loginRateLimiter struct {
	mu          sync.Mutex
	maxAttempts int
	window      time.Duration
	buckets     map[string]*loginFailureBucket
}

func newLoginRateLimiter(maxAttempts int, window time.Duration) *loginRateLimiter {
	return &loginRateLimiter{
		maxAttempts: maxAttempts,
		window:      window,
		buckets:     make(map[string]*loginFailureBucket),
	}
}

func (l *loginRateLimiter) checkBlocked(ip string, now time.Time) (blocked bool, retryAfterSec int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[ip]
	if !ok {
		return false, 0
	}
	cutoff := now.Add(-l.window)
	kept := b.attempts[:0]
	for _, ts := range b.attempts {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	b.attempts = kept
	if len(kept) == 0 {
		delete(l.buckets, ip)
		return false, 0
	}
	if len(kept) >= l.maxAttempts {
		rem := int(kept[0].Add(l.window).Sub(now).Seconds()) + 1
		if rem < 1 {
			rem = 1
		}
		return true, rem
	}
	return false, 0
}

func (l *loginRateLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		cutoff := now.Add(-l.window)
		for k, b := range l.buckets {
			if len(b.attempts) == 0 || !b.attempts[len(b.attempts)-1].After(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[ip]
	if !ok {
		b = &loginFailureBucket{}
		l.buckets[ip] = b
	}
	cutoff := now.Add(-l.window)
	kept := b.attempts[:0]
	for _, ts := range b.attempts {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	b.attempts = append(kept, now)
}

func (l *loginRateLimiter) clear(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, ip)
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// Handler serves /api/admin/* management endpoints.
type Handler struct {
	cfg            *config.Config
	tenantRepo     domain.TenantRepo
	apiKeyRepo     domain.APIKeyRepo
	credRepo       domain.CredentialRepo
	channelRepo    domain.ChannelRepo
	ledgerRepo     domain.LedgerRepo
	pricingRepo    domain.ModelPricingRepo
	alertRepo      domain.AlertRepo
	alertEngine    *alert.Engine
	metricsHandler http.Handler
	cache          *cache.Manager
	balancer       *balancer.Router
	quotaMgr       *quota.Manager
	httpClient     *http.Client
	loginLimiter   *loginRateLimiter
	aesKey         []byte
}

// NewHandler creates a control-plane Handler.
func NewHandler(
	cfg *config.Config,
	tenantRepo domain.TenantRepo,
	apiKeyRepo domain.APIKeyRepo,
	channelRepo domain.ChannelRepo,
	ledgerRepo domain.LedgerRepo,
	cacheMgr *cache.Manager,
	bal *balancer.Router,
	quotaMgr *quota.Manager,
	aesKey []byte,
) *Handler {
	policy := netguard.Policy{
		AllowPrivate: cfg == nil || cfg.Server.Mode != "production",
	}
	if cfg != nil {
		policy.AllowHosts = cfg.Security.OutboundAllowHosts
	}
	return &Handler{
		cfg:          cfg,
		tenantRepo:   tenantRepo,
		apiKeyRepo:   apiKeyRepo,
		channelRepo:  channelRepo,
		ledgerRepo:   ledgerRepo,
		cache:        cacheMgr,
		balancer:     bal,
		quotaMgr:     quotaMgr,
		httpClient:   netguard.NewSafeHTTPClient(15*time.Second, policy),
		loginLimiter: newLoginRateLimiter(loginMaxFailedAttempts, loginFailureWindow),
		aesKey:       aesKey,
	}
}

// SetPricingRepo attaches an optional ModelPricingRepo for dynamic model pricing management.
func (h *Handler) SetPricingRepo(repo domain.ModelPricingRepo) {
	h.pricingRepo = repo
}

// SetCredentialRepo attaches an optional CredentialRepo for centralized external cloud key management.
func (h *Handler) SetCredentialRepo(repo domain.CredentialRepo) {
	h.credRepo = repo
}

// SetAlertSubsystem attaches optional AlertRepo and AlertEngine for monitoring rules and webhook alerts.
func (h *Handler) SetAlertSubsystem(repo domain.AlertRepo, eng *alert.Engine) {
	h.alertRepo = repo
	h.alertEngine = eng
}

// SetMetricsHandler attaches the Prometheus exposition handler for JWT-protected console scraping.
func (h *Handler) SetMetricsHandler(mh http.Handler) {
	h.metricsHandler = mh
}

// RegisterRoutes attaches all control-plane endpoints to mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/auth/login", h.handleLogin)

	mux.HandleFunc("GET /api/admin/tenants", h.withAdminAuth(h.handleListTenants))
	mux.HandleFunc("POST /api/admin/tenants", h.withAdminAuth(h.handleCreateTenant))
	mux.HandleFunc("PATCH /api/admin/tenants/{id}", h.withAdminAuth(h.handleUpdateTenant))
	mux.HandleFunc("POST /api/admin/tenants/{id}/grant", h.withAdminAuth(h.handleGrantTenantQuota))

	mux.HandleFunc("GET /api/admin/api-keys", h.withAdminAuth(h.handleListAPIKeys))
	mux.HandleFunc("POST /api/admin/api-keys", h.withAdminAuth(h.handleCreateAPIKey))
	mux.HandleFunc("PATCH /api/admin/api-keys/{id}", h.withAdminAuth(h.handleUpdateAPIKey))
	mux.HandleFunc("DELETE /api/admin/api-keys/{id}", h.withAdminAuth(h.handleDeleteAPIKey))
	mux.HandleFunc("POST /api/admin/api-keys/{id}/reveal", h.withAdminAuth(h.handleRevealAPIKey))
	mux.HandleFunc("POST /api/admin/api-keys/{id}/rotate", h.withAdminAuth(h.handleRotateAPIKey))
	mux.HandleFunc("POST /api/admin/api-keys/{id}/test-access", h.withAdminAuth(h.handleTestAPIKeyAccess))

	mux.HandleFunc("GET /api/admin/credentials", h.withAdminAuth(h.handleListCredentials))
	mux.HandleFunc("POST /api/admin/credentials", h.withAdminAuth(h.handleCreateCredential))
	mux.HandleFunc("PATCH /api/admin/credentials/{id}", h.withAdminAuth(h.handleUpdateCredential))
	mux.HandleFunc("DELETE /api/admin/credentials/{id}", h.withAdminAuth(h.handleDeleteCredential))
	mux.HandleFunc("POST /api/admin/credentials/{id}/reveal", h.withAdminAuth(h.handleRevealCredential))
	mux.HandleFunc("POST /api/admin/credentials/{id}/test", h.withAdminAuth(h.handleTestCredential))
	mux.HandleFunc("POST /api/admin/credentials/{id}/fetch-models", h.withAdminAuth(h.handleFetchCredentialModels))

	mux.HandleFunc("GET /api/admin/channels", h.withAdminAuth(h.handleListChannels))
	mux.HandleFunc("GET /api/admin/channels/runtime-stats", h.withAdminAuth(h.handleChannelRuntimeStats))
	mux.HandleFunc("POST /api/admin/channels", h.withAdminAuth(h.handleCreateChannel))
	mux.HandleFunc("POST /api/admin/channels/fetch-models-preview", h.withAdminAuth(h.handlePreviewChannelModels))
	mux.HandleFunc("PATCH /api/admin/channels/{id}", h.withAdminAuth(h.handleUpdateChannel))
	mux.HandleFunc("DELETE /api/admin/channels/{id}", h.withAdminAuth(h.handleDeleteChannel))
	mux.HandleFunc("POST /api/admin/channels/{id}/reset-breaker", h.withAdminAuth(h.handleResetChannelBreaker))
	mux.HandleFunc("POST /api/admin/channels/{id}/reveal-key", h.withAdminAuth(h.handleRevealChannelKey))
	mux.HandleFunc("POST /api/admin/channels/{id}/test", h.withAdminAuth(h.handleTestChannel))
	mux.HandleFunc("POST /api/admin/channels/{id}/fetch-models", h.withAdminAuth(h.handleFetchChannelModels))

	mux.HandleFunc("GET /api/admin/logs", h.withAdminAuth(h.handleListLogs))
	mux.HandleFunc("GET /api/admin/logs/{request_id}", h.withAdminAuth(h.handleGetLogDetail))
	mux.HandleFunc("GET /api/admin/ledger", h.withAdminAuth(h.handleListLedger))
	mux.HandleFunc("GET /api/admin/metrics/overview", h.withAdminAuth(h.handleMetricsOverview))
	mux.HandleFunc("GET /api/admin/metrics/prometheus", h.withAdminAuth(h.handlePrometheusMetrics))

	mux.HandleFunc("GET /api/admin/models", h.withAdminAuth(h.handleListModelsCatalog))
	mux.HandleFunc("POST /api/admin/models/register", h.withAdminAuth(h.handleRegisterModel))
	mux.HandleFunc("GET /api/admin/pricings", h.withAdminAuth(h.handleListPricings))
	mux.HandleFunc("POST /api/admin/pricings", h.withAdminAuth(h.handleUpsertPricing))
	mux.HandleFunc("POST /api/admin/pricings/ensure-defaults", h.withAdminAuth(h.handleEnsureDefaultPricings))
	mux.HandleFunc("DELETE /api/admin/pricings/{id}", h.withAdminAuth(h.handleDeletePricing))

	mux.HandleFunc("GET /api/admin/alerts/rules", h.withAdminAuth(h.handleListAlertRules))
	mux.HandleFunc("POST /api/admin/alerts/rules", h.withAdminAuth(h.handleSaveAlertRule))
	mux.HandleFunc("DELETE /api/admin/alerts/rules/{id}", h.withAdminAuth(h.handleDeleteAlertRule))
	mux.HandleFunc("POST /api/admin/alerts/rules/{id}/test", h.withAdminAuth(h.handleTestAlertRule))
	mux.HandleFunc("POST /api/admin/alerts/evaluate", h.withAdminAuth(h.handleEvaluateAlertsNow))
	mux.HandleFunc("GET /api/admin/alerts/events", h.withAdminAuth(h.handleListAlertEvents))
}

func (h *Handler) withAdminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			domain.ErrUnauthorized("missing admin bearer token").WriteJSON(w)
			return
		}
		tok := strings.TrimSpace(auth[7:])
		if _, err := jwt.Verify(tok, h.cfg.Security.JWTSecret); err != nil {
			domain.ErrUnauthorized("invalid or expired admin token").WriteJSON(w)
			return
		}
		next(w, r)
	}
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	clientIP := extractClientIP(r)
	if h.loginLimiter != nil {
		if blocked, retryAfter := h.loginLimiter.checkBlocked(clientIP, now); blocked {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			domain.ErrRateLimited("admin_login_rate_limited", "too many failed login attempts; try again later").WriteJSON(w)
			return
		}
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	userMatch := subtle.ConstantTimeCompare([]byte(body.Username), []byte(h.cfg.Security.AdminUsername)) == 1
	passMatch := subtle.ConstantTimeCompare([]byte(body.Password), []byte(h.cfg.Security.AdminPassword)) == 1
	if !userMatch || !passMatch {
		if h.loginLimiter != nil {
			h.loginLimiter.recordFailure(clientIP, now)
		}
		domain.ErrUnauthorized("invalid admin credentials").WriteJSON(w)
		return
	}
	if h.loginLimiter != nil {
		h.loginLimiter.clear(clientIP)
	}
	tok, exp, err := jwt.Sign(body.Username, h.cfg.Security.JWTSecret, adminTokenTTL)
	if err != nil {
		domain.ErrUpstreamFailure("failed to issue token", err).WriteJSON(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      tok,
		"expires_at": exp,
		"username":   body.Username,
	})
}

func (h *Handler) handlePrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	if h.metricsHandler == nil {
		domain.ErrNotFound("metrics registry unavailable").WriteJSON(w)
		return
	}
	h.metricsHandler.ServeHTTP(w, r)
}

// --- Tenants ---

type tenantView struct {
	domain.Tenant
	RuntimeAvailable    *int64     `json:"runtime_available,omitempty"`
	RuntimeFrozen       *int64     `json:"runtime_frozen,omitempty"`
	RuntimeBudgetUsed   *int64     `json:"runtime_budget_used,omitempty"`
	RuntimeBudgetFrozen *int64     `json:"runtime_budget_frozen,omitempty"`
	BudgetResetAt       *time.Time `json:"budget_reset_at,omitempty"`
}

func (h *Handler) handleListTenants(w http.ResponseWriter, r *http.Request) {
	items, err := h.tenantRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	now := time.Now().UTC()
	views := make([]tenantView, 0, len(items))
	for _, t := range items {
		if p := domain.NormalizeBudgetPeriod(t.BudgetPeriod); p != "" {
			t.BudgetPeriod = p
		} else {
			t.BudgetPeriod = domain.BudgetPeriodNone
		}
		t.BudgetUsedQuota = domain.EffectiveBudgetUsed(t.BudgetPeriod, t.BudgetPeriodKey, t.BudgetUsedQuota, now)
		tv := tenantView{
			Tenant:        t,
			BudgetResetAt: domain.NextBudgetResetTime(t.BudgetPeriod, now),
		}
		if h.quotaMgr != nil {
			if avail, frozen, ok, qErr := h.quotaMgr.GetTenantRuntimeQuota(r.Context(), t.ID); qErr == nil && ok {
				tv.RuntimeAvailable = &avail
				tv.RuntimeFrozen = &frozen
			}
			bUsed, bFrozen, resetAt := h.quotaMgr.GetTenantRuntimeBudget(r.Context(), &t)
			if resetAt != nil {
				tv.RuntimeBudgetUsed = &bUsed
				tv.RuntimeBudgetFrozen = &bFrozen
				tv.BudgetResetAt = resetAt
			}
		}
		views = append(views, tv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h *Handler) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name             string `json:"name"`
		TierGroup        string `json:"tier_group"`
		TotalQuota       int64  `json:"total_quota"`
		RPMLimit         int    `json:"rpm_limit"`
		TPMLimit         int    `json:"tpm_limit"`
		MaxInflight      int    `json:"max_inflight"`
		BudgetPeriod     string `json:"budget_period"`
		BudgetLimitQuota int64  `json:"budget_limit_quota"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("tenant name is required", nil).WriteJSON(w)
		return
	}
	period := domain.NormalizeBudgetPeriod(body.BudgetPeriod)
	if period == "" {
		domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
		return
	}
	t := &domain.Tenant{
		Name:             strings.TrimSpace(body.Name),
		TierGroup:        strings.TrimSpace(body.TierGroup),
		Status:           domain.TenantStatusEnabled,
		TotalQuota:       body.TotalQuota,
		RPMLimit:         body.RPMLimit,
		TPMLimit:         body.TPMLimit,
		MaxInflight:      body.MaxInflight,
		BudgetPeriod:     period,
		BudgetLimitQuota: max(int64(0), body.BudgetLimitQuota),
	}
	if err := h.tenantRepo.Create(r.Context(), t); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *Handler) handleUpdateTenant(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.tenantRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("tenant not found").WriteJSON(w)
		return
	}

	var body struct {
		Name             *string `json:"name"`
		TierGroup        *string `json:"tier_group"`
		Status           *int8   `json:"status"`
		RPMLimit         *int    `json:"rpm_limit"`
		TPMLimit         *int    `json:"tpm_limit"`
		MaxInflight      *int    `json:"max_inflight"`
		BudgetPeriod     *string `json:"budget_period"`
		BudgetLimitQuota *int64  `json:"budget_limit_quota"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.TierGroup != nil {
		existing.TierGroup = strings.TrimSpace(*body.TierGroup)
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if body.RPMLimit != nil && *body.RPMLimit > 0 {
		existing.RPMLimit = *body.RPMLimit
	}
	if body.TPMLimit != nil && *body.TPMLimit > 0 {
		existing.TPMLimit = *body.TPMLimit
	}
	if body.MaxInflight != nil && *body.MaxInflight > 0 {
		existing.MaxInflight = *body.MaxInflight
	}
	if body.BudgetPeriod != nil {
		period := domain.NormalizeBudgetPeriod(*body.BudgetPeriod)
		if period == "" {
			domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
			return
		}
		if existing.BudgetPeriod != period {
			existing.BudgetPeriod = period
			existing.BudgetUsedQuota = 0
			existing.BudgetPeriodKey = ""
		}
	}
	if body.BudgetLimitQuota != nil {
		existing.BudgetLimitQuota = max(int64(0), *body.BudgetLimitQuota)
	}

	if err := h.tenantRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.SyncTenantBudget(r.Context(), existing)
	}
	h.cache.InvalidateTenant(r.Context(), existing.ID)
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleGrantTenantQuota(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		DeltaQuota int64  `json:"delta_quota"`
		RequestID  string `json:"request_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.DeltaQuota <= 0 {
		domain.ErrInvalidRequest("delta_quota must be positive", nil).WriteJSON(w)
		return
	}
	reqID := strings.TrimSpace(body.RequestID)
	if reqID == "" {
		reqID = idgen.NewUUIDv7()
	}
	if err := h.tenantRepo.GrantQuota(r.Context(), id, reqID, body.DeltaQuota); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.CreditTenant(r.Context(), id, body.DeltaQuota)
	}
	h.cache.InvalidateTenant(r.Context(), id)
	updated, err := h.tenantRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// --- API Keys ---

type apiKeyView struct {
	domain.APIKey
	RuntimeBudgetUsed   *int64     `json:"runtime_budget_used,omitempty"`
	RuntimeBudgetFrozen *int64     `json:"runtime_budget_frozen,omitempty"`
	BudgetResetAt       *time.Time `json:"budget_reset_at,omitempty"`
}

func (h *Handler) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	var tenantID uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("tenant_id")); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id query parameter", err).WriteJSON(w)
			return
		}
		tenantID = parsed
	}
	items, err := h.apiKeyRepo.List(r.Context(), tenantID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	now := time.Now().UTC()
	views := make([]apiKeyView, 0, len(items))
	for _, k := range items {
		if p := domain.NormalizeBudgetPeriod(k.BudgetPeriod); p != "" {
			k.BudgetPeriod = p
		} else {
			k.BudgetPeriod = domain.BudgetPeriodNone
		}
		k.BudgetUsedQuota = domain.EffectiveBudgetUsed(k.BudgetPeriod, k.BudgetPeriodKey, k.BudgetUsedQuota, now)
		kv := apiKeyView{
			APIKey:        k,
			BudgetResetAt: domain.NextBudgetResetTime(k.BudgetPeriod, now),
		}
		if h.quotaMgr != nil {
			bUsed, bFrozen, resetAt := h.quotaMgr.GetAPIKeyRuntimeBudget(r.Context(), &k)
			if resetAt != nil {
				kv.RuntimeBudgetUsed = &bUsed
				kv.RuntimeBudgetFrozen = &bFrozen
				kv.BudgetResetAt = resetAt
			}
		}
		views = append(views, kv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TenantID         uint64     `json:"tenant_id"`
		Name             string     `json:"name"`
		QuotaLimit       *int64     `json:"quota_limit"`
		AllowedModels    []string   `json:"allowed_models"`
		RPMLimit         int        `json:"rpm_limit"`
		TPMLimit         int        `json:"tpm_limit"`
		MaxInflight      int        `json:"max_inflight"`
		BudgetPeriod     string     `json:"budget_period"`
		BudgetLimitQuota int64      `json:"budget_limit_quota"`
		ExpiresAt        *time.Time `json:"expires_at"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.TenantID == 0 || strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("tenant_id and name are required", nil).WriteJSON(w)
		return
	}
	period := domain.NormalizeBudgetPeriod(body.BudgetPeriod)
	if period == "" {
		domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
		return
	}

	rawKey, prefix, keyHash, err := crypto.GenerateAPIKey()
	if err != nil {
		domain.ErrUpstreamFailure("failed to generate API key", err).WriteJSON(w)
		return
	}
	keyCipher, err := crypto.EncryptAESGCM(rawKey, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to encrypt API key", err).WriteJSON(w)
		return
	}

	quotaLimit := int64(-1)
	if body.QuotaLimit != nil {
		quotaLimit = *body.QuotaLimit
	}
	k := &domain.APIKey{
		TenantID:         body.TenantID,
		Name:             strings.TrimSpace(body.Name),
		KeyPrefix:        prefix,
		KeyHash:          keyHash,
		KeyCipher:        keyCipher,
		CanReveal:        true,
		Status:           domain.APIKeyStatusEnabled,
		QuotaLimit:       quotaLimit,
		AllowedModels:    cleanStringSlice(body.AllowedModels),
		RPMLimit:         body.RPMLimit,
		TPMLimit:         body.TPMLimit,
		MaxInflight:      body.MaxInflight,
		BudgetPeriod:     period,
		BudgetLimitQuota: max(int64(0), body.BudgetLimitQuota),
		ExpiresAt:        body.ExpiresAt,
	}
	if err := h.apiKeyRepo.Create(r.Context(), k); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateAPIKey(r.Context(), keyHash)
	writeJSON(w, http.StatusCreated, map[string]any{
		"raw_key": rawKey,
		"api_key": k,
	})
}

func (h *Handler) handleUpdateAPIKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.apiKeyRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("api key not found").WriteJSON(w)
		return
	}

	var body struct {
		Name             *string    `json:"name"`
		Status           *int8      `json:"status"`
		QuotaLimit       *int64     `json:"quota_limit"`
		AllowedModels    []string   `json:"allowed_models"`
		RPMLimit         *int       `json:"rpm_limit"`
		TPMLimit         *int       `json:"tpm_limit"`
		MaxInflight      *int       `json:"max_inflight"`
		BudgetPeriod     *string    `json:"budget_period"`
		BudgetLimitQuota *int64     `json:"budget_limit_quota"`
		ExpiresAt        *time.Time `json:"expires_at"`
		ClearExpiresAt   bool       `json:"clear_expires_at"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if body.QuotaLimit != nil {
		existing.QuotaLimit = *body.QuotaLimit
	}
	if body.AllowedModels != nil {
		existing.AllowedModels = cleanStringSlice(body.AllowedModels)
	}
	if body.RPMLimit != nil && *body.RPMLimit > 0 {
		existing.RPMLimit = *body.RPMLimit
	}
	if body.TPMLimit != nil && *body.TPMLimit > 0 {
		existing.TPMLimit = *body.TPMLimit
	}
	if body.MaxInflight != nil && *body.MaxInflight > 0 {
		existing.MaxInflight = *body.MaxInflight
	}
	if body.BudgetPeriod != nil {
		period := domain.NormalizeBudgetPeriod(*body.BudgetPeriod)
		if period == "" {
			domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
			return
		}
		if existing.BudgetPeriod != period {
			existing.BudgetPeriod = period
			existing.BudgetUsedQuota = 0
			existing.BudgetPeriodKey = ""
		}
	}
	if body.BudgetLimitQuota != nil {
		existing.BudgetLimitQuota = max(int64(0), *body.BudgetLimitQuota)
	}
	if body.ClearExpiresAt {
		existing.ExpiresAt = nil
	} else if body.ExpiresAt != nil {
		existing.ExpiresAt = body.ExpiresAt
	}

	if err := h.apiKeyRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.SyncAPIKeyLimit(r.Context(), existing)
	}
	h.cache.InvalidateAPIKey(r.Context(), existing.KeyHash)
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.apiKeyRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("api key not found").WriteJSON(w)
		return
	}
	if err := h.apiKeyRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateAPIKey(r.Context(), existing.KeyHash)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

// --- Channels ---

func (h *Handler) handleListChannels(w http.ResponseWriter, r *http.Request) {
	items, err := h.channelRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string            `json:"name"`
		CredentialID uint64            `json:"credential_id"`
		Vendor       string            `json:"vendor"`
		Region       string            `json:"region"`
		APIVersion   string            `json:"api_version"`
		ProviderType string            `json:"provider_type"`
		BaseURL      string            `json:"base_url"`
		APIKey       string            `json:"api_key"`
		Models       []string          `json:"models"`
		ModelMapping map[string]string `json:"model_mapping"`
		TierGroups   []string          `json:"tier_groups"`
		Priority     int               `json:"priority"`
		Weight       int               `json:"weight"`
		Status       int8              `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	models := cleanStringSlice(body.Models)
	name := strings.TrimSpace(body.Name)
	provider := strings.ToLower(strings.TrimSpace(body.ProviderType))
	vendor := strings.TrimSpace(body.Vendor)
	region := strings.TrimSpace(body.Region)
	apiVersion := strings.TrimSpace(body.APIVersion)
	baseURL := strings.TrimSpace(body.BaseURL)
	var cipherKey string
	var credName string
	var extraHeaders map[string]string

	if body.CredentialID > 0 {
		if h.credRepo == nil {
			domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
			return
		}
		cred, err := h.credRepo.GetByID(r.Context(), body.CredentialID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if cred == nil {
			domain.ErrNotFound("provider credential not found").WriteJSON(w)
			return
		}
		credName = cred.Name
		if provider == "" {
			provider = cred.ProviderType
		}
		if vendor == "" {
			vendor = cred.Vendor
		}
		if region == "" {
			region = cred.Region
		}
		if baseURL == "" {
			baseURL = cred.BaseURL
		}
		if apiVersion == "" {
			apiVersion = cred.APIVersion
		}
		cipherKey = cred.APIKeyCipher
		extraHeaders = cred.ExtraHeaders
	}

	status := body.Status
	if status == 0 {
		status = domain.ChannelStatusEnabled
	}
	if models == nil {
		models = []string{}
	}
	if name == "" || baseURL == "" {
		domain.ErrInvalidRequest("name and base_url are required", nil).WriteJSON(w)
		return
	}
	if status != domain.ChannelStatusDisabled && len(models) == 0 {
		domain.ErrInvalidRequest("name, base_url, and models are required (or set status=2 to save as a draft channel)", nil).WriteJSON(w)
		return
	}
	if provider == "" {
		provider = "openai"
	}
	if !isValidProviderType(provider) {
		domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
		return
	}
	vendor = domain.NormalizeVendor(vendor, provider)
	if provider == "azure_openai" && apiVersion == "" {
		apiVersion = adaptor.DefaultAzureAPIVersion
	}
	if body.CredentialID == 0 || strings.TrimSpace(body.APIKey) != "" {
		var err error
		cipherKey, err = crypto.EncryptAESGCM(body.APIKey, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt channel api key", err).WriteJSON(w)
			return
		}
	}

	ch := &domain.Channel{
		Name:           name,
		CredentialID:   body.CredentialID,
		CredentialName: credName,
		Vendor:         vendor,
		Region:         region,
		APIVersion:     apiVersion,
		ProviderType:   provider,
		BaseURL:        baseURL,
		APIKeyCipher:   cipherKey,
		ExtraHeaders:   extraHeaders,
		Models:         models,
		ModelMapping:   cleanStringMap(body.ModelMapping),
		TierGroups:     cleanStringSlice(body.TierGroups),
		Priority:       body.Priority,
		Weight:         body.Weight,
		Status:         status,
	}
	if err := h.channelRepo.Create(r.Context(), ch); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusCreated, ch)
}

func (h *Handler) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("channel not found").WriteJSON(w)
		return
	}

	var body struct {
		Name         *string           `json:"name"`
		CredentialID *uint64           `json:"credential_id"`
		Vendor       *string           `json:"vendor"`
		Region       *string           `json:"region"`
		APIVersion   *string           `json:"api_version"`
		ProviderType *string           `json:"provider_type"`
		BaseURL      *string           `json:"base_url"`
		APIKey       *string           `json:"api_key"`
		Models       []string          `json:"models"`
		ModelMapping map[string]string `json:"model_mapping"`
		TierGroups   []string          `json:"tier_groups"`
		Priority     *int              `json:"priority"`
		Weight       *int              `json:"weight"`
		Status       *int8             `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.CredentialID != nil {
		if *body.CredentialID == 0 {
			existing.CredentialID = 0
			existing.CredentialName = ""
			existing.ExtraHeaders = nil
		} else {
			if h.credRepo == nil {
				domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
				return
			}
			cred, err := h.credRepo.GetByID(r.Context(), *body.CredentialID)
			if err != nil {
				writeRepoError(w, err)
				return
			}
			if cred == nil {
				domain.ErrNotFound("provider credential not found").WriteJSON(w)
				return
			}
			existing.CredentialID = cred.ID
			existing.CredentialName = cred.Name
			existing.Vendor = cred.Vendor
			existing.ProviderType = cred.ProviderType
			existing.Region = cred.Region
			existing.BaseURL = cred.BaseURL
			existing.APIVersion = cred.APIVersion
			existing.APIKeyCipher = cred.APIKeyCipher
			existing.ExtraHeaders = cred.ExtraHeaders
		}
	}
	if body.ProviderType != nil {
		provider := strings.ToLower(strings.TrimSpace(*body.ProviderType))
		if !isValidProviderType(provider) {
			domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
			return
		}
		existing.ProviderType = provider
	}
	if body.Vendor != nil {
		existing.Vendor = domain.NormalizeVendor(*body.Vendor, existing.ProviderType)
	} else {
		existing.Vendor = domain.NormalizeVendor(existing.Vendor, existing.ProviderType)
	}
	if body.Region != nil {
		existing.Region = strings.TrimSpace(*body.Region)
	}
	if body.APIVersion != nil {
		existing.APIVersion = strings.TrimSpace(*body.APIVersion)
	}
	if existing.ProviderType == "azure_openai" && strings.TrimSpace(existing.APIVersion) == "" {
		existing.APIVersion = adaptor.DefaultAzureAPIVersion
	}
	if body.BaseURL != nil {
		existing.BaseURL = strings.TrimSpace(*body.BaseURL)
	}
	if body.APIKey != nil {
		cipherKey, err := crypto.EncryptAESGCM(*body.APIKey, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt channel api key", err).WriteJSON(w)
			return
		}
		existing.APIKeyCipher = cipherKey
	}
	if body.Models != nil {
		cleaned := cleanStringSlice(body.Models)
		if cleaned == nil {
			cleaned = []string{}
		}
		existing.Models = cleaned
	}
	if body.ModelMapping != nil {
		existing.ModelMapping = cleanStringMap(body.ModelMapping)
	}
	if body.TierGroups != nil {
		existing.TierGroups = cleanStringSlice(body.TierGroups)
	}
	if body.Priority != nil {
		existing.Priority = *body.Priority
	}
	if body.Weight != nil && *body.Weight > 0 {
		existing.Weight = *body.Weight
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if existing.Status == domain.ChannelStatusEnabled && len(existing.Models) == 0 {
		domain.ErrInvalidRequest("启用状态的渠道至少需要配置一个对外模型，请先拉取/勾选模型或保存为停用草稿", nil).WriteJSON(w)
		return
	}

	if err := h.channelRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.channelRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *Handler) handleResetChannelBreaker(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.channelRepo.ResetBreaker(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.balancer != nil {
		h.balancer.ResetChannel(id)
	}
	h.cache.InvalidateRoutes(r.Context())
	ch, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (h *Handler) handleChannelRuntimeStats(w http.ResponseWriter, r *http.Request) {
	if h.balancer == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	stats, err := h.balancer.RuntimeStats(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": stats})
}

// --- Logs, Ledger & Metrics ---

func (h *Handler) handleListLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := domain.UsageLogFilter{
		RequestID:   strings.TrimSpace(q.Get("request_id")),
		Model:       strings.TrimSpace(q.Get("model")),
		StatusClass: strings.TrimSpace(q.Get("status_class")),
		Limit:       parsePositiveIntOrDefault(q.Get("limit"), 50),
	}
	if raw := strings.TrimSpace(q.Get("tenant_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id", err).WriteJSON(w)
			return
		}
		filter.TenantID = v
	}
	if raw := strings.TrimSpace(q.Get("channel_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid channel_id", err).WriteJSON(w)
			return
		}
		filter.ChannelID = v
	}
	items, err := h.ledgerRepo.ListUsageLogs(r.Context(), filter)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleGetLogDetail(w http.ResponseWriter, r *http.Request) {
	reqID := strings.TrimSpace(r.PathValue("request_id"))
	if reqID == "" {
		domain.ErrInvalidRequest("request_id is required", nil).WriteJSON(w)
		return
	}
	item, err := h.ledgerRepo.GetUsageLogByRequestID(r.Context(), reqID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if item == nil {
		domain.ErrNotFound("usage log not found").WriteJSON(w)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) handleListLedger(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := parsePositiveIntOrDefault(q.Get("limit"), 50)
	var tenantID uint64
	if raw := strings.TrimSpace(q.Get("tenant_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id", err).WriteJSON(w)
			return
		}
		tenantID = v
	}
	items, err := h.ledgerRepo.ListLedgerEntries(r.Context(), tenantID, limit)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMetricsOverview(w http.ResponseWriter, r *http.Request) {
	hours := parsePositiveIntOrDefault(r.URL.Query().Get("hours"), 24)
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	ov, err := h.ledgerRepo.AggregateOverview(r.Context(), since)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// --- Dynamic Model Pricing ---

func (h *Handler) handleListPricings(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": domain.Stage8SeedPricings()})
		return
	}
	items, err := h.pricingRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleUpsertPricing(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		domain.ErrUpstreamFailure("pricing repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		Model              string   `json:"model"`
		ModelType          string   `json:"model_type"`
		DisplayName        string   `json:"display_name"`
		ProviderOwner      string   `json:"provider_owner"`
		ContextWindow      int      `json:"context_window"`
		Capabilities       []string `json:"capabilities"`
		Description        string   `json:"description"`
		InputMicroPer1K    int64    `json:"input_micro_per_1k"`
		OutputMicroPer1K   int64    `json:"output_micro_per_1k"`
		CachedInputMicro1K int64    `json:"cached_input_micro_1k"`
		PerCallMicro       int64    `json:"per_call_micro"`
		Status             int8     `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Model) == "" {
		domain.ErrInvalidRequest("model is required", nil).WriteJSON(w)
		return
	}
	p := &domain.ModelPricing{
		Model:              strings.TrimSpace(body.Model),
		ModelType:          strings.TrimSpace(body.ModelType),
		DisplayName:        strings.TrimSpace(body.DisplayName),
		ProviderOwner:      strings.TrimSpace(body.ProviderOwner),
		ContextWindow:      body.ContextWindow,
		Capabilities:       cleanStringSlice(body.Capabilities),
		Description:        strings.TrimSpace(body.Description),
		InputMicroPer1K:    body.InputMicroPer1K,
		OutputMicroPer1K:   body.OutputMicroPer1K,
		CachedInputMicro1K: body.CachedInputMicro1K,
		PerCallMicro:       body.PerCallMicro,
		Status:             body.Status,
	}
	if err := h.pricingRepo.Upsert(r.Context(), p); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidatePricings(r.Context())
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) handleDeletePricing(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		domain.ErrUpstreamFailure("pricing repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.pricingRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidatePricings(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

// --- Alerting Rules & Events ---

func (h *Handler) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": domain.DefaultAlertRules()})
		return
	}
	items, err := h.alertRepo.ListRules(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleSaveAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		domain.ErrUpstreamFailure("alert repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		ID             uint64 `json:"id"`
		Name           string `json:"name"`
		RuleType       string `json:"rule_type"`
		ThresholdValue int    `json:"threshold_value"`
		CooldownSec    int    `json:"cooldown_sec"`
		WebhookType    string `json:"webhook_type"`
		WebhookURL     string `json:"webhook_url"`
		Enabled        *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("alert rule name is required", nil).WriteJSON(w)
		return
	}
	ruleType := strings.ToLower(strings.TrimSpace(body.RuleType))
	switch ruleType {
	case "breaker_open", "error_rate", "budget_threshold":
	default:
		domain.ErrInvalidRequest("invalid rule_type (must be breaker_open, error_rate, or budget_threshold)", nil).WriteJSON(w)
		return
	}
	webhookType := strings.ToLower(strings.TrimSpace(body.WebhookType))
	switch webhookType {
	case "", "generic":
		webhookType = "generic"
	case "feishu", "dingtalk", "wecom":
	default:
		domain.ErrInvalidRequest("invalid webhook_type (must be feishu, dingtalk, wecom, or generic)", nil).WriteJSON(w)
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	rule := &domain.AlertRule{
		ID:             body.ID,
		Name:           strings.TrimSpace(body.Name),
		RuleType:       ruleType,
		ThresholdValue: body.ThresholdValue,
		CooldownSec:    body.CooldownSec,
		WebhookType:    webhookType,
		WebhookURL:     strings.TrimSpace(body.WebhookURL),
		Enabled:        enabled,
	}
	if err := h.alertRepo.SaveRule(r.Context(), rule); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (h *Handler) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		domain.ErrUpstreamFailure("alert repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.alertRepo.DeleteRule(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *Handler) handleTestAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil || h.alertEngine == nil {
		domain.ErrUpstreamFailure("alert engine not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	rule, err := h.alertRepo.GetRuleByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if rule == nil {
		domain.ErrNotFound("alert rule not found").WriteJSON(w)
		return
	}
	ev, err := h.alertEngine.SendTestAlert(r.Context(), rule)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (h *Handler) handleEvaluateAlertsNow(w http.ResponseWriter, r *http.Request) {
	if h.alertEngine == nil {
		domain.ErrUpstreamFailure("alert engine not configured", nil).WriteJSON(w)
		return
	}
	emitted, err := h.alertEngine.EvaluateNow(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"emitted": emitted, "count": len(emitted)})
}

func (h *Handler) handleListAlertEvents(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	limit := parsePositiveIntOrDefault(r.URL.Query().Get("limit"), 100)
	items, err := h.alertRepo.ListEvents(r.Context(), limit)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// --- Helpers ---

func decodeJSON(r *http.Request, dst any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 2*1024*1024)).Decode(dst)
}

func parseUint64Path(w http.ResponseWriter, r *http.Request, name string) (uint64, bool) {
	raw := strings.TrimSpace(r.PathValue(name))
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		domain.ErrInvalidRequest("invalid path parameter "+name, err).WriteJSON(w)
		return 0, false
	}
	return id, true
}

func parsePositiveIntOrDefault(raw string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeRepoError(w http.ResponseWriter, err error) {
	var gwErr *domain.GatewayError
	if errors.As(err, &gwErr) {
		gwErr.WriteJSON(w)
		return
	}
	domain.ErrUpstreamFailure("repository error", err).WriteJSON(w)
}
