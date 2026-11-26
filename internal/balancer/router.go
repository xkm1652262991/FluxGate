// Package balancer implements ability routing, streaming-aware Peak-EWMA scoring,
// Power-of-Two-Choices (P2C) selection, and three-tier semantic circuit breaking.
package balancer

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"

	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
)

// ChannelRuntimeStat exposes live per-channel EWMA latency, concurrency, and breaker state.
type ChannelRuntimeStat struct {
	ChannelID           uint64  `json:"channel_id"`
	Name                string  `json:"name"`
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
}

// Router implements domain.LoadBalancer over cached ability routing snapshots.
type Router struct {
	cache *cache.Manager
	cfg   RouterConfig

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

func (r *Router) ReportSuccess(channelID uint64, ttftMs, tpotMs float64) {
	r.getOrCreateState(channelID).reportSuccess(r.cfg.NowFn(), ttftMs, tpotMs)
}

func (r *Router) ReportFailure(channelID uint64, statusCode int, retryAfterSec int, slowTTFT bool) {
	r.getOrCreateState(channelID).reportFailure(r.cfg.NowFn(), statusCode, retryAfterSec, slowTTFT)
}

// ResetChannel clears in-memory circuit-breaker state for channelID.
func (r *Router) ResetChannel(channelID uint64) {
	r.getOrCreateState(channelID).reset()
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
