// Package balancer implements ability routing, streaming-aware Peak-EWMA scoring,
// Power-of-Two-Choices (P2C) selection, and three-tier semantic circuit breaking.
package balancer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

const (
	breakerSyncChannel = "fg:pubsub:breaker"
	breakerKeyPrefix   = "fg:breaker:ch:"
)

type breakerSyncPayload struct {
	NodeID      string `json:"node_id"`
	ChannelID   uint64 `json:"channel_id"`
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	UntilUnixMs int64  `json:"until_unix_ms,omitempty"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

// ChannelRuntimeStat exposes live per-channel EWMA latency, concurrency, and breaker state.
type ChannelRuntimeStat struct {
	ChannelID           uint64  `json:"channel_id"`
	Name                string  `json:"name"`
	Vendor              string  `json:"vendor"`
	Region              string  `json:"region,omitempty"`
	ProviderType        string  `json:"provider_type"`
	Priority            int     `json:"priority"`
	Weight              int     `json:"weight"`
	Status              int8    `json:"status"`
	Inflight            int64   `json:"inflight"`
	EWMATTFTMs          float64 `json:"ewma_ttft_ms"`
	EWMATPOTMs          float64 `json:"ewma_tpot_ms"`
	CostScore           float64 `json:"cost_score"`
	BreakerState        string  `json:"breaker_state"`
	CooldownRemainingMs int64   `json:"cooldown_remaining_ms"`
	WindowRequests      int     `json:"window_requests"`
	WindowFailures      int     `json:"window_failures"`
	TripReason          string  `json:"trip_reason,omitempty"`
	ClusterSynced       bool    `json:"cluster_synced"`
}

// Router implements domain.LoadBalancer over cached ability routing snapshots.
type Router struct {
	cache *cache.Manager
	cfg   RouterConfig

	rdb    *redis.Client
	nodeID string
	log    *slog.Logger

	mu     sync.RWMutex
	states map[uint64]*channelState
}

// NewRouter creates a channel Router using DefaultRouterConfig.
func NewRouter(cacheMgr *cache.Manager) *Router {
	return NewRouterWithConfig(cacheMgr, DefaultRouterConfig())
}

// NewRouterWithConfig creates a channel Router with custom EWMA and breaker parameters.
func NewRouterWithConfig(cacheMgr *cache.Manager, cfg RouterConfig) *Router {
	if cfg.NowFn == nil {
		cfg.NowFn = DefaultRouterConfig().NowFn
	}
	if cfg.WindowBuckets <= 0 {
		cfg.WindowBuckets = 10
	}
	if cfg.HalfOpenMaxProbes <= 0 {
		cfg.HalfOpenMaxProbes = 3
	}
	return &Router{
		cache:  cacheMgr,
		cfg:    cfg,
		states: make(map[uint64]*channelState),
	}
}

func (r *Router) getOrCreateState(channelID uint64) *channelState {
	r.mu.RLock()
	st, ok := r.states[channelID]
	r.mu.RUnlock()
	if ok {
		return st
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if st, ok = r.states[channelID]; ok {
		return st
	}
	st = newChannelState(r.cfg)
	r.states[channelID] = st
	return st
}

// InflightCount returns the active stream count for channelID.
func (r *Router) InflightCount(channelID uint64) int64 {
	return r.getOrCreateState(channelID).inflight.Load()
}

func (r *Router) AcquireInflight(channelID uint64) {
	r.getOrCreateState(channelID).inflight.Add(1)
}

func (r *Router) ReleaseInflight(channelID uint64) {
	c := &r.getOrCreateState(channelID).inflight
	for {
		cur := c.Load()
		if cur <= 0 {
			return
		}
		if c.CompareAndSwap(cur, cur-1) {
			return
		}
	}
}

// EnableClusterSync hydrates active breaker states from Redis and subscribes to peer broadcasts until ctx is canceled.
func (r *Router) EnableClusterSync(ctx context.Context, rdb *redis.Client, log *slog.Logger) error {
	if rdb == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	r.rdb = rdb
	r.nodeID = idgen.NewUUIDv7()
	r.log = log

	// Cold-start hydration of active cluster breaker states.
	iter := rdb.Scan(ctx, 0, breakerKeyPrefix+"*", 100).Iterator()
	for iter.Next(ctx) {
		raw, err := rdb.Get(ctx, iter.Val()).Result()
		if err != nil {
			continue
		}
		var p breakerSyncPayload
		if err := json.Unmarshal([]byte(raw), &p); err != nil || p.ChannelID == 0 {
			continue
		}
		r.getOrCreateState(p.ChannelID).applyRemoteSync(r.cfg.NowFn(), p.State, p.Reason, p.UntilUnixMs)
	}
	if err := iter.Err(); err != nil {
		log.Warn("scan cluster breaker keys failed during hydration", slog.Any("err", err))
	}

	pubsub := rdb.Subscribe(ctx, breakerSyncChannel)
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return fmt.Errorf("subscribe %s: %w", breakerSyncChannel, err)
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
				r.handleBreakerSyncMsg(msg.Payload)
			}
		}
	}()
	return nil
}

func (r *Router) handleBreakerSyncMsg(payload string) {
	var ev breakerSyncPayload
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		if r.log != nil {
			r.log.Warn("invalid cluster breaker payload", slog.Any("err", err))
		}
		return
	}
	if ev.NodeID == r.nodeID || ev.ChannelID == 0 {
		return
	}
	r.getOrCreateState(ev.ChannelID).applyRemoteSync(r.cfg.NowFn(), ev.State, ev.Reason, ev.UntilUnixMs)
}

func (r *Router) syncStateToCluster(channelID uint64, tr breakerTransition) {
	if r.rdb == nil || !tr.Changed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	nowMs := r.cfg.NowFn().UnixMilli()
	payload := breakerSyncPayload{
		NodeID:      r.nodeID,
		ChannelID:   channelID,
		State:       tr.State,
		Reason:      tr.Reason,
		UntilUnixMs: tr.UntilUnixMs,
		UpdatedAtMs: nowMs,
	}
	key := fmt.Sprintf("%s%d", breakerKeyPrefix, channelID)
	switch tr.State {
	case "closed":
		if err := r.rdb.Del(ctx, key).Err(); err != nil && r.log != nil {
			r.log.Warn("delete cluster breaker key failed", slog.Uint64("channel_id", channelID), slog.Any("err", err))
		}
	case "open", "cooling_429":
		ttlMs := tr.UntilUnixMs - nowMs
		if ttlMs < 1000 {
			ttlMs = 1000
		}
		if b, err := json.Marshal(payload); err == nil {
			if err := r.rdb.Set(ctx, key, b, time.Duration(ttlMs)*time.Millisecond).Err(); err != nil && r.log != nil {
				r.log.Warn("set cluster breaker key failed", slog.Uint64("channel_id", channelID), slog.Any("err", err))
			}
		}
	case "hard_tripped":
		if b, err := json.Marshal(payload); err == nil {
			if err := r.rdb.Set(ctx, key, b, 24*time.Hour).Err(); err != nil && r.log != nil {
				r.log.Warn("set hard_tripped cluster breaker key failed", slog.Uint64("channel_id", channelID), slog.Any("err", err))
			}
		}
	}
	if b, err := json.Marshal(payload); err == nil {
		if err := r.rdb.Publish(ctx, breakerSyncChannel, string(b)).Err(); err != nil && r.log != nil {
			r.log.Warn("publish cluster breaker state failed", slog.Uint64("channel_id", channelID), slog.Any("err", err))
		}
	}
}

func (r *Router) ReportSuccess(channelID uint64, ttftMs, tpotMs float64) {
	tr := r.getOrCreateState(channelID).reportSuccess(r.cfg.NowFn(), ttftMs, tpotMs)
	r.syncStateToCluster(channelID, tr)
}

func (r *Router) ReportFailure(channelID uint64, statusCode int, retryAfterSec int, slowTTFT bool) {
	tr := r.getOrCreateState(channelID).reportFailure(r.cfg.NowFn(), statusCode, retryAfterSec, slowTTFT)
	r.syncStateToCluster(channelID, tr)
}

// ResetChannel clears in-memory and cluster-shared circuit-breaker state for channelID.
func (r *Router) ResetChannel(channelID uint64) {
	r.getOrCreateState(channelID).reset()
	r.syncStateToCluster(channelID, breakerTransition{Changed: true, State: "closed"})
}

// SelectChannel filters healthy channels in the highest available priority tier,
// then selects via Power-of-Two-Choices (P2C) minimizing Peak-EWMA streaming cost.
func (r *Router) SelectChannel(ctx context.Context, tierGroup, model string, excluded map[uint64]struct{}) (*domain.Channel, error) {
	snap, err := r.cache.GetRoutingSnapshot(ctx)
	if err != nil {
		return nil, err
	}

	candidates := snap.LookupChannels(tierGroup, model)
	if len(candidates) == 0 {
		return nil, domain.ErrNoHealthyChannel(model)
	}

	now := r.cfg.NowFn()

	for retry := 0; retry < 3; retry++ {
		var tierPool []*domain.Channel
		highestPrio := 0
		foundTier := false

		for _, ch := range candidates {
			if ch.Status != domain.ChannelStatusEnabled {
				continue
			}
			if _, skip := excluded[ch.ID]; skip {
				continue
			}
			st := r.getOrCreateState(ch.ID)
			if !st.canAdmit(now) {
				continue
			}
			if !foundTier {
				highestPrio = ch.Priority
				foundTier = true
			}
			if ch.Priority < highestPrio {
				break
			}
			tierPool = append(tierPool, ch)
		}

		if len(tierPool) == 0 {
			return nil, domain.ErrNoHealthyChannel(model)
		}

		var picked *domain.Channel
		switch len(tierPool) {
		case 1:
			picked = tierPool[0]
		case 2:
			c0 := r.getOrCreateState(tierPool[0].ID).cost(tierPool[0].Weight)
			c1 := r.getOrCreateState(tierPool[1].ID).cost(tierPool[1].Weight)
			if c0 <= c1 {
				picked = tierPool[0]
			} else {
				picked = tierPool[1]
			}
		default:
			i := rand.IntN(len(tierPool))
			j := rand.IntN(len(tierPool) - 1)
			if j >= i {
				j++
			}
			ci := r.getOrCreateState(tierPool[i].ID).cost(tierPool[i].Weight)
			cj := r.getOrCreateState(tierPool[j].ID).cost(tierPool[j].Weight)
			if ci <= cj {
				picked = tierPool[i]
			} else {
				picked = tierPool[j]
			}
		}

		if r.getOrCreateState(picked.ID).commitSelection(now) {
			return picked, nil
		}
	}

	return nil, domain.ErrNoHealthyChannel(model)
}

// RuntimeStats collects a consistent snapshot of per-channel EWMA and circuit-breaker metrics.
func (r *Router) RuntimeStats(ctx context.Context) ([]ChannelRuntimeStat, error) {
	snap, err := r.cache.GetRoutingSnapshot(ctx)
	if err != nil {
		return nil, err
	}

	now := r.cfg.NowFn()
	stats := make([]ChannelRuntimeStat, 0, len(snap.ChannelByID))

	for _, ch := range snap.ChannelByID {
		st := r.getOrCreateState(ch.ID)
		st.mu.Lock()
		st.advanceTimersLocked(now)
		totalReq, totalFail := st.windowCountsLocked(now)
		ttft := st.ewmaTTFT
		tpot := st.ewmaTPOT
		bState := st.breakerState
		reason := st.tripReason
		var cooldownRemMs int64
		if bState == "cooling_429" && st.cooldownUntil.After(now) {
			cooldownRemMs = st.cooldownUntil.Sub(now).Milliseconds()
		} else if bState == "open" && st.openUntil.After(now) {
			cooldownRemMs = st.openUntil.Sub(now).Milliseconds()
		}
		st.mu.Unlock()

		if ch.Status == domain.ChannelStatusHardTripped {
			bState = "hard_tripped"
			if ch.TripReason != "" {
				reason = ch.TripReason
			}
		} else if ch.Status == domain.ChannelStatusDisabled {
			bState = "disabled"
		}

		inf := st.inflight.Load()
		w := ch.Weight
		if w <= 0 {
			w = 100
		}
		cost := (ttft + 20.0*tpot) * float64(1+inf) / float64(w)

		stats = append(stats, ChannelRuntimeStat{
			ChannelID:           ch.ID,
			Name:                ch.Name,
			Vendor:              ch.Vendor,
			Region:              ch.Region,
			ProviderType:        ch.ProviderType,
			Priority:            ch.Priority,
			Weight:              w,
			Status:              ch.Status,
			Inflight:            inf,
			EWMATTFTMs:          ttft,
			EWMATPOTMs:          tpot,
			CostScore:           cost,
			BreakerState:        bState,
			CooldownRemainingMs: cooldownRemMs,
			WindowRequests:      totalReq,
			WindowFailures:      totalFail,
			TripReason:          reason,
			ClusterSynced:       r.rdb != nil,
		})
	}

	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Priority != stats[j].Priority {
			return stats[i].Priority > stats[j].Priority
		}
		return stats[i].ChannelID < stats[j].ChannelID
	})
	return stats, nil
}
