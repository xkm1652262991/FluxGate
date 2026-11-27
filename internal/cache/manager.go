// Package cache implements multi-level caching (L1 in-memory + L2 Redis) with singleflight
// request coalescing and Redis Pub/Sub cross-node invalidation.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/xukunming/fluxgate/internal/domain"
)

const (
	l1TTL             = 60 * time.Second
	l2TTL             = 5 * time.Minute
	negativeTTL       = 15 * time.Second
	negativeSentinel  = "__NULL__"
	invalidateChannel = "fg:pubsub:invalidate"
)

type l1Entry[T any] struct {
	val       T
	notFound  bool
	expiresAt time.Time
}

type invalidationMsg struct {
	Kind   string `json:"kind"`   // apikey | tenant | routes | pricings
	Target string `json:"target"` // keyHash or tenantID
}

type pricingSnapshot struct {
	builtAt  time.Time
	byModel  map[string]domain.ModelPricing
	allItems []domain.ModelPricing
}

// RoutingSnapshot holds an immutable, zero-lock view of enabled channel routes.
type RoutingSnapshot struct {
	BuiltAt       time.Time
	Routes        map[string]map[string][]*domain.Channel // tierGroup -> model -> channels (Priority DESC)
	ChannelByID   map[uint64]*domain.Channel
	ModelsByGroup map[string][]string
}

// LookupChannels returns candidate channels for (tierGroup, model).
func (s *RoutingSnapshot) LookupChannels(tierGroup, model string) []*domain.Channel {
	if s == nil {
		return nil
	}
	byModel, ok := s.Routes[tierGroup]
	if !ok {
		return nil
	}
	return byModel[model]
}

// ModelsForGroup returns sorted model IDs open to tierGroup.
func (s *RoutingSnapshot) ModelsForGroup(tierGroup string) []string {
	if s == nil {
		return nil
	}
	return slices.Clone(s.ModelsByGroup[tierGroup])
}

// Manager coordinates L1 memory cache, L2 Redis cache, singleflight deduplication,
// and Pub/Sub invalidation across FluxGate nodes.
type Manager struct {
	rdb         *redis.Client
	tenantRepo  domain.TenantRepo
	apiKeyRepo  domain.APIKeyRepo
	channelRepo domain.ChannelRepo
	pricingRepo domain.ModelPricingRepo
	log         *slog.Logger

	sf singleflight.Group

	keyMu    sync.RWMutex
	keyL1    map[string]l1Entry[*domain.APIKey]
	tenantMu sync.RWMutex
	tenantL1 map[uint64]l1Entry[*domain.Tenant]

	snapshot    atomic.Pointer[RoutingSnapshot]
	pricingSnap atomic.Pointer[pricingSnapshot]
}

// SetPricingRepo attaches an optional ModelPricingRepo for dynamic L1+PubSub pricing lookups.
func (m *Manager) SetPricingRepo(repo domain.ModelPricingRepo) {
	m.pricingRepo = repo
	m.pricingSnap.Store(nil)
}

// NewManager constructs a multi-level cache Manager.
func NewManager(
	rdb *redis.Client,
	tenantRepo domain.TenantRepo,
	apiKeyRepo domain.APIKeyRepo,
	channelRepo domain.ChannelRepo,
	log *slog.Logger,
) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{
		rdb:         rdb,
		tenantRepo:  tenantRepo,
		apiKeyRepo:  apiKeyRepo,
		channelRepo: channelRepo,
		log:         log,
		keyL1:       make(map[string]l1Entry[*domain.APIKey]),
		tenantL1:    make(map[uint64]l1Entry[*domain.Tenant]),
	}
}

func apiKeyRedisKey(keyHash string) string {
	return "fg:cache:apikey:" + keyHash
}

func tenantRedisKey(id uint64) string {
	return fmt.Sprintf("fg:cache:tenant:%d", id)
}

// StartSubscriber subscribes to Redis Pub/Sub invalidation broadcasts and spawns a
// background listener that evicts local L1 caches until ctx is canceled.
func (m *Manager) StartSubscriber(ctx context.Context) error {
	if m.rdb == nil {
		return nil
	}
	pubsub := m.rdb.Subscribe(ctx, invalidateChannel)
	// Wait for initial subscribe handshake so callers avoid startup races.
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return fmt.Errorf("subscribe %s: %w", invalidateChannel, err)
	}

	ch := pubsub.Channel()
	go func() {
		defer func() { _ = pubsub.Close() }()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				m.handleInvalidationPayload(msg.Payload)
			}
		}
	}()
	return nil
}

func (m *Manager) handleInvalidationPayload(payload string) {
	var ev invalidationMsg
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		m.log.Warn("invalid cache invalidation payload", slog.String("payload", payload), slog.Any("err", err))
		return
	}
	switch ev.Kind {
	case "apikey":
		m.keyMu.Lock()
		delete(m.keyL1, ev.Target)
		m.keyMu.Unlock()
	case "tenant":
		if tid, err := strconv.ParseUint(ev.Target, 10, 64); err == nil {
			m.tenantMu.Lock()
			delete(m.tenantL1, tid)
			m.tenantMu.Unlock()
		}
	case "routes":
		m.snapshot.Store(nil)
	case "pricings":
		m.pricingSnap.Store(nil)
	}
}

// GetAPIKeyByHash retrieves an API key using L1 -> singleflight -> L2 Redis -> APIKeyRepo.
func (m *Manager) GetAPIKeyByHash(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	now := time.Now()
	m.keyMu.RLock()
	if entry, ok := m.keyL1[keyHash]; ok && now.Before(entry.expiresAt) {
		m.keyMu.RUnlock()
		if entry.notFound {
			return nil, nil
		}
		cp := *entry.val
		cp.AllowedModels = slices.Clone(entry.val.AllowedModels)
		return &cp, nil
	}
	m.keyMu.RUnlock()

	v, err, _ := m.sf.Do("apikey:"+keyHash, func() (any, error) {
		if m.rdb != nil {
			raw, err := m.rdb.Get(ctx, apiKeyRedisKey(keyHash)).Result()
			if err == nil {
				if raw == negativeSentinel {
					m.setKeyL1Negative(keyHash)
					return (*domain.APIKey)(nil), nil
				}
				var k domain.APIKey
				if uErr := json.Unmarshal([]byte(raw), &k); uErr == nil {
					k.KeyHash = keyHash
					m.setKeyL1(keyHash, &k)
					return &k, nil
				}
			} else if !errors.Is(err, redis.Nil) {
				m.log.Warn("redis get apikey error; falling back to repo", slog.Any("err", err))
			}
		}

		k, err := m.apiKeyRepo.GetByHash(ctx, keyHash)
		if err != nil {
			return nil, err
		}
		if k == nil {
			m.setKeyL1Negative(keyHash)
			if m.rdb != nil {
				_ = m.rdb.Set(ctx, apiKeyRedisKey(keyHash), negativeSentinel, negativeTTL).Err()
			}
			return (*domain.APIKey)(nil), nil
		}
		m.setKeyL1(keyHash, k)
		if m.rdb != nil {
			if b, mErr := json.Marshal(k); mErr == nil {
				_ = m.rdb.Set(ctx, apiKeyRedisKey(keyHash), b, l2TTL).Err()
			}
		}
		return k, nil
	})
	if err != nil {
		return nil, err
	}
	res := v.(*domain.APIKey)
	if res == nil {
		return nil, nil
	}
	cp := *res
	cp.AllowedModels = slices.Clone(res.AllowedModels)
	return &cp, nil
}

func (m *Manager) setKeyL1(keyHash string, k *domain.APIKey) {
	cp := *k
	cp.AllowedModels = slices.Clone(k.AllowedModels)
	m.keyMu.Lock()
	m.keyL1[keyHash] = l1Entry[*domain.APIKey]{
		val:       &cp,
		expiresAt: time.Now().Add(l1TTL),
	}
	m.keyMu.Unlock()
}

func (m *Manager) setKeyL1Negative(keyHash string) {
	m.keyMu.Lock()
	m.keyL1[keyHash] = l1Entry[*domain.APIKey]{
		notFound:  true,
		expiresAt: time.Now().Add(negativeTTL),
	}
	m.keyMu.Unlock()
}

// GetTenantByID retrieves a Tenant using L1 -> singleflight -> L2 Redis -> TenantRepo.
func (m *Manager) GetTenantByID(ctx context.Context, tenantID uint64) (*domain.Tenant, error) {
	now := time.Now()
	m.tenantMu.RLock()
	if entry, ok := m.tenantL1[tenantID]; ok && now.Before(entry.expiresAt) {
		m.tenantMu.RUnlock()
		if entry.notFound {
			return nil, nil
		}
		cp := *entry.val
		return &cp, nil
	}
	m.tenantMu.RUnlock()

	v, err, _ := m.sf.Do(fmt.Sprintf("tenant:%d", tenantID), func() (any, error) {
		if m.rdb != nil {
			raw, err := m.rdb.Get(ctx, tenantRedisKey(tenantID)).Result()
			if err == nil {
				if raw == negativeSentinel {
					m.setTenantL1Negative(tenantID)
					return (*domain.Tenant)(nil), nil
				}
				var t domain.Tenant
				if uErr := json.Unmarshal([]byte(raw), &t); uErr == nil {
					m.setTenantL1(tenantID, &t)
					return &t, nil
				}
			} else if !errors.Is(err, redis.Nil) {
				m.log.Warn("redis get tenant error; falling back to repo", slog.Any("err", err))
			}
		}

		t, err := m.tenantRepo.GetByID(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			m.setTenantL1Negative(tenantID)
			if m.rdb != nil {
				_ = m.rdb.Set(ctx, tenantRedisKey(tenantID), negativeSentinel, negativeTTL).Err()
			}
			return (*domain.Tenant)(nil), nil
		}
		m.setTenantL1(tenantID, t)
		if m.rdb != nil {
			if b, mErr := json.Marshal(t); mErr == nil {
				_ = m.rdb.Set(ctx, tenantRedisKey(tenantID), b, l2TTL).Err()
			}
		}
		return t, nil
	})
	if err != nil {
		return nil, err
	}
	res := v.(*domain.Tenant)
	if res == nil {
		return nil, nil
	}
	cp := *res
	return &cp, nil
}

func (m *Manager) setTenantL1(tenantID uint64, t *domain.Tenant) {
	cp := *t
	m.tenantMu.Lock()
	m.tenantL1[tenantID] = l1Entry[*domain.Tenant]{
		val:       &cp,
		expiresAt: time.Now().Add(l1TTL),
	}
	m.tenantMu.Unlock()
}

func (m *Manager) setTenantL1Negative(tenantID uint64) {
	m.tenantMu.Lock()
	m.tenantL1[tenantID] = l1Entry[*domain.Tenant]{
		notFound:  true,
		expiresAt: time.Now().Add(negativeTTL),
	}
	m.tenantMu.Unlock()
}

// GetRoutingSnapshot returns a fresh atomic RoutingSnapshot, rebuilding via singleflight when expired or invalidated.
func (m *Manager) GetRoutingSnapshot(ctx context.Context) (*RoutingSnapshot, error) {
	snap := m.snapshot.Load()
	if snap != nil && time.Since(snap.BuiltAt) < l1TTL {
		return snap, nil
	}

	v, err, _ := m.sf.Do("routing_snapshot", func() (any, error) {
		if cur := m.snapshot.Load(); cur != nil && time.Since(cur.BuiltAt) < l1TTL {
			return cur, nil
		}
		channels, err := m.channelRepo.List(ctx)
		if err != nil {
			return nil, err
		}
		abilities, err := m.channelRepo.ListEnabledAbilities(ctx)
		if err != nil {
			return nil, err
		}

		chByID := make(map[uint64]*domain.Channel, len(channels))
		for i := range channels {
			ch := channels[i]
			chByID[ch.ID] = &ch
		}

		routes := make(map[string]map[string][]*domain.Channel)
		modelSets := make(map[string]map[string]struct{})

		for _, ab := range abilities {
			if !ab.Enabled {
				continue
			}
			ch, ok := chByID[ab.ChannelID]
			if !ok || ch.Status != domain.ChannelStatusEnabled {
				continue
			}
			if _, ok := routes[ab.TierGroup]; !ok {
				routes[ab.TierGroup] = make(map[string][]*domain.Channel)
				modelSets[ab.TierGroup] = make(map[string]struct{})
			}
			routes[ab.TierGroup][ab.Model] = append(routes[ab.TierGroup][ab.Model], ch)
			modelSets[ab.TierGroup][ab.Model] = struct{}{}
		}

		modelsByGroup := make(map[string][]string, len(modelSets))
		for grp, set := range modelSets {
			models := make([]string, 0, len(set))
			for mdl := range set {
				models = append(models, mdl)
			}
			sort.Strings(models)
			modelsByGroup[grp] = models
		}

		for _, byModel := range routes {
			for mdl, list := range byModel {
				sort.Slice(list, func(i, j int) bool {
					if list[i].Priority != list[j].Priority {
						return list[i].Priority > list[j].Priority
					}
					return list[i].ID < list[j].ID
				})
				byModel[mdl] = list
			}
		}

		built := &RoutingSnapshot{
			BuiltAt:       time.Now(),
			Routes:        routes,
			ChannelByID:   chByID,
			ModelsByGroup: modelsByGroup,
		}
		m.snapshot.Store(built)
		return built, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*RoutingSnapshot), nil
}

// InvalidateAPIKey evicts the API key from L1 and L2 Redis and notifies peer nodes via Pub/Sub.
func (m *Manager) InvalidateAPIKey(ctx context.Context, keyHash string) {
	m.keyMu.Lock()
	delete(m.keyL1, keyHash)
	m.keyMu.Unlock()
	if m.rdb != nil {
		_ = m.rdb.Del(ctx, apiKeyRedisKey(keyHash)).Err()
		m.publishInvalidation(ctx, invalidationMsg{Kind: "apikey", Target: keyHash})
	}
}

// InvalidateTenant evicts the Tenant from L1 and L2 Redis and notifies peer nodes via Pub/Sub.
func (m *Manager) InvalidateTenant(ctx context.Context, tenantID uint64) {
	m.tenantMu.Lock()
	delete(m.tenantL1, tenantID)
	m.tenantMu.Unlock()
	if m.rdb != nil {
		_ = m.rdb.Del(ctx, tenantRedisKey(tenantID)).Err()
		m.publishInvalidation(ctx, invalidationMsg{Kind: "tenant", Target: strconv.FormatUint(tenantID, 10)})
	}
}

// InvalidateRoutes clears the local routing snapshot and notifies peer nodes via Pub/Sub.
func (m *Manager) InvalidateRoutes(ctx context.Context) {
	m.snapshot.Store(nil)
	if m.rdb != nil {
		m.publishInvalidation(ctx, invalidationMsg{Kind: "routes"})
	}
}

// InvalidatePricings clears the local pricing catalog snapshot and notifies peer nodes via Pub/Sub.
func (m *Manager) InvalidatePricings(ctx context.Context) {
	m.pricingSnap.Store(nil)
	if m.rdb != nil {
		m.publishInvalidation(ctx, invalidationMsg{Kind: "pricings"})
	}
}

// GetModelPricing looks up active pricing by exact lowercase match or longest prefix match.
func (m *Manager) GetModelPricing(ctx context.Context, model string) (*domain.ModelPricing, error) {
	if m.pricingRepo == nil {
		return nil, nil
	}
	target := strings.ToLower(strings.TrimSpace(model))
	if target == "" {
		return nil, nil
	}

	snap := m.pricingSnap.Load()
	if snap == nil || time.Since(snap.builtAt) >= l1TTL {
		v, err, _ := m.sf.Do("model_pricings", func() (any, error) {
			if cur := m.pricingSnap.Load(); cur != nil && time.Since(cur.builtAt) < l1TTL {
				return cur, nil
			}
			items, err := m.pricingRepo.List(ctx)
			if err != nil {
				return nil, err
			}
			byModel := make(map[string]domain.ModelPricing, len(items))
			active := make([]domain.ModelPricing, 0, len(items))
			for _, it := range items {
				if it.Status != 1 {
					continue
				}
				k := strings.ToLower(strings.TrimSpace(it.Model))
				if k == "" {
					continue
				}
				byModel[k] = it
				active = append(active, it)
			}
			built := &pricingSnapshot{
				builtAt:  time.Now(),
				byModel:  byModel,
				allItems: active,
			}
			m.pricingSnap.Store(built)
			return built, nil
		})
		if err != nil {
			return nil, err
		}
		snap = v.(*pricingSnapshot)
	}

	if exact, ok := snap.byModel[target]; ok {
		cp := exact
		return &cp, nil
	}
	var best *domain.ModelPricing
	for i := range snap.allItems {
		cand := snap.allItems[i]
		prefix := strings.ToLower(strings.TrimSpace(cand.Model))
		if strings.HasPrefix(target, prefix) && (best == nil || len(prefix) > len(best.Model)) {
			best = &cand
		}
	}
	if best == nil {
		return nil, nil
	}
	cp := *best
	return &cp, nil
}

func (m *Manager) publishInvalidation(ctx context.Context, msg invalidationMsg) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	if err := m.rdb.Publish(ctx, invalidateChannel, string(b)).Err(); err != nil {
		m.log.Warn("publish cache invalidation failed", slog.Any("err", err))
	}
}
