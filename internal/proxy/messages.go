package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
)

// HandleMessages serves native Anthropic Messages API traffic (POST /v1/messages),
// supporting x-api-key and Bearer auth, native Anthropic channels, and cross-provider failover to OpenAI channels.
func (h *RelayHandler) HandleMessages(w http.ResponseWriter, r *http.Request) {
	reqStart := time.Now()
	reqID := ensureRequestID(w, r)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		writeAnthropicGatewayError(w, domain.ErrInvalidRequest("failed to read request body", err))
		return
	}
	req, err := adaptor.ParseAnthropicInboundRequest(rawBody)
	if err != nil {
		writeAnthropicGatewayError(w, domain.ErrInvalidRequest(err.Error(), err))
		return
	}

	endpoint := r.URL.Path
	if endpoint == "" {
		endpoint = "/v1/messages"
	}
	h.relayChatCore(w, r, reqStart, reqID, endpoint, req, true, writeAnthropicGatewayError)
}

func writeAnthropicGatewayError(w http.ResponseWriter, gErr *domain.GatewayError) {
	if gErr == nil {
		return
	}
	errType := anthropicErrorType(gErr)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(gErr.HTTPStatus)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "error",
		"error": map[string]string{
			"type":    errType,
			"message": gErr.Message,
		},
	})
}

func anthropicErrorType(gErr *domain.GatewayError) string {
	switch gErr.HTTPStatus {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusPaymentRequired:
		return "billing_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusBadRequest:
		return "invalid_request_error"
	default:
		if gErr.Type != "" {
			return gErr.Type
		}
		return "api_error"
	}
}
