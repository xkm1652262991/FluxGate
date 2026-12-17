package control

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

// --- Tenants ---

type tenantView struct {
	domain.Tenant
	RuntimeAvailable    *int64     `json:"runtime_available,omitempty"`
	RuntimeFrozen       *int64     `json:"runtime_frozen,omitempty"`
	RuntimeBudgetUsed   *int64     `json:"runtime_budget_used,omitempty"`
	RuntimeBudgetFrozen *int64     `json:"runtime_budget_frozen,omitempty"`
	BudgetResetAt       *time.Time `json:"budget_reset_at,omitempty"`
}

func (h *Handler) handleListTenants(w http.ResponseWriter, r *http.Request) {
	items, err := h.tenantRepo.List(r.Context())
	if err != nil {
		writeRepoError(w, err)
		return
	}
	now := time.Now().UTC()
	views := make([]tenantView, 0, len(items))
	for _, t := range items {
		if p := domain.NormalizeBudgetPeriod(t.BudgetPeriod); p != "" {
			t.BudgetPeriod = p
		} else {
			t.BudgetPeriod = domain.BudgetPeriodNone
		}
		t.BudgetUsedQuota = domain.EffectiveBudgetUsed(t.BudgetPeriod, t.BudgetPeriodKey, t.BudgetUsedQuota, now)
		tv := tenantView{
			Tenant:        t,
			BudgetResetAt: domain.NextBudgetResetTime(t.BudgetPeriod, now),
		}
		if h.quotaMgr != nil {
			if avail, frozen, ok, qErr := h.quotaMgr.GetTenantRuntimeQuota(r.Context(), t.ID); qErr == nil && ok {
				tv.RuntimeAvailable = &avail
				tv.RuntimeFrozen = &frozen
			}
			bUsed, bFrozen, resetAt := h.quotaMgr.GetTenantRuntimeBudget(r.Context(), &t)
			if resetAt != nil {
				tv.RuntimeBudgetUsed = &bUsed
				tv.RuntimeBudgetFrozen = &bFrozen
				tv.BudgetResetAt = resetAt
			}
		}
		views = append(views, tv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h *Handler) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name             string `json:"name"`
		TierGroup        string `json:"tier_group"`
		TotalQuota       int64  `json:"total_quota"`
		RPMLimit         int    `json:"rpm_limit"`
		TPMLimit         int    `json:"tpm_limit"`
		MaxInflight      int    `json:"max_inflight"`
		BudgetPeriod     string `json:"budget_period"`
		BudgetLimitQuota int64  `json:"budget_limit_quota"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("tenant name is required", nil).WriteJSON(w)
		return
	}
	period := domain.NormalizeBudgetPeriod(body.BudgetPeriod)
	if period == "" {
		domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
		return
	}
	t := &domain.Tenant{
		Name:             strings.TrimSpace(body.Name),
		TierGroup:        strings.TrimSpace(body.TierGroup),
		Status:           domain.TenantStatusEnabled,
		TotalQuota:       body.TotalQuota,
		RPMLimit:         body.RPMLimit,
		TPMLimit:         body.TPMLimit,
		MaxInflight:      body.MaxInflight,
		BudgetPeriod:     period,
		BudgetLimitQuota: max(int64(0), body.BudgetLimitQuota),
	}
	if err := h.tenantRepo.Create(r.Context(), t); err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *Handler) handleUpdateTenant(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	existing, err := h.tenantRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if existing == nil {
		domain.ErrNotFound("tenant not found").WriteJSON(w)
		return
	}

	var body struct {
		Name             *string `json:"name"`
		TierGroup        *string `json:"tier_group"`
		Status           *int8   `json:"status"`
		RPMLimit         *int    `json:"rpm_limit"`
		TPMLimit         *int    `json:"tpm_limit"`
		MaxInflight      *int    `json:"max_inflight"`
		BudgetPeriod     *string `json:"budget_period"`
		BudgetLimitQuota *int64  `json:"budget_limit_quota"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.TierGroup != nil {
		existing.TierGroup = strings.TrimSpace(*body.TierGroup)
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if body.RPMLimit != nil && *body.RPMLimit > 0 {
		existing.RPMLimit = *body.RPMLimit
	}
	if body.TPMLimit != nil && *body.TPMLimit > 0 {
		existing.TPMLimit = *body.TPMLimit
	}
	if body.MaxInflight != nil && *body.MaxInflight > 0 {
		existing.MaxInflight = *body.MaxInflight
	}
	if body.BudgetPeriod != nil {
		period := domain.NormalizeBudgetPeriod(*body.BudgetPeriod)
		if period == "" {
			domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
			return
		}
		if existing.BudgetPeriod != period {
			existing.BudgetPeriod = period
			existing.BudgetUsedQuota = 0
			existing.BudgetPeriodKey = ""
		}
	}
	if body.BudgetLimitQuota != nil {
		existing.BudgetLimitQuota = max(int64(0), *body.BudgetLimitQuota)
	}

	if err := h.tenantRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.SyncTenantBudget(r.Context(), existing)
	}
	h.cache.InvalidateTenant(r.Context(), existing.ID)
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleGrantTenantQuota(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUint64Path(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		DeltaQuota int64  `json:"delta_quota"`
		RequestID  string `json:"request_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.DeltaQuota <= 0 {
		domain.ErrInvalidRequest("delta_quota must be positive", nil).WriteJSON(w)
		return
	}
	reqID := strings.TrimSpace(body.RequestID)
	if reqID == "" {
		reqID = idgen.NewUUIDv7()
	}
	if err := h.tenantRepo.GrantQuota(r.Context(), id, reqID, body.DeltaQuota); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.CreditTenant(r.Context(), id, body.DeltaQuota)
	}
	h.cache.InvalidateTenant(r.Context(), id)
	updated, err := h.tenantRepo.GetByID(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// --- API Keys ---

type apiKeyView struct {
	domain.APIKey
	RuntimeBudgetUsed   *int64     `json:"runtime_budget_used,omitempty"`
	RuntimeBudgetFrozen *int64     `json:"runtime_budget_frozen,omitempty"`
	BudgetResetAt       *time.Time `json:"budget_reset_at,omitempty"`
}

func (h *Handler) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	var tenantID uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("tenant_id")); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			domain.ErrInvalidRequest("invalid tenant_id query parameter", err).WriteJSON(w)
			return
		}
		tenantID = parsed
	}
	items, err := h.apiKeyRepo.List(r.Context(), tenantID)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	now := time.Now().UTC()
	views := make([]apiKeyView, 0, len(items))
	for _, k := range items {
		if p := domain.NormalizeBudgetPeriod(k.BudgetPeriod); p != "" {
			k.BudgetPeriod = p
		} else {
			k.BudgetPeriod = domain.BudgetPeriodNone
		}
		k.BudgetUsedQuota = domain.EffectiveBudgetUsed(k.BudgetPeriod, k.BudgetPeriodKey, k.BudgetUsedQuota, now)
		kv := apiKeyView{
			APIKey:        k,
			BudgetResetAt: domain.NextBudgetResetTime(k.BudgetPeriod, now),
		}
		if h.quotaMgr != nil {
			bUsed, bFrozen, resetAt := h.quotaMgr.GetAPIKeyRuntimeBudget(r.Context(), &k)
			if resetAt != nil {
				kv.RuntimeBudgetUsed = &bUsed
				kv.RuntimeBudgetFrozen = &bFrozen
				kv.BudgetResetAt = resetAt
			}
		}
		views = append(views, kv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TenantID         uint64     `json:"tenant_id"`
		Name             string     `json:"name"`
		QuotaLimit       *int64     `json:"quota_limit"`
		AllowedModels    []string   `json:"allowed_models"`
		RPMLimit         int        `json:"rpm_limit"`
		TPMLimit         int        `json:"tpm_limit"`
		MaxInflight      int        `json:"max_inflight"`
		BudgetPeriod     string     `json:"budget_period"`
		BudgetLimitQuota int64      `json:"budget_limit_quota"`
		ExpiresAt        *time.Time `json:"expires_at"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.TenantID == 0 || strings.TrimSpace(body.Name) == "" {
		domain.ErrInvalidRequest("tenant_id and name are required", nil).WriteJSON(w)
		return
	}
	period := domain.NormalizeBudgetPeriod(body.BudgetPeriod)
	if period == "" {
		domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
		return
	}

	rawKey, prefix, keyHash, err := crypto.GenerateAPIKey()
	if err != nil {
		domain.ErrUpstreamFailure("failed to generate API key", err).WriteJSON(w)
		return
	}
	keyCipher, err := crypto.EncryptAESGCM(rawKey, h.aesKey)
	if err != nil {
		domain.ErrUpstreamFailure("failed to encrypt API key", err).WriteJSON(w)
		return
	}

	quotaLimit := int64(-1)
	if body.QuotaLimit != nil {
		quotaLimit = *body.QuotaLimit
	}
	k := &domain.APIKey{
		TenantID:         body.TenantID,
		Name:             strings.TrimSpace(body.Name),
		KeyPrefix:        prefix,
		KeyHash:          keyHash,
		KeyCipher:        keyCipher,
		CanReveal:        true,
		Status:           domain.APIKeyStatusEnabled,
		QuotaLimit:       quotaLimit,
		AllowedModels:    cleanStringSlice(body.AllowedModels),
		RPMLimit:         body.RPMLimit,
		TPMLimit:         body.TPMLimit,
		MaxInflight:      body.MaxInflight,
		BudgetPeriod:     period,
		BudgetLimitQuota: max(int64(0), body.BudgetLimitQuota),
		ExpiresAt:        body.ExpiresAt,
	}
	if err := h.apiKeyRepo.Create(r.Context(), k); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateAPIKey(r.Context(), keyHash)
	writeJSON(w, http.StatusCreated, map[string]any{
		"raw_key": rawKey,
		"api_key": k,
	})
}

func (h *Handler) handleUpdateAPIKey(w http.ResponseWriter, r *http.Request) {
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

	var body struct {
		Name             *string    `json:"name"`
		Status           *int8      `json:"status"`
		QuotaLimit       *int64     `json:"quota_limit"`
		AllowedModels    []string   `json:"allowed_models"`
		RPMLimit         *int       `json:"rpm_limit"`
		TPMLimit         *int       `json:"tpm_limit"`
		MaxInflight      *int       `json:"max_inflight"`
		BudgetPeriod     *string    `json:"budget_period"`
		BudgetLimitQuota *int64     `json:"budget_limit_quota"`
		ExpiresAt        *time.Time `json:"expires_at"`
		ClearExpiresAt   bool       `json:"clear_expires_at"`
	}
	if err := decodeJSON(r, &body); err != nil {
		domain.ErrInvalidRequest("invalid JSON payload", err).WriteJSON(w)
		return
	}
	if body.Name != nil {
		existing.Name = strings.TrimSpace(*body.Name)
	}
	if body.Status != nil {
		existing.Status = *body.Status
	}
	if body.QuotaLimit != nil {
		existing.QuotaLimit = *body.QuotaLimit
	}
	if body.AllowedModels != nil {
		existing.AllowedModels = cleanStringSlice(body.AllowedModels)
	}
	if body.RPMLimit != nil && *body.RPMLimit > 0 {
		existing.RPMLimit = *body.RPMLimit
	}
	if body.TPMLimit != nil && *body.TPMLimit > 0 {
		existing.TPMLimit = *body.TPMLimit
	}
	if body.MaxInflight != nil && *body.MaxInflight > 0 {
		existing.MaxInflight = *body.MaxInflight
	}
	if body.BudgetPeriod != nil {
		period := domain.NormalizeBudgetPeriod(*body.BudgetPeriod)
		if period == "" {
			domain.ErrInvalidRequest("invalid budget_period (must be none, daily, or monthly)", nil).WriteJSON(w)
			return
		}
		if existing.BudgetPeriod != period {
			existing.BudgetPeriod = period
			existing.BudgetUsedQuota = 0
			existing.BudgetPeriodKey = ""
		}
	}
	if body.BudgetLimitQuota != nil {
		existing.BudgetLimitQuota = max(int64(0), *body.BudgetLimitQuota)
	}
	if body.ClearExpiresAt {
		existing.ExpiresAt = nil
	} else if body.ExpiresAt != nil {
		existing.ExpiresAt = body.ExpiresAt
	}

	if err := h.apiKeyRepo.Update(r.Context(), existing); err != nil {
		writeRepoError(w, err)
		return
	}
	if h.quotaMgr != nil {
		_ = h.quotaMgr.SyncAPIKeyLimit(r.Context(), existing)
	}
	h.cache.InvalidateAPIKey(r.Context(), existing.KeyHash)
	writeJSON(w, http.StatusOK, existing)
}

func (h *Handler) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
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
	if err := h.apiKeyRepo.Delete(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}
	h.cache.InvalidateAPIKey(r.Context(), existing.KeyHash)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

