// Package ratelimit implements multi-dimensional distributed rate limiting
// (in-flight SSE streams, weighted sliding-window RPM, and delayed-refill TPM) via Redis Lua.
package ratelimit

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/scripts/lua"
)

const defaultLeaseMs int64 = 300_000 // 5 minutes per active stream slot

// Limiter implements domain.RateLimiter using atomic embedded Redis Lua scripts.
type Limiter struct {
	rdb            *redis.Client
	acquireScript  *redis.Script
	completeScript *redis.Script
	leaseMs        int64
	nowFn          func() time.Time

	limitsMu sync.RWMutex
	limits   map[string][2]int // "<tid>:<kid>" -> [tenantTPMLimit, keyTPMLimit]
}

// NewLimiter constructs a Limiter wired to rdb.
func NewLimiter(rdb *redis.Client) *Limiter {
	acqRaw, err := lua.Scripts.ReadFile("ratelimit_acquire.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded ratelimit_acquire.lua: %v", err))
	}
	compRaw, err := lua.Scripts.ReadFile("ratelimit_complete.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded ratelimit_complete.lua: %v", err))
	}
	return &Limiter{
		rdb:            rdb,
		acquireScript:  redis.NewScript(string(acqRaw)),
		completeScript: redis.NewScript(string(compRaw)),
		leaseMs:        defaultLeaseMs,
		nowFn:          time.Now,
		limits:         make(map[string][2]int),
	}
}

func (l *Limiter) setLeaseMsForTest(leaseMs int64) {
	l.leaseMs = leaseMs
}

func (l *Limiter) setNowFnForTest(fn func() time.Time) {
	l.nowFn = fn
}

func tenantTag(tid uint64) string {
	return fmt.Sprintf("{t:%d}", tid)
}

func inflightKeys(tid, kid uint64) (string, string) {
	tag := tenantTag(tid)
	return fmt.Sprintf("fg:rl:%s:t_inf", tag), fmt.Sprintf("fg:rl:%s:k:%d:inf", tag, kid)
}

func tpmKeys(tid, kid uint64) (string, string) {
	tag := tenantTag(tid)
	return fmt.Sprintf("fg:rl:%s:t_tpm", tag), fmt.Sprintf("fg:rl:%s:k:%d:tpm", tag, kid)
}

func rpmKeys(tid, kid uint64, minBucket int64) (tPrev, tCurr, kPrev, kCurr string) {
	tag := tenantTag(tid)
	prev := minBucket - 1
	tPrev = fmt.Sprintf("fg:rl:%s:t_rpm:%d", tag, prev)
	tCurr = fmt.Sprintf("fg:rl:%s:t_rpm:%d", tag, minBucket)
	kPrev = fmt.Sprintf("fg:rl:%s:k:%d:rpm:%d", tag, kid, prev)
	kCurr = fmt.Sprintf("fg:rl:%s:k:%d:rpm:%d", tag, kid, minBucket)
	return tPrev, tCurr, kPrev, kCurr
}

func limitCacheKey(tid, kid uint64) string {
	return strconv.FormatUint(tid, 10) + ":" + strconv.FormatUint(kid, 10)
}

func (l *Limiter) rememberLimits(tid, kid uint64, tTPM, kTPM int) {
	key := limitCacheKey(tid, kid)
	l.limitsMu.Lock()
	l.limits[key] = [2]int{tTPM, kTPM}
	l.limitsMu.Unlock()
}

func (l *Limiter) recallLimits(tid, kid uint64) (int, int) {
	key := limitCacheKey(tid, kid)
	l.limitsMu.RLock()
	vals, ok := l.limits[key]
	l.limitsMu.RUnlock()
	if !ok {
		return 0, 0
	}
	return vals[0], vals[1]
}

// Acquire atomically checks and reserves In-flight, RPM, and Prompt TPM limits across tenant & key scopes.
func (l *Limiter) Acquire(ctx context.Context, reqID string, tenant *domain.Tenant, key *domain.APIKey, estPromptTokens int) (*domain.RateLimitResult, error) {
	if l.rdb == nil {
		return &domain.RateLimitResult{Allowed: true}, nil
	}

	l.rememberLimits(tenant.ID, key.ID, tenant.TPMLimit, key.TPMLimit)

	now := l.nowFn()
	nowMs := now.UnixMilli()
	minBucket := nowMs / 60000
	elapsedMs := nowMs % 60000

	tInf, kInf := inflightKeys(tenant.ID, key.ID)
	tTPM, kTPM := tpmKeys(tenant.ID, key.ID)
	tPrev, tCurr, kPrev, kCurr := rpmKeys(tenant.ID, key.ID, minBucket)

	keys := []string{tInf, tPrev, tCurr, tTPM, kInf, kPrev, kCurr, kTPM}
	args := []any{
		nowMs,
		elapsedMs,
		reqID,
		l.leaseMs,
		estPromptTokens,
		tenant.MaxInflight,
		tenant.RPMLimit,
		tenant.TPMLimit,
		key.MaxInflight,
		key.RPMLimit,
		key.TPMLimit,
	}

	raw, err := l.acquireScript.Run(ctx, l.rdb, keys, args...).Result()
	if err != nil {
		return nil, fmt.Errorf("ratelimit acquire lua: %w", err)
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) < 4 {
		return nil, fmt.Errorf("unexpected ratelimit acquire lua return: %#v", raw)
	}

	allowed := toInt64(arr[0]) == 1
	reason, _ := arr[1].(string)
	retryAfter := int(toInt64(arr[2]))
	curInflight := int(toInt64(arr[3]))

	return &domain.RateLimitResult{
		Allowed:         allowed,
		RejectReason:    reason,
		RetryAfterSec:   retryAfter,
		CurrentInflight: curInflight,
	}, nil
}

// Complete releases the in-flight stream slot and back-fills actualCompletionTokens into the TPM buckets.
func (l *Limiter) Complete(ctx context.Context, reqID string, tenantID, keyID uint64, actualCompletionTokens int) error {
	if l.rdb == nil {
		return nil
	}
	tInf, kInf := inflightKeys(tenantID, keyID)
	tTPM, kTPM := tpmKeys(tenantID, keyID)
	tLimit, kLimit := l.recallLimits(tenantID, keyID)

	nowMs := l.nowFn().UnixMilli()
	keys := []string{tInf, tTPM, kInf, kTPM}
	args := []any{nowMs, reqID, actualCompletionTokens, tLimit, kLimit}
	if err := l.completeScript.Run(ctx, l.rdb, keys, args...).Err(); err != nil {
		return fmt.Errorf("ratelimit complete lua: %w", err)
	}
	return nil
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	default:
		return 0
	}
}
