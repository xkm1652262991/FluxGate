package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

type admittedRequest struct {
	reqID         string
	key           *domain.APIKey
	tenant        *domain.Tenant
	pricing       *domain.ModelPricing
	reservedQuota int64
	reqStart      time.Time
}


func (h *RelayHandler) authenticate(r *http.Request) (*domain.APIKey, *domain.Tenant, *domain.GatewayError) {
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	rawKey := ""
	if rawAuth != "" {
		rawKey = rawAuth
		if len(rawAuth) >= 7 && strings.EqualFold(rawAuth[:7], "Bearer ") {
			rawKey = strings.TrimSpace(rawAuth[7:])
		}
	} else if xKey := strings.TrimSpace(r.Header.Get("x-api-key")); xKey != "" {
		rawKey = xKey
	} else {
		return nil, nil, domain.ErrUnauthorized("missing Authorization Bearer or x-api-key header")
	}
	if rawKey == "" {
		return nil, nil, domain.ErrUnauthorized("empty API key")
	}

	keyHash := crypto.HashAPIKey(rawKey)
	key, err := h.cache.GetAPIKeyByHash(r.Context(), keyHash)
	if err != nil {
		return nil, nil, domain.ErrUpstreamFailure("failed to verify API key", err)
	}
	if key == nil || key.Status != domain.APIKeyStatusEnabled {
		return nil, nil, domain.ErrUnauthorized("invalid or disabled API key")
	}
	if key.ExpiresAt != nil && time.Now().UTC().After(*key.ExpiresAt) {
		return nil, nil, domain.ErrUnauthorized("API key expired")
	}

	tenant, err := h.cache.GetTenantByID(r.Context(), key.TenantID)
	if err != nil {
		return nil, nil, domain.ErrUpstreamFailure("failed to load tenant", err)
	}
	if tenant == nil || tenant.Status != domain.TenantStatusEnabled {
		return nil, nil, domain.ErrForbidden("tenant_frozen", "tenant account is inactive or frozen")
	}
	return key, tenant, nil
}


func ensureRequestID(w http.ResponseWriter, r *http.Request) string {
	reqID := logger.RequestIDFromContext(r.Context())
	if reqID == "" {
		reqID = idgen.NewUUIDv7()
		w.Header().Set("X-FluxGate-Request-Id", reqID)
	}
	return reqID
}

func defaultGatewayErrorWriter(w http.ResponseWriter, gErr *domain.GatewayError) {
	if gErr != nil {
		gErr.WriteJSON(w)
	}
}

func (h *RelayHandler) admitRequest(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	reqStart time.Time,
	endpoint string,
	model string,
	reqSummary string,
	estPromptTokens int,
	calcReserve func(tenant *domain.Tenant, key *domain.APIKey, mp *domain.ModelPricing) int64,
) (*admittedRequest, bool) {
	return h.admitRequestWithWriter(w, r, reqID, reqStart, endpoint, model, reqSummary, estPromptTokens, calcReserve, defaultGatewayErrorWriter)
}

func (h *RelayHandler) admitRequestWithWriter(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	reqStart time.Time,
	endpoint string,
	model string,
	reqSummary string,
	estPromptTokens int,
	calcReserve func(tenant *domain.Tenant, key *domain.APIKey, mp *domain.ModelPricing) int64,
	errWriter func(http.ResponseWriter, *domain.GatewayError),
) (*admittedRequest, bool) {
	if errWriter == nil {
		errWriter = defaultGatewayErrorWriter
	}
	key, tenant, gErr := h.authenticate(r)
	if gErr != nil {
		if h.metrics != nil {
			h.metrics.IncRejection(gErr.Code)
		}
		errWriter(w, gErr)
		return nil, false
	}
	if len(key.AllowedModels) > 0 && !slices.Contains(key.AllowedModels, model) {
		msg := fmt.Sprintf("model %q is not allowed for this API key", model)
		h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusForbidden, "model_not_allowed", msg, reqSummary)
		errWriter(w, domain.ErrForbidden("model_not_allowed", msg))
		return nil, false
	}

	if h.quotaMgr == nil {
		if tenant.AvailableQuota() <= 0 {
			h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusPaymentRequired, "insufficient_quota", "tenant quota exhausted", reqSummary)
			errWriter(w, domain.ErrInsufficientQuota("tenant quota exhausted"))
			return nil, false
		}
		if !key.IsUnlimited() && key.UsedQuota >= key.QuotaLimit {
			h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusPaymentRequired, "insufficient_quota", "API key quota limit exhausted", reqSummary)
			errWriter(w, domain.ErrInsufficientQuota("API key quota limit exhausted"))
			return nil, false
		}
	}

	mp, _ := h.cache.GetModelPricing(r.Context(), model)

	if h.rateLimiter != nil {
		rlRes, err := h.rateLimiter.Acquire(r.Context(), reqID, tenant, key, estPromptTokens)
		if err != nil {
			h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusBadGateway, "rate_limit_error", err.Error(), reqSummary)
			errWriter(w, domain.ErrUpstreamFailure("rate limit check error", err))
			return nil, false
		}
		if !rlRes.Allowed {
			if rlRes.RetryAfterSec > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(rlRes.RetryAfterSec))
			}
			msg := "rate limit exceeded: " + rlRes.RejectReason
			h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusTooManyRequests, rlRes.RejectReason, msg, reqSummary)
			errWriter(w, domain.ErrRateLimited(rlRes.RejectReason, msg))
			return nil, false
		}
	}

	var reservedQuota int64
	if h.quotaMgr != nil {
		reservedQuota = calcReserve(tenant, key, mp)
		if reservedQuota < 1 {
			reservedQuota = 1
		}
		resv, err := h.quotaMgr.Reserve(r.Context(), reqID, tenant.ID, key.ID, reservedQuota)
		if err != nil {
			if h.rateLimiter != nil {
				_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, 0)
			}
			var gwErr *domain.GatewayError
			if errors.As(err, &gwErr) {
				code := gwErr.Code
				for _, known := range []string{"TENANT_BUDGET_EXCEEDED", "KEY_BUDGET_EXCEEDED", "TENANT_INSUFFICIENT_QUOTA", "KEY_INSUFFICIENT_QUOTA"} {
					if strings.Contains(gwErr.Message, known) {
						code = known
						break
					}
				}
				h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, gwErr.HTTPStatus, code, gwErr.Message, reqSummary)
				errWriter(w, gwErr)
				return nil, false
			}
			h.recordRejection(reqID, tenant.ID, key.ID, endpoint, model, reqStart, http.StatusPaymentRequired, "insufficient_quota", err.Error(), reqSummary)
			errWriter(w, domain.ErrInsufficientQuota("quota reservation failed"))
			return nil, false
		}
		reservedQuota = resv.ReservedQuota
	}

	return &admittedRequest{
		reqID:         reqID,
		key:           key,
		tenant:        tenant,
		pricing:       mp,
		reservedQuota: reservedQuota,
		reqStart:      reqStart,
	}, true
}

func (h *RelayHandler) recordRejection(
	reqID string,
	tenantID, keyID uint64,
	endpoint, model string,
	reqStart time.Time,
	statusCode int,
	errCode, errDetail, reqSummary string,
) {
	if h.metrics != nil {
		h.metrics.IncRejection(errCode)
	}
	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:      reqID,
		TenantID:       tenantID,
		APIKeyID:       keyID,
		Endpoint:       endpoint,
		RequestedModel: model,
		ActualModel:    model,
		StatusCode:     statusCode,
		CostQuota:      0,
		TotalLatencyMs: int(time.Since(reqStart).Milliseconds()),
		FinishStatus:   "rejected",
		ErrorCode:      errCode,
		ErrorDetail:    domain.SanitizeTraceText(errDetail, 480),
		RequestSummary: reqSummary,
		CreatedAt:      time.Now().UTC(),
	})
}

func (h *RelayHandler) finishFailedRequest(
	w http.ResponseWriter,
	reqID string,
	tenantID, keyID uint64,
	endpoint, model string,
	isStream bool,
	reservedQuota int64,
	retryCount int,
	reqStart time.Time,
	reqSummary string,
	attempts []domain.AttemptTrace,
	lastErr *domain.GatewayError,
) {
	h.finishFailedRequestWithWriter(w, reqID, tenantID, keyID, endpoint, model, isStream, reservedQuota, retryCount, reqStart, reqSummary, attempts, lastErr, defaultGatewayErrorWriter)
}

func (h *RelayHandler) finishFailedRequestWithWriter(
	w http.ResponseWriter,
	reqID string,
	tenantID, keyID uint64,
	endpoint, model string,
	isStream bool,
	reservedQuota int64,
	retryCount int,
	reqStart time.Time,
	reqSummary string,
	attempts []domain.AttemptTrace,
	lastErr *domain.GatewayError,
	errWriter func(http.ResponseWriter, *domain.GatewayError),
) {
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Release(context.Background(), reqID, tenantID, keyID)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), reqID, tenantID, keyID, 0)
	}
	if lastErr == nil {
		lastErr = domain.ErrNoHealthyChannel(model)
	}
	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:      reqID,
		TenantID:       tenantID,
		APIKeyID:       keyID,
		Endpoint:       endpoint,
		RequestedModel: model,
		ActualModel:    model,
		IsStream:       isStream,
		StatusCode:     lastErr.HTTPStatus,
		ReservedQuota:  reservedQuota,
		TotalLatencyMs: int(time.Since(reqStart).Milliseconds()),
		RetryCount:     retryCount,
		FinishStatus:   "upstream_error",
		ErrorCode:      lastErr.Code,
		ErrorDetail:    domain.SanitizeTraceText(lastErr.Message, 480),
		RequestSummary: reqSummary,
		Attempts:       attempts,
		CreatedAt:      time.Now().UTC(),
	})
	if errWriter == nil {
		errWriter = defaultGatewayErrorWriter
	}
	errWriter(w, lastErr)
}


func (h *RelayHandler) cleanupPreResponseAbort(
	reqID string,
	tenantID, keyID uint64,
	ch *domain.Channel,
	endpoint string,
	actualModel string,
	reqModel string,
	isStream bool,
	reservedQuota int64,
	retryCount int,
	reqStart time.Time,
	finishStatus string,
	reqSummary string,
	attempts []domain.AttemptTrace,
) {
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Release(context.Background(), reqID, tenantID, keyID)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), reqID, tenantID, keyID, 0)
	}
	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:      reqID,
		TenantID:       tenantID,
		APIKeyID:       keyID,
		Endpoint:       endpoint,
		ChannelID:      ch.ID,
		ProviderType:   ch.ProviderType,
		RequestedModel: reqModel,
		ActualModel:    actualModel,
		IsStream:       isStream,
		StatusCode:     499,
		ReservedQuota:  reservedQuota,
		TotalLatencyMs: int(time.Since(reqStart).Milliseconds()),
		RetryCount:     retryCount,
		FinishStatus:   finishStatus,
		ErrorCode:      finishStatus,
		RequestSummary: reqSummary,
		Attempts:       attempts,
		CreatedAt:      time.Now().UTC(),
	})
}

func (h *RelayHandler) emitUsageEvent(ev domain.UsageSettledEvent) {
	if h.metrics != nil {
		h.metrics.ObserveUsageEvent(ev)
	}
	if h.sink == nil {
		return
	}
	if err := h.sink.Publish(context.Background(), &ev); err != nil {
		h.log.Warn("failed to publish usage event", slog.String("request_id", ev.RequestID), slog.Any("err", err))
	}
}

