package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
)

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
		h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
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
	h.balancer.ReportModelSuccess(ch.ID, req.Model, 0, tpotMs)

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
		currentReserved   = reservedQuota
		estStreamTokens   int
		lastLeaseRenew    = time.Now()
	)
	extender, hasExtender := h.quotaMgr.(streamQuotaExtender)
	var leaseRenewInterval time.Duration
	if hasExtender && h.quotaMgr != nil {
		leaseRenewInterval = extender.LeaseDuration() / 2
		if leaseRenewInterval < 25*time.Millisecond {
			leaseRenewInterval = 25 * time.Millisecond
		}
	}

	for scanner.Scan() {
		ev, err := adp.ParseStreamLine(scanner.Bytes(), req.Model)
		if err != nil {
			if !firstChunkFlushed {
				h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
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
			estStreamTokens += estimateTextTokens(ev.DeltaText)
			if streamPreview.Len() < 600 {
				streamPreview.WriteString(ev.DeltaText)
			}
		}
		if hasExtender && h.quotaMgr != nil {
			runningPrompt := estPromptTokens
			if promptTokens > runningPrompt {
				runningPrompt = promptTokens
			}
			runningComp := estStreamTokens
			if completionTokens > runningComp {
				runningComp = completionTokens
			}
			estRunningCost := CalculateQuotaWithPricing(mp, req.Model, tenant.TierGroup, runningPrompt, runningComp, cachedTokens)
			if estRunningCost > currentReserved {
				segCost := CalculateQuotaWithPricing(mp, req.Model, tenant.TierGroup, 0, 2048, 0)
				delta := max(estRunningCost-currentReserved, segCost)
				newResv, extErr := extender.ExtendReserve(context.Background(), reqID, tenant.ID, key.ID, delta)
				if extErr != nil {
					finishStatus = "quota_exhausted"
					errorCode = "mid_stream_quota_exhausted"
					errorDetail = domain.SanitizeTraceText(extErr.Error(), 240)
					if firstChunkFlushed {
						if anthropicInbound && anthWriter != nil {
							anthWriter.WriteError("rate_limit_error", "quota exhausted mid-stream")
						} else {
							writeSSEErrorFrame(w, "quota exhausted mid-stream")
						}
						flusher.Flush()
					}
					_ = resp.Body.Close()
					break
				}
				currentReserved = newResv
				reservedQuota = currentReserved
				lastLeaseRenew = time.Now()
			} else if leaseRenewInterval > 0 && time.Since(lastLeaseRenew) >= leaseRenewInterval {
				if _, extErr := extender.ExtendReserve(context.Background(), reqID, tenant.ID, key.ID, 0); extErr == nil {
					lastLeaseRenew = time.Now()
				}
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
		h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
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

	if finishStatus == "quota_exhausted" {
		// Preserve quota_exhausted termination state after intentional resp.Body.Close().
	} else if r.Context().Err() != nil {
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
		h.balancer.ReportModelSuccess(ch.ID, req.Model, float64(ttftMs), tpotMs)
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

