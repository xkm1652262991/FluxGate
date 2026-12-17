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

	"github.com/xukunming/fluxgate/internal/alert"
	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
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
