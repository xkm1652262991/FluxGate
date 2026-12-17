package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
)

const (
	maxImageResponseBytes    = 32 * 1024 * 1024
	maxAudioUploadBytes      = 25 * 1024 * 1024
	maxTranscriptionRespBytes = 8 * 1024 * 1024
)

type multimodalDispatchSpec struct {
	endpoint        string
	model           string
	estPromptTokens int
	reqSummary      string
	contentType     func(actualModel string) string
	buildBody       func(actualModel string) ([]byte, error)
	onSuccess       func(ch *domain.Channel, resp *http.Response, actualModel string, attemptStart time.Time, retryCount int, attempts []domain.AttemptTrace)
}

func (h *RelayHandler) executeMultimodalFailover(
	w http.ResponseWriter,
	r *http.Request,
	adm *admittedRequest,
	spec multimodalDispatchSpec,
) {
	key, tenant, reservedQuota := adm.key, adm.tenant, adm.reservedQuota
	excluded := make(map[uint64]struct{}, maxFailoverAttempts)
	attempts := make([]domain.AttemptTrace, 0, maxFailoverAttempts)
	var lastErr *domain.GatewayError
	retryCount := 0

	for attempt := 0; attempt < maxFailoverAttempts; attempt++ {
		ch, err := h.balancer.SelectChannel(r.Context(), tenant.TierGroup, spec.model, excluded)
		if err != nil {
			if lastErr != nil {
				break
			}
			var gwErr *domain.GatewayError
			if errors.As(err, &gwErr) {
				lastErr = gwErr
			} else {
				lastErr = domain.ErrNoHealthyChannel(spec.model)
			}
			break
		}
		excluded[ch.ID] = struct{}{}

		plainKey, err := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
		if err != nil {
			h.log.Error("decrypt channel api key failed", slog.Uint64("channel_id", ch.ID), slog.Any("err", err))
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: spec.model,
				StatusCode: http.StatusBadGateway, Error: "channel credential decrypt error",
			})
			lastErr = domain.ErrUpstreamFailure("channel credential decrypt error", err)
			retryCount++
			continue
		}

		actualModel := adaptor.ResolveModel(ch, spec.model)
		outboundBody, err := spec.buildBody(actualModel)
		if err != nil {
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel,
				StatusCode: http.StatusBadGateway, Error: domain.SanitizeTraceText(err.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("failed to encode upstream request", err)
			retryCount++
			continue
		}

		targetURL := adaptor.BuildUpstreamURL(ch, actualModel, spec.endpoint)
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(outboundBody))
		if err != nil {
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel,
				StatusCode: http.StatusBadGateway, Error: domain.SanitizeTraceText(err.Error(), 240),
			})
			lastErr = domain.ErrUpstreamFailure("failed to build upstream request", err)
			retryCount++
			continue
		}
		upReq.Header.Set("Content-Type", spec.contentType(actualModel))
		adaptor.ApplyUpstreamAuth(upReq, ch, plainKey)
		copyMockHeaders(r, upReq)

		attemptStart := time.Now()
		h.balancer.AcquireInflight(ch.ID)
		resp, doErr := h.client.Do(upReq)
		if doErr != nil {
			h.balancer.ReleaseInflight(ch.ID)
			if r.Context().Err() != nil {
				attempts = append(attempts, domain.AttemptTrace{
					Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel,
					StatusCode: 499, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: "client_canceled",
				})
				h.cleanupPreResponseAbort(adm.reqID, tenant.ID, key.ID, ch, spec.endpoint, actualModel, spec.model, false, reservedQuota, retryCount, adm.reqStart, "client_canceled", spec.reqSummary, attempts)
				return
			}
			h.balancer.ReportModelFailure(ch.ID, spec.model, http.StatusBadGateway, 0, false)
			attempts = append(attempts, domain.AttemptTrace{
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel,
				StatusCode: http.StatusBadGateway, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: domain.SanitizeTraceText(doErr.Error(), 240),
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
				Attempt: attempt + 1, ChannelID: ch.ID, Provider: ch.ProviderType, Model: actualModel,
				StatusCode: resp.StatusCode, LatencyMs: int(time.Since(attemptStart).Milliseconds()), Error: domain.SanitizeTraceText(string(errSnippet), 240),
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
			h.balancer.ReportModelFailure(ch.ID, spec.model, resp.StatusCode, retryAfter, false)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusPaymentRequired {
				reason := fmt.Sprintf("upstream returned %d", resp.StatusCode)
				_ = h.channelRepo.MarkHardTripped(context.Background(), ch.ID, reason)
				h.cache.InvalidateRoutes(context.Background())
			}

			retryCount++
			continue
		}

		spec.onSuccess(ch, resp, actualModel, attemptStart, retryCount, attempts)
		return
	}

	h.finishFailedRequest(w, adm.reqID, tenant.ID, key.ID, spec.endpoint, spec.model, false, reservedQuota, retryCount, adm.reqStart, spec.reqSummary, attempts, lastErr)
}

// HandleImageGenerations serves POST /v1/images/generations with per-image + resolution/quality pricing.
func (h *RelayHandler) HandleImageGenerations(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		domain.ErrInvalidRequest("failed to read image generation request", err).WriteJSON(w)
		return
	}
	var req domain.ImageGenerationRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		domain.ErrInvalidRequest("invalid JSON request body", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		domain.ErrInvalidRequest("model field is required", nil).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		domain.ErrInvalidRequest("prompt field is required", nil).WriteJSON(w)
		return
	}
	n := req.N
	if n <= 0 {
		n = 1
	} else if n > 10 {
		domain.ErrInvalidRequest("n must be between 1 and 10", nil).WriteJSON(w)
		return
	}
	size := strings.TrimSpace(req.Size)
	if size == "" {
		size = "1024x1024"
	}
	quality := strings.TrimSpace(req.Quality)
	if quality == "" {
		quality = "standard"
	}

	reqSummary := domain.SanitizeTraceText(fmt.Sprintf("[n=%d size=%s quality=%s] %s", n, size, quality, req.Prompt), 480)
	estTokens := max(16, n*256)
	adm, ok := h.admitRequest(w, r, reqID, reqStart, "/v1/images/generations", req.Model, reqSummary, estTokens, func(t *domain.Tenant, _ *domain.APIKey, mp *domain.ModelPricing) int64 {
		return CalculateImageQuota(mp, t.TierGroup, n, size, quality)
	})
	if !ok {
		return
	}

	promptUnits := estimateTextTokens(req.Prompt)
	h.executeMultimodalFailover(w, r, adm, multimodalDispatchSpec{
		endpoint:        "/v1/images/generations",
		model:           req.Model,
		estPromptTokens: estTokens,
		reqSummary:      reqSummary,
		contentType:     func(string) string { return "application/json" },
		buildBody: func(actualModel string) ([]byte, error) {
			if actualModel == req.Model {
				return rawBody, nil
			}
			if rw, err := rewriteModelField(rawBody, actualModel); err == nil {
				return rw, nil
			}
			return rawBody, nil
		},
		onSuccess: func(ch *domain.Channel, resp *http.Response, actualModel string, attemptStart time.Time, retryCount int, attempts []domain.AttemptTrace) {
			defer h.balancer.ReleaseInflight(ch.ID)
			defer resp.Body.Close()

			respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxImageResponseBytes))
			latencyMs := int(time.Since(attemptStart).Milliseconds())
			if readErr != nil {
				h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
				h.finishFailedRequest(w, reqID, adm.tenant.ID, adm.key.ID, "/v1/images/generations", req.Model, false, adm.reservedQuota, retryCount, reqStart, reqSummary, attempts, domain.ErrUpstreamFailure("failed to read upstream image response", readErr))
				return
			}
			// Non-streaming image generation latency must not pollute streaming TTFT or trip L3 SlowTTFTMs.
			h.balancer.ReportModelSuccess(ch.ID, req.Model, 0, 0)

			actualImages := n
			var parsedImg domain.ImageGenerationResponse
			if err := json.Unmarshal(respBytes, &parsedImg); err == nil && len(parsedImg.Data) > 0 {
				actualImages = len(parsedImg.Data)
			}
			costQuota := CalculateImageQuota(adm.pricing, adm.tenant.TierGroup, actualImages, size, quality)

			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			setFluxGateTelemetryHeaders(w, ch, latencyMs, retryCount, adm.reservedQuota)
			h.recordMultimodalSettlement(adm, ch, "/v1/images/generations", req.Model, actualModel, promptUnits, actualImages, costQuota, latencyMs, retryCount, reqSummary, fmt.Sprintf("images=%d size=%s quality=%s", actualImages, size, quality), attempts)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(respBytes)
		},
	})
}

// HandleAudioSpeech serves POST /v1/audio/speech (TTS) with character-based billing and raw audio streaming.
func (h *RelayHandler) HandleAudioSpeech(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	if err != nil {
		domain.ErrInvalidRequest("failed to read speech request", err).WriteJSON(w)
		return
	}
	var req domain.AudioSpeechRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		domain.ErrInvalidRequest("invalid JSON request body", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		domain.ErrInvalidRequest("model field is required", nil).WriteJSON(w)
		return
	}
	if strings.TrimSpace(req.Input) == "" {
		domain.ErrInvalidRequest("input field is required", nil).WriteJSON(w)
		return
	}

	charCount := utf8.RuneCountInString(req.Input)
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = "alloy"
	}
	reqSummary := domain.SanitizeTraceText(fmt.Sprintf("[voice=%s chars=%d] %s", voice, charCount, req.Input), 480)
	estTokens := max(4, charCount/3)
	adm, ok := h.admitRequest(w, r, reqID, reqStart, "/v1/audio/speech", req.Model, reqSummary, estTokens, func(t *domain.Tenant, _ *domain.APIKey, mp *domain.ModelPricing) int64 {
		return CalculateTTSQuota(mp, t.TierGroup, charCount)
	})
	if !ok {
		return
	}

	h.executeMultimodalFailover(w, r, adm, multimodalDispatchSpec{
		endpoint:        "/v1/audio/speech",
		model:           req.Model,
		estPromptTokens: estTokens,
		reqSummary:      reqSummary,
		contentType:     func(string) string { return "application/json" },
		buildBody: func(actualModel string) ([]byte, error) {
			if actualModel == req.Model {
				return rawBody, nil
			}
			if rw, err := rewriteModelField(rawBody, actualModel); err == nil {
				return rw, nil
			}
			return rawBody, nil
		},
		onSuccess: func(ch *domain.Channel, resp *http.Response, actualModel string, attemptStart time.Time, retryCount int, attempts []domain.AttemptTrace) {
			defer h.balancer.ReleaseInflight(ch.ID)
			defer resp.Body.Close()

			ttftMs := int(time.Since(attemptStart).Milliseconds())
			ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
			if ct == "" {
				ct = "audio/mpeg"
			}
			w.Header().Set("Content-Type", ct)
			setFluxGateTelemetryHeaders(w, ch, ttftMs, retryCount, adm.reservedQuota)
			w.WriteHeader(http.StatusOK)

			written, copyErr := io.Copy(w, resp.Body)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			totalMs := int(time.Since(attemptStart).Milliseconds())
			if copyErr != nil {
				h.balancer.ReportModelFailure(ch.ID, req.Model, http.StatusBadGateway, 0, false)
			} else {
				h.balancer.ReportModelSuccess(ch.ID, req.Model, float64(ttftMs), 0)
			}

			costQuota := CalculateTTSQuota(adm.pricing, adm.tenant.TierGroup, charCount)
			h.recordMultimodalSettlement(adm, ch, "/v1/audio/speech", req.Model, actualModel, charCount, int(written), costQuota, totalMs, retryCount, reqSummary, fmt.Sprintf("audio_bytes=%d content_type=%s", written, ct), attempts)
		},
	})
}

// HandleAudioTranscriptions serves POST /v1/audio/transcriptions (STT) with multipart parsing and duration billing.
func (h *RelayHandler) HandleAudioTranscriptions(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	origCT := r.Header.Get("Content-Type")
	mediaType, params, err := mime.ParseMediaType(origCT)
	if err != nil || !strings.HasPrefix(strings.ToLower(mediaType), "multipart/") || strings.TrimSpace(params["boundary"]) == "" {
		domain.ErrInvalidRequest("Content-Type must be multipart/form-data with boundary", err).WriteJSON(w)
		return
	}
	boundary := params["boundary"]

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxAudioUploadBytes+1024))
	if err != nil {
		domain.ErrInvalidRequest("failed to read multipart audio payload", err).WriteJSON(w)
		return
	}
	if len(rawBody) > maxAudioUploadBytes {
		domain.ErrInvalidRequest("uploaded audio file exceeds 25MB limit", nil).WriteJSON(w)
		return
	}

	model, fileName, audioBytes, parseErr := inspectAudioMultipart(rawBody, boundary)
	if parseErr != nil {
		domain.ErrInvalidRequest("invalid multipart audio form: "+parseErr.Error(), parseErr).WriteJSON(w)
		return
	}
	if strings.TrimSpace(model) == "" {
		domain.ErrInvalidRequest("multipart form field 'model' is required", nil).WriteJSON(w)
		return
	}
	if audioBytes <= 0 {
		domain.ErrInvalidRequest("multipart form field 'file' must not be empty", nil).WriteJSON(w)
		return
	}

	// Reserve conservatively at ~64kbps (8 KB/s) so Reserve >= actual Settle for standard compressed audio.
	estReserveSec := math.Max(2.0, float64(audioBytes)/8000.0)
	reqSummary := domain.SanitizeTraceText(fmt.Sprintf("[file=%s bytes=%d est_sec=%.1f]", fileName, audioBytes, estReserveSec), 480)
	estTokens := max(8, int(estReserveSec)*5)
	adm, ok := h.admitRequest(w, r, reqID, reqStart, "/v1/audio/transcriptions", model, reqSummary, estTokens, func(t *domain.Tenant, _ *domain.APIKey, mp *domain.ModelPricing) int64 {
		return CalculateSTTQuota(mp, t.TierGroup, estReserveSec)
	})
	if !ok {
		return
	}

	rewrittenCTs := make(map[string]string)
	h.executeMultimodalFailover(w, r, adm, multimodalDispatchSpec{
		endpoint:        "/v1/audio/transcriptions",
		model:           model,
		estPromptTokens: estTokens,
		reqSummary:      reqSummary,
		contentType: func(actualModel string) string {
			if actualModel == model {
				return origCT
			}
			if ct, ok := rewrittenCTs[actualModel]; ok && ct != "" {
				return ct
			}
			return origCT
		},
		buildBody: func(actualModel string) ([]byte, error) {
			if actualModel == model {
				return rawBody, nil
			}
			body, ct, rwErr := rewriteMultipartModelField(rawBody, boundary, actualModel)
			if rwErr != nil {
				return nil, rwErr
			}
			rewrittenCTs[actualModel] = ct
			return body, nil
		},
		onSuccess: func(ch *domain.Channel, resp *http.Response, actualModel string, attemptStart time.Time, retryCount int, attempts []domain.AttemptTrace) {
			defer h.balancer.ReleaseInflight(ch.ID)
			defer resp.Body.Close()

			respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTranscriptionRespBytes))
			latencyMs := int(time.Since(attemptStart).Milliseconds())
			if readErr != nil {
				h.balancer.ReportModelFailure(ch.ID, model, http.StatusBadGateway, 0, false)
				h.finishFailedRequest(w, reqID, adm.tenant.ID, adm.key.ID, "/v1/audio/transcriptions", model, false, adm.reservedQuota, retryCount, reqStart, reqSummary, attempts, domain.ErrUpstreamFailure("failed to read transcription response", readErr))
				return
			}
			// Non-streaming transcription latency must not pollute streaming TTFT or trip L3 SlowTTFTMs.
			h.balancer.ReportModelSuccess(ch.ID, model, 0, 0)

			actualSec := math.Max(1.0, float64(audioBytes)/16000.0)
			var parsedSTT domain.AudioTranscriptionResponse
			respSummary := ""
			if err := json.Unmarshal(respBytes, &parsedSTT); err == nil {
				if parsedSTT.Duration > 0 {
					actualSec = parsedSTT.Duration
				}
				respSummary = parsedSTT.Text
			} else {
				respSummary = string(respBytes)
			}

			costQuota := CalculateSTTQuota(adm.pricing, adm.tenant.TierGroup, actualSec)
			ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
			if ct == "" {
				ct = "application/json; charset=utf-8"
			}
			w.Header().Set("Content-Type", ct)
			setFluxGateTelemetryHeaders(w, ch, latencyMs, retryCount, adm.reservedQuota)
			h.recordMultimodalSettlement(adm, ch, "/v1/audio/transcriptions", model, actualModel, int(math.Ceil(actualSec)), max(1, utf8.RuneCountInString(respSummary)/3), costQuota, latencyMs, retryCount, reqSummary, respSummary, attempts)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(respBytes)
		},
	})
}

func (h *RelayHandler) recordMultimodalSettlement(
	adm *admittedRequest,
	ch *domain.Channel,
	endpoint string,
	reqModel string,
	actualModel string,
	promptUnits int,
	compUnits int,
	costQuota int64,
	latencyMs int,
	retryCount int,
	reqSummary string,
	respSummary string,
	attempts []domain.AttemptTrace,
) {
	if h.quotaMgr != nil {
		_ = h.quotaMgr.Settle(context.Background(), adm.reqID, adm.tenant.ID, adm.key.ID, costQuota)
	}
	if h.rateLimiter != nil {
		_ = h.rateLimiter.Complete(context.Background(), adm.reqID, adm.tenant.ID, adm.key.ID, compUnits)
	}
	attempts = append(attempts, domain.AttemptTrace{
		Attempt:    len(attempts) + 1,
		ChannelID:  ch.ID,
		Provider:   ch.ProviderType,
		Model:      actualModel,
		StatusCode: http.StatusOK,
		LatencyMs:  latencyMs,
	})
	h.emitUsageEvent(domain.UsageSettledEvent{
		RequestID:        adm.reqID,
		TenantID:         adm.tenant.ID,
		APIKeyID:         adm.key.ID,
		Endpoint:         endpoint,
		ChannelID:        ch.ID,
		ProviderType:     ch.ProviderType,
		RequestedModel:   reqModel,
		ActualModel:      actualModel,
		IsStream:         false,
		StatusCode:       http.StatusOK,
		PromptTokens:     promptUnits,
		CompletionTokens: compUnits,
		ReservedQuota:    adm.reservedQuota,
		CostQuota:        costQuota,
		TTFTMs:           latencyMs,
		TotalLatencyMs:   int(time.Since(adm.reqStart).Milliseconds()),
		RetryCount:       retryCount,
		FinishStatus:     "ok",
		RequestSummary:   reqSummary,
		ResponseSummary:  domain.SanitizeTraceText(respSummary, 480),
		Attempts:         attempts,
		CreatedAt:        time.Now().UTC(),
	})
}

func inspectAudioMultipart(rawBody []byte, boundary string) (model, fileName string, audioBytes int64, err error) {
	mr := multipart.NewReader(bytes.NewReader(rawBody), boundary)
	for {
		part, nextErr := mr.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return "", "", 0, nextErr
		}
		name := part.FormName()
		if name == "model" {
			b, _ := io.ReadAll(io.LimitReader(part, 1024))
			model = strings.TrimSpace(string(b))
		} else if name == "file" {
			if fileName == "" {
				fileName = part.FileName()
			}
			n, _ := io.Copy(io.Discard, part)
			audioBytes += n
		}
		_ = part.Close()
	}
	return model, fileName, audioBytes, nil
}

func rewriteMultipartModelField(rawBody []byte, origBoundary, actualModel string) ([]byte, string, error) {
	mr := multipart.NewReader(bytes.NewReader(rawBody), origBoundary)
	var out bytes.Buffer
	mw := multipart.NewWriter(&out)
	replaced := false

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", err
		}
		fieldName := part.FormName()
		if fieldName == "model" {
			_ = part.Close()
			if err := mw.WriteField("model", actualModel); err != nil {
				return nil, "", err
			}
			replaced = true
			continue
		}
		var pw io.Writer
		var createErr error
		if part.FileName() != "" {
			pw, createErr = mw.CreatePart(part.Header)
		} else {
			pw, createErr = mw.CreateFormField(fieldName)
		}
		if createErr != nil {
			_ = part.Close()
			return nil, "", createErr
		}
		if _, cpErr := io.Copy(pw, part); cpErr != nil {
			_ = part.Close()
			return nil, "", cpErr
		}
		_ = part.Close()
	}
	if !replaced {
		if err := mw.WriteField("model", actualModel); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return out.Bytes(), mw.FormDataContentType(), nil
}
