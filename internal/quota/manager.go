// Package quota implements two-phase atomic quota reservation, settlement, release,
// and background orphan reconciliation over Redis Lua.
package quota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/scripts/lua"
)

const (
	defaultLeaseMs           int64 = 300_000
	activeTenantsKey               = "fg:q:active_tenants"
	sentinelKey                    = "fg:q:sentinel"
	recoveryBaselineExposure int64 = 500_000 // $1.00 baseline safety threshold during Redis recovery
	degradedOutputCap              = 1024    // capped output tokens for high-risk low-balance tenants during lag window
)

// LagProvider reports currently unpersisted billing backlog (e.g. Kafka queue / consumer lag).
type LagProvider func(ctx context.Context) (pendingEvents int64, lagDuration time.Duration)

var (
	initHashIfMissingScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
    redis.call('HSET', KEYS[1],
        'avail', tostring(ARGV[1]),
        'frozen', '0',
        'p_period', tostring(ARGV[2]),
        'p_limit', tostring(ARGV[3]),
        'p_win', tostring(ARGV[4]),
        'p_used', tostring(ARGV[5]),
        'p_frozen', '0'
    )
    return 1
end
return 0
`)

	initKeyIfMissingScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
    redis.call('HSET', KEYS[1],
        'avail', tostring(ARGV[1]),
        'frozen', '0',
        'unlimited', tostring(ARGV[2]),
        'p_period', tostring(ARGV[3]),
        'p_limit', tostring(ARGV[4]),
        'p_win', tostring(ARGV[5]),
        'p_used', tostring(ARGV[6]),
        'p_frozen', '0'
    )
    return 1
end
return 0
`)

	creditIfExistsScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
    return redis.call('HINCRBY', KEYS[1], 'avail', tonumber(ARGV[1]))
end
return 0
`)

	syncTenantBudgetScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
    local old_period = redis.call('HGET', KEYS[1], 'p_period') or 'none'
    local old_win = redis.call('HGET', KEYS[1], 'p_win') or ''
    redis.call('HSET', KEYS[1], 'p_period', tostring(ARGV[1]), 'p_limit', tostring(ARGV[2]))
    if tostring(ARGV[3]) == '' then
        redis.call('HSET', KEYS[1], 'p_win', '', 'p_used', '0', 'p_frozen', '0')
    elseif old_period ~= tostring(ARGV[1]) or old_win ~= tostring(ARGV[3]) then
        redis.call('HSET', KEYS[1], 'p_win', tostring(ARGV[3]), 'p_used', tostring(ARGV[4]), 'p_frozen', '0')
    end
    return 1
end
return 0
`)

	syncKeyIfExistsScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
    local old_period = redis.call('HGET', KEYS[1], 'p_period') or 'none'
    local old_win = redis.call('HGET', KEYS[1], 'p_win') or ''
    local cur_frozen = tonumber(redis.call('HGET', KEYS[1], 'frozen') or '0') or 0
    local net_avail = tonumber(ARGV[1]) - cur_frozen
    if net_avail < 0 then net_avail = 0 end
    redis.call('HSET', KEYS[1],
        'avail', tostring(net_avail),
        'unlimited', tostring(ARGV[2]),
        'p_period', tostring(ARGV[3]),
        'p_limit', tostring(ARGV[4])
    )
    if tostring(ARGV[5]) == '' then
        redis.call('HSET', KEYS[1], 'p_win', '', 'p_used', '0', 'p_frozen', '0')
    elseif old_period ~= tostring(ARGV[3]) or old_win ~= tostring(ARGV[5]) then
        redis.call('HSET', KEYS[1], 'p_win', tostring(ARGV[5]), 'p_used', tostring(ARGV[6]), 'p_frozen', '0')
    end
    return 1
end
return 0
`)

	healTenantAvailScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
    local cur_avail = tonumber(redis.call('HGET', KEYS[1], 'avail') or '0') or 0
    local cur_frozen = tonumber(redis.call('HGET', KEYS[1], 'frozen') or '0') or 0
    local expected_total = tonumber(ARGV[1]) or 0
    local drift = expected_total - (cur_avail + cur_frozen)
    if drift ~= 0 then
        local new_avail = cur_avail + drift
        if new_avail < 0 then new_avail = 0 end
        redis.call('HSET', KEYS[1], 'avail', tostring(new_avail))
        return drift
    end
end
return 0
`)
)

// Manager implements domain.QuotaManager using Reserve/Settle/Release Redis Lua scripts.
type Manager struct {
	rdb        *redis.Client
	tenantRepo domain.TenantRepo
	apiKeyRepo domain.APIKeyRepo
	log        *slog.Logger

	reserveScript *redis.Script
	extendScript  *redis.Script
	settleScript  *redis.Script
	releaseScript *redis.Script

	sf          singleflight.Group
	leaseMs     int64
	nowFn       func() time.Time
	lagProvider LagProvider

	recoveryMu     sync.Mutex
	recoveryActive bool
}

// NewManager constructs a two-phase QuotaManager.
func NewManager(rdb *redis.Client, tenantRepo domain.TenantRepo, apiKeyRepo domain.APIKeyRepo, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	resRaw, err := lua.Scripts.ReadFile("quota_reserve.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded quota_reserve.lua: %v", err))
	}
	extRaw, err := lua.Scripts.ReadFile("quota_extend.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded quota_extend.lua: %v", err))
	}
	setRaw, err := lua.Scripts.ReadFile("quota_settle.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded quota_settle.lua: %v", err))
	}
	relRaw, err := lua.Scripts.ReadFile("quota_release.lua")
	if err != nil {
		panic(fmt.Sprintf("read embedded quota_release.lua: %v", err))
	}
	m := &Manager{
		rdb:           rdb,
		tenantRepo:    tenantRepo,
		apiKeyRepo:    apiKeyRepo,
		log:           log,
		reserveScript: redis.NewScript(string(resRaw)),
		extendScript:  redis.NewScript(string(extRaw)),
		settleScript:  redis.NewScript(string(setRaw)),
		releaseScript: redis.NewScript(string(relRaw)),
		leaseMs:       defaultLeaseMs,
		nowFn:         time.Now,
	}
	if rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = rdb.SetNX(ctx, sentinelKey, "1", 0).Err()
		cancel()
	}
	return m
}

// SetLagProvider injects a billing-pipeline backlog inspector used during Redis recovery windows.
func (m *Manager) SetLagProvider(fn LagProvider) {
	m.lagProvider = fn
}

// LeaseDuration returns the configured reservation lease duration.
func (m *Manager) LeaseDuration() time.Duration {
	return time.Duration(m.leaseMs) * time.Millisecond
}

// SetLeaseMs overrides the default reservation lease duration (used in tests and benchmarks).
func (m *Manager) SetLeaseMs(leaseMs int64) {
	m.leaseMs = leaseMs
}

// SetNowFn overrides the clock source (used in deterministic tests and benchmarks).
func (m *Manager) SetNowFn(fn func() time.Time) {
	m.nowFn = fn
}

func (m *Manager) setLeaseMsForTest(leaseMs int64) {
	m.SetLeaseMs(leaseMs)
}

func (m *Manager) setNowFnForTest(fn func() time.Time) {
	m.SetNowFn(fn)
}

func tenantTag(tid uint64) string {
	return fmt.Sprintf("{t:%d}", tid)
}

func acctKey(tid uint64) string {
	return fmt.Sprintf("fg:q:%s:acct", tenantTag(tid))
}

func apiKeyQuotaKey(tid, kid uint64) string {
	return fmt.Sprintf("fg:q:%s:key:%d", tenantTag(tid), kid)
}

func resvKey(tid uint64, reqID string) string {
	return fmt.Sprintf("fg:q:%s:resv:%s", tenantTag(tid), reqID)
}

func inflightZSetKey(tid uint64) string {
	return fmt.Sprintf("fg:q:%s:inflight", tenantTag(tid))
}

// Reserve atomically freezes reserveQuota from tenant (and sub-capped APIKey) available balances.
func (m *Manager) Reserve(ctx context.Context, reqID string, tenantID, keyID uint64, reserveQuota int64) (*domain.QuotaReservation, error) {
	if m.rdb == nil {
		return &domain.QuotaReservation{RequestID: reqID, TenantID: tenantID, APIKeyID: keyID, ReservedQuota: reserveQuota}, nil
	}
	if reserveQuota < 0 {
		reserveQuota = 0
	}

	keys := []string{
		acctKey(tenantID),
		apiKeyQuotaKey(tenantID, keyID),
		resvKey(tenantID, reqID),
		inflightZSetKey(tenantID),
	}

	for attempt := 0; attempt < 3; attempt++ {
		now := m.nowFn()
		nowMs := now.UnixMilli()
		dayWin := domain.BudgetWindowKey(domain.BudgetPeriodDaily, now)
		monthWin := domain.BudgetWindowKey(domain.BudgetPeriodMonthly, now)
		raw, err := m.reserveScript.Run(ctx, m.rdb, keys, reqID, keyID, reserveQuota, nowMs, m.leaseMs, dayWin, monthWin).Result()
		if err != nil {
			return nil, fmt.Errorf("quota reserve lua: %w", err)
		}
		arr, ok := raw.([]any)
		if !ok || len(arr) < 3 {
			return nil, fmt.Errorf("unexpected quota reserve lua return: %#v", raw)
		}

		code := toInt64(arr[0])
		status, _ := arr[1].(string)
		val := toInt64(arr[2])

		switch code {
		case -1:
			if err := m.hydrateTenant(ctx, tenantID); err != nil {
				return nil, err
			}
			continue
		case -2:
			if err := m.hydrateAPIKey(ctx, tenantID, keyID); err != nil {
				return nil, err
			}
			continue
		case 0:
			return nil, domain.ErrInsufficientQuota(fmt.Sprintf("%s (available=%d, required=%d)", status, val, reserveQuota))
		case 1:
			_ = m.rdb.SAdd(ctx, activeTenantsKey, strconv.FormatUint(tenantID, 10)).Err()
			return &domain.QuotaReservation{
				RequestID:     reqID,
				TenantID:      tenantID,
				APIKeyID:      keyID,
				ReservedQuota: val,
			}, nil
		default:
			return nil, fmt.Errorf("unknown quota reserve code %d (%s)", code, status)
		}
	}
	return nil, fmt.Errorf("quota reserve exceeded hydration retries for tenant=%d", tenantID)
}

// ExtendReserve atomically freezes an additional deltaQuota and renews the inflight lease TTL
// for an active RESERVED streaming request. Pass deltaQuota=0 for lease-only renewal.
func (m *Manager) ExtendReserve(ctx context.Context, reqID string, tenantID, keyID uint64, deltaQuota int64) (int64, error) {
	if m.rdb == nil {
		return deltaQuota, nil
	}
	if deltaQuota < 0 {
		deltaQuota = 0
	}
	keys := []string{
		acctKey(tenantID),
		apiKeyQuotaKey(tenantID, keyID),
		resvKey(tenantID, reqID),
		inflightZSetKey(tenantID),
	}
	nowMs := m.nowFn().UnixMilli()
	raw, err := m.extendScript.Run(ctx, m.rdb, keys, reqID, deltaQuota, nowMs, m.leaseMs).Result()
	if err != nil {
		return 0, fmt.Errorf("quota extend lua: %w", err)
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) < 3 {
		return 0, fmt.Errorf("unexpected quota extend return: %#v", raw)
	}
	code := toInt64(arr[0])
	status, _ := arr[1].(string)
	val := toInt64(arr[2])
	if code != 1 {
		return val, domain.ErrInsufficientQuota(fmt.Sprintf("%s (available=%d, delta=%d)", status, val, deltaQuota))
	}
	return val, nil
}

// EvaluateRecoveryDegradation detects when Redis restarted empty while billing events are still lagging
// in Kafka/WAL, and applies graded degradation ONLY to low-balance edge tenants (wealthy tenants run full speed).
func (m *Manager) EvaluateRecoveryDegradation(ctx context.Context, tenant *domain.Tenant, key *domain.APIKey) (degraded bool, maxOutputCap int) {
	if m.rdb == nil || tenant == nil {
		return false, 0
	}
	// Check whether Redis sentinel survived; a missing sentinel signals an empty Redis restart.
	exists, err := m.rdb.Exists(ctx, sentinelKey).Result()
	if err == nil && exists == 0 {
		m.recoveryMu.Lock()
		m.recoveryActive = true
		m.recoveryMu.Unlock()
		_ = m.rdb.Set(ctx, sentinelKey, "1", 0).Err()
		m.log.Warn("redis quota sentinel missing (detected empty restart); enabling graded recovery protection")
	}

	m.recoveryMu.Lock()
	inRecovery := m.recoveryActive
	m.recoveryMu.Unlock()
	if !inRecovery {
		return false, 0
	}

	var lagEvents int64
	var lagDur time.Duration
	if m.lagProvider != nil {
		lagEvents, lagDur = m.lagProvider(ctx)
		if lagEvents <= 0 && lagDur <= 0 {
			m.recoveryMu.Lock()
			m.recoveryActive = false
			m.recoveryMu.Unlock()
			return false, 0
		}
	} else {
		// Without an explicit lag provider, clear recovery after sentinel is restored.
		m.recoveryMu.Lock()
		m.recoveryActive = false
		m.recoveryMu.Unlock()
		return false, 0
	}

	// Worst-case unpersisted spend exposure: max($1 baseline, tenant TPM burn rate * lagSec * 2).
	lagSec := lagDur.Seconds()
	if lagSec < 1 && lagEvents > 0 {
		lagSec = 1
	}
	tpm := tenant.TPMLimit
	if tpm <= 0 {
		tpm = 500_000
	}
	// Conservative blended rate ~1,500 micro_quota per 1K tokens => 1.5 mq/token.
	rateBasedExposure := int64(float64(tpm)/60.0*1.5*lagSec*2.0) + lagEvents*2000
	exposure := max(recoveryBaselineExposure, rateBasedExposure)

	avail := max(int64(0), tenant.AvailableQuota())
	if key != nil && !key.IsUnlimited() {
		avail = min(avail, max(int64(0), key.QuotaLimit-key.UsedQuota))
	}
	if avail <= exposure {
		return true, degradedOutputCap
	}
	return false, 0
}

// HealTenantBalanceDrift reconciles Redis (avail + frozen) against MySQL total_quota - used_quota.
// Returns the signed drift corrected (0 if already consistent or not hydrated).
func (m *Manager) HealTenantBalanceDrift(ctx context.Context, tenantID uint64, expectedAvail int64) (int64, error) {
	if m.rdb == nil {
		return 0, nil
	}
	if expectedAvail < 0 {
		expectedAvail = 0
	}
	raw, err := healTenantAvailScript.Run(ctx, m.rdb, []string{acctKey(tenantID)}, expectedAvail).Result()
	if err != nil {
		return 0, err
	}
	return toInt64(raw), nil
}

// Settle reconciles a reservation with actualQuota, returning any surplus back to avail.
func (m *Manager) Settle(ctx context.Context, reqID string, tenantID, keyID uint64, actualQuota int64) error {
	_, err := m.SettleWithStatus(ctx, reqID, tenantID, keyID, actualQuota)
	return err
}

// SettleWithStatus runs quota_settle.lua and returns the transition status string for diagnostics/tests.
func (m *Manager) SettleWithStatus(ctx context.Context, reqID string, tenantID, keyID uint64, actualQuota int64) (string, error) {
	if m.rdb == nil {
		return "NOOP", nil
	}
	keys := []string{
		acctKey(tenantID),
		apiKeyQuotaKey(tenantID, keyID),
		resvKey(tenantID, reqID),
		inflightZSetKey(tenantID),
	}
	raw, err := m.settleScript.Run(ctx, m.rdb, keys, reqID, actualQuota).Result()
	if err != nil {
		return "", fmt.Errorf("quota settle lua: %w", err)
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) < 2 {
		return "", fmt.Errorf("unexpected quota settle return: %#v", raw)
	}
	status, _ := arr[1].(string)
	return status, nil
}

// Release rolls back a RESERVED pre-authorization back into available balance.
func (m *Manager) Release(ctx context.Context, reqID string, tenantID, keyID uint64) error {
	_, err := m.ReleaseWithStatus(ctx, reqID, tenantID, keyID)
	return err
}

// ReleaseWithStatus runs quota_release.lua and returns the transition status string.
func (m *Manager) ReleaseWithStatus(ctx context.Context, reqID string, tenantID, keyID uint64) (string, error) {
	if m.rdb == nil {
		return "NOOP", nil
	}
	keys := []string{
		acctKey(tenantID),
		apiKeyQuotaKey(tenantID, keyID),
		resvKey(tenantID, reqID),
		inflightZSetKey(tenantID),
	}
	raw, err := m.releaseScript.Run(ctx, m.rdb, keys, reqID).Result()
	if err != nil {
		return "", fmt.Errorf("quota release lua: %w", err)
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) < 2 {
		return "", fmt.Errorf("unexpected quota release return: %#v", raw)
	}
	status, _ := arr[1].(string)
	return status, nil
}

// CreditTenant atomically adds deltaQuota to an already-hydrated tenant Redis balance.
func (m *Manager) CreditTenant(ctx context.Context, tenantID uint64, deltaQuota int64) error {
	if m.rdb == nil || deltaQuota == 0 {
		return nil
	}
	return creditIfExistsScript.Run(ctx, m.rdb, []string{acctKey(tenantID)}, deltaQuota).Err()
}

// SyncTenantBudget updates cached Redis periodic budget policy fields if currently hydrated.
func (m *Manager) SyncTenantBudget(ctx context.Context, t *domain.Tenant) error {
	if m.rdb == nil || t == nil {
		return nil
	}
	now := m.nowFn()
	period, limit, win, used := normalizeBudgetArgs(t.BudgetPeriod, t.BudgetLimitQuota, t.BudgetPeriodKey, t.BudgetUsedQuota, now)
	return syncTenantBudgetScript.Run(ctx, m.rdb, []string{acctKey(t.ID)}, period, limit, win, used).Err()
}

// SyncAPIKeyLimit updates cached Redis APIKey sub-cap and periodic budget metadata if currently hydrated.
func (m *Manager) SyncAPIKeyLimit(ctx context.Context, k *domain.APIKey) error {
	if m.rdb == nil || k == nil {
		return nil
	}
	unlimited := 0
	var avail int64
	if k.IsUnlimited() {
		unlimited = 1
	} else {
		avail = max(0, k.QuotaLimit-k.UsedQuota)
	}
	now := m.nowFn()
	period, limit, win, used := normalizeBudgetArgs(k.BudgetPeriod, k.BudgetLimitQuota, k.BudgetPeriodKey, k.BudgetUsedQuota, now)
	return syncKeyIfExistsScript.Run(ctx, m.rdb, []string{apiKeyQuotaKey(k.TenantID, k.ID)}, avail, unlimited, period, limit, win, used).Err()
}

// GetTenantRuntimeQuota reads live Redis avail & frozen balances if hydrated.
func (m *Manager) GetTenantRuntimeQuota(ctx context.Context, tenantID uint64) (avail, frozen int64, exists bool, err error) {
	if m.rdb == nil {
		return 0, 0, false, nil
	}
	vals, err := m.rdb.HGetAll(ctx, acctKey(tenantID)).Result()
	if err != nil {
		return 0, 0, false, err
	}
	if len(vals) == 0 {
		return 0, 0, false, nil
	}
	avail, _ = strconv.ParseInt(vals["avail"], 10, 64)
	frozen, _ = strconv.ParseInt(vals["frozen"], 10, 64)
	return avail, frozen, true, nil
}

// EffectiveAvailableQuota returns the tightest live spendable micro_quota across tenant lifetime balance,
// tenant periodic budget, API key sub-cap, and API key periodic budget.
func (m *Manager) EffectiveAvailableQuota(ctx context.Context, tenant *domain.Tenant, key *domain.APIKey) int64 {
	if tenant == nil {
		return 0
	}
	eff := max(int64(0), tenant.AvailableQuota())
	if avail, _, exists, err := m.GetTenantRuntimeQuota(ctx, tenant.ID); err == nil && exists {
		eff = max(int64(0), avail)
	}
	if tenant.BudgetLimitQuota > 0 && domain.NormalizeBudgetPeriod(tenant.BudgetPeriod) != "" && domain.NormalizeBudgetPeriod(tenant.BudgetPeriod) != domain.BudgetPeriodNone {
		used, frozen, _ := m.GetTenantRuntimeBudget(ctx, tenant)
		rem := max(int64(0), tenant.BudgetLimitQuota-used-frozen)
		eff = min(eff, rem)
	}
	if key != nil {
		if !key.IsUnlimited() {
			keyAvail := max(int64(0), key.QuotaLimit-key.UsedQuota)
			if m.rdb != nil {
				if vals, err := m.rdb.HGetAll(ctx, apiKeyQuotaKey(tenant.ID, key.ID)).Result(); err == nil && len(vals) > 0 {
					if v, pErr := strconv.ParseInt(vals["avail"], 10, 64); pErr == nil {
						keyAvail = max(int64(0), v)
					}
				}
			}
			eff = min(eff, keyAvail)
		}
		if key.BudgetLimitQuota > 0 && domain.NormalizeBudgetPeriod(key.BudgetPeriod) != "" && domain.NormalizeBudgetPeriod(key.BudgetPeriod) != domain.BudgetPeriodNone {
			used, frozen, _ := m.GetAPIKeyRuntimeBudget(ctx, key)
			rem := max(int64(0), key.BudgetLimitQuota-used-frozen)
			eff = min(eff, rem)
		}
	}
	return max(int64(0), eff)
}

// GetTenantRuntimeBudget returns live periodic budget usage, frozen amount, and next reset time for tenant.
func (m *Manager) GetTenantRuntimeBudget(ctx context.Context, t *domain.Tenant) (used, frozen int64, resetAt *time.Time) {
	if t == nil {
		return 0, 0, nil
	}
	return m.readRuntimeBudget(ctx, acctKey(t.ID), t.BudgetPeriod, t.BudgetPeriodKey, t.BudgetUsedQuota)
}

// GetAPIKeyRuntimeBudget returns live periodic budget usage, frozen amount, and next reset time for key.
func (m *Manager) GetAPIKeyRuntimeBudget(ctx context.Context, k *domain.APIKey) (used, frozen int64, resetAt *time.Time) {
	if k == nil {
		return 0, 0, nil
	}
	return m.readRuntimeBudget(ctx, apiKeyQuotaKey(k.TenantID, k.ID), k.BudgetPeriod, k.BudgetPeriodKey, k.BudgetUsedQuota)
}

func (m *Manager) readRuntimeBudget(ctx context.Context, redisKey, rawPeriod, dbWin string, dbUsed int64) (used, frozen int64, resetAt *time.Time) {
	now := m.nowFn()
	period := domain.NormalizeBudgetPeriod(rawPeriod)
	if period == "" || period == domain.BudgetPeriodNone {
		return 0, 0, nil
	}
	resetAt = domain.NextBudgetResetTime(period, now)
	targetWin := domain.BudgetWindowKey(period, now)
	used = domain.EffectiveBudgetUsed(period, dbWin, dbUsed, now)

	if m.rdb == nil {
		return used, 0, resetAt
	}
	vals, err := m.rdb.HGetAll(ctx, redisKey).Result()
	if err != nil || len(vals) == 0 {
		return used, 0, resetAt
	}
	if vals["p_win"] != targetWin || domain.NormalizeBudgetPeriod(vals["p_period"]) != period {
		return 0, 0, resetAt
	}
	used, _ = strconv.ParseInt(vals["p_used"], 10, 64)
	frozen, _ = strconv.ParseInt(vals["p_frozen"], 10, 64)
	return used, frozen, resetAt
}

// GetReservationInfo reads keyID and reserved quota for an existing reservation hash.
func (m *Manager) GetReservationInfo(ctx context.Context, tenantID uint64, reqID string) (keyID uint64, reserved int64, ok bool, err error) {
	if m.rdb == nil {
		return 0, 0, false, nil
	}
	vals, err := m.rdb.HGetAll(ctx, resvKey(tenantID, reqID)).Result()
	if err != nil {
		return 0, 0, false, err
	}
	if len(vals) == 0 {
		return 0, 0, false, nil
	}
	keyID, _ = strconv.ParseUint(vals["kid"], 10, 64)
	reserved, _ = strconv.ParseInt(vals["reserved"], 10, 64)
	return keyID, reserved, true, nil
}

func normalizeBudgetArgs(rawPeriod string, limit int64, dbWin string, dbUsed int64, now time.Time) (period string, pLimit int64, targetWin string, used int64) {
	period = domain.NormalizeBudgetPeriod(rawPeriod)
	if period == "" {
		period = domain.BudgetPeriodNone
	}
	pLimit = max(int64(0), limit)
	targetWin = domain.BudgetWindowKey(period, now)
	used = domain.EffectiveBudgetUsed(period, dbWin, dbUsed, now)
	return period, pLimit, targetWin, used
}

func (m *Manager) hydrateTenant(ctx context.Context, tenantID uint64) error {
	_, err, _ := m.sf.Do(fmt.Sprintf("hydrate:t:%d", tenantID), func() (any, error) {
		t, err := m.tenantRepo.GetByID(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.ErrNotFound("tenant not found")
		}
		avail := max(int64(0), t.AvailableQuota())
		period, pLimit, win, used := normalizeBudgetArgs(t.BudgetPeriod, t.BudgetLimitQuota, t.BudgetPeriodKey, t.BudgetUsedQuota, m.nowFn())
		if err := initHashIfMissingScript.Run(ctx, m.rdb, []string{acctKey(tenantID)}, avail, period, pLimit, win, used).Err(); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return err
}

func (m *Manager) hydrateAPIKey(ctx context.Context, tenantID, keyID uint64) error {
	_, err, _ := m.sf.Do(fmt.Sprintf("hydrate:k:%d:%d", tenantID, keyID), func() (any, error) {
		k, err := m.apiKeyRepo.GetByID(ctx, keyID)
		if err != nil {
			return nil, err
		}
		if k == nil {
			return nil, domain.ErrNotFound("api key not found")
		}
		unlimited := 0
		var avail int64
		if k.IsUnlimited() {
			unlimited = 1
		} else {
			avail = max(int64(0), k.QuotaLimit-k.UsedQuota)
		}
		period, pLimit, win, used := normalizeBudgetArgs(k.BudgetPeriod, k.BudgetLimitQuota, k.BudgetPeriodKey, k.BudgetUsedQuota, m.nowFn())
		if err := initKeyIfMissingScript.Run(ctx, m.rdb, []string{apiKeyQuotaKey(tenantID, keyID)}, avail, unlimited, period, pLimit, win, used).Err(); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return err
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
		var err error
		_ = errors.Is(err, nil)
		return 0
	}
}
