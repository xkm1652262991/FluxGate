package proxy

import (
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
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/observability"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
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

type streamQuotaExtender interface {
	ExtendReserve(ctx context.Context, reqID string, tenantID, keyID uint64, deltaQuota int64) (int64, error)
	LeaseDuration() time.Duration
}

type recoveryDegrader interface {
	EvaluateRecoveryDegradation(ctx context.Context, tenant *domain.Tenant, key *domain.APIKey) (degraded bool, maxOutputCap int)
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
		// Graded Redis recovery protection: cap high-risk low-balance tenants while keeping wealthy tenants at full speed.
		if rd, ok := h.quotaMgr.(recoveryDegrader); ok && h.quotaMgr != nil {
			if degraded, maxCap := rd.EvaluateRecoveryDegradation(r.Context(), t, k); degraded && maxCap > 0 {
				if req.MaxTokens == nil || *req.MaxTokens <= 0 || *req.MaxTokens > maxCap {
					capped := maxCap
					req.MaxTokens = &capped
				}
				w.Header().Set("X-FluxGate-Quota-Degraded", "true")
			}
		}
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
			h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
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
							h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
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
			h.balancer.ReportModelFailure(ch.ID, req.Model, resp.StatusCode, retryAfter, false)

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
