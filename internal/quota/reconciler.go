package quota

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
)

const (
	reconcilerLockKey = "fg:q:reconciler:lock"
	reconcilerLockTTL = 30 * time.Second
)

var releaseLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
    return redis.call('DEL', KEYS[1])
end
return 0
`)

// Reconciler periodically scans expired in-flight quota reservations and either settles
// persisted transactions or rolls back orphan frozen balances caused by gateway crashes.
// Multi-instance deployments coordinate via a Redis distributed leader lock.
type Reconciler struct {
	rdb         *redis.Client
	quotaMgr    *Manager
	ledgerRepo  domain.LedgerRepo
	tenantRepo  domain.TenantRepo
	sink        domain.UsageEventSink
	lagProvider LagProvider
	nodeID      string
	log         *slog.Logger
}

// NewReconciler constructs an orphan reservation Reconciler.
func NewReconciler(
	rdb *redis.Client,
	quotaMgr *Manager,
	ledgerRepo domain.LedgerRepo,
	sink domain.UsageEventSink,
	log *slog.Logger,
) *Reconciler {
	if log == nil {
		log = slog.Default()
	}
	return &Reconciler{
		rdb:        rdb,
		quotaMgr:   quotaMgr,
		ledgerRepo: ledgerRepo,
		nodeID:     idgen.NewUUIDv7(),
		log:        log,
		sink:       sink,
	}
}

// SetDriftHealing wires optional TenantRepo and LagProvider for periodic Redis-vs-MySQL balance self-healing.
func (r *Reconciler) SetDriftHealing(tenantRepo domain.TenantRepo, lagProvider LagProvider) {
	r.tenantRepo = tenantRepo
	r.lagProvider = lagProvider
}

// Start runs ReconcileOnce on interval until ctx is canceled.
func (r *Reconciler) Start(ctx context.Context, interval time.Duration) {
	if r.rdb == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		pass := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pass++
				if count, err := r.ReconcileOnce(ctx); err != nil {
					r.log.Warn("quota reconcile pass error", slog.Any("err", err))
				} else if count > 0 {
					r.log.Info("quota reconciler cleaned orphan reservations", slog.Int("reconciled", count))
				}
				// Periodically heal any Redis-vs-MySQL drift (e.g. post-AOF restart) once Kafka lag is zero.
				if pass%4 == 0 {
					if healed, err := r.HealDriftOnce(ctx); err != nil {
						r.log.Warn("quota drift healing error", slog.Any("err", err))
					} else if healed > 0 {
						r.log.Info("quota reconciler self-healed redis balance drift", slog.Int("tenants_healed", healed))
					}
				}
			}
		}
	}()
}

func (r *Reconciler) acquireLeaderLock(ctx context.Context) (bool, error) {
	return r.rdb.SetNX(ctx, reconcilerLockKey, r.nodeID, reconcilerLockTTL).Result()
}

func (r *Reconciler) releaseLeaderLock() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = releaseLockScript.Run(ctx, r.rdb, []string{reconcilerLockKey}, r.nodeID).Err()
}

// ReconcileOnce inspects all active tenants for expired inflight reservations and reconciles them.
// Coordinates across gateway instances using a Redis distributed leader lock.
func (r *Reconciler) ReconcileOnce(ctx context.Context) (int, error) {
	if r.rdb == nil {
		return 0, nil
	}
	acquired, err := r.acquireLeaderLock(ctx)
	if err != nil {
		return 0, err
	}
	if !acquired {
		return 0, nil
	}
	defer r.releaseLeaderLock()

	tenantStrs, err := r.rdb.SMembers(ctx, activeTenantsKey).Result()
	if err != nil {
		return 0, err
	}

	nowMsStr := strconv.FormatInt(r.quotaMgr.nowFn().UnixMilli(), 10)
	reconciledCount := 0

	for _, tStr := range tenantStrs {
		tid, err := strconv.ParseUint(tStr, 10, 64)
		if err != nil || tid == 0 {
			continue
		}
		zKey := inflightZSetKey(tid)
		expiredIDs, err := r.rdb.ZRangeByScore(ctx, zKey, &redis.ZRangeBy{
			Min:    "-inf",
			Max:    nowMsStr,
			Offset: 0,
			Count:  100,
		}).Result()
		if err != nil {
			r.log.Warn("scan expired inflight reservations failed", slog.Uint64("tenant_id", tid), slog.Any("err", err))
			continue
		}

		for _, reqID := range expiredIDs {
			kid, reserved, _, _ := r.quotaMgr.GetReservationInfo(ctx, tid, reqID)

			var usageRow *domain.UsageLog
			if r.ledgerRepo != nil {
				usageRow, err = r.ledgerRepo.GetUsageLogByRequestID(ctx, reqID)
				if err != nil {
					r.log.Warn("lookup usage log during reconcile failed", slog.String("request_id", reqID), slog.Any("err", err))
					continue
				}
			}

			if usageRow != nil {
				if err := r.quotaMgr.Settle(ctx, reqID, tid, kid, usageRow.CostQuota); err != nil {
					r.log.Warn("reconcile settle failed", slog.String("request_id", reqID), slog.Any("err", err))
					continue
				}
			} else {
				status, err := r.quotaMgr.ReleaseWithStatus(ctx, reqID, tid, kid)
				if err != nil {
					r.log.Warn("reconcile release failed", slog.String("request_id", reqID), slog.Any("err", err))
					continue
				}
				if status == "RELEASED" && r.sink != nil {
					_ = r.sink.Publish(ctx, &domain.UsageSettledEvent{
						RequestID:     reqID,
						TenantID:      tid,
						APIKeyID:      kid,
						StatusCode:    499,
						ReservedQuota: reserved,
						CostQuota:     0,
						FinishStatus:  "reconciled",
						ErrorCode:     "orphan_lease_expired",
						CreatedAt:     time.Now().UTC(),
					})
				}
			}
			reconciledCount++
		}

		remaining, err := r.rdb.ZCard(ctx, zKey).Result()
		if err == nil && remaining == 0 {
			_ = r.rdb.SRem(ctx, activeTenantsKey, tStr).Err()
		}
	}

	return reconciledCount, nil
}

// HealDriftOnce compares MySQL authoritative tenant balances against hydrated Redis balances
// when billing lag is zero, self-healing any minor drift after Redis restarts or AOF recovery.
func (r *Reconciler) HealDriftOnce(ctx context.Context) (int, error) {
	if r.rdb == nil || r.tenantRepo == nil || r.quotaMgr == nil {
		return 0, nil
	}
	if r.lagProvider != nil {
		if pending, lagDur := r.lagProvider(ctx); pending > 0 || lagDur > 0 {
			return 0, nil
		}
	}
	acquired, err := r.acquireLeaderLock(ctx)
	if err != nil || !acquired {
		return 0, err
	}
	defer r.releaseLeaderLock()

	tenants, err := r.tenantRepo.List(ctx)
	if err != nil {
		return 0, err
	}
	healed := 0
	for _, t := range tenants {
		drift, err := r.quotaMgr.HealTenantBalanceDrift(ctx, t.ID, t.AvailableQuota())
		if err != nil {
			r.log.Warn("heal tenant balance drift failed", slog.Uint64("tenant_id", t.ID), slog.Any("err", err))
			continue
		}
		if drift != 0 {
			healed++
			r.log.Info("corrected redis quota balance drift",
				slog.Uint64("tenant_id", t.ID),
				slog.Int64("drift_delta", drift),
			)
		}
	}
	return healed, nil
}
