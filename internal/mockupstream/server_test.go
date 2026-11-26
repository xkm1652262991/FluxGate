package mockupstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestOpenAINonStreamAndUsage(t *testing.T) {
	srv := NewServer(ChaosProfile{
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 10,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	body := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Hello world from FluxGate!"}],"stream":false}`
	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var parsed domain.ChatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(parsed.Choices) != 1 || parsed.Choices[0].Message.Content == "" {
		t.Fatalf("expected non-empty choice content, got %+v", parsed.Choices)
	}
	if parsed.Usage == nil || parsed.Usage.CompletionTokens != 10 || parsed.Usage.PromptTokens < 4 {
		t.Fatalf("unexpected usage: %+v", parsed.Usage)
	}
}

func TestOpenAIStreamAndTTFT(t *testing.T) {
	srv := NewServer(ChaosProfile{
		BaseTTFTMs:              60,
		BaseTPOTMs:              2,
		DefaultCompletionTokens: 6,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	body := `{"model":"deepseek-chat","messages":[{"role":"user","content":"stream test"}],"stream":true,"stream_options":{"include_usage":true}}`
	start := time.Now()
	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST stream failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	scanner := bufio.NewScanner(resp.Body)
	var firstChunkElapsed time.Duration
	sawDone := false
	sawUsage := false
	contentChunks := 0

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		if firstChunkElapsed == 0 {
			firstChunkElapsed = time.Since(start)
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			sawDone = true
			break
		}
		var chunk domain.ChatStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("unmarshal chunk %q: %v", payload, err)
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			contentChunks++
		}
		if chunk.Usage != nil && chunk.Usage.CompletionTokens == 6 {
			sawUsage = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}
	if firstChunkElapsed < 45*time.Millisecond {
		t.Fatalf("expected TTFT delay >= 45ms, got %v", firstChunkElapsed)
	}
	if contentChunks != 6 || !sawUsage || !sawDone {
		t.Fatalf("unexpected stream summary: contentChunks=%d sawUsage=%v sawDone=%v", contentChunks, sawUsage, sawDone)
	}
}

func TestAnthropicMessagesStreamFraming(t *testing.T) {
	srv := NewServer(ChaosProfile{
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 4,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	reqBody := `{"model":"claude-3-5-sonnet-latest","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"Hi Claude"}]}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-ant-valid")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/messages failed: %v", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	text := string(raw)
	for _, expected := range []string{
		"event: message_start",
		"event: content_block_start",
		"event: content_block_delta",
		"event: message_delta",
		"event: message_stop",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing Anthropic SSE event %q in body:\n%s", expected, text)
		}
	}
}

func TestDeterministicFaultInjectionAndMidStreamDrop(t *testing.T) {
	srv := NewServer(ChaosProfile{BaseTTFTMs: 1, BaseTPOTMs: 1, DefaultCompletionTokens: 10})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	cases := []struct {
		name       string
		authHeader string
		forceHdr   string
		retryAfter string
		wantStatus int
		wantRetry  string
	}{
		{name: "invalid key 401", authHeader: "Bearer sk-invalid-key-123", wantStatus: http.StatusUnauthorized},
		{name: "exhausted key 402", authHeader: "Bearer sk-exhausted-key-999", wantStatus: http.StatusPaymentRequired},
		{name: "forced 429 with retry-after", authHeader: "Bearer ok", forceHdr: "429", retryAfter: "7", wantStatus: http.StatusTooManyRequests, wantRetry: "7"},
		{name: "forced 503", authHeader: "Bearer ok", forceHdr: "503", wantStatus: http.StatusServiceUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Authorization", tc.authHeader)
			if tc.forceHdr != "" {
				req.Header.Set("X-Mock-Force-Status", tc.forceHdr)
			}
			if tc.retryAfter != "" {
				req.Header.Set("X-Mock-Retry-After", tc.retryAfter)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("got status %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if tc.wantRetry != "" && resp.Header.Get("Retry-After") != tc.wantRetry {
				t.Fatalf("got Retry-After=%q, want %q", resp.Header.Get("Retry-After"), tc.wantRetry)
			}
		})
	}

	// Test deterministic mid-stream connection drop.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"drop"}]}`))
	req.Header.Set("X-Mock-Tokens", "10")
	req.Header.Set("X-Mock-Drop-After-Chunks", "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("drop stream request failed: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if bytes.Contains(raw, []byte("[DONE]")) {
		t.Fatalf("expected truncated stream without [DONE], got:\n%s", string(raw))
	}
	if srv.Stats().DroppedStreams != 1 {
		t.Fatalf("expected DroppedStreams=1, got %d", srv.Stats().DroppedStreams)
	}
}

func TestClientMidStreamCancellationCleansActiveStreams(t *testing.T) {
	srv := NewServer(ChaosProfile{BaseTTFTMs: 5, BaseTPOTMs: 40, DefaultCompletionTokens: 50})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"cancel me"}]}`))
	req.Header.Set("X-Mock-Tokens", "50")
	req.Header.Set("X-Mock-TPOT-Ms", "40")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	linesRead := 0
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			linesRead++
			if linesRead >= 3 {
				cancel()
				_ = resp.Body.Close()
				break
			}
		}
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		st := srv.Stats()
		if st.ActiveStreams == 0 && st.CanceledStreams == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected active_streams=0 and canceled_streams=1 after cancel, got %+v", srv.Stats())
}
