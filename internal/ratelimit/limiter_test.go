package ratelimit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestInflightCapAndZombieSlotCleanup(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	lim := NewLimiter(rdb)
	lim.setLeaseMsForTest(80)

	var clockMu sync.Mutex
	now := time.Unix(1700000040, 0) // cleanly inside a minute bucket
	lim.setNowFnForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	tenant := &domain.Tenant{ID: 1, RPMLimit: 100, TPMLimit: 100000, MaxInflight: 10}
	key := &domain.APIKey{ID: 1, TenantID: 1, RPMLimit: 100, TPMLimit: 100000, MaxInflight: 2}
	ctx := context.Background()

	res1, err := lim.Acquire(ctx, "req-1", tenant, key, 10)
	if err != nil || !res1.Allowed || res1.CurrentInflight != 1 {
		t.Fatalf("req-1 failed: %+v err=%v", res1, err)
	}
	res2, err := lim.Acquire(ctx, "req-2", tenant, key, 10)
	if err != nil || !res2.Allowed || res2.CurrentInflight != 2 {
		t.Fatalf("req-2 failed: %+v err=%v", res2, err)
	}
	res3, err := lim.Acquire(ctx, "req-3", tenant, key, 10)
	if err != nil || res3.Allowed || res3.RejectReason != "KEY_INFLIGHT_EXCEEDED" {
		t.Fatalf("expected KEY_INFLIGHT_EXCEEDED for req-3, got %+v err=%v", res3, err)
	}

	// Complete req-1 frees one slot immediately.
	if err := lim.Complete(ctx, "req-1", 1, 1, 5); err != nil {
		t.Fatalf("Complete req-1 failed: %v", err)
	}
	// Idempotent second Complete should be harmless.
	if err := lim.Complete(ctx, "req-1", 1, 1, 50000); err != nil {
		t.Fatalf("duplicate Complete req-1 failed: %v", err)
	}

	res3Retry, err := lim.Acquire(ctx, "req-3", tenant, key, 10)
	if err != nil || !res3Retry.Allowed {
		t.Fatalf("expected req-3 allowed after req-1 Complete, got %+v err=%v", res3Retry, err)
	}

	// Simulate crashed handler leaving req-2 & req-3 dangling past lease_ms (80ms).
	clockMu.Lock()
	now = now.Add(150 * time.Millisecond)
	clockMu.Unlock()

	res4, err := lim.Acquire(ctx, "req-4", tenant, key, 10)
	if err != nil || !res4.Allowed || res4.CurrentInflight != 1 {
		t.Fatalf("expected expired zombie slots purged and req-4 allowed, got %+v err=%v", res4, err)
	}
}

func TestWeightedSlidingWindowRPM(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	lim := NewLimiter(rdb)
	var clockMu sync.Mutex
	// Minute boundary base: 1700000040 is 1700000040 / 60 = 28333334 min exact? Let's align explicitly.
	baseMin := time.Unix(28333334*60, 0)
	now := baseMin
	lim.setNowFnForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	tenant := &domain.Tenant{ID: 1, RPMLimit: 100, TPMLimit: 1000000, MaxInflight: 50}
	key := &domain.APIKey{ID: 2, TenantID: 1, RPMLimit: 4, TPMLimit: 1000000, MaxInflight: 50}
	ctx := context.Background()

	// Use all 4 requests in minute N.
	for i := 0; i < 4; i++ {
		reqID := string(rune('a'+i)) + "-m0"
		res, err := lim.Acquire(ctx, reqID, tenant, key, 10)
		if err != nil || !res.Allowed {
			t.Fatalf("minute 0 req %d unexpected deny: %+v err=%v", i, res, err)
		}
		_ = lim.Complete(ctx, reqID, 1, 2, 0)
	}

	// Move 15s into minute N+1: prev weight = 0.75 => est = 4 * 0.75 = 3.0 -> allows 1 request (est+1 = 4 <= 4), blocks 2nd (4+1 = 5 > 4)!
	clockMu.Lock()
	now = baseMin.Add(75 * time.Second)
	clockMu.Unlock()

	resAllow, err := lim.Acquire(ctx, "m1-ok", tenant, key, 10)
	if err != nil || !resAllow.Allowed {
		t.Fatalf("expected 1 allowed request at 15s into next minute, got %+v err=%v", resAllow, err)
	}
	_ = lim.Complete(ctx, "m1-ok", 1, 2, 0)

	resDeny, err := lim.Acquire(ctx, "m1-deny", tenant, key, 10)
	if err != nil || resDeny.Allowed || resDeny.RejectReason != "KEY_RPM_EXCEEDED" {
		t.Fatalf("expected KEY_RPM_EXCEEDED due to sliding window weight, got %+v err=%v", resDeny, err)
	}
}

func TestDelayedRefillTPMOverdraftAndRecovery(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	lim := NewLimiter(rdb)
	var clockMu sync.Mutex
	now := time.Unix(28333334*60, 0)
	lim.setNowFnForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	tenant := &domain.Tenant{ID: 1, RPMLimit: 1000, TPMLimit: 1000000, MaxInflight: 50}
	key := &domain.APIKey{ID: 3, TenantID: 1, RPMLimit: 1000, TPMLimit: 600, MaxInflight: 50} // 10 tokens/sec
	ctx := context.Background()

	// Acquire with small prompt (100 tokens), leaving 500 tokens.
	res, err := lim.Acquire(ctx, "tpm-1", tenant, key, 100)
	if err != nil || !res.Allowed {
		t.Fatalf("initial TPM acquire failed: %+v err=%v", res, err)
	}
	// Stream generates 800 completion tokens -> bucket drops to 500 - 800 = -300 (overdraft).
	if err := lim.Complete(ctx, "tpm-1", 1, 3, 800); err != nil {
		t.Fatalf("Complete overdraft failed: %v", err)
	}

	// Immediate next request needing 50 tokens must be throttled with KEY_TPM_EXCEEDED.
	resBlocked, err := lim.Acquire(ctx, "tpm-2", tenant, key, 50)
	if err != nil || resBlocked.Allowed || resBlocked.RejectReason != "KEY_TPM_EXCEEDED" || resBlocked.RetryAfterSec <= 0 {
		t.Fatalf("expected KEY_TPM_EXCEEDED while negative, got %+v err=%v", resBlocked, err)
	}

	// Advance 40 seconds (40s * 10 tokens/s = +400 tokens => -300 + 400 = +100 tokens).
	clockMu.Lock()
	now = now.Add(40 * time.Second)
	clockMu.Unlock()

	resRecovered, err := lim.Acquire(ctx, "tpm-3", tenant, key, 50)
	if err != nil || !resRecovered.Allowed {
		t.Fatalf("expected TPM recovery after 40s, got %+v err=%v", resRecovered, err)
	}
}
