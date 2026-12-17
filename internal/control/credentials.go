package control

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/netguard"
)

func (h *Handler) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	creds, err := h.credRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	channels, err := h.channelRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}

	type refSummary struct {
		channelCount int
		models       []string
	}
	refs := make(map[uint64]*refSummary, len(creds))
	for i := range channels {
		ch := &channels[i]
		if ch.CredentialID == 0 {
			continue
		}
		entry := refs[ch.CredentialID]
		if entry == nil {
			entry = &refSummary{}
			refs[ch.CredentialID] = entry
		}
		entry.channelCount++
		for _, m := range ch.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed != "" && !slices.Contains(entry.models, trimmed) {
				entry.models = append(entry.models, trimmed)
			}
		}
	}

	for i := range creds {
		if ref, ok := refs[creds[i].ID]; ok {
			sort.Strings(ref.models)
			creds[i].ChannelCount = ref.channelCount
			creds[i].ModelCount = len(ref.models)
			creds[i].BoundModels = ref.models
		}
	}
	if creds == nil {
		creds = []domain.ProviderCredential{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": creds})
}

func (h *Handler) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		Name         string            `json:"name"`
		Vendor       string            `json:"vendor"`
		ProviderType string            `json:"provider_type"`
		Region       string            `json:"region"`
		BaseURL      string            `json:"base_url"`
		APIVersion   string            `json:"api_version"`
		APIKey       string            `json:"api_key"`
		ExtraHeaders map[string]string `json:"extra_headers"`
		Status       int8              `json:"status"`
		Remark       string            `json:"remark"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	name := strings.TrimSpace(body.Name)
	baseURL := strings.TrimSpace(body.BaseURL)
	if name == "" || baseURL == "" {
		domain.ErrInvalidRequest("凭证名称与接口地址 (Base URL) 不能为空", nil).WriteJSON(w)
		return
	}
	provider := strings.ToLower(strings.TrimSpace(body.ProviderType))
	if provider == "" {
		provider = "openai"
	}
	if !isValidProviderType(provider) {
		domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
		return
	}
	vendor := domain.NormalizeVendor(body.Vendor, provider)
	apiVersion := strings.TrimSpace(body.APIVersion)
	if provider == "azure_openai" && apiVersion == "" {
		apiVersion = adaptor.DefaultAzureAPIVersion
	}
	plainKey := strings.TrimSpace(body.APIKey)
	cipherKey, err := crypto.EncryptAESGCM(plainKey, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to encrypt external api key", err).WriteJSON(w)
		return
	}

	cred := &domain.ProviderCredential{
		Name:         name,
		Vendor:       vendor,
		ProviderType: provider,
		Region:       strings.TrimSpace(body.Region),
		BaseURL:      baseURL,
		APIVersion:   apiVersion,
		APIKeyCipher: cipherKey,
		KeyMasked:    domain.MaskSecret(plainKey),
		ExtraHeaders: cleanStringMap(body.ExtraHeaders),
		Status:       body.Status,
		Remark:       strings.TrimSpace(body.Remark),
	}
	if err := h.credRepo.Create(r.Context(), cred); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cred)
}

func (h *Handler) handleUpdateCredential(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.credRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("credential not found").WriteJSON(w)
		return
	}

	var body struct {
		Name         *string           `json:"name"`
		Vendor       *string           `json:"vendor"`
		ProviderType *string           `json:"provider_type"`
		Region       *string           `json:"region"`
		BaseURL      *string           `json:"base_url"`
		APIVersion   *string           `json:"api_version"`
		APIKey       *string           `json:"api_key"`
		ExtraHeaders map[string]string `json:"extra_headers"`
		Status       *int8             `json:"status"`
		Remark       *string           `json:"remark"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" {
			domain.ErrInvalidRequest("凭证名称不能为空", nil).WriteJSON(w)
			return
		}
		existing.Name = name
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
	if body.BaseURL != nil {
		urlStr := strings.TrimSpace(*body.BaseURL)
		if urlStr == "" {
			domain.ErrInvalidRequest("Base URL 不能为空", nil).WriteJSON(w)
			return
		}
		existing.BaseURL = urlStr
	}
	if body.APIVersion != nil {
		existing.APIVersion = strings.TrimSpace(*body.APIVersion)
	}
	if existing.ProviderType == "azure_openai" && strings.TrimSpace(existing.APIVersion) == "" {
		existing.APIVersion = adaptor.DefaultAzureAPIVersion
	}
	if body.APIKey != nil {
		plain := strings.TrimSpace(*body.APIKey)
		cipherKey, err := crypto.EncryptAESGCM(plain, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt external api key", err).WriteJSON(w)
			return
		}
		existing.APIKeyCipher = cipherKey
		existing.KeyMasked = domain.MaskSecret(plain)
	}
	if body.ExtraHeaders != nil {
		existing.ExtraHeaders = cleanStringMap(body.ExtraHeaders)
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if body.Remark != nil {
		existing.Remark = strings.TrimSpace(*body.Remark)
	}

	if err := h.credRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidateRoutes(r.Context())
	}
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	if err := h.credRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidateRoutes(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *Handler) handleRevealCredential(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	cred, err := h.credRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if cred == nil {
		domain.ErrNotFound("credential not found").WriteJSON(w)
		return
	}
	var plainKey string
	if strings.TrimSpace(cred.APIKeyCipher) != "" {
		plainKey, err = crypto.DecryptAESGCM(cred.APIKeyCipher, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to decrypt external api key", err).WriteJSON(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"credential_id": cred.ID,
		"name":          cred.Name,
		"api_key":       plainKey,
		"masked_key":    domain.MaskSecret(plainKey),
	})
}

func (h *Handler) handleTestCredential(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	cred, err := h.credRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if cred == nil {
		domain.ErrNotFound("credential not found").WriteJSON(w)
		return
	}

	var body struct {
		Model string `json:"model"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}

	var plainKey string
	if strings.TrimSpace(cred.APIKeyCipher) != "" {
		plainKey, err = crypto.DecryptAESGCM(cred.APIKeyCipher, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to decrypt external api key", err).WriteJSON(w)
			return
		}
	}

	testModel := strings.TrimSpace(body.Model)
	if testModel == "" {
		if strings.EqualFold(cred.ProviderType, "anthropic") {
			testModel = "claude-3-5-sonnet"
		} else {
			testModel = "gpt-4o-mini"
		}
	}

	synthCh := &domain.Channel{
		ID:           cred.ID,
		Name:         cred.Name,
		Vendor:       cred.Vendor,
		Region:       cred.Region,
		APIVersion:   cred.APIVersion,
		ProviderType: cred.ProviderType,
		BaseURL:      cred.BaseURL,
		ExtraHeaders: cred.ExtraHeaders,
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	client := h.httpClient
	if client == nil {
		client = netguard.NewSafeHTTPClient(12*time.Second, netguard.Policy{})
	}
	res := probeChannelConnectivity(ctx, client, synthCh, plainKey, testModel)
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleFetchCredentialModels(w http.ResponseWriter, r *http.Request) {
	if h.credRepo == nil {
		domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
		return
	}
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	cred, err := h.credRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if cred == nil {
		domain.ErrNotFound("credential not found").WriteJSON(w)
		return
	}

	var plainKey string
	if strings.TrimSpace(cred.APIKeyCipher) != "" {
		plainKey, err = crypto.DecryptAESGCM(cred.APIKeyCipher, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to decrypt external api key", err).WriteJSON(w)
			return
		}
	}

	synthCh := &domain.Channel{
		Name:         cred.Name,
		CredentialID: cred.ID,
		Vendor:       domain.NormalizeVendor(cred.Vendor, cred.ProviderType),
		Region:       cred.Region,
		APIVersion:   cred.APIVersion,
		ProviderType: cred.ProviderType,
		BaseURL:      cred.BaseURL,
		ExtraHeaders: cred.ExtraHeaders,
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	discovered, probeTarget, warning, gwErr := discoverUpstreamModels(ctx, h.httpClient, synthCh, plainKey)
	if gwErr != nil {
		gwErr.WriteJSON(w)
		return
	}

	var boundModels []string
	combinedMapping := make(map[string]string)
	if channels, listErr := h.channelRepo.List(r.Context()); listErr == nil {
		for i := range channels {
			ch := &channels[i]
			if ch.CredentialID != cred.ID {
				continue
			}
			boundModels = append(boundModels, ch.Models...)
			for k, v := range ch.ModelMapping {
				combinedMapping[k] = v
			}
		}
	}

	existing, added, removed := computeModelSyncDiff(discovered, boundModels, combinedMapping)
	unpriced := h.findUnpricedModels(r.Context(), discovered)

	msg := fmt.Sprintf("凭证「%s」共探测到 %d 个上游可用模型（已绑定渠道 %d 个 / 未绑定新增 %d 个）", cred.Name, len(discovered), len(existing), len(added))
	writeJSON(w, http.StatusOK, domain.ChannelModelsDiscoverResult{
		CredentialID:   cred.ID,
		CredentialName: cred.Name,
		Vendor:         synthCh.Vendor,
		ProviderType:   cred.ProviderType,
		BaseURL:        cred.BaseURL,
		ProbeTarget:    probeTarget,
		Models:         discovered,
		ExistingModels: existing,
		AddedModels:    added,
		RemovedModels:  removed,
		UnpricedModels: unpriced,
		Applied:        false,
		Warning:        warning,
		Message:        msg,
	})
}

func (h *Handler) handleRegisterModel(w http.ResponseWriter, r *http.Request) {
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

		BindingMode   string   `json:"binding_mode"` // none | credential | new_credential | existing_channel
		CredentialID  uint64   `json:"credential_id"`
		ChannelID     uint64   `json:"channel_id"`
		ChannelName   string   `json:"channel_name"`
		UpstreamModel string   `json:"upstream_model"`
		TierGroups    []string `json:"tier_groups"`
		Priority      int      `json:"priority"`
		Weight        int      `json:"weight"`

		CredentialName string            `json:"credential_name"`
		Vendor         string            `json:"vendor"`
		ProviderType   string            `json:"provider_type"`
		Region         string            `json:"region"`
		BaseURL        string            `json:"base_url"`
		APIVersion     string            `json:"api_version"`
		APIKey         string            `json:"api_key"`
		ExtraHeaders   map[string]string `json:"extra_headers"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	modelName := strings.TrimSpace(body.Model)
	if modelName == "" {
		domain.ErrInvalidRequest("模型标识不能为空", nil).WriteJSON(w)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.BindingMode))
	if mode == "" {
		mode = "none"
	}

	// Pre-validate binding parameters before mutating database.
	var targetCred *domain.ProviderCredential
	var targetChannel *domain.Channel
	var newCredPlainKey string

	switch mode {
	case "none":
	case "existing_channel":
		if body.ChannelID == 0 {
			domain.ErrInvalidRequest("请选择要绑定的上游渠道", nil).WriteJSON(w)
			return
		}
		var err error
		targetChannel, err = h.channelRepo.GetByID(r.Context(), body.ChannelID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if targetChannel == nil {
			domain.ErrNotFound("target channel not found").WriteJSON(w)
			return
		}
	case "credential":
		if h.credRepo == nil || body.CredentialID == 0 {
			domain.ErrInvalidRequest("请选择外部凭证库中的云厂商凭证", nil).WriteJSON(w)
			return
		}
		var err error
		targetCred, err = h.credRepo.GetByID(r.Context(), body.CredentialID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if targetCred == nil {
			domain.ErrNotFound("provider credential not found").WriteJSON(w)
			return
		}
	case "new_credential":
		if h.credRepo == nil {
			domain.ErrUpstreamFailure("credential repository not configured", nil).WriteJSON(w)
			return
		}
		if strings.TrimSpace(body.BaseURL) == "" {
			domain.ErrInvalidRequest("新建外部凭证并绑定时，Base URL 不能为空", nil).WriteJSON(w)
			return
		}
		proto := strings.ToLower(strings.TrimSpace(body.ProviderType))
		if proto == "" {
			proto = "openai"
		}
		if !isValidProviderType(proto) {
			domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
			return
		}
		body.ProviderType = proto
		newCredPlainKey = strings.TrimSpace(body.APIKey)
	default:
		domain.ErrInvalidRequest("invalid binding_mode (must be none, credential, new_credential, or existing_channel)", nil).WriteJSON(w)
		return
	}

	// 1. Upsert pricing & catalog metadata.
	p := &domain.ModelPricing{
		Model:              modelName,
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

	upstreamModel := strings.TrimSpace(body.UpstreamModel)
	tierGroups := cleanStringSlice(body.TierGroups)
	if len(tierGroups) == 0 {
		tierGroups = []string{"default", "vip", "enterprise"}
	}
	weight := body.Weight
	if weight <= 0 {
		weight = 100
	}

	var boundCred *domain.ProviderCredential
	var boundCh *domain.Channel

	switch mode {
	case "existing_channel":
		if !channelHasModel(targetChannel, p.Model) {
			targetChannel.Models = append(targetChannel.Models, p.Model)
		}
		if upstreamModel != "" && !strings.EqualFold(upstreamModel, p.Model) {
			if targetChannel.ModelMapping == nil {
				targetChannel.ModelMapping = make(map[string]string)
			}
			targetChannel.ModelMapping[p.Model] = upstreamModel
		}
		if err := h.channelRepo.Update(r.Context(), targetChannel); err != nil {
			writeRepoError(w, err)
			return
		}
		boundCh = targetChannel

	case "new_credential":
		vendor := domain.NormalizeVendor(body.Vendor, body.ProviderType)
		credName := strings.TrimSpace(body.CredentialName)
		if credName == "" {
			credName = fmt.Sprintf("%s-%s", vendor, p.Model)
		}
		apiVer := strings.TrimSpace(body.APIVersion)
		if body.ProviderType == "azure_openai" && apiVer == "" {
			apiVer = adaptor.DefaultAzureAPIVersion
		}
		cipherKey, err := crypto.EncryptAESGCM(newCredPlainKey, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to encrypt external api key", err).WriteJSON(w)
			return
		}
		boundCred = &domain.ProviderCredential{
			Name:         credName,
			Vendor:       vendor,
			ProviderType: body.ProviderType,
			Region:       strings.TrimSpace(body.Region),
			BaseURL:      strings.TrimSpace(body.BaseURL),
			APIVersion:   apiVer,
			APIKeyCipher: cipherKey,
			KeyMasked:    domain.MaskSecret(newCredPlainKey),
			ExtraHeaders: cleanStringMap(body.ExtraHeaders),
			Status:       domain.CredentialStatusEnabled,
		}
		if err := h.credRepo.Create(r.Context(), boundCred); err != nil {
			writeRepoError(w, err)
			return
		}
		targetCred = boundCred
		fallthrough

	case "credential":
		boundCred = targetCred
		channels, err := h.channelRepo.List(r.Context())
		if err != nil {
			writeRepoError(w, err)
			return
		}
		reqChName := strings.TrimSpace(body.ChannelName)
		var matched *domain.Channel
		for i := range channels {
			c := &channels[i]
			if c.CredentialID != targetCred.ID {
				continue
			}
			if reqChName == "" || strings.EqualFold(c.Name, reqChName) {
				matched = c
				break
			}
		}
		if matched != nil {
			if !channelHasModel(matched, p.Model) {
				matched.Models = append(matched.Models, p.Model)
			}
			if upstreamModel != "" && !strings.EqualFold(upstreamModel, p.Model) {
				if matched.ModelMapping == nil {
					matched.ModelMapping = make(map[string]string)
				}
				matched.ModelMapping[p.Model] = upstreamModel
			}
			if err := h.channelRepo.Update(r.Context(), matched); err != nil {
				writeRepoError(w, err)
				return
			}
			boundCh = matched
		} else {
			chName := reqChName
			if chName == "" {
				chName = targetCred.Name
			}
			var mapping map[string]string
			if upstreamModel != "" && !strings.EqualFold(upstreamModel, p.Model) {
				mapping = map[string]string{p.Model: upstreamModel}
			}
			newCh := &domain.Channel{
				Name:           chName,
				CredentialID:   targetCred.ID,
				CredentialName: targetCred.Name,
				Vendor:         targetCred.Vendor,
				Region:         targetCred.Region,
				APIVersion:     targetCred.APIVersion,
				ProviderType:   targetCred.ProviderType,
				BaseURL:        targetCred.BaseURL,
				APIKeyCipher:   targetCred.APIKeyCipher,
				ExtraHeaders:   targetCred.ExtraHeaders,
				Models:         []string{p.Model},
				ModelMapping:   mapping,
				TierGroups:     tierGroups,
				Priority:       body.Priority,
				Weight:         weight,
				Status:         domain.ChannelStatusEnabled,
			}
			if err := h.channelRepo.Create(r.Context(), newCh); err != nil {
				writeRepoError(w, err)
				return
			}
			boundCh = newCh
		}
	}

	if h.cache != nil {
		h.cache.InvalidatePricings(r.Context())
		if boundCh != nil {
			h.cache.InvalidateRoutes(r.Context())
		}
	}

	msg := fmt.Sprintf("已保存模型「%s」目录与定价", p.Model)
	if boundCh != nil {
		msg = fmt.Sprintf("已注册模型「%s」并绑定至渠道「#%d %s」", p.Model, boundCh.ID, boundCh.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pricing":    p,
		"credential": boundCred,
		"channel":    boundCh,
		"message":    msg,
	})
}

func (h *Handler) handleTestAPIKeyAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	k, err := h.apiKeyRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if k == nil {
		domain.ErrNotFound("api key not found").WriteJSON(w)
		return
	}
	tenant, err := h.tenantRepo.GetByID(r.Context(), k.TenantID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if tenant == nil {
		domain.ErrNotFound("tenant not found").WriteJSON(w)
		return
	}

	expired := k.ExpiresAt != nil && time.Now().UTC().After(*k.ExpiresAt)
	active := k.Status == domain.APIKeyStatusEnabled && tenant.Status == domain.TenantStatusEnabled && !expired

	snap, err := h.cache.GetRoutingSnapshot(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}

	groupModels := snap.ModelsForGroup(tenant.TierGroup)
	accessible := make([]string, 0, len(groupModels))
	blocked := make([]string, 0)
	for _, m := range groupModels {
		if len(k.AllowedModels) == 0 || slices.Contains(k.AllowedModels, m) {
			accessible = append(accessible, m)
		} else {
			blocked = append(blocked, m)
		}
	}
	sort.Strings(accessible)
	sort.Strings(blocked)

	var expiresAtStr string
	if k.ExpiresAt != nil {
		expiresAtStr = k.ExpiresAt.UTC().Format(time.RFC3339)
	}

	msg := fmt.Sprintf("密钥当前有效，所属分组 %s，实际可调用 %d 个在线模型", tenant.TierGroup, len(accessible))
	if expired {
		msg = "该虚拟密钥已超过有效期（expires_at），所有请求将返回 401"
	} else if k.Status != domain.APIKeyStatusEnabled {
		msg = "该虚拟密钥处于停用状态，所有请求将返回 401"
	} else if tenant.Status != domain.TenantStatusEnabled {
		msg = "所属租户工作空间处于冻结状态，所有请求将返回 403"
	} else if len(k.AllowedModels) > 0 && len(accessible) == 0 {
		msg = "白名单已配置，但当前没有已启用渠道匹配所选模型，请到模型管理绑定云厂商渠道"
	}

	writeJSON(w, http.StatusOK, domain.APIKeyAccessCheckResult{
		APIKeyID:         k.ID,
		Name:             k.Name,
		TenantID:         tenant.ID,
		TierGroup:        tenant.TierGroup,
		Active:           active,
		Expired:          expired,
		ExpiresAt:        expiresAtStr,
		AllowedModels:    slices.Clone(k.AllowedModels),
		AccessibleModels: accessible,
		BlockedModels:    blocked,
		Message:          msg,
	})
}
