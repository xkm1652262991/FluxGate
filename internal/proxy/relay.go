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
	"time"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

const maxFailoverAttempts = 3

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
	cache       *cache.Manager
	balancer    domain.LoadBalancer
	adaptors    *adaptor.Registry
	channelRepo domain.ChannelRepo
	sink        domain.UsageEventSink
	rateLimiter domain.RateLimiter
	quotaMgr    domain.QuotaManager
	aesKey      []byte
	client      *http.Client
	log         *slog.Logger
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
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &RelayHandler{
		cache:       cacheMgr,
		balancer:    bal,
		adaptors:    adaptors,
		channelRepo: channelRepo,
		sink:        sink,
		aesKey:      aesKey,
		client:      &http.Client{Transport: transport},
		log:         log,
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

func (h *RelayHandler) authenticate(r *http.Request) (*domain.APIKey, *domain.Tenant, *domain.GatewayError) {
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	if rawAuth == "" {
		return nil, nil, domain.ErrUnauthorized("missing Authorization Bearer API key")
	}
	rawKey := rawAuth
	if len(rawAuth) >= 7 && strings.EqualFold(rawAuth[:7], "Bearer ") {
		rawKey = strings.TrimSpace(rawAuth[7:])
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

	estPromptTokens := EstimatePromptTokens(req.Messages, req.Tools)
	adm, ok := h.admitRequest(w, r, reqID, reqStart, req.Model, estPromptTokens, func(mp *domain.ModelPricing) int64 {
		return EstimateReserveQuota(&req, "", estPromptTokens, mp)
	})
	if !ok {
		return
	}

	reservedQuota := adm.reservedQuota
	key, tenant, mp := adm.key, adm.tenant, adm.pricing
	excluded := make(map[uint64]struct{}, maxFailoverAttempts)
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
			retryCount++
			continue
		}

		adp, err := h.adaptors.Get(ch.ProviderType)
		if err != nil {
			lastErr = domain.ErrUpstreamFailure("unsupported channel provider", err)
			retryCount++
			continue
		}

		upReq, actualModel, err := adp.BuildRequest(r.Context(), ch, plainKey, &req)
		if err != nil {
			lastErr = domain.ErrUpstreamFailure("failed to build upstream request", err)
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
				h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, actualModel, req.Model, req.Stream, reservedQuota, retryCount, reqStart, "client_canceled")
				return
			}
			h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
			lastErr = domain.ErrUpstreamFailure("upstream request failed", doErr)
			retryCount++
			continue
		}

		if resp.StatusCode >= 400 {
			errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			h.balancer.ReleaseInflight(ch.ID)

			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			h.balancer.ReportFailure(ch.ID, resp.StatusCode, retryAfter, false)

			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusPaymentRequired {
				reason := fmt.Sprintf("upstream returned %d", resp.StatusCode)
				_ = h.channelRepo.MarkHardTripped(context.Background(), ch.ID, reason)
				h.cache.InvalidateRoutes(context.Background())
			}

			lastErr = &domain.GatewayError{
				HTTPStatus: resp.StatusCode,
				Type:       "upstream_error",
				Code:       fmt.Sprintf("upstream_%d", resp.StatusCode),
				Message:    strings.TrimSpace(string(errSnippet)),
			}
			retryCount++
			continue
		}

		if !req.Stream {
			h.handleNonStreamSuccess(w, r, resp, adp, ch, tenant, key, mp, req, actualModel, reqID, estPromptTokens, reservedQuota, retryCount, attemptStart, reqStart)
			return
		}

		completed, streamErr := h.handleStreamAttempt(w, r, resp, adp, ch, tenant, key, mp, req, actualModel, reqID, estPromptTokens, reservedQuota, retryCount, attemptStart, reqStart)
		if completed {
			return
		}
		// Pre-first-byte stream failure allows safe failover to next healthy channel.
		lastErr = streamErr
		retryCount++
	}

	h.finishFailedRequest(w, reqID, tenant.ID, key.ID, req.Model, req.Stream, reservedQuota, retryCount, reqStart, lastErr)
}

func ensureRequestID(w http.ResponseWriter, r *http.Request) string {
	reqID := logger.RequestIDFromContext(r.Context())
	if reqID == "" {
		reqID = idgen.NewUUIDv7()
		w.Header().Set("X-FluxGate-Request-Id", reqID)
	}
	return reqID
}

func (h *RelayHandler) admitRequest(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	reqStart time.Time,
	model string,
	estPromptTokens int,
	calcReserve func(mp *domain.ModelPricing) int64,
) (*admittedRequest, bool) {
	key, tenant, gErr := h.authenticate(r)
	if gErr != nil {
		gErr.WriteJSON(w)
		return nil, false
	}
	if len(key.AllowedModels) > 0 && !slices.Contains(key.AllowedModels, model) {
		domain.ErrForbidden("model_not_allowed", fmt.Sprintf("model %q is not allowed for this API key", model)).WriteJSON(w)
		return nil, false
	}

	if h.quotaMgr == nil {
		if tenant.AvailableQuota() <= 0 {
			domain.ErrInsufficientQuota("tenant quota exhausted").WriteJSON(w)
			return nil, false
		}
		if !key.IsUnlimited() && key.UsedQuota >= key.QuotaLimit {
			domain.ErrInsufficientQuota("API key quota limit exhausted").WriteJSON(w)
			return nil, false
		}
	}

	mp, _ := h.cache.GetModelPricing(r.Context(), model)

	if h.rateLimiter != nil {
		rlRes, err := h.rateLimiter.Acquire(r.Context(), reqID, tenant, key, estPromptTokens)
		if err != nil {
			domain.ErrUpstreamFailure("rate limit check error", err).WriteJSON(w)
			return nil, false
		}
		if !rlRes.Allowed {
			if rlRes.RetryAfterSec > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(rlRes.RetryAfterSec))
			}
			domain.ErrRateLimited(rlRes.RejectReason, "rate limit exceeded: "+rlRes.RejectReason).WriteJSON(w)
			return nil, false
		}
	}

	var reservedQuota int64
	if h.quotaMgr != nil {
		// Recompute reserve with tenant tier discount accurately.
		reservedQuota = calcReserve(mp)
		if reservedQuota > 0 {
			reservedQuota = int64(float64(reservedQuota)*groupDiscountMultiplier(tenant.TierGroup) + 0.9999)
		}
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
				gwErr.WriteJSON(w)
				return nil, false
			}
			domain.ErrInsufficientQuota("quota reservation failed").WriteJSON(w)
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

func (h *RelayHandler) finishFailedRequest(
	w http.ResponseWriter,
	reqID string,
	tenantID, keyID uint64,
	model string,
	isStream bool,
	reservedQuota int64,
	retryCount int,
	reqStart time.Time,
	lastErr *domain.GatewayError,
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
		RequestedModel: model,
		ActualModel:    model,
		IsStream:       isStream,
		StatusCode:     lastErr.HTTPStatus,
		ReservedQuota:  reservedQuota,
		TotalLatencyMs: int(time.Since(reqStart).Milliseconds()),
		RetryCount:     retryCount,
		FinishStatus:   "upstream_error",
		ErrorCode:      lastErr.Code,
		CreatedAt:      time.Now().UTC(),
	})
	lastErr.WriteJSON(w)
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
	actualModel string,
	reqID string,
	estPromptTokens int,
	reservedQuota int64,
	retryCount int,
	attemptStart time.Time,
	reqStart time.Time,
) {
	defer h.balancer.ReleaseInflight(ch.ID)
	defer resp.Body.Close()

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
		domain.ErrUpstreamFailure("failed to parse upstream response", err).WriteJSON(w)
		return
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
	h.balancer.ReportSuccess(ch.ID, float64(ttftMs), tpotMs)

	costQuota := CalculateQuotaWithPricing(mp, req.Model, tenant.TierGroup, promptTokens, compTokens, cachedTokens)
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Settle(context.Background(), reqID, tenant.ID, key.ID, costQuota)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, compTokens)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	setFluxGateTelemetryHeaders(w, ch, ttftMs, retryCount, reservedQuota)

	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:        reqID,
		TenantID:         tenant.ID,
		APIKeyID:         key.ID,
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
		CreatedAt:        time.Now().UTC(),
	})

	w.WriteHeader(http.StatusOK)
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
	actualModel string,
	reqID string,
	estPromptTokens int,
	reservedQuota int64,
	retryCount int,
	attemptStart time.Time,
	reqStart time.Time,
) (bool, *domain.GatewayError) {
	defer h.balancer.ReleaseInflight(ch.ID)
	defer resp.Body.Close()

	flusher, ok := w.(http.Flusher)
	if !ok {
		return true, domain.ErrUpstreamFailure("streaming unsupported by response writer", nil)
	}

	scanner := bufio.NewScanner(resp.Body)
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
	)

	for scanner.Scan() {
		ev, err := adp.ParseStreamLine(scanner.Bytes(), req.Model)
		if err != nil {
			if !firstChunkFlushed {
				h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
				return false, domain.ErrUpstreamFailure("upstream stream parse error before first chunk", err)
			}
			finishStatus = "upstream_error"
			errorCode = "stream_parse_error"
			writeSSEErrorFrame(w, err.Error())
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
				w.WriteHeader(http.StatusOK)
				firstChunkFlushed = true
			}
			writeSSEChunk(w, ev.Chunk)
			flusher.Flush()
		}
	}

	scanErr := scanner.Err()
	if !firstChunkFlushed {
		h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
		if r.Context().Err() != nil {
			h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, actualModel, req.Model, req.Stream, reservedQuota, retryCount, reqStart, "client_canceled")
			return true, nil
		}
		return false, domain.ErrUpstreamFailure("upstream closed stream before first chunk", scanErr)
	}

	if r.Context().Err() != nil {
		finishStatus = "client_canceled"
	} else if scanErr != nil {
		finishStatus = "upstream_error"
		errorCode = "upstream_stream_interrupted"
		writeSSEErrorFrame(w, "upstream stream interrupted")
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

	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:        reqID,
		TenantID:         tenant.ID,
		APIKeyID:         key.ID,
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
		CreatedAt:        time.Now().UTC(),
	})

	if finishStatus == "ok" {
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
	return true, nil
}

func (h *RelayHandler) cleanupPreResponseAbort(
	reqID string,
	tenantID, keyID uint64,
	ch *domain.Channel,
	actualModel string,
	reqModel string,
	isStream bool,
	reservedQuota int64,
	retryCount int,
	reqStart time.Time,
	finishStatus string,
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
		CreatedAt:      time.Now().UTC(),
	})
}

func (h *RelayHandler) emitUsageEvent(ev domain.UsageSettledEvent) {
	if h.sink == nil {
		return
	}
	if err := h.sink.Publish(context.Background(), &ev); err != nil {
		h.log.Warn("failed to publish usage event", slog.String("request_id", ev.RequestID), slog.Any("err", err))
	}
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
