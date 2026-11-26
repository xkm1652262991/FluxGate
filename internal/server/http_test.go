package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestHealthzAndReadyzAndRequestID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("info", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	// 1. Auto-generated UUIDv7 request ID on /healthz
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	app.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status=%d, want 200", rec.Code)
	}
	reqID := rec.Header().Get("X-FluxGate-Request-Id")
	if _, err := idgen.ExtractTimestampMs(reqID); err != nil {
		t.Fatalf("expected valid UUIDv7 X-FluxGate-Request-Id header, got %q: %v", reqID, err)
	}

	var healthPayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &healthPayload); err != nil {
		t.Fatalf("decode /healthz JSON: %v", err)
	}
	if healthPayload["status"] != "ok" || healthPayload["request_id"] != reqID {
		t.Fatalf("unexpected /healthz body: %+v", healthPayload)
	}

	// 2. Caller-provided X-Request-Id preservation on /readyz
	req2 := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	req2.Header.Set("X-Request-Id", "custom-trace-id-42")
	rec2 := httptest.NewRecorder()
	app.Handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /readyz status=%d, want 200", rec2.Code)
	}
	if got := rec2.Header().Get("X-FluxGate-Request-Id"); got != "custom-trace-id-42" {
		t.Fatalf("expected preserved request ID, got %q", got)
	}
}
