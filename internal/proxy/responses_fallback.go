package proxy

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

const (
	responsesPrefTTL        = time.Hour
	maxResponsesPrefEntries = 4096
)

type responsesRouteKey struct {
	ChannelID uint64
	Model     string
}

type responsesPrefCache struct {
	mu      sync.RWMutex
	entries map[responsesRouteKey]time.Time
}

func newResponsesPrefCache() *responsesPrefCache {
	return &responsesPrefCache{
		entries: make(map[responsesRouteKey]time.Time),
	}
}

func (c *responsesPrefCache) PrefersResponses(channelID uint64, actualModel string) bool {
	if c == nil || channelID == 0 || actualModel == "" {
		return false
	}
	key := responsesRouteKey{ChannelID: channelID, Model: strings.ToLower(strings.TrimSpace(actualModel))}
	c.mu.RLock()
	exp, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		c.Clear(channelID, actualModel)
		return false
	}
	return true
}

func (c *responsesPrefCache) Mark(channelID uint64, actualModel string) {
	if c == nil || channelID == 0 || actualModel == "" {
		return
	}
	key := responsesRouteKey{ChannelID: channelID, Model: strings.ToLower(strings.TrimSpace(actualModel))}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxResponsesPrefEntries {
		for k, exp := range c.entries {
			if now.After(exp) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxResponsesPrefEntries {
			// Reset map to keep memory strictly bounded.
			c.entries = make(map[responsesRouteKey]time.Time)
		}
	}
	c.entries[key] = now.Add(responsesPrefTTL)
}

func (c *responsesPrefCache) Clear(channelID uint64, actualModel string) {
	if c == nil || channelID == 0 || actualModel == "" {
		return
	}
	key := responsesRouteKey{ChannelID: channelID, Model: strings.ToLower(strings.TrimSpace(actualModel))}
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func supportsResponsesFallback(providerType string) bool {
	switch strings.ToLower(strings.TrimSpace(providerType)) {
	case "openai", "azure_openai":
		return true
	default:
		return false
	}
}

func modelExplicitlyRequiresResponses(mp *domain.ModelPricing) bool {
	if mp == nil || len(mp.Capabilities) == 0 {
		return false
	}
	for _, capTag := range mp.Capabilities {
		switch strings.ToLower(strings.TrimSpace(capTag)) {
		case "responses", "responses_only":
			return true
		}
	}
	return false
}

// shouldFallbackToResponsesAPI inspects an upstream 4xx response from `/v1/chat/completions`
// and detects clear signals that the model requires the OpenAI Responses API (`/v1/responses`).
func shouldFallbackToResponsesAPI(statusCode int, body string) bool {
	switch statusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
	default:
		return false
	}
	lower := strings.ToLower(body)
	mentionsResponses := strings.Contains(lower, "v1/responses") ||
		strings.Contains(lower, "/openai/responses") ||
		strings.Contains(lower, "/responses") ||
		strings.Contains(lower, "responses api") ||
		strings.Contains(lower, "responses endpoint")
	if !mentionsResponses {
		return false
	}
	return strings.Contains(lower, "chat/completions") ||
		strings.Contains(lower, "chat completions") ||
		strings.Contains(lower, "not support") ||
		strings.Contains(lower, "unsupported") ||
		strings.Contains(lower, "only supported") ||
		strings.Contains(lower, "please use") ||
		strings.Contains(lower, "use /") ||
		strings.Contains(lower, "use the responses") ||
		strings.Contains(lower, "required for this model") ||
		strings.Contains(lower, "不支持") ||
		strings.Contains(lower, "改用")
}
