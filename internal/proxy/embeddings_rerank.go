package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
)

// HandleEmbeddings serves POST /v1/embeddings through full auth, 3D rate limit,
// two-phase quota reserve/settle, P2C routing with failover, and billing audit logging.
func (h *RelayHandler) HandleEmbeddings(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		domain.ErrInvalidRequest("failed to read embeddings request body", err).WriteJSON(w)
		return
	}
	var req domain.EmbeddingRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		domain.ErrInvalidRequest("invalid JSON request body", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		domain.ErrInvalidRequest("model field is required", nil).WriteJSON(w)
		return
	}
	if req.Input == nil || len(req.ParseInputs()) == 0 {
		domain.ErrInvalidRequest("input field must not be empty", nil).WriteJSON(w)
		return
	}

	estTokens := EstimateEmbeddingTokens(req.Input)
	h.relayJSONEndpoint(w, r, reqID, reqStart, req.Model, estTokens, "/v1/embeddings", rawBody)
}

// HandleRerank serves POST /v1/rerank through full auth, 3D rate limit,
// two-phase quota reserve/settle, P2C routing with failover, and billing audit logging.
func (h *RelayHandler) HandleRerank(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		domain.ErrInvalidRequest("failed to read rerank request body", err).WriteJSON(w)
		return
	}
	var req domain.RerankRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		domain.ErrInvalidRequest("invalid JSON request body", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		domain.ErrInvalidRequest("model field is required", nil).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Query) == "" || len(req.Documents) == 0 {
		domain.ErrInvalidRequest("query and documents are required", nil).WriteJSON(w)
		return
	}

	estTokens := EstimateRerankTokens(req.Query, req.Documents)
	h.relayJSONEndpoint(w, r, reqID, reqStart, req.Model, estTokens, "/v1/rerank", rawBody)
}

func (h *RelayHandler) relayJSONEndpoint(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	reqStart time.Time,
	model string,
	estPromptTokens int,
	endpointSuffix string,
	rawBody []byte,
) {
	adm, ok := h.admitRequest(w, r, reqID, reqStart, model, estPromptTokens, func(mp *domain.ModelPricing) int64 {
		return CalculateQuotaWithPricing(mp, model, "default", estPromptTokens, 0, 0)
	})
	if !ok {
		return
	}

	key, tenant, mp, reservedQuota := adm.key, adm.tenant, adm.pricing, adm.reservedQuota
	excluded := make(map[uint64]struct{}, maxFailoverAttempts)
	var lastErr *domain.GatewayError
	retryCount := 0

	for attempt := 0; attempt < maxFailoverAttempts; attempt++ {
		ch, err := h.balancer.SelectChannel(r.Context(), tenant.TierGroup, model, excluded)
		if err != nil {
			if lastErr != nil {
				break
			}
			var gwErr *domain.GatewayError
			if errors.As(err, &gwErr) {
				lastErr = gwErr
			} else {
				lastErr = domain.ErrNoHealthyChannel(model)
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

		actualModel := adaptor.ResolveModel(ch, model)
		outboundBody := rawBody
		if actualModel != model {
			if rewritten, rwErr := rewriteModelField(rawBody, actualModel); rwErr == nil {
				outboundBody = rewritten
			}
		}

		targetURL := strings.TrimRight(ch.BaseURL, "/") + endpointSuffix
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(outboundBody))
		if err != nil {
			lastErr = domain.ErrUpstreamFailure("failed to build upstream request", err)
			retryCount++
			continue
		}
		upReq.Header.Set("Content-Type", "application/json")
		if strings.TrimSpace(plainKey) != "" {
			upReq.Header.Set("Authorization", "Bearer "+plainKey)
		}
		copyMockHeaders(r, upReq)

		attemptStart := time.Now()
		h.balancer.AcquireInflight(ch.ID)
		resp, doErr := h.client.Do(upReq)
		if doErr != nil {
			h.balancer.ReleaseInflight(ch.ID)
			if r.Context().Err() != nil {
				h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, actualModel, model, false, reservedQuota, retryCount, reqStart, "client_canceled")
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

		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		_ = resp.Body.Close()
		h.balancer.ReleaseInflight(ch.ID)
		if readErr != nil {
			h.balancer.ReportFailure(ch.ID, http.StatusBadGateway, 0, false)
			lastErr = domain.ErrUpstreamFailure("failed to read upstream response", readErr)
			retryCount++
			continue
		}

		latencyMs := int(time.Since(attemptStart).Milliseconds())
		h.balancer.ReportSuccess(ch.ID, float64(latencyMs), 0)

		promptTokens, compTokens, cachedTokens := extractUsageFromJSON(respBytes, estPromptTokens)
		costQuota := CalculateQuotaWithPricing(mp, model, tenant.TierGroup, promptTokens, compTokens, cachedTokens)
		if h.quotaMgr != nil {
			_ = h.quotaMgr.Settle(context.Background(), reqID, tenant.ID, key.ID, costQuota)
		}
		if h.rateLimiter != nil {
			_ = h.rateLimiter.Complete(context.Background(), reqID, tenant.ID, key.ID, compTokens)
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		setFluxGateTelemetryHeaders(w, ch, latencyMs, retryCount, reservedQuota)

		h.emitUsageEvent(domain.UsageSettledEvent{
			RequestID:        reqID,
			TenantID:         tenant.ID,
			APIKeyID:         key.ID,
			ChannelID:        ch.ID,
			ProviderType:     ch.ProviderType,
			RequestedModel:   model,
			ActualModel:      actualModel,
			IsStream:         false,
			StatusCode:       http.StatusOK,
			PromptTokens:     promptTokens,
			CompletionTokens: compTokens,
			ReservedQuota:    reservedQuota,
			CostQuota:        costQuota,
			TTFTMs:           latencyMs,
			TotalLatencyMs:   int(time.Since(reqStart).Milliseconds()),
			RetryCount:       retryCount,
			FinishStatus:     "ok",
			CreatedAt:        time.Now().UTC(),
		})

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBytes)
		return
	}

	h.finishFailedRequest(w, reqID, tenant.ID, key.ID, model, false, reservedQuota, retryCount, reqStart, lastErr)
}

func rewriteModelField(raw []byte, actualModel string) ([]byte, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m["model"] = actualModel
	return json.Marshal(m)
}

func extractUsageFromJSON(respBytes []byte, fallbackPrompt int) (promptTokens, compTokens, cachedTokens int) {
	promptTokens = fallbackPrompt
	var env struct {
		Usage *domain.TokenUsage `json:"usage"`
		Meta  *struct {
			BilledUnits *struct {
				InputTokens  int `json:"input_tokens"`
				SearchUnits  int `json:"search_units"`
				OutputTokens int `json:"output_tokens"`
			} `json:"billed_units"`
			Tokens *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"tokens"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(respBytes, &env); err != nil {
		return promptTokens, 0, 0
	}
	if env.Usage != nil {
		if env.Usage.PromptTokens > 0 {
			promptTokens = env.Usage.PromptTokens
		}
		if env.Usage.CompletionTokens > 0 {
			compTokens = env.Usage.CompletionTokens
		} else if env.Usage.TotalTokens > promptTokens {
			compTokens = env.Usage.TotalTokens - promptTokens
		}
		if env.Usage.PromptTokensDetails != nil {
			cachedTokens = env.Usage.PromptTokensDetails.CachedTokens
		}
		return promptTokens, compTokens, cachedTokens
	}
	if env.Meta != nil {
		if env.Meta.Tokens != nil && env.Meta.Tokens.InputTokens > 0 {
			promptTokens = env.Meta.Tokens.InputTokens
			compTokens = env.Meta.Tokens.OutputTokens
		} else if env.Meta.BilledUnits != nil && env.Meta.BilledUnits.InputTokens > 0 {
			promptTokens = env.Meta.BilledUnits.InputTokens
			compTokens = env.Meta.BilledUnits.OutputTokens
		}
	}
	return promptTokens, compTokens, 0
}
