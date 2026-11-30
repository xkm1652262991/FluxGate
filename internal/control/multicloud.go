package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
)

func isValidProviderType(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "openai", "azure_openai", "anthropic", "mock":
		return true
	default:
		return false
	}
}

func cleanStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func cleanStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		kk := strings.TrimSpace(k)
		vv := strings.TrimSpace(v)
		if kk == "" || vv == "" {
			continue
		}
		out[kk] = vv
	}
	return out
}

func inferModelType(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "rerank"):
		return "rerank"
	case strings.Contains(m, "embed") || strings.Contains(m, "bge-m3"):
		return "embedding"
	case strings.Contains(m, "dall-e") || strings.Contains(m, "image"):
		return "image"
	case strings.Contains(m, "tts"):
		return "audio_tts"
	case strings.Contains(m, "whisper") || strings.Contains(m, "stt"):
		return "audio_stt"
	default:
		return "chat"
	}
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := json.NewDecoder(io.LimitReader(r.Body, 1*1024*1024)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func channelHasModel(ch *domain.Channel, model string) bool {
	for _, m := range ch.Models {
		if strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(model)) {
			return true
		}
	}
	return false
}

func (h *Handler) handleListModelsCatalog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var pricings []domain.ModelPricing
	var err error
	if h.pricingRepo != nil {
		pricings, err = h.pricingRepo.List(ctx)
		if err != nil {
			writeRepoError(w, err)
			return
		}
	} else {
		pricings = domain.Stage8SeedPricings()
	}

	channels, err := h.channelRepo.List(ctx)
	if err != nil {
		writeRepoError(w, err)
		return
	}

	statByID := make(map[uint64]balancer.ChannelRuntimeStat, len(channels))
	if h.balancer != nil {
		if stats, stErr := h.balancer.RuntimeStats(ctx); stErr == nil {
			for _, st := range stats {
				statByID[st.ChannelID] = st
			}
		}
	}

	catalogByKey := make(map[string]domain.ModelPricing, len(pricings)+8)
	orderedKeys := make([]string, 0, len(pricings)+8)
	for _, p := range pricings {
		domain.ApplyCatalogMetadataDefaults(&p)
		key := strings.ToLower(strings.TrimSpace(p.Model))
		if key == "" {
			continue
		}
		if _, exists := catalogByKey[key]; !exists {
			orderedKeys = append(orderedKeys, key)
		}
		catalogByKey[key] = p
	}

	for _, ch := range channels {
		for _, rawModel := range ch.Models {
			canonical := strings.TrimSpace(rawModel)
			key := strings.ToLower(canonical)
			if key == "" {
				continue
			}
			if _, exists := catalogByKey[key]; !exists {
				synth := domain.ModelPricing{
					Model:     canonical,
					ModelType: inferModelType(canonical),
					Status:    1,
				}
				domain.ApplyCatalogMetadataDefaults(&synth)
				catalogByKey[key] = synth
				orderedKeys = append(orderedKeys, key)
			}
		}
	}

	allItems := make([]domain.ModelCatalogItem, 0, len(orderedKeys))
	boundModels := 0
	unboundModels := 0
	healthyModels := 0

	for _, key := range orderedKeys {
		pricing := catalogByKey[key]
		bindings := make([]domain.ModelCatalogBinding, 0)
		healthyCount := 0

		for i := range channels {
			ch := &channels[i]
			if !channelHasModel(ch, pricing.Model) {
				continue
			}
			upstream := adaptor.ResolveModel(ch, pricing.Model)
			rt := statByID[ch.ID]
			breakerState := rt.BreakerState
			switch ch.Status {
			case domain.ChannelStatusDisabled:
				breakerState = "disabled"
			case domain.ChannelStatusHardTripped:
				breakerState = "hard_tripped"
			default:
				if breakerState == "" {
					breakerState = "closed"
				}
			}
			if ch.Status == domain.ChannelStatusEnabled && breakerState == "closed" {
				healthyCount++
			}
			bindings = append(bindings, domain.ModelCatalogBinding{
				ChannelID:     ch.ID,
				ChannelName:   ch.Name,
				Vendor:        domain.NormalizeVendor(ch.Vendor, ch.ProviderType),
				Region:        ch.Region,
				ProviderType:  ch.ProviderType,
				UpstreamModel: upstream,
				Mapped:        !strings.EqualFold(upstream, pricing.Model),
				Priority:      ch.Priority,
				Weight:        ch.Weight,
				ChannelStatus: ch.Status,
				BreakerState:  breakerState,
				EWMATTFTMs:    rt.EWMATTFTMs,
				TierGroups:    slices.Clone(ch.TierGroups),
			})
		}

		sort.Slice(bindings, func(i, j int) bool {
			if bindings[i].Priority != bindings[j].Priority {
				return bindings[i].Priority > bindings[j].Priority
			}
			return bindings[i].ChannelID < bindings[j].ChannelID
		})

		if len(bindings) > 0 {
			boundModels++
		} else {
			unboundModels++
		}
		if healthyCount > 0 {
			healthyModels++
		}

		allItems = append(allItems, domain.ModelCatalogItem{
			ModelPricing: pricing,
			ChannelCount: len(bindings),
			HealthyCount: healthyCount,
			Unbound:      len(bindings) == 0,
			Bindings:     bindings,
		})
	}

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	modelTypeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("model_type")))
	vendorFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("vendor")))
	boundFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("bound")))

	filtered := make([]domain.ModelCatalogItem, 0, len(allItems))
	for _, it := range allItems {
		if modelTypeFilter != "" && !strings.EqualFold(it.ModelType, modelTypeFilter) {
			continue
		}
		if boundFilter == "bound" && it.ChannelCount == 0 {
			continue
		}
		if boundFilter == "unbound" && it.ChannelCount > 0 {
			continue
		}
		if vendorFilter != "" {
			matchedVendor := false
			for _, b := range it.Bindings {
				if strings.EqualFold(b.Vendor, vendorFilter) {
					matchedVendor = true
					break
				}
			}
			if !matchedVendor {
				continue
			}
		}
		if q != "" {
			matched := strings.Contains(strings.ToLower(it.Model), q) ||
				strings.Contains(strings.ToLower(it.DisplayName), q) ||
				strings.Contains(strings.ToLower(it.ProviderOwner), q) ||
				strings.Contains(strings.ToLower(it.Description), q)
			if !matched {
				for _, b := range it.Bindings {
					if strings.Contains(strings.ToLower(b.ChannelName), q) ||
						strings.Contains(strings.ToLower(b.Region), q) ||
						strings.Contains(strings.ToLower(b.UpstreamModel), q) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].ChannelCount != filtered[j].ChannelCount {
			return filtered[i].ChannelCount > filtered[j].ChannelCount
		}
		return filtered[i].Model < filtered[j].Model
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"items": filtered,
		"summary": map[string]int{
			"total_models":   len(allItems),
			"bound_models":   boundModels,
			"unbound_models": unboundModels,
			"healthy_models": healthyModels,
			"total_channels": len(channels),
		},
	})
}

func (h *Handler) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	ch, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if ch == nil {
		domain.ErrNotFound("channel not found").WriteJSON(w)
		return
	}

	var body struct {
		Model string `json:"model"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}

	plainKey, err := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to decrypt channel api key", err).WriteJSON(w)
		return
	}

	testModel := strings.TrimSpace(body.Model)
	if testModel == "" && len(ch.Models) > 0 {
		testModel = strings.TrimSpace(ch.Models[0])
	}
	if testModel == "" {
		testModel = "gpt-4o-mini"
	}
	actualModel := adaptor.ResolveModel(ch, testModel)

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	client := h.httpClient
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	var res domain.ChannelTestResult
	provider := strings.ToLower(strings.TrimSpace(ch.ProviderType))
	switch provider {
	case "anthropic":
		payload, _ := json.Marshal(map[string]any{
			"model":      actualModel,
			"max_tokens": 16,
			"stream":     false,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		res = runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/messages"), payload, actualModel)
	case "azure_openai":
		payload, _ := json.Marshal(map[string]any{
			"model":      actualModel,
			"max_tokens": 16,
			"stream":     false,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		res = runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/chat/completions"), payload, actualModel)
	default:
		modelsURL := adaptor.BuildUpstreamURL(ch, actualModel, "/v1/models")
		res = runUpstreamProbe(ctx, client, ch, plainKey, http.MethodGet, modelsURL, nil, actualModel)
		if !res.Success && (res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed) {
			payload, _ := json.Marshal(map[string]any{
				"model":      actualModel,
				"max_tokens": 16,
				"stream":     false,
				"messages":   []map[string]string{{"role": "user", "content": "ping"}},
			})
			res = runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/chat/completions"), payload, actualModel)
		}
	}

	writeJSON(w, http.StatusOK, res)
}

func runUpstreamProbe(
	ctx context.Context,
	client *http.Client,
	ch *domain.Channel,
	plainKey string,
	method string,
	targetURL string,
	payload []byte,
	actualModel string,
) domain.ChannelTestResult {
	res := domain.ChannelTestResult{
		ChannelID:    ch.ID,
		ChannelName:  ch.Name,
		Vendor:       domain.NormalizeVendor(ch.Vendor, ch.ProviderType),
		ProviderType: ch.ProviderType,
		ProbeTarget:  targetURL,
		TestedModel:  actualModel,
	}

	var bodyReader io.Reader
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		res.Message = domain.SanitizeTraceText(err.Error(), 240)
		return res
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	adaptor.ApplyUpstreamAuth(req, ch, plainKey)

	start := time.Now()
	resp, doErr := client.Do(req)
	res.LatencyMs = time.Since(start).Milliseconds()
	if doErr != nil {
		res.Message = domain.SanitizeTraceText(doErr.Error(), 240)
		return res
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	res.StatusCode = resp.StatusCode
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.Success = true
		if method == http.MethodGet {
			found := parseUpstreamModelIDs(raw)
			res.ModelsFound = found
			res.Message = fmt.Sprintf("连通正常 (%dms)，发现 %d 个上游模型", res.LatencyMs, len(found))
		} else {
			res.Message = fmt.Sprintf("连通正常 (%dms)，模型 %s 响应成功", res.LatencyMs, actualModel)
		}
		return res
	}

	snippet := domain.SanitizeTraceText(string(raw), 240)
	if snippet == "" {
		snippet = http.StatusText(resp.StatusCode)
	}
	res.Message = fmt.Sprintf("上游返回 HTTP %d: %s", resp.StatusCode, snippet)
	return res
}

func parseUpstreamModelIDs(raw []byte) []string {
	var parsed struct {
		Data []struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Name  string `json:"name"`
		} `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}

	seen := make(map[string]struct{})
	out := make([]string, 0, len(parsed.Data)+len(parsed.Models))
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}

	for _, item := range parsed.Data {
		switch {
		case item.ID != "":
			add(item.ID)
		case item.Model != "":
			add(item.Model)
		case item.Name != "":
			add(item.Name)
		}
	}
	for _, rm := range parsed.Models {
		var str string
		if json.Unmarshal(rm, &str) == nil && str != "" {
			add(str)
			continue
		}
		var obj struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Name  string `json:"name"`
		}
		if json.Unmarshal(rm, &obj) == nil {
			if obj.ID != "" {
				add(obj.ID)
			} else if obj.Model != "" {
				add(obj.Model)
			} else if obj.Name != "" {
				add(obj.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (h *Handler) handleFetchChannelModels(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	ch, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if ch == nil {
		domain.ErrNotFound("channel not found").WriteJSON(w)
		return
	}

	var body struct {
		Apply bool `json:"apply"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}

	plainKey, err := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to decrypt channel api key", err).WriteJSON(w)
		return
	}

	modelsURL := adaptor.BuildUpstreamURL(ch, "", "/v1/models")
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		domain.ErrUpstreamFailure("failed to build models discovery request", err).WriteJSON(w)
		return
	}
	adaptor.ApplyUpstreamAuth(req, ch, plainKey)

	client := h.httpClient
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	resp, doErr := client.Do(req)
	if doErr != nil {
		domain.ErrUpstreamFailure("upstream models discovery request failed", doErr).WriteJSON(w)
		return
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if resp.StatusCode >= 400 {
		snippet := domain.SanitizeTraceText(string(raw), 240)
		domain.ErrUpstreamFailure(fmt.Sprintf("upstream returned status %d: %s", resp.StatusCode, snippet), nil).WriteJSON(w)
		return
	}

	discovered := parseUpstreamModelIDs(raw)
	existingSet := make(map[string]struct{}, len(ch.Models))
	for _, m := range ch.Models {
		existingSet[strings.TrimSpace(m)] = struct{}{}
	}
	added := make([]string, 0)
	for _, m := range discovered {
		if _, exists := existingSet[m]; !exists {
			added = append(added, m)
		}
	}

	applied := false
	msg := fmt.Sprintf("从上游拉取到 %d 个模型，其中 %d 个为本渠道新增模型", len(discovered), len(added))
	if body.Apply && len(added) > 0 {
		ch.Models = append(ch.Models, added...)
		if err := h.channelRepo.Update(r.Context(), ch); err != nil {
			writeRepoError(w, err)
			return
		}
		if h.cache != nil {
			h.cache.InvalidateRoutes(r.Context())
		}
		applied = true
		msg = fmt.Sprintf("已合并 %d 个上游新增模型并热更新渠道路由", len(added))
	} else if body.Apply && len(added) == 0 {
		applied = true
		msg = "上游模型已全部存在于当前渠道列表，无需变更"
	}

	writeJSON(w, http.StatusOK, domain.ChannelModelsDiscoverResult{
		ChannelID:    ch.ID,
		ChannelName:  ch.Name,
		Vendor:       domain.NormalizeVendor(ch.Vendor, ch.ProviderType),
		ProviderType: ch.ProviderType,
		BaseURL:      ch.BaseURL,
		Models:       discovered,
		AddedModels:  added,
		Applied:      applied,
		Message:      msg,
	})
}

func maskSecret(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	r := []rune(trimmed)
	if len(r) <= 8 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:4]) + "••••" + string(r[len(r)-4:])
}

func (h *Handler) handleRevealChannelKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	ch, err := h.channelRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if ch == nil {
		domain.ErrNotFound("channel not found").WriteJSON(w)
		return
	}
	var plainKey string
	if strings.TrimSpace(ch.APIKeyCipher) != "" {
		plainKey, err = crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
		if err != nil {
			domain.ErrUpstreamFailure("failed to decrypt channel api key", err).WriteJSON(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"channel_id":   ch.ID,
		"channel_name": ch.Name,
		"api_key":      plainKey,
		"masked_key":   maskSecret(plainKey),
	})
}

func (h *Handler) handleRevealAPIKey(w http.ResponseWriter, r *http.Request) {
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
	if strings.TrimSpace(k.KeyCipher) == "" {
		domain.ErrInvalidRequest("该历史密钥仅保留哈希校验值，无法还原明文；请点击「重置并复制」签发新密钥", nil).WriteJSON(w)
		return
	}
	plainKey, err := crypto.DecryptAESGCM(k.KeyCipher, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to decrypt API key", err).WriteJSON(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"api_key_id": k.ID,
		"name":       k.Name,
		"key_prefix": k.KeyPrefix,
		"raw_key":    plainKey,
		"masked_key": maskSecret(plainKey),
	})
}

func (h *Handler) handleRotateAPIKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.apiKeyRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("api key not found").WriteJSON(w)
		return
	}

	oldHash := existing.KeyHash
	rawKey, prefix, keyHash, err := crypto.GenerateAPIKey()
	if err != nil {
		domain.ErrUpstreamFailure("failed to generate new API key", err).WriteJSON(w)
		return
	}
	keyCipher, err := crypto.EncryptAESGCM(rawKey, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to encrypt new API key", err).WriteJSON(w)
		return
	}

	existing.KeyPrefix = prefix
	existing.KeyHash = keyHash
	existing.KeyCipher = keyCipher
	existing.CanReveal = true

	if err := h.apiKeyRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.cache != nil {
		h.cache.InvalidateAPIKey(r.Context(), oldHash)
		h.cache.InvalidateAPIKey(r.Context(), existing.KeyHash)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"raw_key": rawKey,
		"api_key": existing,
	})
}
