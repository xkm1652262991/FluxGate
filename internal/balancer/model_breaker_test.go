package balancer

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestTwoTierCircuitBreakerIsolatesModelsAndHardTripsChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mr := miniredis.RunT(t)
	rdbA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdbA.Close()
	rdbB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdbB.Close()

	st := memory.NewStore()
	ch := &domain.Channel{
		Name:         "multi-model-upstream",
		ProviderType: "openai",
		BaseURL:      "http://upstream.local",
		Models:       []string{"gpt-4o", "claude-3-5-sonnet"},
		TierGroups:   []string{"default"},
		Priority:     10,
		Weight:       100,
	}
	if err := st.ChannelRepo().Create(ctx, ch); err != nil {
		t.Fatalf("create channel: %v", err)
	}

	cmA := cache.NewManager(rdbA, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("warn", "text"))
	cmB := cache.NewManager(rdbB, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("warn", "text"))

	cfg := DefaultRouterConfig()
	cfg.MinSamples = 3
	cfg.OpenDuration = 10 * time.Second

	nodeA := NewRouterWithConfig(cmA, cfg)
	nodeB := NewRouterWithConfig(cmB, cfg)
	if err := nodeA.EnableClusterSync(ctx, rdbA, logger.New("warn", "text")); err != nil {
		t.Fatalf("nodeA EnableClusterSync: %v", err)
	}
	if err := nodeB.EnableClusterSync(ctx, rdbB, logger.New("warn", "text")); err != nil {
		t.Fatalf("nodeB EnableClusterSync: %v", err)
	}

	// 1) L2 429 on gpt-4o must isolate ONLY (ch, gpt-4o); claude-3-5-sonnet on the SAME channel stays healthy.
	nodeA.ReportModelFailure(ch.ID, "gpt-4o", 429, 15, false)

	if _, err := nodeA.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected gpt-4o to be isolated after 429 cooldown")
	}
	pickedOther, err := nodeA.SelectChannel(ctx, "default", "claude-3-5-sonnet", nil)
	if err != nil || pickedOther.ID != ch.ID {
		t.Fatalf("expected claude-3-5-sonnet on same channel to remain healthy, got ch=%+v err=%v", pickedOther, err)
	}

	// Wait briefly for Redis Pub/Sub cluster propagation to Node B.
	deadline := time.Now().Add(2 * time.Second)
	synced := false
	for time.Now().Before(deadline) {
		if _, err := nodeB.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
			synced = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !synced {
		t.Fatal("expected per-model 429 cooldown to sync to nodeB via Redis pubsub")
	}
	if pickedB, err := nodeB.SelectChannel(ctx, "default", "claude-3-5-sonnet", nil); err != nil || pickedB.ID != ch.ID {
		t.Fatalf("nodeB must still admit claude-3-5-sonnet while gpt-4o is cooling, got ch=%+v err=%v", pickedB, err)
	}

	// RuntimeStats should surface the degraded per-model breaker without mislabeling channel as hard_tripped.
	stats, err := nodeA.RuntimeStats(ctx)
	if err != nil || len(stats) != 1 {
		t.Fatalf("RuntimeStats failed: len=%d err=%v", len(stats), err)
	}
	if stats[0].BreakerState != "closed" || len(stats[0].ModelBreakers) != 1 || stats[0].ModelBreakers[0].Model != "gpt-4o" {
		t.Fatalf("unexpected model_breakers telemetry: %+v", stats[0])
	}

	// 2) ResetChannel must clear per-model breakers across cluster too.
	nodeA.ResetChannel(ch.ID)
	if _, err := nodeA.SelectChannel(ctx, "default", "gpt-4o", nil); err != nil {
		t.Fatalf("expected gpt-4o admitted after ResetChannel, got %v", err)
	}

	// 3) L1 401 credential failure MUST hard-trip the entire channel (blocks BOTH models).
	nodeA.ReportModelFailure(ch.ID, "gpt-4o", 401, 0, false)
	if _, err := nodeA.SelectChannel(ctx, "default", "gpt-4o", nil); err == nil {
		t.Fatal("expected gpt-4o rejected after L1 401 hard trip")
	}
	if _, err := nodeA.SelectChannel(ctx, "default", "claude-3-5-sonnet", nil); err == nil {
		t.Fatal("expected claude-3-5-sonnet ALSO rejected after L1 401 channel-wide hard trip")
	}
}
