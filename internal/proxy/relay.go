package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/observability"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

const (
	maxFailoverAttempts       = 3
	defaultUpstreamHeaderWait = 180 * time.Second
	defaultStreamIdleWait     = 45 * time.Second
	minClampedOutputTokens    = 32
	unboundedSafetyCeiling    = 16384
)

type effectiveQuotaReader interface {
	EffectiveAvailableQuota(ctx context.Context, tenant *domain.Tenant, key *domain.APIKey) int64
}

// isRetryableUpstreamStatus returns true only for channel/transient failures that merit failover.
// Client-side errors (400, 403, 404, 422, etc.) are returned directly without retrying other channels.
func isRetryableUpstreamStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusUnauthorized,
		http.StatusPaymentRequired,
		http.StatusRequestTimeout,
		http.StatusTooManyRequests:
		return true
	default:
		return statusCode >= 500
	}
}

type idleTimeoutReader struct {
	rc       io.ReadCloser
	timeout  time.Duration
	timedOut atomic.Bool
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	if r.timeout <= 0 {
		return r.rc.Read(p)
	}
	var readDone atomic.Bool
	timer := time.AfterFunc(r.timeout, func() {
		if readDone.CompareAndSwap(false, true) {
			r.timedOut.Store(true)
			_ = r.rc.Close()
		}
	})
	n, err := r.rc.Read(p)
	readDone.Store(true)
	timer.Stop()
	if r.timedOut.Load() {
		return n, fmt.Errorf("upstream stream idle timeout after %s", r.timeout)
	}
	return n, err
}

type admittedRequest struct {
	reqID         string
	key           *domain.APIKey
	tenant        *domain.Tenant
	pricing       *domain.ModelPricing
	reservedQuota int64
	reqStart      time.Time
}

// RelayHandler handles OpenAI-compatible data-plane traffic (/v1/chat/completions, /v1/models).
type RelayHandler struct {
	cache          *cache.Manager
	balancer       domain.LoadBalancer
	adaptors       *adaptor.Registry
	channelRepo    domain.ChannelRepo
	sink           domain.UsageEventSink
	rateLimiter    domain.RateLimiter
	quotaMgr       domain.QuotaManager
	metrics        *observability.Registry
	responsesCache    *responsesPrefCache
	aesKey            []byte
	transport         *http.Transport
	client            *http.Client
	streamIdleTimeout time.Duration
	log               *slog.Logger
}

// NewRelayHandler constructs a RelayHandler with a pooled SSE-friendly HTTP transport.
func NewRelayHandler(
	cacheMgr *cache.Manager,
	bal domain.LoadBalancer,
	adaptors *adaptor.Registry,
	channelRepo domain.ChannelRepo,
	sink domain.UsageEventSink,
	aesKey []byte,
	log *slog.Logger,
) *RelayHandler {
	if log == nil {
		log = slog.Default()
	}
	transport := &http.Transport{
		MaxIdleConns:          1000,
		MaxIdleConnsPerHost:   200,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: defaultUpstreamHeaderWait,
	}
	return &RelayHandler{
		cache:             cacheMgr,
		balancer:          bal,
		adaptors:          adaptors,
		channelRepo:       channelRepo,
		sink:              sink,
		responsesCache:    newResponsesPrefCache(),
		aesKey:            aesKey,
		transport:         transport,
		client:            &http.Client{Transport: transport},
		streamIdleTimeout: defaultStreamIdleWait,
		log:               log,
	}
}

// SetUpstreamTimeouts configures upstream HTTP response-header and SSE inter-chunk idle timeouts.
func (h *RelayHandler) SetUpstreamTimeouts(headerTimeout, streamIdleTimeout time.Duration) {
	if headerTimeout > 0 && h.transport != nil {
		h.transport.ResponseHeaderTimeout = headerTimeout
	}
	if streamIdleTimeout > 0 {
		h.streamIdleTimeout = streamIdleTimeout
	}
}

// SetRateLimiter attaches an optional Stage 3 distributed RateLimiter.
func (h *RelayHandler) SetRateLimiter(rl domain.RateLimiter) {
	h.rateLimiter = rl
}

// SetQuotaManager attaches an optional Stage 3 two-phase QuotaManager.
func (h *RelayHandler) SetQuotaManager(qm domain.QuotaManager) {
	h.quotaMgr = qm
}

// SetMetrics attaches an optional Stage 7B Prometheus metrics registry.
func (h *RelayHandler) SetMetrics(m *observability.Registry) {
	h.metrics = m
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

// HandleModels serves GET /v1/models filtered by the authenticated key's tier_group and model whitelist.
func (h *RelayHandler) HandleModels(w http.ResponseWriter, r *http.Request) {
	key, tenant, gErr := h.authenticate(r)
	if gErr != nil {
		gErr.WriteJSON(w)
		return
	}

	snap, err := h.cache.GetRoutingSnapshot(r.Context())
	if err != nil {
		domain.ErrUpstreamFailure("failed to load available models", err).WriteJSON(w)
		return
	}

	models := snap.ModelsForGroup(tenant.TierGroup)
	if len(key.AllowedModels) > 0 {
		filtered := make([]string, 0, len(models))
		for _, m := range models {
			if slices.Contains(key.AllowedModels, m) {
				filtered = append(filtered, m)
			}
		}
		models = filtered
	}

	data := make([]map[string]any, 0, len(models))
	now := time.Now().Unix()
	for _, m := range models {
		data = append(data, map[string]any{
			"id":       m,
			"object":   "model",
			"created":  now,
			"owned_by": "fluxgate",
		})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   data,
	})
}

// HandleChatCompletions serves POST /v1/chat/completions for both non-streaming and SSE streaming calls.
func (h *RelayHandler) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	var req domain.ChatCompletionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024*1024)).Decode(&req); err != nil {
		domain.ErrInvalidRequest("invalid JSON request body", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		domain.ErrInvalidRequest("model field is required", nil).WriteJSON(w)
		return
	}
	if len(req.Messages) == 0 {
		domain.ErrInvalidRequest("messages field must not be empty", nil).WriteJSON(w)
		return
	}

	endpoint := r.URL.Path
	if endpoint == "" {
		endpoint = "/v1/chat/completions"
	}
	h.relayChatCore(w, r, reqStart, reqID, endpoint, &req, false, defaultGatewayErrorWriter)
}

func (h *RelayHandler) relayChatCore(
	w http.ResponseWriter,
	r *http.Request,
	reqStart time.Time,
	reqID string,
	endpoint string,
	req *domain.ChatCompletionRequest,
	anthropicInbound bool,
	errWriter func(http.ResponseWriter, *domain.GatewayError),
) {
	reqSummary := summarizeChatRequest(req)
	estPromptTokens := EstimatePromptTokens(req.Messages, req.Tools)
	adm, ok := h.admitRequestWithWriter(w, r, reqID, reqStart, endpoint, req.Model, reqSummary, estPromptTokens, func(t *domain.Tenant, k *domain.APIKey, mp *domain.ModelPricing) int64 {
		// Dynamically clamp unbounded requests (omitted max_tokens) to what the tenant/key can actually afford,
		// preventing both false rejections of low-balance users and overdraft on long reasoning outputs.
		if req.MaxTokens == nil || *req.MaxTokens <= 0 {
			var availQuota int64
			if qr, ok := h.quotaMgr.(effectiveQuotaReader); ok && h.quotaMgr != nil {
				availQuota = qr.EffectiveAvailableQuota(r.Context(), t, k)
			} else if t != nil {
				availQuota = max(int64(0), t.AvailableQuota())
			}
			affordable := MaxAffordableCompletionTokens(mp, req.Model, t.TierGroup, availQuota, estPromptTokens)
			if affordable >= minClampedOutputTokens && affordable < defaultMaxEstTokens {
				clamped := affordable
				req.MaxTokens = &clamped
			} else if affordable >= defaultMaxEstTokens && affordable < unboundedSafetyCeiling {
				clamped := defaultMaxEstTokens
				req.MaxTokens = &clamped
			}
		}
		return EstimateReserveQuota(req, t.TierGroup, estPromptTokens, mp)
	}, errWriter)
	if !ok {
		return
	}

	reservedQuota := adm.reservedQuota
	key, tenant, mp := adm.key, adm.tenant, adm.pricing
	excluded := make(map[uint64]struct{}, maxFailoverAttempts)
	attempts := make([]domain.AttemptTrace, 0, maxFailoverAttempts)
	var lastErr *domain.GatewayError
	retryCount := 0

	for attempt := 0; attempt < maxFailoverAttempts; attempt++ {
		ch, err := h.balancer.SelectChannel(r.Context(), tenant.TierGroup, req.Model, excluded)
		if err != nil {
			if lastErr != nil {
				break
			}
			var gwErr *domain.GatewayError
			if errors.As(err, &gwErr) {
				lastErr = gwErr
			} else {
				lastErr = domain.ErrNoHealthyChannel(req.Model)
			}
			break
		}
		excluded[ch.ID] = struct{}{}

		plainKey, err := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
		if err != nil {
			h.log.Error("decrypt channel api key failed", slog.Uint64("channel_id", ch.ID), slog.Any("err", err))
			lastErr = domain.ErrUpstreamFailure("channel credential decrypt error", err)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    attempt + 1,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      req.Model,
				StatusCode: http.StatusBadGateway,
				Error:      "channel credential decrypt error",
			})
			retryCount++
			continue
		}

		adp, err := h.adaptors.Get(ch.ProviderType)
		if err != nil {
			lastErr = domain.ErrUpstreamFailure("unsupported channel provider", err)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    attempt + 1,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      req.Model,
				StatusCode: http.StatusBadGateway,
				Error:      "unsupported channel provider",
			})
			retryCount++
			continue
		}

		resolvedModel := adaptor.ResolveModel(ch, req.Model)
		usedResponses := strings.EqualFold(adp.ProviderType(), adaptor.ProviderTypeOpenAIResponses)
		if !usedResponses && supportsResponsesFallback(ch.ProviderType) &&
			(modelExplicitlyRequiresResponses(mp) || h.responsesCache.PrefersResponses(ch.ID, resolvedModel)) {
			if respAdp, rErr := h.adaptors.Get(adaptor.ProviderTypeOpenAIResponses); rErr == nil {
				adp = respAdp
				usedResponses = true
			}
		}

		upReq, actualModel, err := adp.BuildRequest(r.Context(), ch, plainKey, req)
		if err != nil {
			lastErr = domain.ErrUpstreamFailure("failed to build upstream request", err)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    attempt + 1,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      actualModel,
				StatusCode: http.StatusBadGateway,
				Error:      domain.SanitizeTraceText(err.Error(), 240),
			})
			retryCount++
			continue
		}
		copyMockHeaders(r, upReq)

		attemptStart := time.Now()
		h.balancer.AcquireInflight(ch.ID)
		resp, doErr := h.client.Do(upReq)
		if doErr != nil {
			h.balancer.ReleaseInflight(ch.ID)
			if r.Context().Err() != nil {
				attempts = append(attempts, domain.AttemptTrace{
					Attempt:    attempt + 1,
					ChannelID:  ch.ID,
					Provider:   ch.ProviderType,
					Model:      actualModel,
					StatusCode: 499,
					LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
					Error:      "client_canceled",
				})
				h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, endpoint, actualModel, req.Model, req.Stream, reservedQuota, retryCount, reqStart, "client_canceled", reqSummary, attempts)
				return
			}
			h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    attempt + 1,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      actualModel,
				StatusCode: http.StatusBadGateway,
				LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
				Error:      domain.SanitizeTraceText(doErr.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("upstream request failed", doErr)
			retryCount++
			continue
		}

		if resp.StatusCode >= 400 {
			errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			h.balancer.ReleaseInflight(ch.ID)

			// Auto-switch in-place to OpenAI Responses API when the upstream explicitly rejects
			// `/v1/chat/completions` for this model and instructs using `/v1/responses`.
			if !usedResponses && supportsResponsesFallback(ch.ProviderType) && shouldFallbackToResponsesAPI(resp.StatusCode, string(errSnippet)) {
				if respAdp, rErr := h.adaptors.Get(adaptor.ProviderTypeOpenAIResponses); rErr == nil {
					attempts = append(attempts, domain.AttemptTrace{
						Attempt:    len(attempts) + 1,
						ChannelID:  ch.ID,
						Provider:   ch.ProviderType,
						Model:      actualModel,
						StatusCode: resp.StatusCode,
						LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
						Error:      "chat/completions unsupported; auto-switched to /v1/responses",
					})
					h.log.Info("auto-switching upstream model from chat/completions to responses api",
						slog.Uint64("channel_id", ch.ID),
						slog.String("model", actualModel),
						slog.Int("status_code", resp.StatusCode),
					)
					retryReq, retryActualModel, buildErr := respAdp.BuildRequest(r.Context(), ch, plainKey, req)
					if buildErr == nil {
						copyMockHeaders(r, retryReq)
						adp = respAdp
						actualModel = retryActualModel
						usedResponses = true
						attemptStart = time.Now()
						h.balancer.AcquireInflight(ch.ID)
						resp, doErr = h.client.Do(retryReq)
						if doErr != nil {
							h.balancer.ReleaseInflight(ch.ID)
							if r.Context().Err() != nil {
								attempts = append(attempts, domain.AttemptTrace{
									Attempt:    len(attempts) + 1,
									ChannelID:  ch.ID,
									Provider:   ch.ProviderType,
									Model:      actualModel,
									StatusCode: 499,
									LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
									Error:      "client_canceled",
								})
								h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, endpoint, actualModel, req.Model, req.Stream, reservedQuota, retryCount, reqStart, "client_canceled", reqSummary, attempts)
								return
							}
							h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
							attempts = append(attempts, domain.AttemptTrace{
								Attempt:    len(attempts) + 1,
								ChannelID:  ch.ID,
								Provider:   ch.ProviderType,
								Model:      actualModel,
								StatusCode: http.StatusBadGateway,
								LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
								Error:      domain.SanitizeTraceText(doErr.Error(), 240),
							})
							lastErr = domain.ErrUpstreamFailure("upstream responses request failed", doErr)
							retryCount++
							continue
						}
						if resp.StatusCode < 400 {
							h.responsesCache.Mark(ch.ID, actualModel)
							goto handleSuccess
						}
						errSnippet, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
						_ = resp.Body.Close()
						h.balancer.ReleaseInflight(ch.ID)
					}
				}
			}

			if usedResponses && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
				h.responsesCache.Clear(ch.ID, actualModel)
			}

			cleanErr := domain.SanitizeTraceText(string(errSnippet), 240)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    len(attempts) + 1,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      actualModel,
				StatusCode: resp.StatusCode,
				LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
				Error:      cleanErr,
			})
			lastErr = &domain.GatewayError{
				HTTPStatus: resp.StatusCode,
				Type:       "upstream_error",
				Code:       fmt.Sprintf("upstream_%d", resp.StatusCode),
				Message:    strings.TrimSpace(string(errSnippet)),
			}

			if !isRetryableUpstreamStatus(resp.StatusCode) {
				break
			}

			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			h.balancer.ReportFailure(ch.ID, resp.StatusCode, retryAfter, false)

			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusPaymentRequired {
				reason := fmt.Sprintf("upstream returned %d", resp.StatusCode)
				_ = h.channelRepo.MarkHardTripped(context.Background(), ch.ID, reason)
				h.cache.InvalidateRoutes(context.Background())
			}

			retryCount++
			continue
		}

	handleSuccess:
		if !req.Stream {
			h.handleNonStreamSuccess(w, r, resp, adp, ch, tenant, key, mp, *req, endpoint, actualModel, reqID, estPromptTokens, reservedQuota, retryCount, attemptStart, reqStart, reqSummary, attempts, anthropicInbound, errWriter)
			return
		}

		completed, streamErr, attemptTrace := h.handleStreamAttempt(w, r, resp, adp, ch, tenant, key, mp, *req, endpoint, actualModel, reqID, estPromptTokens, reservedQuota, retryCount, len(attempts)+1, attemptStart, reqStart, reqSummary, attempts, anthropicInbound)
		if completed {
			return
		}
		if attemptTrace != nil {
			attempts = append(attempts, *attemptTrace)
		}
		// Pre-first-byte stream failure allows safe failover to next healthy channel.
		lastErr = streamErr
		retryCount++
	}

	h.finishFailedRequestWithWriter(w, reqID, tenant.ID, key.ID, endpoint, req.Model, req.Stream, reservedQuota, retryCount, reqStart, reqSummary, attempts, lastErr, errWriter)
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

func (h *RelayHandler) handleNonStreamSuccess(
	w http.ResponseWriter,
	_ *http.Request,
	resp *http.Response,
	adp domain.Adaptor,
	ch *domain.Channel,
	tenant *domain.Tenant,
	key *domain.APIKey,
	mp *domain.ModelPricing,
	req domain.ChatCompletionRequest,
	endpoint string,
	actualModel string,
	reqID string,
	estPromptTokens int,
	reservedQuota int64,
	retryCount int,
	attemptStart time.Time,
	reqStart time.Time,
	reqSummary string,
	attempts []domain.AttemptTrace,
	anthropicInbound bool,
	errWriter func(http.ResponseWriter, *domain.GatewayError),
) {
	defer h.balancer.ReleaseInflight(ch.ID)
	defer resp.Body.Close()

	if errWriter == nil {
		errWriter = defaultGatewayErrorWriter
	}
	ttftMs := int(time.Since(attemptStart).Milliseconds())
	parsed, err := adp.ParseNonStream(resp)
	if err != nil {
		h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
		if h.quotaMgr != nil {
			_ = h.quotaMgr.Release(context.Background(), reqID, tenant.ID, key.ID)
		}
		if h.rateLimiter != nil {
			_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, 0)
		}
		attempts = append(attempts, domain.AttemptTrace{
			Attempt:    len(attempts) + 1,
			ChannelID:  ch.ID,
			Provider:   ch.ProviderType,
			Model:      actualModel,
			StatusCode: http.StatusBadGateway,
			LatencyMs:  ttftMs,
			Error:      domain.SanitizeTraceText(err.Error(), 240),
		})
		h.emitUsageEvent(domain.UsageSettledEvent{
			RequestID:      reqID,
			TenantID:       tenant.ID,
			APIKeyID:       key.ID,
			Endpoint:       endpoint,
			ChannelID:      ch.ID,
			ProviderType:   ch.ProviderType,
			RequestedModel: req.Model,
			ActualModel:    actualModel,
			StatusCode:     http.StatusBadGateway,
			ReservedQuota:  reservedQuota,
			TTFTMs:         ttftMs,
			TotalLatencyMs: int(time.Since(reqStart).Milliseconds()),
			RetryCount:     retryCount,
			FinishStatus:   "upstream_error",
			ErrorCode:      "parse_error",
			ErrorDetail:    domain.SanitizeTraceText(err.Error(), 480),
			RequestSummary: reqSummary,
			Attempts:       attempts,
			CreatedAt:      time.Now().UTC(),
		})
		errWriter(w, domain.ErrUpstreamFailure("failed to parse upstream response", err))
		return
	}

	var rawOut []byte
	if anthropicInbound {
		var fmtErr error
		rawOut, fmtErr = adaptor.FormatAnthropicNonStreamResponse(parsed, req.Model)
		if fmtErr != nil {
			errWriter(w, domain.ErrUpstreamFailure("failed to encode anthropic response", fmtErr))
			return
		}
	}

	promptTokens := estPromptTokens
	compTokens := 0
	cachedTokens := 0
	if parsed.Usage != nil {
		if parsed.Usage.PromptTokens > 0 {
			promptTokens = parsed.Usage.PromptTokens
		}
		compTokens = parsed.Usage.CompletionTokens
		if parsed.Usage.PromptTokensDetails != nil {
			cachedTokens = parsed.Usage.PromptTokensDetails.CachedTokens
		}
	}
	tpotMs := 0.0
	if compTokens > 0 {
		tpotMs = float64(ttftMs) / float64(compTokens)
	}
	// Do not pass non-streaming total latency as TTFT, or long generations will falsely trip L3 SlowTTFTMs.
	h.balancer.ReportSuccess(ch.ID, 0, tpotMs)

	costQuota := CalculateQuotaWithPricing(mp, req.Model, tenant.TierGroup, promptTokens, compTokens, cachedTokens)
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Settle(context.Background(), reqID, tenant.ID, key.ID, costQuota)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, compTokens)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	setFluxGateTelemetryHeaders(w, ch, ttftMs, retryCount, reservedQuota)
	if adp.ProviderType() == adaptor.ProviderTypeOpenAIResponses {
		w.Header().Set("X-FluxGate-Upstream-API", "responses")
	}

	attempts = append(attempts, domain.AttemptTrace{
		Attempt:    len(attempts) + 1,
		ChannelID:  ch.ID,
		Provider:   ch.ProviderType,
		Model:      actualModel,
		StatusCode: http.StatusOK,
		LatencyMs:  ttftMs,
	})
	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:        reqID,
		TenantID:         tenant.ID,
		APIKeyID:         key.ID,
		Endpoint:         endpoint,
		ChannelID:        ch.ID,
		ProviderType:     ch.ProviderType,
		RequestedModel:   req.Model,
		ActualModel:      actualModel,
		IsStream:         false,
		StatusCode:       http.StatusOK,
		PromptTokens:     promptTokens,
		CompletionTokens: compTokens,
		ReservedQuota:    reservedQuota,
		CostQuota:        costQuota,
		TTFTMs:           ttftMs,
		TotalLatencyMs:   int(time.Since(reqStart).Milliseconds()),
		RetryCount:       retryCount,
		FinishStatus:     "ok",
		RequestSummary:   reqSummary,
		ResponseSummary:  summarizeChatResponse(parsed),
		Attempts:         attempts,
		CreatedAt:        time.Now().UTC(),
	})

	w.WriteHeader(http.StatusOK)
	if anthropicInbound {
		_, _ = w.Write(rawOut)
		return
	}
	_ = json.NewEncoder(w).Encode(parsed)
}

func (h *RelayHandler) handleStreamAttempt(
	w http.ResponseWriter,
	r *http.Request,
	resp *http.Response,
	adp domain.Adaptor,
	ch *domain.Channel,
	tenant *domain.Tenant,
	key *domain.APIKey,
	mp *domain.ModelPricing,
	req domain.ChatCompletionRequest,
	endpoint string,
	actualModel string,
	reqID string,
	estPromptTokens int,
	reservedQuota int64,
	retryCount int,
	attemptNum int,
	attemptStart time.Time,
	reqStart time.Time,
	reqSummary string,
	attempts []domain.AttemptTrace,
	anthropicInbound bool,
) (bool, *domain.GatewayError, *domain.AttemptTrace) {
	defer h.balancer.ReleaseInflight(ch.ID)
	defer resp.Body.Close()

	flusher, ok := w.(http.Flusher)
	if !ok {
		return true, domain.ErrUpstreamFailure("streaming unsupported by response writer", nil), nil
	}

	streamReader := &idleTimeoutReader{rc: resp.Body, timeout: h.streamIdleTimeout}
	scanner := bufio.NewScanner(streamReader)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	var (
		firstChunkFlushed bool
		ttftMs            int
		firstChunkAt      time.Time
		promptTokens      int
		completionTokens  int
		cachedTokens      int
		deltaTextRunes    int
		sawUsageChunk     bool
		finishStatus      = "ok"
		errorCode         string
		errorDetail       string
		streamPreview     strings.Builder
		sawToolName       string
		anthWriter        *adaptor.AnthropicSSEWriter
	)

	for scanner.Scan() {
		ev, err := adp.ParseStreamLine(scanner.Bytes(), req.Model)
		if err != nil {
			if !firstChunkFlushed {
				h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
				return false, domain.ErrUpstreamFailure("upstream stream parse error before first chunk", err), &domain.AttemptTrace{
					Attempt:    attemptNum,
					ChannelID:  ch.ID,
					Provider:   ch.ProviderType,
					Model:      actualModel,
					StatusCode: http.StatusBadGateway,
					LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
					Error:      domain.SanitizeTraceText(err.Error(), 240),
				}
			}
			finishStatus = "upstream_error"
			errorCode = "stream_parse_error"
			errorDetail = domain.SanitizeTraceText(err.Error(), 480)
			if anthropicInbound && anthWriter != nil {
				anthWriter.WriteError("api_error", err.Error())
			} else {
				writeSSEErrorFrame(w, err.Error())
			}
			flusher.Flush()
			break
		}
		if ev == nil {
			continue
		}
		if ev.Usage != nil {
			if ev.Usage.PromptTokens > 0 {
				promptTokens = ev.Usage.PromptTokens
			}
			if ev.Usage.CompletionTokens > 0 {
				completionTokens = ev.Usage.CompletionTokens
			}
			if ev.Usage.PromptTokensDetails != nil && ev.Usage.PromptTokensDetails.CachedTokens > 0 {
				cachedTokens = ev.Usage.PromptTokensDetails.CachedTokens
			}
			if ev.Chunk != nil && ev.Chunk.Usage != nil && ev.Usage.TotalTokens > 0 {
				sawUsageChunk = true
			}
		}
		if ev.DeltaText != "" {
			deltaTextRunes += utf8.RuneCountInString(ev.DeltaText)
			if streamPreview.Len() < 600 {
				streamPreview.WriteString(ev.DeltaText)
			}
		}
		if ev.Chunk != nil && len(ev.Chunk.Choices) > 0 {
			for _, tc := range ev.Chunk.Choices[0].Delta.ToolCalls {
				if tc.Function.Name != "" && sawToolName == "" {
					sawToolName = tc.Function.Name
				}
			}
		}
		if ev.Done {
			break
		}
		if ev.Chunk != nil {
			if !firstChunkFlushed {
				firstChunkAt = time.Now()
				ttftMs = int(firstChunkAt.Sub(attemptStart).Milliseconds())
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("Connection", "keep-alive")
				w.Header().Set("X-Accel-Buffering", "no")
				setFluxGateTelemetryHeaders(w, ch, ttftMs, retryCount, reservedQuota)
				if adp.ProviderType() == adaptor.ProviderTypeOpenAIResponses {
					w.Header().Set("X-FluxGate-Upstream-API", "responses")
				}
				w.WriteHeader(http.StatusOK)
				firstChunkFlushed = true
				if anthropicInbound {
					inTok := estPromptTokens
					if promptTokens > 0 {
						inTok = promptTokens
					}
					anthWriter = adaptor.NewAnthropicSSEWriter(w, "msg_"+reqID, req.Model, inTok)
					anthWriter.WriteMessageStart()
				}
			}
			if anthropicInbound {
				anthWriter.WriteChunk(ev.Chunk)
			} else {
				writeSSEChunk(w, ev.Chunk)
			}
			flusher.Flush()
		}
	}

	scanErr := scanner.Err()
	if !firstChunkFlushed {
		h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
		if r.Context().Err() != nil {
			attempts = append(attempts, domain.AttemptTrace{
				Attempt:    attemptNum,
				ChannelID:  ch.ID,
				Provider:   ch.ProviderType,
				Model:      actualModel,
				StatusCode: 499,
				LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
				Error:      "client_canceled",
			})
			h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, endpoint, actualModel, req.Model, req.Stream, reservedQuota, retryCount, reqStart, "client_canceled", reqSummary, attempts)
			return true, nil, nil
		}
		errMsg := "upstream closed stream before first chunk"
		if scanErr != nil {
			errMsg = scanErr.Error()
		}
		return false, domain.ErrUpstreamFailure("upstream closed stream before first chunk", scanErr), &domain.AttemptTrace{
			Attempt:    attemptNum,
			ChannelID:  ch.ID,
			Provider:   ch.ProviderType,
			Model:      actualModel,
			StatusCode: http.StatusBadGateway,
			LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
			Error:      domain.SanitizeTraceText(errMsg, 240),
		}
	}

	if r.Context().Err() != nil {
		finishStatus = "client_canceled"
		errorCode = "client_canceled"
	} else if scanErr != nil {
		finishStatus = "upstream_error"
		errorCode = "upstream_stream_interrupted"
		errorDetail = domain.SanitizeTraceText(scanErr.Error(), 480)
		if anthropicInbound && anthWriter != nil {
			anthWriter.WriteError("api_error", "upstream stream interrupted")
		} else {
			writeSSEErrorFrame(w, "upstream stream interrupted")
		}
		flusher.Flush()
	}

	if promptTokens == 0 {
		promptTokens = estPromptTokens
	}
	if completionTokens == 0 && deltaTextRunes > 0 {
		completionTokens = max(1, deltaTextRunes/3)
	}

	if finishStatus == "ok" {
		var tpotMs float64
		if completionTokens > 0 {
			genMs := time.Since(firstChunkAt).Milliseconds()
			if genMs > 0 {
				tpotMs = float64(genMs) / float64(completionTokens)
			}
		}
		h.balancer.ReportSuccess(ch.ID, float64(ttftMs), tpotMs)
	}

	costQuota := CalculateQuotaWithPricing(mp, req.Model, tenant.TierGroup, promptTokens, completionTokens, cachedTokens)
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Settle(context.Background(), reqID, tenant.ID, key.ID, costQuota)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, completionTokens)
	}

	statusCode := http.StatusOK
	if finishStatus == "client_canceled" {
		statusCode = 499
	}

	respSummary := streamPreview.String()
	if sawToolName != "" {
		respSummary = "[tool_call: " + sawToolName + "] " + respSummary
	}
	attempts = append(attempts, domain.AttemptTrace{
		Attempt:    attemptNum,
		ChannelID:  ch.ID,
		Provider:   ch.ProviderType,
		Model:      actualModel,
		StatusCode: statusCode,
		LatencyMs:  int(time.Since(attemptStart).Milliseconds()),
		Error:      errorCode,
	})

	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:        reqID,
		TenantID:         tenant.ID,
		APIKeyID:         key.ID,
		Endpoint:         endpoint,
		ChannelID:        ch.ID,
		ProviderType:     ch.ProviderType,
		RequestedModel:   req.Model,
		ActualModel:      actualModel,
		IsStream:         true,
		StatusCode:       statusCode,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		ReservedQuota:    reservedQuota,
		CostQuota:        costQuota,
		TTFTMs:           ttftMs,
		TotalLatencyMs:   int(time.Since(reqStart).Milliseconds()),
		RetryCount:       retryCount,
		FinishStatus:     finishStatus,
		ErrorCode:        errorCode,
		ErrorDetail:      errorDetail,
		RequestSummary:   reqSummary,
		ResponseSummary:  domain.SanitizeTraceText(respSummary, 480),
		Attempts:         attempts,
		CreatedAt:        time.Now().UTC(),
	})

	if finishStatus == "ok" {
		if anthropicInbound {
			anthWriter.Close(completionTokens)
			flusher.Flush()
			return true, nil, nil
		}
		if !sawUsageChunk && (req.StreamOptions == nil || req.StreamOptions.IncludeUsage) {
			writeSSEChunk(w, &domain.ChatStreamChunk{
				ID:      "chatcmpl-" + reqID,
				Object:  "chat.completion.chunk",
				Created: time.Now().Unix(),
				Model:   req.Model,
				Choices: []domain.ChatStreamChoice{},
				Usage: &domain.TokenUsage{
					PromptTokens:     promptTokens,
					CompletionTokens: completionTokens,
					TotalTokens:      promptTokens + completionTokens,
				},
			})
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}
	return true, nil, nil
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

func summarizeChatRequest(req *domain.ChatCompletionRequest) string {
	if req == nil || len(req.Messages) == 0 {
		return ""
	}
	var lastText string
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if len(m.ContentParts) > 0 {
			var sb strings.Builder
			for _, p := range m.ContentParts {
				if p.Type == "text" && p.Text != "" {
					sb.WriteString(p.Text)
				} else if p.Type == "image_url" {
					sb.WriteString(" [image]")
				}
			}
			lastText = sb.String()
		} else if m.Content != "" {
			lastText = m.Content
		} else if len(m.ToolCalls) > 0 {
			lastText = "[assistant tool_calls]"
		}
		if lastText != "" {
			break
		}
	}
	var prefix string
	if len(req.Tools) > 0 {
		prefix = fmt.Sprintf("[msgs=%d,tools=%d] ", len(req.Messages), len(req.Tools))
	} else if len(req.Messages) > 1 {
		prefix = fmt.Sprintf("[msgs=%d] ", len(req.Messages))
	}
	return domain.SanitizeTraceText(prefix+lastText, 480)
}

func summarizeChatResponse(resp *domain.ChatCompletionResponse) string {
	if resp == nil || len(resp.Choices) == 0 {
		return ""
	}
	msg := resp.Choices[0].Message
	var parts []string
	if msg.ReasoningContent != "" {
		parts = append(parts, "[thinking] "+msg.ReasoningContent)
	}
	if len(msg.ToolCalls) > 0 {
		names := make([]string, 0, len(msg.ToolCalls))
		for _, tc := range msg.ToolCalls {
			if tc.Function.Name != "" {
				names = append(names, tc.Function.Name)
			}
		}
		if len(names) > 0 {
			parts = append(parts, "[tool_calls: "+strings.Join(names, ",")+"]")
		}
	}
	if msg.Content != "" {
		parts = append(parts, msg.Content)
	}
	return domain.SanitizeTraceText(strings.Join(parts, " "), 480)
}

func setFluxGateTelemetryHeaders(w http.ResponseWriter, ch *domain.Channel, ttftMs, retryCount int, reservedQuota int64) {
	w.Header().Set("X-FluxGate-Channel-Id", strconv.FormatUint(ch.ID, 10))
	w.Header().Set("X-FluxGate-Provider", ch.ProviderType)
	w.Header().Set("X-FluxGate-Retry-Count", strconv.Itoa(retryCount))
	w.Header().Set("X-FluxGate-TTFT-Ms", strconv.Itoa(ttftMs))
	w.Header().Set("X-FluxGate-Reserved-Quota", strconv.FormatInt(reservedQuota, 10))
}

func writeSSEChunk(w http.ResponseWriter, chunk *domain.ChatStreamChunk) {
	b, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

func writeSSEErrorFrame(w http.ResponseWriter, msg string) {
	b, _ := json.Marshal(map[string]any{
		"error": map[string]string{
			"message": msg,
			"type":    "upstream_error",
			"code":    "stream_interrupted",
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

func parseRetryAfter(val string) int {
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func copyMockHeaders(src, dst *http.Request) {
	for k, vals := range src.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Mock-") && len(vals) > 0 {
			dst.Header.Set(k, vals[0])
		}
	}
}
