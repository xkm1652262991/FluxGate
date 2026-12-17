// Package memory provides a thread-safe in-memory implementation of all FluxGate repositories
// for embedded development mode and automated integration testing.
package memory

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

// Store implements TenantRepo, APIKeyRepo, ChannelRepo, and LedgerRepo in memory.
type Store struct {
	mu sync.RWMutex

	nextTenantID  uint64
	nextKeyID     uint64
	nextCredID    uint64
	nextChannelID uint64
	nextAbilityID uint64
	nextLedgerID     uint64
	nextLogID        uint64
	nextPricingID    uint64
	nextAlertRuleID  uint64
	nextAlertEventID uint64

	tenants     map[uint64]*domain.Tenant
	apiKeys     map[uint64]*domain.APIKey
	keyHashes   map[string]uint64
	credentials map[uint64]*domain.ProviderCredential
	channels    map[uint64]*domain.Channel
	abilities   []domain.ChannelAbility
	ledger      []domain.QuotaLedgerEntry
	usageLogs   []domain.UsageLog
	pricings    map[string]*domain.ModelPricing
	alertRules  map[uint64]*domain.AlertRule
	alertEvents []domain.AlertEvent

	seenUsageReqs  map[string]struct{}
	seenLedgerKeys map[string]struct{}
}

// NewStore creates an in-memory Store pre-seeded with the Default Workspace (100 USD = 50,000,000 micro_quota).
func NewStore() *Store {
	now := time.Now().UTC()
	s := &Store{
		nextTenantID:     2,
		nextKeyID:        1,
		nextCredID:       1,
		nextChannelID:    1,
		nextAbilityID:    1,
		nextLedgerID:     2,
		nextLogID:        1,
		nextPricingID:    1,
		nextAlertRuleID:  1,
		nextAlertEventID: 1,
		tenants:          make(map[uint64]*domain.Tenant),
		apiKeys:          make(map[uint64]*domain.APIKey),
		keyHashes:        make(map[string]uint64),
		credentials:      make(map[uint64]*domain.ProviderCredential),
		channels:         make(map[uint64]*domain.Channel),
		pricings:         make(map[string]*domain.ModelPricing),
		alertRules:       make(map[uint64]*domain.AlertRule),
		seenUsageReqs:    make(map[string]struct{}),
		seenLedgerKeys:   make(map[string]struct{}),
	}

	for _, mp := range domain.Stage8SeedPricings() {
		cp := mp
		if mp.Capabilities != nil {
			cp.Capabilities = slices.Clone(mp.Capabilities)
		}
		cp.ID = s.nextPricingID
		s.nextPricingID++
		s.pricings[strings.ToLower(cp.Model)] = &cp
	}

	for _, ar := range domain.DefaultAlertRules() {
		cp := ar
		if cp.ID >= s.nextAlertRuleID {
			s.nextAlertRuleID = cp.ID + 1
		}
		s.alertRules[cp.ID] = &cp
	}

	s.tenants[1] = &domain.Tenant{
		ID:               1,
		Name:             "Default Workspace",
		TierGroup:        "default",
		Status:           domain.TenantStatusEnabled,
		TotalQuota:       100 * domain.MicroQuotaPerUSD,
		UsedQuota:        0,
		RPMLimit:         600,
		TPMLimit:         500000,
		MaxInflight:      50,
		BudgetPeriod:     domain.BudgetPeriodNone,
		BudgetLimitQuota: 0,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	const seedReqID = "00000000-0000-7000-8000-000000000001"
	s.ledger = append(s.ledger, domain.QuotaLedgerEntry{
		ID:         1,
		RequestID:  seedReqID,
		TenantID:   1,
		APIKeyID:   0,
		EventType:  domain.LedgerEventGrant,
		DeltaQuota: 100 * domain.MicroQuotaPerUSD,
		CreatedAt:  now,
	})
	s.seenLedgerKeys[ledgerIdemKey(seedReqID, domain.LedgerEventGrant)] = struct{}{}
	return s
}

func ledgerIdemKey(reqID string, eventType int8) string {
	return fmt.Sprintf("%s:%d", reqID, eventType)
}

func cloneTenant(t *domain.Tenant) *domain.Tenant {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func cloneAPIKey(k *domain.APIKey) *domain.APIKey {
	if k == nil {
		return nil
	}
	cp := *k
	cp.CanReveal = strings.TrimSpace(cp.KeyCipher) != ""
	if k.AllowedModels != nil {
		cp.AllowedModels = slices.Clone(k.AllowedModels)
	}
	if k.ExpiresAt != nil {
		exp := *k.ExpiresAt
		cp.ExpiresAt = &exp
	}
	return &cp
}

func cloneChannel(ch *domain.Channel) *domain.Channel {
	if ch == nil {
		return nil
	}
	cp := *ch
	if ch.Models != nil {
		cp.Models = slices.Clone(ch.Models)
	}
	if ch.TierGroups != nil {
		cp.TierGroups = slices.Clone(ch.TierGroups)
	}
	if ch.ModelMapping != nil {
		cp.ModelMapping = make(map[string]string, len(ch.ModelMapping))
		for k, v := range ch.ModelMapping {
			cp.ModelMapping[k] = v
		}
	}
	if ch.ExtraHeaders != nil {
		cp.ExtraHeaders = make(map[string]string, len(ch.ExtraHeaders))
		for k, v := range ch.ExtraHeaders {
			cp.ExtraHeaders[k] = v
		}
	}
	return &cp
}

// --- TenantRepo ---

func (s *Store) GetByID(_ context.Context, id uint64) (*domain.Tenant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tenants[id]
	if !ok {
		return nil, nil
	}
	return cloneTenant(t), nil
}

func (s *Store) List(_ context.Context) ([]domain.Tenant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Tenant, 0, len(s.tenants))
	for _, t := range s.tenants {
		out = append(out, *cloneTenant(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) Create(_ context.Context, t *domain.Tenant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	cp := cloneTenant(t)
	cp.ID = s.nextTenantID
	s.nextTenantID++
	if cp.TierGroup == "" {
		cp.TierGroup = "default"
	}
	if cp.Status == 0 {
		cp.Status = domain.TenantStatusEnabled
	}
	if cp.RPMLimit <= 0 {
		cp.RPMLimit = 600
	}
	if cp.TPMLimit <= 0 {
		cp.TPMLimit = 500000
	}
	if cp.MaxInflight <= 0 {
		cp.MaxInflight = 50
	}
	if p := domain.NormalizeBudgetPeriod(cp.BudgetPeriod); p != "" {
		cp.BudgetPeriod = p
	} else {
		cp.BudgetPeriod = domain.BudgetPeriodNone
	}
	if cp.BudgetLimitQuota < 0 {
		cp.BudgetLimitQuota = 0
	}
	if cp.BudgetPeriod == domain.BudgetPeriodNone {
		cp.BudgetUsedQuota = 0
		cp.BudgetPeriodKey = ""
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	s.tenants[cp.ID] = cp

	if cp.TotalQuota > 0 {
		reqID := fmt.Sprintf("tenant-init-%d", cp.ID)
		s.ledger = append(s.ledger, domain.QuotaLedgerEntry{
			ID:         s.nextLedgerID,
			RequestID:  reqID,
			TenantID:   cp.ID,
			EventType:  domain.LedgerEventGrant,
			DeltaQuota: cp.TotalQuota,
			CreatedAt:  now,
		})
		s.nextLedgerID++
		s.seenLedgerKeys[ledgerIdemKey(reqID, domain.LedgerEventGrant)] = struct{}{}
	}
	*t = *cloneTenant(cp)
	return nil
}

func (s *Store) Update(_ context.Context, t *domain.Tenant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.tenants[t.ID]
	if !ok {
		return domain.ErrNotFound("tenant not found")
	}
	if t.Name != "" {
		cur.Name = t.Name
	}
	if t.TierGroup != "" {
		cur.TierGroup = t.TierGroup
	}
	if t.Status != 0 {
		cur.Status = t.Status
	}
	if t.RPMLimit > 0 {
		cur.RPMLimit = t.RPMLimit
	}
	if t.TPMLimit > 0 {
		cur.TPMLimit = t.TPMLimit
	}
	if t.MaxInflight > 0 {
		cur.MaxInflight = t.MaxInflight
	}
	if p := domain.NormalizeBudgetPeriod(t.BudgetPeriod); t.BudgetPeriod != "" && p != "" {
		if cur.BudgetPeriod != p {
			cur.BudgetPeriod = p
			cur.BudgetUsedQuota = 0
			cur.BudgetPeriodKey = ""
		}
	}
	if t.BudgetLimitQuota >= 0 {
		cur.BudgetLimitQuota = t.BudgetLimitQuota
	}
	cur.UpdatedAt = time.Now().UTC()
	*t = *cloneTenant(cur)
	return nil
}

func (s *Store) GrantQuota(_ context.Context, tenantID uint64, requestID string, deltaQuota int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.tenants[tenantID]
	if !ok {
		return domain.ErrNotFound("tenant not found")
	}
	idem := ledgerIdemKey(requestID, domain.LedgerEventGrant)
	if _, exists := s.seenLedgerKeys[idem]; exists {
		return nil
	}
	now := time.Now().UTC()
	cur.TotalQuota += deltaQuota
	cur.UpdatedAt = now
	s.ledger = append(s.ledger, domain.QuotaLedgerEntry{
		ID:         s.nextLedgerID,
		RequestID:  requestID,
		TenantID:   tenantID,
		EventType:  domain.LedgerEventGrant,
		DeltaQuota: deltaQuota,
		CreatedAt:  now,
	})
	s.nextLedgerID++
	s.seenLedgerKeys[idem] = struct{}{}
	return nil
}

// --- APIKeyRepo ---

func (s *Store) GetByHash(_ context.Context, keyHash string) (*domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.keyHashes[keyHash]
	if !ok {
		return nil, nil
	}
	return cloneAPIKey(s.apiKeys[id]), nil
}

func (s *Store) getAPIKeyByIDLocked(id uint64) (*domain.APIKey, bool) {
	k, ok := s.apiKeys[id]
	return k, ok
}

// GetKeyByID satisfies APIKeyRepo.GetByID; implemented via explicit wrapper type or Store methods.
// Note: TenantRepo.GetByID and ChannelRepo.GetByID share the method name GetByID,
// so Store exposes TenantRepo(), APIKeyRepo(), ChannelRepo(), LedgerRepo() views cleanly.

type tenantRepoView struct{ s *Store }
type apiKeyRepoView struct{ s *Store }
type credentialRepoView struct{ s *Store }
type channelRepoView struct{ s *Store }
type ledgerRepoView struct{ s *Store }
type pricingRepoView struct{ s *Store }
type alertRepoView struct{ s *Store }

// TenantRepo returns the TenantRepo view over Store.
func (s *Store) TenantRepo() domain.TenantRepo { return tenantRepoView{s: s} }

// APIKeyRepo returns the APIKeyRepo view over Store.
func (s *Store) APIKeyRepo() domain.APIKeyRepo { return apiKeyRepoView{s: s} }

// CredentialRepo returns the CredentialRepo view over Store.
func (s *Store) CredentialRepo() domain.CredentialRepo { return credentialRepoView{s: s} }

// ChannelRepo returns the ChannelRepo view over Store.
func (s *Store) ChannelRepo() domain.ChannelRepo { return channelRepoView{s: s} }

// LedgerRepo returns the LedgerRepo view over Store.
func (s *Store) LedgerRepo() domain.LedgerRepo { return ledgerRepoView{s: s} }

// PricingRepo returns the ModelPricingRepo view over Store.
func (s *Store) PricingRepo() domain.ModelPricingRepo { return pricingRepoView{s: s} }

// AlertRepo returns the AlertRepo view over Store.
func (s *Store) AlertRepo() domain.AlertRepo { return alertRepoView{s: s} }

func (v tenantRepoView) GetByID(ctx context.Context, id uint64) (*domain.Tenant, error) {
	return v.s.GetByID(ctx, id)
}
func (v tenantRepoView) List(ctx context.Context) ([]domain.Tenant, error) {
	return v.s.List(ctx)
}
func (v tenantRepoView) Create(ctx context.Context, t *domain.Tenant) error {
	return v.s.Create(ctx, t)
}
func (v tenantRepoView) Update(ctx context.Context, t *domain.Tenant) error {
	return v.s.Update(ctx, t)
}
func (v tenantRepoView) GrantQuota(ctx context.Context, tenantID uint64, requestID string, deltaQuota int64) error {
	return v.s.GrantQuota(ctx, tenantID, requestID, deltaQuota)
}

func (v apiKeyRepoView) GetByID(_ context.Context, id uint64) (*domain.APIKey, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	k, ok := v.s.getAPIKeyByIDLocked(id)
	if !ok {
		return nil, nil
	}
	return cloneAPIKey(k), nil
}

func (v apiKeyRepoView) GetByHash(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	return v.s.GetByHash(ctx, keyHash)
}

func (v apiKeyRepoView) List(_ context.Context, tenantID uint64) ([]domain.APIKey, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.APIKey, 0, len(v.s.apiKeys))
	for _, k := range v.s.apiKeys {
		if tenantID > 0 && k.TenantID != tenantID {
			continue
		}
		out = append(out, *cloneAPIKey(k))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (v apiKeyRepoView) Create(_ context.Context, k *domain.APIKey) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if _, ok := v.s.tenants[k.TenantID]; !ok {
		return domain.ErrNotFound("tenant not found")
	}
	if _, dup := v.s.keyHashes[k.KeyHash]; dup {
		return domain.ErrInvalidRequest("duplicate api key hash", nil)
	}
	now := time.Now().UTC()
	cp := cloneAPIKey(k)
	cp.ID = v.s.nextKeyID
	v.s.nextKeyID++
	if cp.Status == 0 {
		cp.Status = domain.APIKeyStatusEnabled
	}
	if cp.RPMLimit <= 0 {
		cp.RPMLimit = 120
	}
	if cp.TPMLimit <= 0 {
		cp.TPMLimit = 100000
	}
	if cp.MaxInflight <= 0 {
		cp.MaxInflight = 20
	}
	if p := domain.NormalizeBudgetPeriod(cp.BudgetPeriod); p != "" {
		cp.BudgetPeriod = p
	} else {
		cp.BudgetPeriod = domain.BudgetPeriodNone
	}
	if cp.BudgetLimitQuota < 0 {
		cp.BudgetLimitQuota = 0
	}
	if cp.BudgetPeriod == domain.BudgetPeriodNone {
		cp.BudgetUsedQuota = 0
		cp.BudgetPeriodKey = ""
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	v.s.apiKeys[cp.ID] = cp
	v.s.keyHashes[cp.KeyHash] = cp.ID
	*k = *cloneAPIKey(cp)
	return nil
}

func (v apiKeyRepoView) Update(_ context.Context, k *domain.APIKey) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.apiKeys[k.ID]
	if !ok {
		return domain.ErrNotFound("api key not found")
	}
	if k.Name != "" {
		cur.Name = k.Name
	}
	if k.KeyHash != "" && k.KeyHash != cur.KeyHash {
		delete(v.s.keyHashes, cur.KeyHash)
		cur.KeyPrefix = k.KeyPrefix
		cur.KeyHash = k.KeyHash
		cur.KeyCipher = k.KeyCipher
		v.s.keyHashes[cur.KeyHash] = cur.ID
	} else if k.KeyCipher != "" {
		cur.KeyCipher = k.KeyCipher
	}
	if k.Status != 0 {
		cur.Status = k.Status
	}
	if k.QuotaLimit != 0 {
		cur.QuotaLimit = k.QuotaLimit
	}
	if k.AllowedModels != nil {
		cur.AllowedModels = slices.Clone(k.AllowedModels)
	}
	if k.RPMLimit > 0 {
		cur.RPMLimit = k.RPMLimit
	}
	if k.TPMLimit > 0 {
		cur.TPMLimit = k.TPMLimit
	}
	if k.MaxInflight > 0 {
		cur.MaxInflight = k.MaxInflight
	}
	if p := domain.NormalizeBudgetPeriod(k.BudgetPeriod); k.BudgetPeriod != "" && p != "" {
		if cur.BudgetPeriod != p {
			cur.BudgetPeriod = p
			cur.BudgetUsedQuota = 0
			cur.BudgetPeriodKey = ""
		}
	}
	if k.BudgetLimitQuota >= 0 {
		cur.BudgetLimitQuota = k.BudgetLimitQuota
	}
	if k.ExpiresAt != nil {
		exp := *k.ExpiresAt
		cur.ExpiresAt = &exp
	} else {
		cur.ExpiresAt = nil
	}
	cur.UpdatedAt = time.Now().UTC()
	*k = *cloneAPIKey(cur)
	return nil
}

func (v apiKeyRepoView) Delete(_ context.Context, id uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.apiKeys[id]
	if !ok {
		return domain.ErrNotFound("api key not found")
	}
	delete(v.s.keyHashes, cur.KeyHash)
	delete(v.s.apiKeys, id)
	return nil
}

// --- ChannelRepo ---

func (s *Store) rebuildAbilitiesLocked() {
	s.abilities = s.abilities[:0]
	for _, ch := range s.channels {
		groups := ch.TierGroups
		if len(groups) == 0 {
			groups = []string{"default"}
		}
		seen := make(map[string]struct{})
		enabled := ch.Status == domain.ChannelStatusEnabled
		for _, g := range groups {
			for _, m := range ch.Models {
				key := g + "\x00" + m
				if _, ok := seen[key]; ok {
					continue
				}
				seen[key] = struct{}{}
				s.abilities = append(s.abilities, domain.ChannelAbility{
					ID:        s.nextAbilityID,
					TierGroup: g,
					Model:     m,
					ChannelID: ch.ID,
					Enabled:   enabled,
					Priority:  ch.Priority,
					Weight:    ch.Weight,
				})
				s.nextAbilityID++
			}
		}
	}
	sort.Slice(s.abilities, func(i, j int) bool {
		if s.abilities[i].Priority != s.abilities[j].Priority {
			return s.abilities[i].Priority > s.abilities[j].Priority
		}
		return s.abilities[i].ChannelID < s.abilities[j].ChannelID
	})
}

func (v channelRepoView) GetByID(_ context.Context, id uint64) (*domain.Channel, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	ch, ok := v.s.channels[id]
	if !ok {
		return nil, nil
	}
	return v.s.hydrateChannelLocked(ch), nil
}

func (v channelRepoView) List(_ context.Context) ([]domain.Channel, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.Channel, 0, len(v.s.channels))
	for _, ch := range v.s.channels {
		out = append(out, *v.s.hydrateChannelLocked(ch))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (v channelRepoView) ListEnabledAbilities(_ context.Context) ([]domain.ChannelAbility, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.ChannelAbility, 0, len(v.s.abilities))
	for _, ab := range v.s.abilities {
		if ab.Enabled {
			out = append(out, ab)
		}
	}
	return out, nil
}

func (v channelRepoView) Create(_ context.Context, ch *domain.Channel) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	now := time.Now().UTC()
	cp := cloneChannel(ch)
	cp.ID = v.s.nextChannelID
	v.s.nextChannelID++
	cp.Vendor = domain.NormalizeVendor(cp.Vendor, cp.ProviderType)
	if cp.Status == 0 {
		cp.Status = domain.ChannelStatusEnabled
	}
	if cp.Weight <= 0 {
		cp.Weight = 100
	}
	if len(cp.TierGroups) == 0 {
		cp.TierGroups = []string{"default"}
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	v.s.channels[cp.ID] = cp
	v.s.rebuildAbilitiesLocked()
	*ch = *v.s.hydrateChannelLocked(cp)
	return nil
}

func (v channelRepoView) Update(_ context.Context, ch *domain.Channel) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.channels[ch.ID]
	if !ok {
		return domain.ErrNotFound("channel not found")
	}
	if ch.Name != "" {
		cur.Name = ch.Name
	}
	cur.CredentialID = ch.CredentialID
	if ch.ProviderType != "" {
		cur.ProviderType = ch.ProviderType
	}
	if ch.Vendor != "" {
		cur.Vendor = domain.NormalizeVendor(ch.Vendor, cur.ProviderType)
	} else {
		cur.Vendor = domain.NormalizeVendor(cur.Vendor, cur.ProviderType)
	}
	cur.Region = ch.Region
	cur.APIVersion = ch.APIVersion
	if ch.BaseURL != "" {
		cur.BaseURL = ch.BaseURL
	}
	if ch.APIKeyCipher != "" {
		cur.APIKeyCipher = ch.APIKeyCipher
	}
	if ch.Models != nil {
		cur.Models = slices.Clone(ch.Models)
	}
	if ch.ModelMapping != nil {
		cur.ModelMapping = make(map[string]string, len(ch.ModelMapping))
		for k, val := range ch.ModelMapping {
			cur.ModelMapping[k] = val
		}
	}
	if ch.TierGroups != nil {
		cur.TierGroups = slices.Clone(ch.TierGroups)
	}
	cur.Priority = ch.Priority
	if ch.Weight > 0 {
		cur.Weight = ch.Weight
	}
	if ch.Status != 0 {
		cur.Status = ch.Status
	}
	cur.TripReason = ch.TripReason
	cur.UpdatedAt = time.Now().UTC()
	v.s.rebuildAbilitiesLocked()
	*ch = *v.s.hydrateChannelLocked(cur)
	return nil
}

func (v channelRepoView) Delete(_ context.Context, id uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if _, ok := v.s.channels[id]; !ok {
		return domain.ErrNotFound("channel not found")
	}
	delete(v.s.channels, id)
	v.s.rebuildAbilitiesLocked()
	return nil
}

func (v channelRepoView) MarkHardTripped(_ context.Context, channelID uint64, reason string) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.channels[channelID]
	if !ok {
		return nil
	}
	cur.Status = domain.ChannelStatusHardTripped
	cur.TripReason = reason
	cur.UpdatedAt = time.Now().UTC()
	v.s.rebuildAbilitiesLocked()
	return nil
}

func (v channelRepoView) ResetBreaker(_ context.Context, channelID uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.channels[channelID]
	if !ok {
		return domain.ErrNotFound("channel not found")
	}
	cur.Status = domain.ChannelStatusEnabled
	cur.TripReason = ""
	cur.UpdatedAt = time.Now().UTC()
	v.s.rebuildAbilitiesLocked()
	return nil
}

// --- LedgerRepo ---

func (v ledgerRepoView) BatchPersistUsage(_ context.Context, events []domain.UsageSettledEvent) error {
	if len(events) == 0 {
		return nil
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()

	for _, ev := range events {
		createdAt := ev.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		endpoint := ev.Endpoint
		if endpoint == "" {
			endpoint = "/v1/chat/completions"
		}
		if _, exists := v.s.seenUsageReqs[ev.RequestID]; !exists {
			v.s.seenUsageReqs[ev.RequestID] = struct{}{}
			v.s.usageLogs = append(v.s.usageLogs, domain.UsageLog{
				ID:               v.s.nextLogID,
				RequestID:        ev.RequestID,
				TenantID:         ev.TenantID,
				APIKeyID:         ev.APIKeyID,
				Endpoint:         endpoint,
				ChannelID:        ev.ChannelID,
				ProviderType:     ev.ProviderType,
				RequestedModel:   ev.RequestedModel,
				ActualModel:      ev.ActualModel,
				IsStream:         ev.IsStream,
				StatusCode:       ev.StatusCode,
				PromptTokens:     ev.PromptTokens,
				CompletionTokens: ev.CompletionTokens,
				ReservedQuota:    ev.ReservedQuota,
				CostQuota:        ev.CostQuota,
				TTFTMs:           ev.TTFTMs,
				TotalLatencyMs:   ev.TotalLatencyMs,
				RetryCount:       ev.RetryCount,
				FinishStatus:     ev.FinishStatus,
				ErrorCode:        ev.ErrorCode,
				ErrorDetail:      ev.ErrorDetail,
				RequestSummary:   ev.RequestSummary,
				ResponseSummary:  ev.ResponseSummary,
				Attempts:         slices.Clone(ev.Attempts),
				CreatedAt:        createdAt,
			})
			v.s.nextLogID++
		} else if ev.FinishStatus != "reconciled" {
			// Upgrade an earlier zero-cost 'reconciled' orphan placeholder if the real event arrives later.
			for i := len(v.s.usageLogs) - 1; i >= 0; i-- {
				if v.s.usageLogs[i].RequestID == ev.RequestID {
					if v.s.usageLogs[i].FinishStatus == "reconciled" && v.s.usageLogs[i].CostQuota == 0 {
						id := v.s.usageLogs[i].ID
						v.s.usageLogs[i] = domain.UsageLog{
							ID:               id,
							RequestID:        ev.RequestID,
							TenantID:         ev.TenantID,
							APIKeyID:         ev.APIKeyID,
							Endpoint:         endpoint,
							ChannelID:        ev.ChannelID,
							ProviderType:     ev.ProviderType,
							RequestedModel:   ev.RequestedModel,
							ActualModel:      ev.ActualModel,
							IsStream:         ev.IsStream,
							StatusCode:       ev.StatusCode,
							PromptTokens:     ev.PromptTokens,
							CompletionTokens: ev.CompletionTokens,
							ReservedQuota:    ev.ReservedQuota,
							CostQuota:        ev.CostQuota,
							TTFTMs:           ev.TTFTMs,
							TotalLatencyMs:   ev.TotalLatencyMs,
							RetryCount:       ev.RetryCount,
							FinishStatus:     ev.FinishStatus,
							ErrorCode:        ev.ErrorCode,
							ErrorDetail:      ev.ErrorDetail,
							RequestSummary:   ev.RequestSummary,
							ResponseSummary:  ev.ResponseSummary,
							Attempts:         slices.Clone(ev.Attempts),
							CreatedAt:        createdAt,
						}
					}
					break
				}
			}
		}

		idem := ledgerIdemKey(ev.RequestID, domain.LedgerEventConsume)
		if ev.CostQuota > 0 {
			if _, exists := v.s.seenLedgerKeys[idem]; !exists {
				v.s.seenLedgerKeys[idem] = struct{}{}
				createdAt := ev.CreatedAt
				if createdAt.IsZero() {
					createdAt = time.Now().UTC()
				}
				v.s.ledger = append(v.s.ledger, domain.QuotaLedgerEntry{
					ID:               v.s.nextLedgerID,
					RequestID:        ev.RequestID,
					TenantID:         ev.TenantID,
					APIKeyID:         ev.APIKeyID,
					EventType:        domain.LedgerEventConsume,
					DeltaQuota:       -ev.CostQuota,
					PromptTokens:     ev.PromptTokens,
					CompletionTokens: ev.CompletionTokens,
					CreatedAt:        createdAt,
				})
				v.s.nextLedgerID++

				if t, ok := v.s.tenants[ev.TenantID]; ok {
					t.UsedQuota += ev.CostQuota
					if win := domain.BudgetWindowKey(t.BudgetPeriod, createdAt); win != "" {
						if t.BudgetPeriodKey != win {
							t.BudgetPeriodKey = win
							t.BudgetUsedQuota = ev.CostQuota
						} else {
							t.BudgetUsedQuota += ev.CostQuota
						}
					}
					t.UpdatedAt = createdAt
				}
				if k, ok := v.s.apiKeys[ev.APIKeyID]; ok {
					k.UsedQuota += ev.CostQuota
					if win := domain.BudgetWindowKey(k.BudgetPeriod, createdAt); win != "" {
						if k.BudgetPeriodKey != win {
							k.BudgetPeriodKey = win
							k.BudgetUsedQuota = ev.CostQuota
						} else {
							k.BudgetUsedQuota += ev.CostQuota
						}
					}
					k.UpdatedAt = createdAt
				}
			}
		}
	}
	return nil
}

func (v ledgerRepoView) HasUsageLog(_ context.Context, requestID string) (bool, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	_, ok := v.s.seenUsageReqs[requestID]
	return ok, nil
}

func cloneUsageLog(u domain.UsageLog) domain.UsageLog {
	cp := u
	if u.Attempts != nil {
		cp.Attempts = slices.Clone(u.Attempts)
	}
	return cp
}

func (v ledgerRepoView) GetUsageLogByRequestID(_ context.Context, requestID string) (*domain.UsageLog, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	for i := len(v.s.usageLogs) - 1; i >= 0; i-- {
		if v.s.usageLogs[i].RequestID == requestID {
			cp := cloneUsageLog(v.s.usageLogs[i])
			return &cp, nil
		}
	}
	return nil, nil
}

func (v ledgerRepoView) ListUsageLogs(_ context.Context, filter domain.UsageLogFilter) ([]domain.UsageLog, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()

	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	reqNeedle := strings.ToLower(strings.TrimSpace(filter.RequestID))
	modelNeedle := strings.ToLower(strings.TrimSpace(filter.Model))
	statusClass := strings.ToLower(strings.TrimSpace(filter.StatusClass))

	out := make([]domain.UsageLog, 0, min(limit, len(v.s.usageLogs)))
	for i := len(v.s.usageLogs) - 1; i >= 0 && len(out) < limit; i-- {
		row := v.s.usageLogs[i]
		if filter.TenantID > 0 && row.TenantID != filter.TenantID {
			continue
		}
		if filter.ChannelID > 0 && row.ChannelID != filter.ChannelID {
			continue
		}
		if reqNeedle != "" && !strings.Contains(strings.ToLower(row.RequestID), reqNeedle) {
			continue
		}
		if modelNeedle != "" && !strings.Contains(strings.ToLower(row.RequestedModel), modelNeedle) {
			continue
		}
		switch statusClass {
		case "error":
			if row.StatusCode < 400 && row.FinishStatus == "ok" {
				continue
			}
		case "slow":
			if row.TTFTMs < 2000 && row.TotalLatencyMs < 5000 {
				continue
			}
		case "retried":
			if row.RetryCount <= 0 {
				continue
			}
		}
		out = append(out, cloneUsageLog(row))
	}
	return out, nil
}

func (v ledgerRepoView) ListLedgerEntries(_ context.Context, tenantID uint64, limit int) ([]domain.QuotaLedgerEntry, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()

	if limit <= 0 || limit > 500 {
		limit = 50
	}
	out := make([]domain.QuotaLedgerEntry, 0, min(limit, len(v.s.ledger)))
	for i := len(v.s.ledger) - 1; i >= 0 && len(out) < limit; i-- {
		row := v.s.ledger[i]
		if tenantID > 0 && row.TenantID != tenantID {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (v ledgerRepoView) AggregateOverview(_ context.Context, since time.Time) (*domain.MetricsOverview, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()

	samples := make([]domain.MetricSample, 0, len(v.s.usageLogs))
	for _, row := range v.s.usageLogs {
		if !since.IsZero() && row.CreatedAt.Before(since) {
			continue
		}
		samples = append(samples, domain.MetricSample{
			ChannelID:        row.ChannelID,
			ProviderType:     row.ProviderType,
			StatusCode:       row.StatusCode,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			CostQuota:        row.CostQuota,
			TTFTMs:           row.TTFTMs,
			CreatedAt:        row.CreatedAt,
		})
	}
	return domain.ComputeMetricsOverview(samples, since), nil
}

// --- ModelPricingRepo ---

func (v pricingRepoView) List(_ context.Context) ([]domain.ModelPricing, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.ModelPricing, 0, len(v.s.pricings))
	for _, p := range v.s.pricings {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (v pricingRepoView) GetByModel(_ context.Context, model string) (*domain.ModelPricing, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	p, ok := v.s.pricings[strings.ToLower(strings.TrimSpace(model))]
	if !ok {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (v pricingRepoView) Upsert(_ context.Context, p *domain.ModelPricing) error {
	key := strings.ToLower(strings.TrimSpace(p.Model))
	if key == "" {
		return domain.ErrInvalidRequest("model is required", nil)
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	now := time.Now().UTC()
	modelType := strings.ToLower(strings.TrimSpace(p.ModelType))
	if modelType == "" {
		modelType = "chat"
	}
	status := p.Status
	if status == 0 {
		status = 1
	}
	if cur, exists := v.s.pricings[key]; exists {
		cur.ModelType = modelType
		if strings.TrimSpace(p.DisplayName) != "" {
			cur.DisplayName = strings.TrimSpace(p.DisplayName)
		}
		if strings.TrimSpace(p.ProviderOwner) != "" {
			cur.ProviderOwner = strings.TrimSpace(p.ProviderOwner)
		}
		if p.ContextWindow > 0 {
			cur.ContextWindow = p.ContextWindow
		}
		if len(p.Capabilities) > 0 {
			cur.Capabilities = slices.Clone(p.Capabilities)
		}
		if strings.TrimSpace(p.Description) != "" {
			cur.Description = strings.TrimSpace(p.Description)
		}
		cur.InputMicroPer1K = p.InputMicroPer1K
		cur.OutputMicroPer1K = p.OutputMicroPer1K
		cur.CachedInputMicro1K = p.CachedInputMicro1K
		cur.PerCallMicro = p.PerCallMicro
		cur.Status = status
		cur.UpdatedAt = now
		domain.ApplyCatalogMetadataDefaults(cur)
		*p = *cur
		if cur.Capabilities != nil {
			p.Capabilities = slices.Clone(cur.Capabilities)
		}
		return nil
	}
	cp := *p
	if p.Capabilities != nil {
		cp.Capabilities = slices.Clone(p.Capabilities)
	}
	cp.ID = v.s.nextPricingID
	v.s.nextPricingID++
	cp.Model = key
	cp.ModelType = modelType
	cp.DisplayName = strings.TrimSpace(p.DisplayName)
	cp.ProviderOwner = strings.TrimSpace(p.ProviderOwner)
	cp.Description = strings.TrimSpace(p.Description)
	cp.Status = status
	cp.UpdatedAt = now
	domain.ApplyCatalogMetadataDefaults(&cp)
	v.s.pricings[key] = &cp
	*p = cp
	if cp.Capabilities != nil {
		p.Capabilities = slices.Clone(cp.Capabilities)
	}
	return nil
}

func (v pricingRepoView) Delete(_ context.Context, id uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	for k, p := range v.s.pricings {
		if p.ID == id {
			delete(v.s.pricings, k)
			return nil
		}
	}
	return domain.ErrNotFound("model pricing not found")
}

// --- AlertRepo ---

func (v alertRepoView) ListRules(_ context.Context) ([]domain.AlertRule, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.AlertRule, 0, len(v.s.alertRules))
	for _, r := range v.s.alertRules {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (v alertRepoView) GetRuleByID(_ context.Context, id uint64) (*domain.AlertRule, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	r, ok := v.s.alertRules[id]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (v alertRepoView) SaveRule(_ context.Context, r *domain.AlertRule) error {
	if r == nil || strings.TrimSpace(r.Name) == "" {
		return domain.ErrInvalidRequest("alert rule name is required", nil)
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	now := time.Now().UTC()
	if r.ID > 0 {
		if cur, ok := v.s.alertRules[r.ID]; ok {
			cur.Name = strings.TrimSpace(r.Name)
			cur.RuleType = strings.TrimSpace(r.RuleType)
			cur.ThresholdValue = r.ThresholdValue
			cur.CooldownSec = r.CooldownSec
			cur.WebhookType = strings.TrimSpace(r.WebhookType)
			cur.WebhookURL = strings.TrimSpace(r.WebhookURL)
			cur.Enabled = r.Enabled
			cur.UpdatedAt = now
			*r = *cur
			return nil
		}
	}
	cp := *r
	cp.ID = v.s.nextAlertRuleID
	v.s.nextAlertRuleID++
	cp.Name = strings.TrimSpace(r.Name)
	cp.RuleType = strings.TrimSpace(r.RuleType)
	cp.WebhookType = strings.TrimSpace(r.WebhookType)
	cp.WebhookURL = strings.TrimSpace(r.WebhookURL)
	if cp.CooldownSec <= 0 {
		cp.CooldownSec = 300
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	v.s.alertRules[cp.ID] = &cp
	*r = cp
	return nil
}

func (v alertRepoView) DeleteRule(_ context.Context, id uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if _, ok := v.s.alertRules[id]; !ok {
		return domain.ErrNotFound("alert rule not found")
	}
	delete(v.s.alertRules, id)
	return nil
}

func (v alertRepoView) CreateEvent(_ context.Context, ev *domain.AlertEvent) error {
	if ev == nil {
		return nil
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cp := *ev
	cp.ID = v.s.nextAlertEventID
	v.s.nextAlertEventID++
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	v.s.alertEvents = append(v.s.alertEvents, cp)
	if len(v.s.alertEvents) > 1000 {
		v.s.alertEvents = v.s.alertEvents[len(v.s.alertEvents)-1000:]
	}
	*ev = cp
	return nil
}

func (v alertRepoView) ListEvents(_ context.Context, limit int) ([]domain.AlertEvent, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := make([]domain.AlertEvent, 0, min(limit, len(v.s.alertEvents)))
	for i := len(v.s.alertEvents) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, v.s.alertEvents[i])
	}
	return out, nil
}
