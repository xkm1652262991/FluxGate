package quota

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/billing"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestConcurrent200GoroutinesZeroOverdraft(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{
		Name:       "tight-quota",
		TierGroup:  "default",
		TotalQuota: 50_000, // Exact quota for 50 reservations of 1,000 each
	}
	if err := st.TenantRepo().Create(ctx, tenant); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	key := &domain.APIKey{
		TenantID:   tenant.ID,
		Name:       "stress-key",
		KeyPrefix:  "sk-fg-st12",
		KeyHash:    "hash-stress-1",
		QuotaLimit: -1,
	}
	if err := st.APIKeyRepo().Create(ctx, key); err != nil {
		t.Fatalf("create key: %v", err)
	}

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))

	const goroutines = 200
	var okCount atomic.Int64
	var failCount atomic.Int64
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		i := i
		go func() {
			defer wg.Done()
			_, err := mgr.Reserve(ctx, fmt.Sprintf("req-stress-%d", i), tenant.ID, key.ID, 1000)
			if err == nil {
				okCount.Add(1)
			} else {
				failCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 50 || failCount.Load() != 150 {
		t.Fatalf("expected strictly 50 succeeded and 150 rejected, got ok=%d fail=%d", okCount.Load(), failCount.Load())
	}

	avail, frozen, exists, err := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if err != nil || !exists || avail != 0 || frozen != 50_000 {
		t.Fatalf("unexpected runtime quota after burst: avail=%d frozen=%d exists=%v err=%v", avail, frozen, exists, err)
	}
}

func TestReserveSettleReleaseAndLateCompensation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{Name: "subcap-tenant", TotalQuota: 10_000}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{
		TenantID:   tenant.ID,
		Name:       "capped-key",
		KeyPrefix:  "sk-fg-cp12",
		KeyHash:    "hash-cap",
		QuotaLimit: 4_000,
	}
	_ = st.APIKeyRepo().Create(ctx, key)

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))

	// 1. Reserve 3,000 -> Settle 1,200 (refund 1,800)
	if _, err := mgr.Reserve(ctx, "r1", tenant.ID, key.ID, 3000); err != nil {
		t.Fatalf("Reserve r1 failed: %v", err)
	}
	status, err := mgr.SettleWithStatus(ctx, "r1", tenant.ID, key.ID, 1200)
	if err != nil || status != "SETTLED" {
		t.Fatalf("Settle r1 got status=%q err=%v", status, err)
	}
	// Idempotent duplicate settle must return ALREADY_SETTLED and not double-charge.
	statusDup, err := mgr.SettleWithStatus(ctx, "r1", tenant.ID, key.ID, 1200)
	if err != nil || statusDup != "ALREADY_SETTLED" {
		t.Fatalf("expected ALREADY_SETTLED, got %q err=%v", statusDup, err)
	}
	avail, frozen, _, _ := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 8800 || frozen != 0 {
		t.Fatalf("expected avail=8800 frozen=0, got avail=%d frozen=%d", avail, frozen)
	}

	// 2. Reserve exceeds key sub-cap (remaining key avail = 4000 - 1200 = 2800)
	if _, err := mgr.Reserve(ctx, "r2", tenant.ID, key.ID, 3000); err == nil {
		t.Fatal("expected KEY_INSUFFICIENT_QUOTA error")
	}

	// 3. Reserve -> Release -> Late Settle (SETTLED_AFTER_RELEASE compensation)
	if _, err := mgr.Reserve(ctx, "r3", tenant.ID, key.ID, 2000); err != nil {
		t.Fatalf("Reserve r3 failed: %v", err)
	}
	if err := mgr.Release(ctx, "r3", tenant.ID, key.ID); err != nil {
		t.Fatalf("Release r3 failed: %v", err)
	}
	lateStatus, err := mgr.SettleWithStatus(ctx, "r3", tenant.ID, key.ID, 500)
	if err != nil || lateStatus != "SETTLED_AFTER_RELEASE" {
		t.Fatalf("expected SETTLED_AFTER_RELEASE, got %q err=%v", lateStatus, err)
	}
	avail, frozen, _, _ = mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 8300 || frozen != 0 {
		t.Fatalf("expected avail=8300 frozen=0 after late settle, got avail=%d frozen=%d", avail, frozen)
	}
}

func TestOrphanReconcilerRollsBackAndSettlesFromDB(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{Name: "crash-tenant", TotalQuota: 20_000}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{TenantID: tenant.ID, Name: "k", KeyPrefix: "sk-fg-ck12", KeyHash: "hash-crash", QuotaLimit: -1}
	_ = st.APIKeyRepo().Create(ctx, key)

	var clockMu sync.Mutex
	now := time.Unix(1700000000, 0)

	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.setLeaseMsForTest(50)
	mgr.setNowFnForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	sink := billing.NewDirectSink(st.LedgerRepo())
	rec := NewReconciler(rdb, mgr, st.LedgerRepo(), sink, logger.New("warn", "text"))

	// Orphan A: Gateway crashed before writing DB -> Reconciler must Release full 3000 & write reconciled log.
	if _, err := mgr.Reserve(ctx, "orphan-unlogged", tenant.ID, key.ID, 3000); err != nil {
		t.Fatalf("Reserve orphan-unlogged failed: %v", err)
	}
	// Orphan B: Gateway wrote usage_log to DB, then crashed before Redis Settle -> Reconciler must Settle 700!
	if _, err := mgr.Reserve(ctx, "orphan-logged", tenant.ID, key.ID, 4000); err != nil {
		t.Fatalf("Reserve orphan-logged failed: %v", err)
	}
	_ = st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{{
		RequestID:    "orphan-logged",
		TenantID:     tenant.ID,
		APIKeyID:     key.ID,
		ChannelID:    1,
		StatusCode:   200,
		CostQuota:    700,
		FinishStatus: "ok",
	}})

	clockMu.Lock()
	now = now.Add(200 * time.Millisecond)
	clockMu.Unlock()

	cleaned, err := rec.ReconcileOnce(ctx)
	if err != nil || cleaned != 2 {
		t.Fatalf("expected 2 reconciled orphans, got %d err=%v", cleaned, err)
	}

	avail, frozen, _, _ := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 19_300 || frozen != 0 {
		t.Fatalf("expected avail=19300 frozen=0 after reconcile, got avail=%d frozen=%d", avail, frozen)
	}

	uLog, _ := st.LedgerRepo().GetUsageLogByRequestID(ctx, "orphan-unlogged")
	if uLog == nil || uLog.FinishStatus != "reconciled" {
		t.Fatalf("expected reconciled usage log for unlogged orphan, got %+v", uLog)
	}
}
