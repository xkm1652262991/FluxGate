package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage7CAnthropicInboundAndMultimodal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockAnth := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-anthropic",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 6,
	})
	tsAnth := httptest.NewServer(mockAnth)
	defer tsAnth.Close()

	mockOpenAI := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-openai",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 6,
	})
	tsOpenAI := httptest.NewServer(mockOpenAI)
	defer tsOpenAI.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)
	// Channel 1: primary Anthropic (supports claude-3-5-sonnet)
	mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "claude-primary",
		"provider_type": "anthropic",
		"base_url":      tsAnth.URL,
		"api_key":       "sk-anth-1",
		"models":        []string{"claude-3-5-sonnet"},
		"tier_groups":   []string{"default"},
		"priority":      10,
	})
	// Channel 2: OpenAI backup (serves claude-3-5-sonnet failover via protocol translation + multimodal models)
	mustCreateChannel(t, gw.URL, adminTok, map[string]any{
		"name":          "openai-multimodal-backup",
		"provider_type": "openai",
		"base_url":      tsOpenAI.URL,
		"api_key":       "sk-oai-2",
		"models":        []string{"claude-3-5-sonnet", "dall-e-3", "tts-1", "whisper-1"},
		"tier_groups":   []string{"default"},
		"priority":      5,
	})
	_, rawKey := mustCreateAPIKey(t, gw.URL, adminTok, 1, "stage7c-key")

	// 1A. Native POST /v1/messages non-stream with x-api-key header.
	anthReqBody := `{"model":"claude-3-5-sonnet","max_tokens":128,"stream":false,"system":"Be brief.","messages":[{"role":"user","content":"Hello Claude via FluxGate"}]}`
	req1, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(anthReqBody))
	req1.Header.Set("x-api-key", rawKey)
	req1.Header.Set("anthropic-version", "2023-06-01")
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/messages non-stream failed: resp=%+v err=%v", resp1, err)
	}
	var anthOut struct {
		Type       string `json:"type"`
		Role       string `json:"role"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	_ = json.NewDecoder(resp1.Body).Decode(&anthOut)
	_ = resp1.Body.Close()
	if anthOut.Type != "message" || anthOut.Role != "assistant" || len(anthOut.Content) == 0 || anthOut.Content[0].Text == "" {
		t.Fatalf("unexpected non-stream anthropic response: %+v", anthOut)
	}
	if resp1.Header.Get("X-FluxGate-Provider") != "anthropic" {
		t.Fatalf("expected primary anthropic provider, got %q", resp1.Header.Get("X-FluxGate-Provider"))
	}

	// 1B. Streaming POST /v1/messages with cross-protocol failover: fail primary Anthropic 503 -> OpenAI translates back to Anthropic SSE!
	p := mockAnth.Profile()
	p.Rate503 = 1.0
	mockAnth.SetProfile(p)

	anthStreamBody := `{"model":"claude-3-5-sonnet","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"Failover to OpenAI and emit Anthropic SSE"}]}`
	req1b, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(anthStreamBody))
	req1b.Header.Set("x-api-key", rawKey)
	req1b.Header.Set("Content-Type", "application/json")
	resp1b, err := http.DefaultClient.Do(req1b)
	if err != nil || resp1b.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/messages stream failover failed: resp=%+v err=%v", resp1b, err)
	}
	sseBytes, _ := io.ReadAll(resp1b.Body)
	_ = resp1b.Body.Close()
	sseText := string(sseBytes)
	for _, want := range []string{
		"event: message_start",
		"event: content_block_start",
		"event: content_block_delta",
		"event: content_block_stop",
		"event: message_delta",
		"event: message_stop",
	} {
		if !strings.Contains(sseText, want) {
			t.Fatalf("expected cross-protocol Anthropic SSE frame %q, got:\n%s", want, sseText)
		}
	}
	if resp1b.Header.Get("X-FluxGate-Provider") != "openai" || resp1b.Header.Get("X-FluxGate-Retry-Count") != "1" {
		t.Fatalf("expected failover to openai with retry=1, got provider=%q retry=%q",
			resp1b.Header.Get("X-FluxGate-Provider"), resp1b.Header.Get("X-FluxGate-Retry-Count"))
	}

	// 2. POST /v1/images/generations (n=2, quality=hd -> 2 * 20,000 * 2.0 = 80,000 mq).
	imgBody := `{"model":"dall-e-3","prompt":"FluxGate cyberpunk cloud router","n":2,"size":"1024x1024","quality":"hd"}`
	req2, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/images/generations", strings.NewReader(imgBody))
	req2.Header.Set("Authorization", "Bearer "+rawKey)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/images/generations failed: resp=%+v err=%v", resp2, err)
	}
	imgReqID := resp2.Header.Get("X-FluxGate-Request-Id")
	var imgOut domain.ImageGenerationResponse
	_ = json.NewDecoder(resp2.Body).Decode(&imgOut)
	_ = resp2.Body.Close()
	if len(imgOut.Data) != 2 || !strings.HasPrefix(imgOut.Data[0].URL, "data:image/svg+xml;base64,") {
		t.Fatalf("unexpected image generation output: %+v", imgOut)
	}

	// 3. POST /v1/audio/speech (TTS: 20 UTF-8 runes * 7500 / 1000 = 150 mq, raw WAV binary stream).
	ttsInput := strings.Repeat("音", 20)
	ttsBody, _ := json.Marshal(domain.AudioSpeechRequest{
		Model: "tts-1",
		Input: ttsInput,
		Voice: "nova",
	})
	req3, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/audio/speech", bytes.NewReader(ttsBody))
	req3.Header.Set("Authorization", "Bearer "+rawKey)
	req3.Header.Set("Content-Type", "application/json")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/audio/speech failed: resp=%+v err=%v", resp3, err)
	}
	ttsReqID := resp3.Header.Get("X-FluxGate-Request-Id")
	wavBytes, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if len(wavBytes) < 100 || string(wavBytes[:4]) != "RIFF" {
		t.Fatalf("expected valid RIFF WAV audio payload, got len=%d", len(wavBytes))
	}

	// 4. POST /v1/audio/transcriptions (STT: multipart upload of generated WAV -> verbose_json + duration billing).
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("model", "whisper-1")
	_ = mw.WriteField("response_format", "verbose_json")
	fw, _ := mw.CreateFormFile("file", "speech-test.wav")
	_, _ = fw.Write(wavBytes)
	_ = mw.Close()

	req4, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/audio/transcriptions", &mpBuf)
	req4.Header.Set("Authorization", "Bearer "+rawKey)
	req4.Header.Set("Content-Type", mw.FormDataContentType())
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil || resp4.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/audio/transcriptions failed: resp=%+v err=%v", resp4, err)
	}
	sttReqID := resp4.Header.Get("X-FluxGate-Request-Id")
	var sttOut domain.AudioTranscriptionResponse
	_ = json.NewDecoder(resp4.Body).Decode(&sttOut)
	_ = resp4.Body.Close()
	if sttOut.Text == "" || sttOut.Duration <= 0 {
		t.Fatalf("unexpected STT output: %+v", sttOut)
	}

	if err := app.FlushBilling(ctx); err != nil {
		t.Fatalf("FlushBilling failed: %v", err)
	}

	// Verify settled usage_logs costs and endpoints match exact multimodal pricing contracts.
	checkLog := func(id, wantEndpoint string, wantCost int64) {
		t.Helper()
		lReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/api/admin/logs/"+id, nil)
		lReq.Header.Set("Authorization", "Bearer "+adminTok)
		lResp, err := http.DefaultClient.Do(lReq)
		if err != nil || lResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/admin/logs/%s failed: resp=%+v err=%v", id, lResp, err)
		}
		var ul domain.UsageLog
		_ = json.NewDecoder(lResp.Body).Decode(&ul)
		_ = lResp.Body.Close()
		if ul.Endpoint != wantEndpoint {
			t.Fatalf("log %s endpoint mismatch: want %q got %q", id, wantEndpoint, ul.Endpoint)
		}
		if wantCost > 0 && ul.CostQuota != wantCost {
			t.Fatalf("log %s cost_quota mismatch: want %d got %d", id, wantCost, ul.CostQuota)
		}
	}

	checkLog(imgReqID, "/v1/images/generations", 80000)
	checkLog(ttsReqID, "/v1/audio/speech", 150)
	checkLog(sttReqID, "/v1/audio/transcriptions", 0)
}
