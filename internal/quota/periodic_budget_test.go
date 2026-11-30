package quota

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestPeriodicDailyAndMonthlyBudgetAutoReset(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{
		Name:             "daily-budget-tenant",
		TotalQuota:       100_000,
		BudgetPeriod:     domain.BudgetPeriodDaily,
		BudgetLimitQuota: 5_000,
	}
	if err := st.TenantRepo().Create(ctx, tenant); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	// Key has unlimited lifetime pool (-1) but enforces an independent daily cap of 3,000.
	key := &domain.APIKey{
		TenantID:         tenant.ID,
		Name:             "daily-capped-key",
		KeyPrefix:        "sk-fg-day1",
		KeyHash:          "hash-day-1",
		QuotaLimit:       -1,
		BudgetPeriod:     domain.BudgetPeriodDaily,
		BudgetLimitQuota: 3_000,
	}
	if err := st.APIKeyRepo().Create(ctx, key); err != nil {
		t.Fatalf("create key: %v", err)
	}

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.SetNowFn(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	// Day 1: Reserve 2,000 -> Settle 1,500
	if _, err := mgr.Reserve(ctx, "d1-r1", tenant.ID, key.ID, 2_000); err != nil {
		t.Fatalf("d1-r1 reserve failed: %v", err)
	}
	if err := mgr.Settle(ctx, "d1-r1", tenant.ID, key.ID, 1_500); err != nil {
		t.Fatalf("d1-r1 settle failed: %v", err)
	}

	tUsed, tFrozen, resetAt := mgr.GetTenantRuntimeBudget(ctx, tenant)
	if tUsed != 1_500 || tFrozen != 0 || resetAt == nil || !resetAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected tenant budget state: used=%d frozen=%d resetAt=%v", tUsed, tFrozen, resetAt)
	}

	// Next reserve of 2,000 exceeds key daily limit (1,500 + 2,000 > 3,000).
	if _, err := mgr.Reserve(ctx, "d1-r2", tenant.ID, key.ID, 2_000); err == nil || !strings.Contains(err.Error(), "KEY_BUDGET_EXCEEDED") {
		t.Fatalf("expected KEY_BUDGET_EXCEEDED, got err=%v", err)
	}

	// Advance past UTC midnight -> auto resets daily window to 20261201!
	clockMu.Lock()
	now = time.Date(2026, 12, 1, 0, 5, 0, 0, time.UTC)
	clockMu.Unlock()

	if _, err := mgr.Reserve(ctx, "d2-r1", tenant.ID, key.ID, 2_500); err != nil {
		t.Fatalf("expected d2-r1 to succeed after daily reset, got err=%v", err)
	}
	if err := mgr.Settle(ctx, "d2-r1", tenant.ID, key.ID, 2_500); err != nil {
		t.Fatalf("d2-r1 settle failed: %v", err)
	}

	// Switch tenant & key to monthly budget via SyncTenantBudget/SyncAPIKeyLimit and verify month rollover.
	tenant.BudgetPeriod = domain.BudgetPeriodMonthly
	tenant.BudgetLimitQuota = 4_000
	tenant.BudgetUsedQuota = 0
	tenant.BudgetPeriodKey = ""
	_ = st.TenantRepo().Update(ctx, tenant)
	_ = mgr.SyncTenantBudget(ctx, tenant)

	key.BudgetPeriod = domain.BudgetPeriodNone
	key.BudgetLimitQuota = 0
	_ = st.APIKeyRepo().Update(ctx, key)
	_ = mgr.SyncAPIKeyLimit(ctx, key)

	if _, err := mgr.Reserve(ctx, "m1-r1", tenant.ID, key.ID, 3_500); err != nil {
		t.Fatalf("m1-r1 reserve failed: %v", err)
	}
	if err := mgr.Settle(ctx, "m1-r1", tenant.ID, key.ID, 3_500); err != nil {
		t.Fatalf("m1-r1 settle failed: %v", err)
	}
	if _, err := mgr.Reserve(ctx, "m1-r2", tenant.ID, key.ID, 1_000); err == nil || !strings.Contains(err.Error(), "TENANT_BUDGET_EXCEEDED") {
		t.Fatalf("expected TENANT_BUDGET_EXCEEDED, got err=%v", err)
	}

	// Advance to 2027-01-01 -> monthly window resets cleanly.
	clockMu.Lock()
	now = time.Date(2027, 1, 1, 0, 1, 0, 0, time.UTC)
	clockMu.Unlock()

	if _, err := mgr.Reserve(ctx, "m2-r1", tenant.ID, key.ID, 3_500); err != nil {
		t.Fatalf("expected m2-r1 to succeed after monthly reset, got err=%v", err)
	}
}

func TestPeriodicBudgetCrossMidnightStreamNoUnderflow(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx := context.Background()
	st := memory.NewStore()
	tenant := &domain.Tenant{
		Name:             "cross-midnight-tenant",
		TotalQuota:       50_000,
		BudgetPeriod:     domain.BudgetPeriodDaily,
		BudgetLimitQuota: 5_000,
	}
	_ = st.TenantRepo().Create(ctx, tenant)
	key := &domain.APIKey{
		TenantID:   tenant.ID,
		Name:       "k-midnight",
		KeyPrefix:  "sk-fg-mid1",
		KeyHash:    "hash-midnight",
		QuotaLimit: -1,
	}
	_ = st.APIKeyRepo().Create(ctx, key)

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 30, 23, 59, 50, 0, time.UTC)
	mgr := NewManager(rdb, st.TenantRepo(), st.APIKeyRepo(), logger.New("warn", "text"))
	mgr.SetNowFn(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	// Request started just before midnight freezes 1,000.
	if _, err := mgr.Reserve(ctx, "req-midnight", tenant.ID, key.ID, 1_000); err != nil {
		t.Fatalf("Reserve req-midnight failed: %v", err)
	}

	// Midnight passes; a new day request runs and rolls Redis p_win -> 20261201.
	clockMu.Lock()
	now = time.Date(2026, 12, 1, 0, 0, 5, 0, time.UTC)
	clockMu.Unlock()

	if _, err := mgr.Reserve(ctx, "req-newday", tenant.ID, key.ID, 600); err != nil {
		t.Fatalf("Reserve req-newday failed: %v", err)
	}
	if err := mgr.Settle(ctx, "req-newday", tenant.ID, key.ID, 400); err != nil {
		t.Fatalf("Settle req-newday failed: %v", err)
	}

	// Yesterday's slow stream finally finishes and settles 700 -> must NOT underflow p_frozen or add 700 to today's budget!
	if err := mgr.Settle(ctx, "req-midnight", tenant.ID, key.ID, 700); err != nil {
		t.Fatalf("Settle req-midnight failed: %v", err)
	}

	tUsed, tFrozen, _ := mgr.GetTenantRuntimeBudget(ctx, tenant)
	if tUsed != 400 || tFrozen != 0 {
		t.Fatalf("expected clean new-day budget used=400 frozen=0, got used=%d frozen=%d", tUsed, tFrozen)
	}

	avail, frozen, _, _ := mgr.GetTenantRuntimeQuota(ctx, tenant.ID)
	if avail != 48_900 || frozen != 0 {
		t.Fatalf("expected exact lifetime balance avail=48900 frozen=0 (50000-400-700), got avail=%d frozen=%d", avail, frozen)
	}
}
