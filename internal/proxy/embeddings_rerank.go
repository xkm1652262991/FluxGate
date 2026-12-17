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
	inputs := req.ParseInputs()
	if req.Input == nil || len(inputs) == 0 {
		domain.ErrInvalidRequest("input field must not be empty", nil).WriteJSON(w)
		return
	}

	reqSummary := domain.SanitizeTraceText(fmt.Sprintf("[inputs=%d] %s", len(inputs), inputs[0]), 480)
	estTokens := EstimateEmbeddingTokens(req.Input)
	h.relayJSONEndpoint(w, r, reqID, reqStart, req.Model, estTokens, "/v1/embeddings", reqSummary, rawBody)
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

	reqSummary := domain.SanitizeTraceText(fmt.Sprintf("[docs=%d] query=%s", len(req.Documents), req.Query), 480)
	estTokens := EstimateRerankTokens(req.Query, req.Documents)
	h.relayJSONEndpoint(w, r, reqID, reqStart, req.Model, estTokens, "/v1/rerank", reqSummary, rawBody)
}

func (h *RelayHandler) relayJSONEndpoint(
	w http.ResponseWriter,
	r *http.Request,
	reqID string,
	reqStart time.Time,
	model string,
	estPromptTokens int,
	endpointSuffix string,
	reqSummary string,
	rawBody []byte,
) {
	adm, ok := h.admitRequest(w, r, reqID, reqStart, endpointSuffix, model, reqSummary, estPromptTokens, func(t *domain.Tenant, _ *domain.APIKey, mp *domain.ModelPricing) int64 {
		return CalculateQuotaWithPricing(mp, model, t.TierGroup, estPromptTokens, 0, 0)
	})
	if !ok {
		return
	}

	key, tenant, mp, reservedQuota := adm.key, adm.tenant, adm.pricing, adm.reservedQuota
	excluded := make(map[uint64]struct{}, maxFailoverAttempts)
	attempts := make([]domain.AttemptTrace, 0, maxFailoverAttempts)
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
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: model, StatusCode: http.StatusBadGateway, Error: "channel credential decrypt error",
			})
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

		targetURL := adaptor.BuildUpstreamURL(ch, actualModel, endpointSuffix)
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(outboundBody))
		if err != nil {
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: http.StatusBadGateway, Error: domain.SanitizeTraceText(err.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("failed to build upstream request", err)
			retryCount++
			continue
		}
		upReq.Header.Set("Content-Type", "application/json")
		adaptor.ApplyUpstreamAuth(upReq, ch, plainKey)
		copyMockHeaders(r, upReq)

		attemptStart := time.Now()
		h.balancer.AcquireInflight(ch.ID)
		resp, doErr := h.client.Do(upReq)
		if doErr != nil {
			h.balancer.ReleaseInflight(ch.ID)
			if r.Context().Err() != nil {
				attempts = append(attempts, domain.AttemptTrace{
					Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: 499, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: "client_canceled",
				})
				h.cleanupPreResponseAbort(reqID, tenant.ID, key.ID, ch, endpointSuffix, actualModel, model, false, reservedQuota, retryCount, reqStart, "client_canceled", reqSummary, attempts)
				return
			}
			h.balancer.ReportModelFailure(ch.ID, model, http.StatusBadGateway, 0, false)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: http.StatusBadGateway, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: domain.SanitizeTraceText(doErr.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("upstream request failed", doErr)
			retryCount++
			continue
		}

		if resp.StatusCode >= 400 {
			errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			h.balancer.ReleaseInflight(ch.ID)

			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: resp.StatusCode, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: domain.SanitizeTraceText(string(errSnippet), 240),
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
			h.balancer.ReportModelFailure(ch.ID, model, resp.StatusCode, retryAfter, false)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusPaymentRequired {
				reason := fmt.Sprintf("upstream returned %d", resp.StatusCode)
				_ = h.channelRepo.MarkHardTripped(context.Background(), ch.ID, reason)
				h.cache.InvalidateRoutes(context.Background())
			}

			retryCount++
			continue
		}

		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		_ = resp.Body.Close()
		h.balancer.ReleaseInflight(ch.ID)
		if readErr != nil {
			h.balancer.ReportModelFailure(ch.ID, model, http.StatusBadGateway, 0, false)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: http.StatusBadGateway, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: domain.SanitizeTraceText(readErr.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("failed to read upstream response", readErr)
			retryCount++
			continue
		}

		latencyMs := int(time.Since(attemptStart).Milliseconds())
		h.balancer.ReportModelSuccess(ch.ID, model, float64(latencyMs), 0)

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

		attempts = append(attempts, domain.AttemptTrace{
			Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel, StatusCode: http.StatusOK, LatencyMs: latencyMs,
		})
		h.emitUsageEvent(domain.UsageSettledEvent{
			RequestID:        reqID,
			TenantID:         tenant.ID,
			APIKeyID:         key.ID,
			Endpoint:         endpointSuffix,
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
			RequestSummary:   reqSummary,
			ResponseSummary:  summarizeJSONEndpointResponse(endpointSuffix, respBytes),
			Attempts:         attempts,
			CreatedAt:        time.Now().UTC(),
		})

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBytes)
		return
	}

	h.finishFailedRequest(w, reqID, tenant.ID, key.ID, endpointSuffix, model, false, reservedQuota, retryCount, reqStart, reqSummary, attempts, lastErr)
}

func summarizeJSONEndpointResponse(endpoint string, respBytes []byte) string {
	switch endpoint {
	case "/v1/embeddings":
		var out domain.EmbeddingResponse
		if err := json.Unmarshal(respBytes, &out); err == nil {
			dim := 0
			if len(out.Data) > 0 {
				if vec, ok := out.Data[0].Embedding.([]any); ok {
					dim = len(vec)
				}
			}
			return fmt.Sprintf("vectors=%d dim=%d", len(out.Data), dim)
		}
	case "/v1/rerank":
		var out domain.RerankResponse
		if err := json.Unmarshal(respBytes, &out); err == nil {
			topScore := 0.0
			if len(out.Results) > 0 {
				topScore = out.Results[0].RelevanceScore
			}
			return fmt.Sprintf("results=%d top_score=%.4f", len(out.Results), topScore)
		}
	}
	return ""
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
