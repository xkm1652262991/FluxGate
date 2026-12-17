package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/netguard"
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
		client = netguard.NewSafeHTTPClient(12*time.Second, netguard.Policy{})
	}
	res := probeChannelConnectivity(ctx, client, ch, plainKey, actualModel)
	writeJSON(w, http.StatusOK, res)
}

func probeChannelConnectivity(
	ctx context.Context,
	client *http.Client,
	ch *domain.Channel,
	plainKey string,
	actualModel string,
) domain.ChannelTestResult {
	provider := strings.ToLower(strings.TrimSpace(ch.ProviderType))
	switch provider {
	case "anthropic":
		payload, _ := json.Marshal(map[string]any{
			"model":      actualModel,
			"max_tokens": 16,
			"stream":     false,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		return runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/messages"), payload, actualModel)
	case "azure_openai":
		payload, _ := json.Marshal(map[string]any{
			"model":      actualModel,
			"max_tokens": 16,
			"stream":     false,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		return runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/chat/completions"), payload, actualModel)
	default:
		modelsURL := adaptor.BuildUpstreamURL(ch, actualModel, "/v1/models")
		res := runUpstreamProbe(ctx, client, ch, plainKey, http.MethodGet, modelsURL, nil, actualModel)
		if !res.Success && (res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed) {
			payload, _ := json.Marshal(map[string]any{
				"model":      actualModel,
				"max_tokens": 16,
				"stream":     false,
				"messages":   []map[string]string{{"role": "user", "content": "ping"}},
			})
			res = runUpstreamProbe(ctx, client, ch, plainKey, http.MethodPost, adaptor.BuildUpstreamURL(ch, actualModel, "/v1/chat/completions"), payload, actualModel)
		}
		return res
	}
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

func parseUpstreamModelPage(raw []byte) ([]string, bool, string) {
	var parsed struct {
		Data []struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Name  string `json:"name"`
		} `json:"data"`
		Models  []json.RawMessage `json:"models"`
		HasMore bool              `json:"has_more"`
		LastID  string            `json:"last_id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false, ""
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
	return out, parsed.HasMore, strings.TrimSpace(parsed.LastID)
}

func parseUpstreamModelIDs(raw []byte) []string {
	out, _, _ := parseUpstreamModelPage(raw)
	sort.Strings(out)
	return out
}

const maxDiscoveryPages = 10

func appendQueryParams(rawURL string, params map[string]string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func fetchUpstreamPage(
	ctx context.Context,
	client *http.Client,
	ch *domain.Channel,
	plainKey string,
	targetURL string,
) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, nil, err
	}
	adaptor.ApplyUpstreamAuth(req, ch, plainKey)
	resp, doErr := client.Do(req)
	if doErr != nil {
		return 0, nil, doErr
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	return resp.StatusCode, raw, nil
}

func discoverUpstreamModels(
	ctx context.Context,
	client *http.Client,
	ch *domain.Channel,
	plainKey string,
) (models []string, probeTarget string, warning string, gwErr *domain.GatewayError) {
	if client == nil {
		client = netguard.NewSafeHTTPClient(15*time.Second, netguard.Policy{})
	}
	provider := strings.ToLower(strings.TrimSpace(ch.ProviderType))
	vendor := domain.NormalizeVendor(ch.Vendor, provider)
	modelsURL := adaptor.BuildUpstreamURL(ch, "", "/v1/models")
	probeTarget = modelsURL

	seen := make(map[string]struct{})
	all := make([]string, 0, 32)
	addAll := func(items []string) {
		for _, m := range items {
			if _, ok := seen[m]; ok {
				continue
			}
			seen[m] = struct{}{}
			all = append(all, m)
		}
	}

	if provider == "anthropic" {
		afterID := ""
		truncated := false
		for page := 0; page < maxDiscoveryPages; page++ {
			params := map[string]string{"limit": "100"}
			if afterID != "" {
				params["after_id"] = afterID
			}
			pageURL := appendQueryParams(modelsURL, params)
			if page == 0 {
				probeTarget = pageURL
			}
			status, raw, err := fetchUpstreamPage(ctx, client, ch, plainKey, pageURL)
			if err != nil {
				return nil, probeTarget, "", domain.ErrUpstreamFailure("拉取 Anthropic 上游模型列表失败", err)
			}
			if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
				return nil, probeTarget, "", domain.ErrUpstreamFailure(
					fmt.Sprintf("当前 Anthropic 上游不支持自动列出 /v1/models（HTTP %d），请直接在表单中手动填写模型名或套用厂商预设模板", status),
					nil,
				)
			}
			if status >= 400 {
				snippet := domain.SanitizeTraceText(string(raw), 240)
				return nil, probeTarget, "", domain.ErrUpstreamFailure(fmt.Sprintf("上游返回 HTTP %d: %s", status, snippet), nil)
			}
			pageModels, hasMore, lastID := parseUpstreamModelPage(raw)
			addAll(pageModels)
			if !hasMore || lastID == "" || lastID == afterID {
				break
			}
			afterID = lastID
			if page == maxDiscoveryPages-1 {
				truncated = true
			}
		}
		if truncated {
			warning = fmt.Sprintf("Anthropic 上游模型数量较多，已自动翻页拉取前 %d 页（共 %d 个模型）。", maxDiscoveryPages, len(all))
		}
		sort.Strings(all)
		return all, probeTarget, warning, nil
	}

	status, raw, err := fetchUpstreamPage(ctx, client, ch, plainKey, modelsURL)
	if err != nil {
		return nil, probeTarget, "", domain.ErrUpstreamFailure("上游模型列表拉取请求失败", err)
	}

	// Fallback to Ollama native /api/tags for private clusters if /v1/models is not exposed.
	if (status == http.StatusNotFound || status == http.StatusMethodNotAllowed) && vendor == domain.VendorPrivate {
		ollamaURL := adaptor.NormalizeBaseURL(ch.BaseURL, "/v1") + "/api/tags"
		if oStatus, oRaw, oErr := fetchUpstreamPage(ctx, client, ch, plainKey, ollamaURL); oErr == nil && oStatus >= 200 && oStatus < 300 {
			pageModels, _, _ := parseUpstreamModelPage(oRaw)
			addAll(pageModels)
			sort.Strings(all)
			probeTarget = ollamaURL
			warning = "上游未开放 /v1/models，已自动回退至 Ollama /api/tags 成功拉取模型列表。"
			return all, probeTarget, warning, nil
		}
	}

	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		if provider == "azure_openai" {
			return nil, probeTarget, "", domain.ErrUpstreamFailure(
				fmt.Sprintf("Azure 上游未开放模型列表接口（HTTP %d）；Azure 路由实际依赖 Deployment 名称，请直接在表单中手动填写标准模型并配置 model_mapping 映射", status),
				nil,
			)
		}
		return nil, probeTarget, "", domain.ErrUpstreamFailure(
			fmt.Sprintf("该上游端点不支持自动发现 /v1/models（HTTP %d），请直接在表单中手动填写模型名或使用预设模板", status),
			nil,
		)
	}
	if status >= 400 {
		snippet := domain.SanitizeTraceText(string(raw), 240)
		return nil, probeTarget, "", domain.ErrUpstreamFailure(fmt.Sprintf("上游返回 HTTP %d: %s", status, snippet), nil)
	}

	pageModels, _, _ := parseUpstreamModelPage(raw)
	addAll(pageModels)
	sort.Strings(all)

	if provider == "azure_openai" {
		warning = "提示：微软云 Azure /openai/models 返回的是区域可用基础模型目录，而非您实际创建的 Deployment 名称；实际路由以 Deployment 为准，请核对并在「模型别名映射」中配置 标准名 -> Deployment ID。"
	}
	return all, probeTarget, warning, nil
}

// computeModelSyncDiff computes added and removed models while respecting model_mapping aliases.
func computeModelSyncDiff(discovered, existingModels []string, mapping map[string]string) (existing, added, removed []string) {
	existing = cleanStringSlice(existingModels)
	if existing == nil {
		existing = []string{}
	}

	coveredLower := make(map[string]struct{}, len(existing)*2)
	for _, m := range existing {
		lm := strings.ToLower(m)
		coveredLower[lm] = struct{}{}
		if mapping != nil {
			if target, ok := mapping[m]; ok && strings.TrimSpace(target) != "" {
				coveredLower[strings.ToLower(strings.TrimSpace(target))] = struct{}{}
			} else {
				for k, v := range mapping {
					if strings.EqualFold(strings.TrimSpace(k), m) && strings.TrimSpace(v) != "" {
						coveredLower[strings.ToLower(strings.TrimSpace(v))] = struct{}{}
						break
					}
				}
			}
		}
	}

	discoveredLower := make(map[string]struct{}, len(discovered))
	added = make([]string, 0)
	for _, m := range discovered {
		lm := strings.ToLower(strings.TrimSpace(m))
		discoveredLower[lm] = struct{}{}
		if _, ok := coveredLower[lm]; !ok {
			added = append(added, m)
		}
	}

	removed = make([]string, 0)
	for _, m := range existing {
		lm := strings.ToLower(m)
		if _, ok := discoveredLower[lm]; ok {
			continue
		}
		mappedFound := false
		if mapping != nil {
			for k, v := range mapping {
				if strings.EqualFold(strings.TrimSpace(k), m) {
					if _, ok := discoveredLower[strings.ToLower(strings.TrimSpace(v))]; ok {
						mappedFound = true
					}
					break
				}
			}
		}
		if !mappedFound {
			removed = append(removed, m)
		}
	}
	return existing, added, removed
}

func (h *Handler) findUnpricedModels(ctx context.Context, models []string) []string {
	cleaned := cleanStringSlice(models)
	if len(cleaned) == 0 {
		return nil
	}
	var pricings []domain.ModelPricing
	if h.pricingRepo != nil {
		var err error
		pricings, err = h.pricingRepo.List(ctx)
		if err != nil {
			return nil
		}
	} else {
		pricings = domain.Stage8SeedPricings()
	}
	pricedSet := make(map[string]struct{}, len(pricings))
	for _, p := range pricings {
		k := strings.ToLower(strings.TrimSpace(p.Model))
		if k != "" {
			pricedSet[k] = struct{}{}
		}
	}
	unpriced := make([]string, 0)
	for _, m := range cleaned {
		if _, ok := pricedSet[strings.ToLower(m)]; !ok {
			unpriced = append(unpriced, m)
		}
	}
	sort.Strings(unpriced)
	return unpriced
}

func (h *Handler) ensureDefaultPricingsForModels(ctx context.Context, models []string) ([]domain.ModelPricing, error) {
	if h.pricingRepo == nil {
		return nil, nil
	}
	unpriced := h.findUnpricedModels(ctx, models)
	if len(unpriced) == 0 {
		return nil, nil
	}
	created := make([]domain.ModelPricing, 0, len(unpriced))
	for _, m := range unpriced {
		p := domain.DefaultPricingForModel(m, inferModelType(m))
		if err := h.pricingRepo.Upsert(ctx, &p); err != nil {
			return created, err
		}
		created = append(created, p)
	}
	if len(created) > 0 && h.cache != nil {
		h.cache.InvalidatePricings(ctx)
	}
	return created, nil
}

func (h *Handler) handlePreviewChannelModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChannelID     uint64            `json:"channel_id"`
		CredentialID  uint64            `json:"credential_id"`
		Vendor        string            `json:"vendor"`
		ProviderType  string            `json:"provider_type"`
		BaseURL       string            `json:"base_url"`
		APIVersion    string            `json:"api_version"`
		APIKey        string            `json:"api_key"`
		ExtraHeaders  map[string]string `json:"extra_headers"`
		CurrentModels []string          `json:"current_models"`
		ModelMapping  map[string]string `json:"model_mapping"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}

	synth := &domain.Channel{
		Vendor:       strings.TrimSpace(body.Vendor),
		ProviderType: strings.ToLower(strings.TrimSpace(body.ProviderType)),
		BaseURL:      strings.TrimSpace(body.BaseURL),
		APIVersion:   strings.TrimSpace(body.APIVersion),
		ExtraHeaders: cleanStringMap(body.ExtraHeaders),
	}
	plainKey := strings.TrimSpace(body.APIKey)
	var credName string
	var chName string
	existingModels := cleanStringSlice(body.CurrentModels)
	mapping := cleanStringMap(body.ModelMapping)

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
		if synth.ProviderType == "" {
			synth.ProviderType = cred.ProviderType
		}
		if synth.Vendor == "" {
			synth.Vendor = cred.Vendor
		}
		if synth.BaseURL == "" {
			synth.BaseURL = cred.BaseURL
		}
		if synth.APIVersion == "" {
			synth.APIVersion = cred.APIVersion
		}
		if len(synth.ExtraHeaders) == 0 {
			synth.ExtraHeaders = cred.ExtraHeaders
		}
		if plainKey == "" && strings.TrimSpace(cred.APIKeyCipher) != "" {
			dec, decErr := crypto.DecryptAESGCM(cred.APIKeyCipher, h.aesKey)
			if decErr != nil {
				domain.ErrUpstreamFailure("failed to decrypt provider credential api key", decErr).WriteJSON(w)
				return
			}
			plainKey = dec
		}
	}

	if body.ChannelID > 0 {
		ch, err := h.channelRepo.GetByID(r.Context(), body.ChannelID)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if ch == nil {
			domain.ErrNotFound("channel not found").WriteJSON(w)
			return
		}
		chName = ch.Name
		if synth.ProviderType == "" {
			synth.ProviderType = ch.ProviderType
		}
		if synth.Vendor == "" {
			synth.Vendor = ch.Vendor
		}
		if synth.BaseURL == "" {
			synth.BaseURL = ch.BaseURL
		}
		if synth.APIVersion == "" {
			synth.APIVersion = ch.APIVersion
		}
		if len(synth.ExtraHeaders) == 0 && body.CredentialID == 0 {
			synth.ExtraHeaders = ch.ExtraHeaders
		}
		if plainKey == "" && body.CredentialID == 0 && strings.TrimSpace(ch.APIKeyCipher) != "" {
			dec, decErr := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
			if decErr != nil {
				domain.ErrUpstreamFailure("failed to decrypt channel api key", decErr).WriteJSON(w)
				return
			}
			plainKey = dec
		}
		if body.CurrentModels == nil {
			existingModels = ch.Models
		}
		if body.ModelMapping == nil {
			mapping = ch.ModelMapping
		}
	}

	if synth.BaseURL == "" {
		domain.ErrInvalidRequest("请先填写接口地址 (Base URL) 或选择外部凭证后再拉取模型", nil).WriteJSON(w)
		return
	}
	if synth.ProviderType == "" {
		synth.ProviderType = "openai"
	}
	if !isValidProviderType(synth.ProviderType) {
		domain.ErrInvalidRequest("invalid provider_type (must be openai, azure_openai, anthropic, or mock)", nil).WriteJSON(w)
		return
	}
	synth.Vendor = domain.NormalizeVendor(synth.Vendor, synth.ProviderType)
	if synth.ProviderType == "azure_openai" && synth.APIVersion == "" {
		synth.APIVersion = adaptor.DefaultAzureAPIVersion
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	discovered, probeTarget, warning, gwErr := discoverUpstreamModels(ctx, h.httpClient, synth, plainKey)
	if gwErr != nil {
		gwErr.WriteJSON(w)
		return
	}

	existing, added, removed := computeModelSyncDiff(discovered, existingModels, mapping)
	unpriced := h.findUnpricedModels(r.Context(), discovered)

	msg := fmt.Sprintf("已从上游拉取 %d 个可用模型（对比当前表单：+%d 新增 / %d 未出现在上游）", len(discovered), len(added), len(removed))
	if len(existing) == 0 {
		msg = fmt.Sprintf("已从上游拉取 %d 个可用模型，请勾选需要对外开放的模型填入表单", len(discovered))
	}

	writeJSON(w, http.StatusOK, domain.ChannelModelsDiscoverResult{
		ChannelID:      body.ChannelID,
		ChannelName:    chName,
		CredentialID:   body.CredentialID,
		CredentialName: credName,
		Vendor:         synth.Vendor,
		ProviderType:   synth.ProviderType,
		BaseURL:        synth.BaseURL,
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
		Apply                 bool              `json:"apply"`
		Mode                  string            `json:"mode"` // merge (default) | replace
		SelectedModels        []string          `json:"selected_models"`
		ModelMappingAdditions map[string]string `json:"model_mapping_additions"`
		AutoCreatePricings    bool              `json:"auto_create_pricings"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}

	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		domain.ErrInvalidRequest("invalid sync mode (must be merge or replace)", nil).WriteJSON(w)
		return
	}

	plainKey, err := crypto.DecryptAESGCM(ch.APIKeyCipher, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to decrypt channel api key", err).WriteJSON(w)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	discovered, probeTarget, warning, gwErr := discoverUpstreamModels(ctx, h.httpClient, ch, plainKey)
	if gwErr != nil {
		gwErr.WriteJSON(w)
		return
	}

	existing, added, removed := computeModelSyncDiff(discovered, ch.Models, ch.ModelMapping)
	mappingAdditions := cleanStringMap(body.ModelMappingAdditions)

	applied := false
	syncedModels := existing
	msg := fmt.Sprintf("从上游拉取到 %d 个模型（+%d 新增 / %d 上游未返回）", len(discovered), len(added), len(removed))

	if body.Apply {
		var nextModels []string
		changed := false

		if mode == "replace" {
			selected := cleanStringSlice(body.SelectedModels)
			if len(selected) == 0 {
				domain.ErrInvalidRequest("覆盖同步模式至少需要勾选一个模型", nil).WriteJSON(w)
				return
			}
			nextModels = selected
			changed = !slices.Equal(existing, nextModels)
		} else {
			nextModels = slices.Clone(existing)
			toAdd := added
			if body.SelectedModels != nil {
				toAdd = cleanStringSlice(body.SelectedModels)
			}
			for _, m := range toAdd {
				if !channelHasModel(&domain.Channel{Models: nextModels}, m) {
					nextModels = append(nextModels, m)
					changed = true
				}
			}
		}

		if len(mappingAdditions) > 0 {
			if ch.ModelMapping == nil {
				ch.ModelMapping = make(map[string]string, len(mappingAdditions))
			}
			for stdName, upName := range mappingAdditions {
				if ch.ModelMapping[stdName] != upName {
					ch.ModelMapping[stdName] = upName
					changed = true
				}
				if !channelHasModel(&domain.Channel{Models: nextModels}, stdName) {
					nextModels = append(nextModels, stdName)
					changed = true
				}
			}
		}

		if changed {
			ch.Models = nextModels
			if err := h.channelRepo.Update(r.Context(), ch); err != nil {
				writeRepoError(w, err)
				return
			}
			if h.cache != nil {
				h.cache.InvalidateRoutes(r.Context())
			}
		}

		createdPricingCount := 0
		if body.AutoCreatePricings {
			created, pErr := h.ensureDefaultPricingsForModels(r.Context(), ch.Models)
			if pErr != nil {
				writeRepoError(w, pErr)
				return
			}
			createdPricingCount = len(created)
		}

		applied = true
		syncedModels = cleanStringSlice(ch.Models)
		existing, _, removed = computeModelSyncDiff(discovered, syncedModels, ch.ModelMapping)

		if mode == "replace" {
			msg = fmt.Sprintf("已按勾选列表覆盖同步，当前渠道共承载 %d 个模型并热更新路由", len(syncedModels))
		} else if changed {
			msg = fmt.Sprintf("已合并同步模型并热更新渠道路由（当前共 %d 个模型）", len(syncedModels))
		} else {
			msg = "所选模型已全部存在于当前渠道列表，无需变更"
		}
		if createdPricingCount > 0 {
			msg += fmt.Sprintf("，同时为 %d 个新模型补录了默认计费单价", createdPricingCount)
		}
	}

	unpricedScope := discovered
	if applied {
		unpricedScope = syncedModels
	}
	unpriced := h.findUnpricedModels(r.Context(), unpricedScope)

	writeJSON(w, http.StatusOK, domain.ChannelModelsDiscoverResult{
		ChannelID:      ch.ID,
		ChannelName:    ch.Name,
		CredentialID:   ch.CredentialID,
		CredentialName: ch.CredentialName,
		Vendor:         domain.NormalizeVendor(ch.Vendor, ch.ProviderType),
		ProviderType:   ch.ProviderType,
		BaseURL:        ch.BaseURL,
		ProbeTarget:    probeTarget,
		Models:         discovered,
		ExistingModels: existing,
		AddedModels:    added,
		RemovedModels:  removed,
		UnpricedModels: unpriced,
		SyncedModels:   syncedModels,
		SyncMode:       mode,
		Applied:        applied,
		Warning:        warning,
		Message:        msg,
	})
}

func (h *Handler) handleEnsureDefaultPricings(w http.ResponseWriter, r *http.Request) {
	if h.pricingRepo == nil {
		domain.ErrUpstreamFailure("pricing repository not configured", nil).WriteJSON(w)
		return
	}
	var body struct {
		Models []string `json:"models"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	models := cleanStringSlice(body.Models)
	if len(models) == 0 {
		domain.ErrInvalidRequest("models list is required", nil).WriteJSON(w)
		return
	}
	created, err := h.ensureDefaultPricingsForModels(r.Context(), models)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if created == nil {
		created = []domain.ModelPricing{}
	}
	msg := fmt.Sprintf("已为 %d 个未定价模型创建默认计费草稿并热更新定价缓存", len(created))
	if len(created) == 0 {
		msg = "所选模型均已配置计费单价，无需重复补录"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created":       created,
		"created_count": len(created),
		"message":       msg,
	})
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
		"masked_key":   domain.MaskSecret(plainKey),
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
		"masked_key": domain.MaskSecret(plainKey),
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
