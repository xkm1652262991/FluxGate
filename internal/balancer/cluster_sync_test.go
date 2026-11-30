package balancer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition timed out: %s", msg)
}

func TestClusterBreakerSyncAndColdStartHydration(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := memory.NewStore()
	chPrimary := &domain.Channel{
		Name: "primary", ProviderType: "openai", BaseURL: "http://p1", APIKeyCipher: "c1",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 10, Weight: 100,
	}
	chBackup := &domain.Channel{
		Name: "backup", ProviderType: "openai", BaseURL: "http://p2", APIKeyCipher: "c2",
		Models: []string{"gpt-4o"}, TierGroups: []string{"default"}, Priority: 5, Weight: 100,
	}
	if err := st.ChannelRepo().Create(ctx, chPrimary); err != nil {
		t.Fatalf("create chPrimary: %v", err)
	}
	if err := st.ChannelRepo().Create(ctx, chBackup); err != nil {
		t.Fatalf("create chBackup: %v", err)
	}

	var clockMu sync.Mutex
	now := time.Now().UTC()
	cfg := DefaultRouterConfig()
	cfg.MinSamples = 3
	cfg.FailureRatioThreshold = 0.50
	cfg.OpenDuration = 30 * time.Second
	cfg.NowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	log := logger.New("warn", "text")
	cacheA := cache.NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), log)
	cacheB := cache.NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), log)

	nodeA := NewRouterWithConfig(cacheA, cfg)
	if err := nodeA.EnableClusterSync(ctx, rdb, log); err != nil {
		t.Fatalf("nodeA EnableClusterSync: %v", err)
	}
	nodeB := NewRouterWithConfig(cacheB, cfg)
	if err := nodeB.EnableClusterSync(ctx, rdb, log); err != nil {
		t.Fatalf("nodeB EnableClusterSync: %v", err)
	}

	// Initially nodeB routes to primary.
	picked, err := nodeB.SelectChannel(ctx, "default", "gpt-4o", nil)
	if err != nil || picked.ID != chPrimary.ID {
		t.Fatalf("expected initial route to chPrimary, got %+v err=%v", picked, err)
	}

	// Trip L3 Open on nodeA -> nodeB must isolate chPrimary and fail over to chBackup.
	nodeA.ReportFailure(chPrimary.ID, 503, 0, false)
	nodeA.ReportFailure(chPrimary.ID, 503, 0, false)
	nodeA.ReportFailure(chPrimary.ID, 503, 0, false)

	waitUntil(t, 1*time.Second, func() bool {
		stats, sErr := nodeB.RuntimeStats(ctx)
		if sErr != nil {
			return false
		}
		for _, s := range stats {
			if s.ChannelID == chPrimary.ID && s.BreakerState == "open" && s.ClusterSynced {
				return true
			}
		}
		return false
	}, "nodeB did not receive L3 open breaker sync from nodeA")

	pickedB, err := nodeB.SelectChannel(ctx, "default", "gpt-4o", nil)
	if err != nil || pickedB.ID != chBackup.ID {
		t.Fatalf("expected nodeB to fail over to chBackup after cluster breaker sync, got %+v err=%v", pickedB, err)
	}

	// Cold-start nodeC after trip -> must immediately hydrate open state from Redis.
	cacheC := cache.NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), log)
	nodeC := NewRouterWithConfig(cacheC, cfg)
	if err := nodeC.EnableClusterSync(ctx, rdb, log); err != nil {
		t.Fatalf("nodeC EnableClusterSync: %v", err)
	}
	pickedC, err := nodeC.SelectChannel(ctx, "default", "gpt-4o", nil)
	if err != nil || pickedC.ID != chBackup.ID {
		t.Fatalf("expected cold-started nodeC to avoid tripped chPrimary, got %+v err=%v", pickedC, err)
	}

	// Admin ResetChannel on nodeA -> both nodeB and nodeC return to closed and route back to chPrimary.
	nodeA.ResetChannel(chPrimary.ID)
	waitUntil(t, 1*time.Second, func() bool {
		pb, _ := nodeB.SelectChannel(ctx, "default", "gpt-4o", nil)
		pc, _ := nodeC.SelectChannel(ctx, "default", "gpt-4o", nil)
		return pb != nil && pb.ID == chPrimary.ID && pc != nil && pc.ID == chPrimary.ID
	}, "nodeB/nodeC did not receive cluster breaker reset")
}
