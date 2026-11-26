package balancer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestRouterPriorityTierAndExclusion(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()

	chHigh := &domain.Channel{
		Name: "primary", ProviderType: "openai", BaseURL: "http://p1", APIKeyCipher: "c1",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
	}
	chLow := &domain.Channel{
		Name: "backup", ProviderType: "anthropic", BaseURL: "http://p2", APIKeyCipher: "c2",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 5, Weight: 100,
	}
	_ = st.ChannelRepo().Create(ctx, chHigh)
	_ = st.ChannelRepo().Create(ctx, chLow)

	cacheMgr := cache.NewManager(nil, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("warn", "text"))
	router := NewRouter(cacheMgr)

	picked, err := router.SelectChannel(ctx, "default", "gpt-4o", nil)
	if err != nil || picked.ID != chHigh.ID {
		t.Fatalf("expected high priority channel %d, got %+v err=%v", chHigh.ID, picked, err)
	}

	picked2, err := router.SelectChannel(ctx, "default", "gpt-4o", map[uint64]struct{}{chHigh.ID: {}})
	if err != nil || picked2.ID != chLow.ID {
		t.Fatalf("expected fallback channel %d, got %+v err=%v", chLow.ID, picked2, err)
	}

	if _, err = router.SelectChannel(ctx, "default", "gpt-4o", map[uint64]struct{}{chHigh.ID: {}, chLow.ID: {}}); err == nil {
		t.Fatal("expected error when all channels excluded")
	}
}

func TestP2CEWMASteersTrafficAwayFromSlowNode(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()

	var fastIDs [2]uint64
	for i := 0; i < 2; i++ {
		ch := &domain.Channel{
			Name: "fast", ProviderType: "openai", BaseURL: "http://fast", APIKeyCipher: "c",
			Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
		}
		_ = st.ChannelRepo().Create(ctx, ch)
		fastIDs[i] = ch.ID
	}
	slowCh := &domain.Channel{
		Name: "slow", ProviderType: "openai", BaseURL: "http://slow", APIKeyCipher: "c",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
	}
	_ = st.ChannelRepo().Create(ctx, slowCh)

	cacheMgr := cache.NewManager(nil, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("warn", "text"))
	router := NewRouter(cacheMgr)

	// Train EWMA: fast channels = 80ms TTFT / 10ms TPOT; slow channel = 5000ms TTFT / 150ms TPOT.
	for i := 0; i < 6; i++ {
		router.ReportSuccess(fastIDs[0], 80, 10)
		router.ReportSuccess(fastIDs[1], 80, 10)
		router.ReportSuccess(slowCh.ID, 5000, 150)
	}

	fastPicks := 0
	const trials = 300
	for i := 0; i < trials; i++ {
		ch, err := router.SelectChannel(ctx, "default", "gpt-4o", nil)
		if err != nil {
			t.Fatalf("SelectChannel failed: %v", err)
		}
		if ch.ID != slowCh.ID {
			fastPicks++
		}
	}
	// With 3 candidates and P2C picking the lower cost of 2 random draws, slowCh only wins if slowCh is drawn twice?
	// Even better: distinct indices i != j never draw slowCh twice, so slowCh has 0% probability of winning P2C!
	if fastPicks != trials {
		t.Fatalf("expected P2C to avoid slow node 100%% of the time with distinct pair draws, got fast=%d/%d", fastPicks, trials)
	}
}

func TestThreeTierSemanticCircuitBreakers(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()

	ch := &domain.Channel{
		Name: "target", ProviderType: "openai", BaseURL: "http://target", APIKeyCipher: "c",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
	}
	_ = st.ChannelRepo().Create(ctx, ch)

	var clockMu sync.Mutex
	now := time.Unix(1700000000, 0)
	cfg := DefaultRouterConfig()
	cfg.MinSamples = 5
	cfg.FailureRatioThreshold = 0.40
	cfg.OpenDuration = 10 * time.Second
	cfg.HalfOpenMaxProbes = 3
	cfg.NowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	cacheMgr := cache.NewManager(nil, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("warn", "text"))
	router := NewRouterWithConfig(cacheMgr, cfg)

	// --- L2: 429 Retry-After cooldown isolation ---
	router.ReportFailure(ch.ID, 429, 4, false)
	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected channel blocked during L2 429 cooldown")
	}
	stats, _ := router.RuntimeStats(ctx)
	if stats[0].BreakerState != "cooling_429" || stats[0].WindowRequests != 0 {
		t.Fatalf("expected cooling_429 without polluting L3 window, got %+v", stats[0])
	}

	// Advance 5s -> L2 auto-recovers
	clockMu.Lock()
	now = now.Add(5 * time.Second)
	clockMu.Unlock()
	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
		t.Fatalf("expected auto-recovery after L2 cooldown, got %v", err)
	}

	// --- L3: 5xx sliding-window trip -> Open -> HalfOpen (3 probes) -> Closed ---
	router.ReportSuccess(ch.ID, 100, 10)
	router.ReportSuccess(ch.ID, 100, 10)
	router.ReportFailure(ch.ID, 503, 0, false)
	router.ReportFailure(ch.ID, 503, 0, false)
	router.ReportFailure(ch.ID, 503, 0, false) // 3/5 = 60% >= 40% -> Open

	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected channel blocked in L3 open state")
	}

	// Advance past OpenDuration (10s) -> HalfOpen admits strictly 3 probes
	clockMu.Lock()
	now = now.Add(11 * time.Second)
	clockMu.Unlock()

	for i := 0; i < 3; i++ {
		if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
			t.Fatalf("expected half-open probe %d admitted, got %v", i+1, err)
		}
	}
	// 4th concurrent call while probes in flight must be rejected
	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected 4th request rejected while 3 half-open probes in flight")
	}

	// Complete 1 failed probe -> re-opens immediately
	router.ReportFailure(ch.ID, 502, 0, false)
	stats, _ = router.RuntimeStats(ctx)
	if stats[0].BreakerState != "open" {
		t.Fatalf("expected re-open after failed probe, got %s", stats[0].BreakerState)
	}

	// Wait again -> 3 successful probes restore Closed
	clockMu.Lock()
	now = now.Add(11 * time.Second)
	clockMu.Unlock()
	for i := 0; i < 3; i++ {
		if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
			t.Fatalf("expected half-open probe %d admitted, got %v", i+1, err)
		}
		router.ReportSuccess(ch.ID, 90, 8)
	}
	stats, _ = router.RuntimeStats(ctx)
	if stats[0].BreakerState != "closed" {
		t.Fatalf("expected closed after 3 successful probes, got %s", stats[0].BreakerState)
	}

	// --- L1: 401 hard trip requires manual ResetChannel ---
	router.ReportFailure(ch.ID, 401, 0, false)
	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected blocked after L1 401 hard trip")
	}
	router.ResetChannel(ch.ID)
	if _, err := router.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
		t.Fatalf("expected allowed after manual ResetChannel, got %v", err)
	}
}
