package quota

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
)

// Reconciler periodically scans expired in-flight quota reservations and either settles
// persisted transactions or rolls back orphan frozen balances caused by gateway crashes.
type Reconciler struct {
	rdb        *redis.Client
	quotaMgr   *Manager
	ledgerRepo domain.LedgerRepo
	sink       domain.UsageEventSink
	log        *slog.Logger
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
		sink:       sink,
		log:        log,
	}
}

// Start runs ReconcileOnce on interval until ctx is canceled.
func (r *Reconciler) Start(ctx context.Context, interval time.Duration) {
	if r.rdb == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if count, err := r.ReconcileOnce(ctx); err != nil {
					r.log.Warn("quota reconcile pass error", slog.Any("err", err))
				} else if count > 0 {
					r.log.Info("quota reconciler cleaned orphan reservations", slog.Int("reconciled", count))
				}
			}
		}
	}()
}

// ReconcileOnce inspects all active tenants for expired inflight reservations and reconciles them.
func (r *Reconciler) ReconcileOnce(ctx context.Context) (int, error) {
	if r.rdb == nil {
		return 0, nil
	}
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
