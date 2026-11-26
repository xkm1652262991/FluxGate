package domain

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// GatewayError represents a structured error rendered in OpenAI-compatible JSON format.
type GatewayError struct {
	HTTPStatus int    `json:"-"`
	Type       string `json:"type"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Err        error  `json:"-"`
}

// Error implements the standard error interface.
func (e *GatewayError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("[%d %s/%s] %s: %v", e.HTTPStatus, e.Type, e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("[%d %s/%s] %s", e.HTTPStatus, e.Type, e.Code, e.Message)
}

// Unwrap exposes the underlying wrapped cause for errors.Is / errors.As.
func (e *GatewayError) Unwrap() error {
	return e.Err
}

// WriteJSON serializes the error payload using OpenAI's {"error": {...}} envelope.
func (e *GatewayError) WriteJSON(w http.ResponseWriter) {
	status := e.HTTPStatus
	if status <= 0 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"message": e.Message,
			"type":    e.Type,
			"code":    e.Code,
		},
	})
}

// ErrInvalidRequest builds a 400 Bad Request GatewayError.
func ErrInvalidRequest(msg string, err error) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusBadRequest,
		Type:       "invalid_request_error",
		Code:       "invalid_request",
		Message:    msg,
		Err:        err,
	}
}

// ErrUnauthorized builds a 401 Unauthorized GatewayError.
func ErrUnauthorized(msg string) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusUnauthorized,
		Type:       "authentication_error",
		Code:       "invalid_api_key",
		Message:    msg,
	}
}

// ErrForbidden builds a 403 Forbidden GatewayError.
func ErrForbidden(code, msg string) *GatewayError {
	if code == "" {
		code = "forbidden"
	}
	return &GatewayError{
		HTTPStatus: http.StatusForbidden,
		Type:       "permission_error",
		Code:       code,
		Message:    msg,
	}
}

// ErrNotFound builds a 404 Not Found GatewayError.
func ErrNotFound(msg string) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusNotFound,
		Type:       "invalid_request_error",
		Code:       "not_found",
		Message:    msg,
	}
}

// ErrInsufficientQuota builds a 402 Payment Required GatewayError.
func ErrInsufficientQuota(msg string) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusPaymentRequired,
		Type:       "insufficient_quota",
		Code:       "insufficient_quota",
		Message:    msg,
	}
}

// ErrRateLimited builds a 429 Too Many Requests GatewayError.
func ErrRateLimited(code, msg string) *GatewayError {
	if code == "" {
		code = "rate_limit_exceeded"
	}
	return &GatewayError{
		HTTPStatus: http.StatusTooManyRequests,
		Type:       "rate_limit_error",
		Code:       code,
		Message:    msg,
	}
}

// ErrNoHealthyChannel builds a 503 Service Unavailable GatewayError.
func ErrNoHealthyChannel(model string) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusServiceUnavailable,
		Type:       "service_unavailable",
		Code:       "no_healthy_channel",
		Message:    fmt.Sprintf("no healthy upstream channel available for model %q", model),
	}
}

// ErrUpstreamFailure builds a 502 Bad Gateway GatewayError.
func ErrUpstreamFailure(msg string, err error) *GatewayError {
	return &GatewayError{
		HTTPStatus: http.StatusBadGateway,
		Type:       "upstream_error",
		Code:       "upstream_gateway_error",
		Message:    msg,
		Err:        err,
	}
}
