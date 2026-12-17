package control

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
)

// --- Channels ---

func (h *Handler) handleListChannels(w http.ResponseWriter, r *http.Request) {
	items, err := h.channelRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string            `json:"name"`
		CredentialID uint64            `json:"credential_id"`
		Vendor       string            `json:"vendor"`
		Region       string            `json:"region"`
		APIVersion   string            `json:"api_version"`
		ProviderType string            `json:"provider_type"`
		BaseURL      string            `json:"base_url"`
		APIKey       string            `json:"api_key"`
		Models       []string          `json:"models"`
		ModelMapping map[string]string `json:"model_mapping"`
		TierGroups   []string          `json:"tier_groups"`
		Priority     int               `json:"priority"`
		Weight       int               `json:"weight"`
		Status       int8              `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	models := cleanStringSlice(body.Models)
	name := strings.TrimSpace(body.Name)
	provider := strings.ToLower(strings.TrimSpace(body.ProviderType))
	vendor := strings.TrimSpace(body.Vendor)
	region := strings.TrimSpace(body.Region)
	apiVersion := strings.TrimSpace(body.APIVersion)
	baseURL := strings.TrimSpace(body.BaseURL)
	var cipherKey string
	var credName string
	var extraHeaders map[string]string

	if body.CredentialID > 0 {
		if h.credRepo == nil {
			domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
			return
		}
		cred, err := h.credRepo.GetByID(r.Context(), body.CredentialID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if cred == nil {
			domain.ErrNotFound("provider credential not found").WriteJSON(w)
			return
		}
		credName = cred.Name
		if provider == "" {
			provider = cred.ProviderType
		}
		if vendor == "" {
			vendor = cred.Vendor
		}
		if region == "" {
			region = cred.Region
		}
		if baseURL == "" {
			baseURL = cred.BaseURL
		}
		if apiVersion == "" {
			apiVersion = cred.APIVersion
		}
		cipherKey = cred.APIKeyCipher
		extraHeaders = cred.ExtraHeaders
	}

	status := body.Status
	if status == 0 {
		status = domain.ChannelStatusEnabled
	}
	if models == nil {
		models = []string{}
	}
	if name == "" || baseURL == "" {
		domain.ErrInvalidRequest("name and base_url are required", nil).WriteJSON(w)
		return
	}
	if status != domain.ChannelStatusDisabled && len(models) == 0 {
		domain.ErrInvalidRequest("name, base_url, and models are required (or set status=2 to save as a draft channel)", nil).WriteJSON(w)
		return
	}
	if provider == "" {
		provider = "openai"
	}
	if !isValidProviderType(provider) {
		domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
		return
	}
	vendor = domain.NormalizeVendor(vendor, provider)
	if provider == "azure_openai" && apiVersion == "" {
		apiVersion = adaptor.DefaultAzureAPIVersion
	}
	if body.CredentialID == 0 || strings.TrimSpace(body.APIKey) != "" {
		var err error
		cipherKey, err = crypto.EncryptAESGCM(body.APIKey, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt channel api key", err).WriteJSON(w)
			return
		}
	}

	ch := &domain.Channel{
		Name:           name,
		CredentialID:   body.CredentialID,
		CredentialName: credName,
		Vendor:         vendor,
		Region:         region,
		APIVersion:     apiVersion,
		ProviderType:   provider,
		BaseURL:        baseURL,
		APIKeyCipher:   cipherKey,
		ExtraHeaders:   extraHeaders,
		Models:         models,
		ModelMapping:   cleanStringMap(body.ModelMapping),
		TierGroups:     cleanStringSlice(body.TierGroups),
		Priority:       body.Priority,
		Weight:         body.Weight,
		Status:         status,
	}
	if err := h.channelRepo.Create(r.Context(), ch); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusCreated, ch)
}

func (h *Handler) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("channel not found").WriteJSON(w)
		return
	}

	var body struct {
		Name         *string           `json:"name"`
		CredentialID *uint64           `json:"credential_id"`
		Vendor       *string           `json:"vendor"`
		Region       *string           `json:"region"`
		APIVersion   *string           `json:"api_version"`
		ProviderType *string           `json:"provider_type"`
		BaseURL      *string           `json:"base_url"`
		APIKey       *string           `json:"api_key"`
		Models       []string          `json:"models"`
		ModelMapping map[string]string `json:"model_mapping"`
		TierGroups   []string          `json:"tier_groups"`
		Priority     *int              `json:"priority"`
		Weight       *int              `json:"weight"`
		Status       *int8             `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.CredentialID != nil {
		if *body.CredentialID == 0 {
			existing.CredentialID = 0
			existing.CredentialName = ""
			existing.ExtraHeaders = nil
		} else {
			if h.credRepo == nil {
				domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
				return
			}
			cred, err := h.credRepo.GetByID(r.Context(), *body.CredentialID)
			if err != nil {
				writeRepoError(w, err)
				return
			}
			if cred == nil {
				domain.ErrNotFound("provider credential not found").WriteJSON(w)
				return
			}
			existing.CredentialID = cred.ID
			existing.CredentialName = cred.Name
			existing.Vendor = cred.Vendor
			existing.ProviderType = cred.ProviderType
			existing.Region = cred.Region
			existing.BaseURL = cred.BaseURL
			existing.APIVersion = cred.APIVersion
			existing.APIKeyCipher = cred.APIKeyCipher
			existing.ExtraHeaders = cred.ExtraHeaders
		}
	}
	if body.ProviderType != nil {
		provider := strings.ToLower(strings.TrimSpace(*body.ProviderType))
		if !isValidProviderType(provider) {
			domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
			return
		}
		existing.ProviderType = provider
	}
	if body.Vendor != nil {
		existing.Vendor = domain.NormalizeVendor(*body.Vendor, existing.ProviderType)
	} else {
		existing.Vendor = domain.NormalizeVendor(existing.Vendor, existing.ProviderType)
	}
	if body.Region != nil {
		existing.Region = strings.TrimSpace(*body.Region)
	}
	if body.APIVersion != nil {
		existing.APIVersion = strings.TrimSpace(*body.APIVersion)
	}
	if existing.ProviderType == "azure_openai" && strings.TrimSpace(existing.APIVersion) == "" {
		existing.APIVersion = adaptor.DefaultAzureAPIVersion
	}
	if body.BaseURL != nil {
		existing.BaseURL = strings.TrimSpace(*body.BaseURL)
	}
	if body.APIKey != nil {
		cipherKey, err := crypto.EncryptAESGCM(*body.APIKey, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt channel api key", err).WriteJSON(w)
			return
		}
		existing.APIKeyCipher = cipherKey
	}
	if body.Models != nil {
		cleaned := cleanStringSlice(body.Models)
		if cleaned == nil {
			cleaned = []string{}
		}
		existing.Models = cleaned
	}
	if body.ModelMapping != nil {
		existing.ModelMapping = cleanStringMap(body.ModelMapping)
	}
	if body.TierGroups != nil {
		existing.TierGroups = cleanStringSlice(body.TierGroups)
	}
	if body.Priority != nil {
		existing.Priority = *body.Priority
	}
	if body.Weight != nil && *body.Weight > 0 {
		existing.Weight = *body.Weight
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if existing.Status == domain.ChannelStatusEnabled && len(existing.Models) == 0 {
		domain.ErrInvalidRequest("启用状态的渠道至少需要配置一个对外模型，请先拉取/勾选模型或保存为停用草稿", nil).WriteJSON(w)
		return
	}

	if err := h.channelRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.channelRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateRoutes(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *Handler) handleResetChannelBreaker(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.channelRepo.ResetBreaker(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.balancer != nil {
		h.balancer.ResetChannel(id)
	}
	h.cache.InvalidateRoutes(r.Context())
	ch, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (h *Handler) handleChannelRuntimeStats(w http.ResponseWriter, r *http.Request) {
	if h.balancer == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	stats, err := h.balancer.RuntimeStats(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": stats})
}

// --- Logs, Ledger & Metrics ---

func (h *Handler) handleListLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := domain.UsageLogFilter{
		RequestID:   strings.TrimSpace(q.Get("request_id")),
		Model:       strings.TrimSpace(q.Get("model")),
		StatusClass: strings.TrimSpace(q.Get("status_class")),
		Limit:       parsePositiveIntOrDefault(q.Get("limit"), 50),
	}
	if raw := strings.TrimSpace(q.Get("tenant_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id", err).WriteJSON(w)
			return
		}
		filter.TenantID = v
	}
	if raw := strings.TrimSpace(q.Get("channel_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid channel_id", err).WriteJSON(w)
			return
		}
		filter.ChannelID = v
	}
	items, err := h.ledgerRepo.ListUsageLogs(r.Context(), filter)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleGetLogDetail(w http.ResponseWriter, r *http.Request) {
	reqID := strings.TrimSpace(r.PathValue("request_id"))
	if reqID == "" {
		domain.ErrInvalidRequest("request_id is required", nil).WriteJSON(w)
		return
	}
	item, err := h.ledgerRepo.GetUsageLogByRequestID(r.Context(), reqID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if item == nil {
		domain.ErrNotFound("usage log not found").WriteJSON(w)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) handleListLedger(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := parsePositiveIntOrDefault(q.Get("limit"), 50)
	var tenantID uint64
	if raw := strings.TrimSpace(q.Get("tenant_id")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id", err).WriteJSON(w)
			return
		}
		tenantID = v
	}
	items, err := h.ledgerRepo.ListLedgerEntries(r.Context(), tenantID, limit)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleMetricsOverview(w http.ResponseWriter, r *http.Request) {
	hours := parsePositiveIntOrDefault(r.URL.Query().Get("hours"), 24)
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	ov, err := h.ledgerRepo.AggregateOverview(r.Context(), since)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// --- Dynamic Model Pricing ---

func (h *Handler) handleListPricings(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": domain.Stage8SeedPricings()})
		return
	}
	items, err := h.pricingRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleUpsertPricing(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		domain.ErrUpstreamFailure("pricing repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		Model              string   `json:"model"`
		ModelType          string   `json:"model_type"`
		DisplayName        string   `json:"display_name"`
		ProviderOwner      string   `json:"provider_owner"`
		ContextWindow      int      `json:"context_window"`
		Capabilities       []string `json:"capabilities"`
		Description        string   `json:"description"`
		InputMicroPer1K    int64    `json:"input_micro_per_1k"`
		OutputMicroPer1K   int64    `json:"output_micro_per_1k"`
		CachedInputMicro1K int64    `json:"cached_input_micro_1k"`
		PerCallMicro       int64    `json:"per_call_micro"`
		Status             int8     `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Model) == "" {
		domain.ErrInvalidRequest("model is required", nil).WriteJSON(w)
		return
	}
	p := &domain.ModelPricing{
		Model:              strings.TrimSpace(body.Model),
		ModelType:          strings.TrimSpace(body.ModelType),
		DisplayName:        strings.TrimSpace(body.DisplayName),
		ProviderOwner:      strings.TrimSpace(body.ProviderOwner),
		ContextWindow:      body.ContextWindow,
		Capabilities:       cleanStringSlice(body.Capabilities),
		Description:        strings.TrimSpace(body.Description),
		InputMicroPer1K:    body.InputMicroPer1K,
		OutputMicroPer1K:   body.OutputMicroPer1K,
		CachedInputMicro1K: body.CachedInputMicro1K,
		PerCallMicro:       body.PerCallMicro,
		Status:             body.Status,
	}
	if err := h.pricingRepo.Upsert(r.Context(), p); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidatePricings(r.Context())
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) handleDeletePricing(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		domain.ErrUpstreamFailure("pricing repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.pricingRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidatePricings(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

// --- Alerting Rules & Events ---

func (h *Handler) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": domain.DefaultAlertRules()})
		return
	}
	items, err := h.alertRepo.ListRules(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleSaveAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		domain.ErrUpstreamFailure("alert repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		ID             uint64 `json:"id"`
		Name           string `json:"name"`
		RuleType       string `json:"rule_type"`
		ThresholdValue int    `json:"threshold_value"`
		CooldownSec    int    `json:"cooldown_sec"`
		WebhookType    string `json:"webhook_type"`
		WebhookURL     string `json:"webhook_url"`
		Enabled        *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("alert rule name is required", nil).WriteJSON(w)
		return
	}
	ruleType := strings.ToLower(strings.TrimSpace(body.RuleType))
	switch ruleType {
	case "breaker_open", "error_rate", "budget_threshold":
	default:
		domain.ErrInvalidRequest("invalid rule_type (must be breaker_open, error_rate, or budget_threshold)", nil).WriteJSON(w)
		return
	}
	webhookType := strings.ToLower(strings.TrimSpace(body.WebhookType))
	switch webhookType {
	case "", "generic":
		webhookType = "generic"
	case "feishu", "dingtalk", "wecom":
	default:
		domain.ErrInvalidRequest("invalid webhook_type (must be feishu, dingtalk, wecom, or generic)", nil).WriteJSON(w)
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	rule := &domain.AlertRule{
		ID:             body.ID,
		Name:           strings.TrimSpace(body.Name),
		RuleType:       ruleType,
		ThresholdValue: body.ThresholdValue,
		CooldownSec:    body.CooldownSec,
		WebhookType:    webhookType,
		WebhookURL:     strings.TrimSpace(body.WebhookURL),
		Enabled:        enabled,
	}
	if err := h.alertRepo.SaveRule(r.Context(), rule); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (h *Handler) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		domain.ErrUpstreamFailure("alert repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.alertRepo.DeleteRule(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *Handler) handleTestAlertRule(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil || h.alertEngine == nil {
		domain.ErrUpstreamFailure("alert engine not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	rule, err := h.alertRepo.GetRuleByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if rule == nil {
		domain.ErrNotFound("alert rule not found").WriteJSON(w)
		return
	}
	ev, err := h.alertEngine.SendTestAlert(r.Context(), rule)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (h *Handler) handleEvaluateAlertsNow(w http.ResponseWriter, r *http.Request) {
	if h.alertEngine == nil {
		domain.ErrUpstreamFailure("alert engine not configured", nil).WriteJSON(w)
		return
	}
	emitted, err := h.alertEngine.EvaluateNow(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"emitted": emitted, "count": len(emitted)})
}

func (h *Handler) handleListAlertEvents(w http.ResponseWriter, r *http.Request) {
	if h.alertRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	limit := parsePositiveIntOrDefault(r.URL.Query().Get("limit"), 100)
	items, err := h.alertRepo.ListEvents(r.Context(), limit)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

