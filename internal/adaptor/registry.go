// Package adaptor defines upstream LLM provider protocol adaptors and registry lookup.
package adaptor

import (
	"fmt"
	"strings"

	"github.com/xukunming/fluxgate/internal/domain"
)

// ResolveModel translates requestedModel using the channel's ModelMapping table when present.
func ResolveModel(ch *domain.Channel, requestedModel string) string {
	if ch != nil && ch.ModelMapping != nil {
		if mapped, ok := ch.ModelMapping[requestedModel]; ok && strings.TrimSpace(mapped) != "" {
			return mapped
		}
	}
	return requestedModel
}

// Registry maps provider_type identifiers to Adaptor implementations.
type Registry struct {
	adaptors map[string]domain.Adaptor
}

// NewRegistry creates a Registry pre-populated with OpenAI, OpenAI Responses, Azure OpenAI, Mock, and Anthropic adaptors.
func NewRegistry() *Registry {
	openai := NewOpenAIAdaptor("openai")
	openaiResponses := NewOpenAIResponsesAdaptor()
	azure := NewAzureOpenAIAdaptor()
	mock := NewOpenAIAdaptor("mock")
	anthropic := NewAnthropicAdaptor()
	return &Registry{
		adaptors: map[string]domain.Adaptor{
			openai.ProviderType():          openai,
			openaiResponses.ProviderType(): openaiResponses,
			azure.ProviderType():           azure,
			mock.ProviderType():            mock,
			anthropic.ProviderType():       anthropic,
		},
	}
}

// Get looks up an Adaptor by providerType.
func (r *Registry) Get(providerType string) (domain.Adaptor, error) {
	key := strings.ToLower(strings.TrimSpace(providerType))
	a, ok := r.adaptors[key]
	if !ok {
		return nil, fmt.Errorf("unsupported provider_type %q", providerType)
	}
	return a, nil
}
