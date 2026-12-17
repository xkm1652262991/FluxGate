package quota

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/billing"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestExtendReserveLeaseRenewalAndExhaustion(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{Name: "stream-ext-tenant", TotalQuota: 5_000}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{TenantID: tenant.ID, Name: "k", KeyPrefix: "sk-fg-ex1", KeyHash: "h-ex1", QuotaLimit: -1}
	_ = st.APIKeyRepo().Create(ctx, key)

	now := time.Unix(1700000000, 0)
	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.SetLeaseMs(1000)
	mgr.SetNowFn(func() time.Time { return now })

	if _, err := mgr.Reserve(ctx, "req-ext-1", tenant.ID, key.ID, 2000); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}

	// Advance clock by 600ms and extend by +2000 -> total reserved = 4000, avail = 1000, lease renewed to t+1600ms.
	now = now.Add(600 * time.Millisecond)
	newTotal, err := mgr.ExtendReserve(ctx, "req-ext-1", tenant.ID, key.ID, 2000)
	if err != nil || newTotal != 4000 {
		t.Fatalf("ExtendReserve +2000 got total=%d err=%v", newTotal, err)
	}

	avail, frozen, _, _ := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 1000 || frozen != 4000 {
		t.Fatalf("expected avail=1000 frozen=4000, got avail=%d frozen=%d", avail, frozen)
	}

	// Lease-only renewal (delta=0) succeeds without touching balances.
	now = now.Add(500 * time.Millisecond)
	if tot, err := mgr.ExtendReserve(ctx, "req-ext-1", tenant.ID, key.ID, 0); err != nil || tot != 4000 {
		t.Fatalf("lease-only ExtendReserve failed: tot=%d err=%v", tot, err)
	}

	// Attempting to extend beyond remaining avail (1000) must reject cleanly without corrupting balance.
	if _, err := mgr.ExtendReserve(ctx, "req-ext-1", tenant.ID, key.ID, 1500); err == nil {
		t.Fatal("expected ExtendReserve to fail on insufficient remaining quota")
	}
	avail, frozen, _, _ = mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 1000 || frozen != 4000 {
		t.Fatalf("failed ExtendReserve mutated balance: avail=%d frozen=%d", avail, frozen)
	}

	// Final settle for 3300 returns 700 surplus -> avail = 1700, frozen = 0.
	if err := mgr.Settle(ctx, "req-ext-1", tenant.ID, key.ID, 3300); err != nil {
		t.Fatalf("Settle failed: %v", err)
	}
	avail, frozen, _, _ = mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 1700 || frozen != 0 {
		t.Fatalf("expected avail=1700 frozen=0 after settle, got avail=%d frozen=%d", avail, frozen)
	}
}

func TestSyncAPIKeyLimitPreservesFrozenBalance(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{Name: "sync-tenant", TotalQuota: 100_000}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{TenantID: tenant.ID, Name: "k", KeyPrefix: "sk-fg-sy1", KeyHash: "h-sy1", QuotaLimit: 5000}
	_ = st.APIKeyRepo().Create(ctx, key)

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))

	// Freeze 3000 in flight on key (key avail becomes 2000, frozen=3000).
	if _, err := mgr.Reserve(ctx, "in-flight-1", tenant.ID, key.ID, 3000); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}

	// Admin updates key quota limit from 5000 -> 6000 while 3000 is frozen.
	// Net available must be (6000 - 0) - 3000 = 3000 (NOT 6000!).
	key.QuotaLimit = 6000
	if err := mgr.SyncAPIKeyLimit(ctx, key); err != nil {
		t.Fatalf("SyncAPIKeyLimit failed: %v", err)
	}

	// Trying to reserve 4000 must fail (only 3000 net available); reserving 3000 must succeed.
	if _, err := mgr.Reserve(ctx, "in-flight-2", tenant.ID, key.ID, 4000); err == nil {
		t.Fatal("expected SyncAPIKeyLimit to account for frozen balance and reject 4000")
	}
	if _, err := mgr.Reserve(ctx, "in-flight-3", tenant.ID, key.ID, 3000); err != nil {
		t.Fatalf("expected 3000 net available to succeed, got %v", err)
	}
}

func TestReconcilerLeaderLockDriftHealingAndUsageLogUpgrade(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{Name: "heal-tenant", TotalQuota: 10_000}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{TenantID: tenant.ID, Name: "k", KeyPrefix: "sk-fg-hl1", KeyHash: "h-hl1", QuotaLimit: -1}
	_ = st.APIKeyRepo().Create(ctx, key)

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.SetLeaseMs(50)
	now := time.Unix(1700000000, 0)
	mgr.SetNowFn(func() time.Time { return now })

	if _, err := mgr.Reserve(ctx, "req-delayed-kafka", tenant.ID, key.ID, 2000); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	now = now.Add(200 * time.Millisecond)

	sink := billing.NewDirectSink(st.LedgerRepo())
	rec := NewReconciler(rdb, mgr, st.LedgerRepo(), sink, logger.New("warn", "text"))

	// 1) Simulate another instance holding the distributed leader lock -> ReconcileOnce must no-op.
	_ = rdb.Set(ctx, reconcilerLockKey, "other-node", 10*time.Second).Err()
	cleaned, err := rec.ReconcileOnce(ctx)
	if err != nil || cleaned != 0 {
		t.Fatalf("expected locked ReconcileOnce to return 0, got %d err=%v", cleaned, err)
	}
	_ = rdb.Del(ctx, reconcilerLockKey).Err()

	// 2) Now lock is free -> reconciler releases orphan and writes reconciled placeholder.
	cleaned, err = rec.ReconcileOnce(ctx)
	if err != nil || cleaned != 1 {
		t.Fatalf("expected 1 reconciled orphan, got %d err=%v", cleaned, err)
	}

	// 3) Delayed real Kafka event arrives later with CostQuota=800 -> must upgrade usage_log AND persist ledger!
	if err := st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{{
		RequestID:      "req-delayed-kafka",
		TenantID:       tenant.ID,
		APIKeyID:       key.ID,
		ChannelID:      1,
		RequestedModel: "gpt-4o",
		StatusCode:     200,
		CostQuota:      800,
		FinishStatus:   "ok",
	}}); err != nil {
		t.Fatalf("delayed real BatchPersistUsage failed: %v", err)
	}
	uLog, _ := st.LedgerRepo().GetUsageLogByRequestID(ctx, "req-delayed-kafka")
	if uLog == nil || uLog.FinishStatus != "ok" || uLog.CostQuota != 800 {
		t.Fatalf("expected delayed real event to upgrade reconciled placeholder, got %+v", uLog)
	}

	// 4) Redis still shows avail=10000 while MySQL is 9200 (drift=-800).
	// When lag > 0, HealDriftOnce must skip; when lag == 0, HealDriftOnce must self-heal Redis to 9200!
	lagging := true
	rec.SetDriftHealing(st.TenantRepo(), func(context.Context) (int64, time.Duration) {
		if lagging {
			return 5, 2 * time.Second
		}
		return 0, 0
	})
	healed, err := rec.HealDriftOnce(ctx)
	if err != nil || healed != 0 {
		t.Fatalf("expected HealDriftOnce to skip while lagging, got healed=%d err=%v", healed, err)
	}

	lagging = false
	healed, err = rec.HealDriftOnce(ctx)
	if err != nil || healed != 1 {
		t.Fatalf("expected HealDriftOnce to heal 1 tenant, got healed=%d err=%v", healed, err)
	}
	avail, frozen, _, _ := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 9200 || frozen != 0 {
		t.Fatalf("expected self-healed Redis avail=9200 frozen=0, got avail=%d frozen=%d", avail, frozen)
	}
}

func TestRedisRecoveryGradedDegradation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	wealthy := &domain.Tenant{Name: "wealthy", TotalQuota: 100_000_000, TPMLimit: 100_000} // $200
	edge := &domain.Tenant{Name: "edge-low", TotalQuota: 200_000, TPMLimit: 100_000}       // $0.40
	_ = st.TenantRepo().Create(ctx, wealthy)
	_ = st.TenantRepo().Create(ctx, edge)

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.SetLagProvider(func(context.Context) (int64, time.Duration) {
		return 25, 5 * time.Second
	})

	// Normal operation (sentinel intact) -> neither tenant degraded.
	if deg, _ := mgr.EvaluateRecoveryDegradation(ctx, edge, nil); deg {
		t.Fatal("edge tenant must not be degraded when sentinel is intact")
	}

	// Simulate empty Redis restart (sentinel wiped) while Kafka has 5s lag.
	_ = rdb.Del(ctx, sentinelKey).Err()

	if deg, _ := mgr.EvaluateRecoveryDegradation(ctx, wealthy, nil); deg {
		t.Fatal("wealthy tenant ($200) must run at full speed during recovery window")
	}
	degEdge, capTok := mgr.EvaluateRecoveryDegradation(ctx, edge, nil)
	if !degEdge || capTok != degradedOutputCap {
		t.Fatalf("expected low-balance edge tenant to enter graded degradation (cap=%d), got deg=%v cap=%d", degradedOutputCap, degEdge, capTok)
	}
}
