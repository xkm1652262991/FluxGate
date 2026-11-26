package billing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

func TestWALAppendAndPartialFailureRecovery(t *testing.T) {
	wal, err := NewWAL(t.TempDir())
	if err != nil {
		t.Fatalf("NewWAL failed: %v", err)
	}

	for i := 0; i < 5; i++ {
		if err := wal.Append(&domain.UsageSettledEvent{
			RequestID: fmt.Sprintf("wal-req-%d", i),
			TenantID:  1,
			CostQuota: 100,
			CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}

	pending, err := wal.PendingCount()
	if err != nil || pending != 5 {
		t.Fatalf("expected 5 pending events, got %d err=%v", pending, err)
	}

	// Simulate batchSize=2 where chunk 1 succeeds and chunk 2 fails.
	call := 0
	var persisted []string
	drained, err := wal.Drain(2, func(evs []domain.UsageSettledEvent) error {
		call++
		if call == 2 {
			return errors.New("simulated db outage")
		}
		for _, ev := range evs {
			persisted = append(persisted, ev.RequestID)
		}
		return nil
	})
	if err == nil || drained != 2 || len(persisted) != 2 {
		t.Fatalf("expected partial drain=2 with err, got drained=%d persisted=%v err=%v", drained, persisted, err)
	}

	// Remaining 3 events must still sit safely on disk.
	pendingAfterErr, _ := wal.PendingCount()
	if pendingAfterErr != 3 {
		t.Fatalf("expected 3 remaining WAL events after partial failure, got %d", pendingAfterErr)
	}

	// Retry succeeds for remaining 3.
	drained2, err := wal.Drain(2, func(evs []domain.UsageSettledEvent) error {
		for _, ev := range evs {
			persisted = append(persisted, ev.RequestID)
		}
		return nil
	})
	if err != nil || drained2 != 3 || len(persisted) != 5 {
		t.Fatalf("expected remaining 3 drained, got drained2=%d total=%d err=%v", drained2, len(persisted), err)
	}

	pendingFinal, _ := wal.PendingCount()
	if pendingFinal != 0 {
		t.Fatalf("expected 0 WAL events after full drain, got %d", pendingFinal)
	}
}

func TestEmbeddedPipelinePartitionedBurstAndFlush(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	pipe, err := NewEmbeddedPipeline(st.LedgerRepo(), t.TempDir(), 4, 50, 20*time.Millisecond, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewEmbeddedPipeline failed: %v", err)
	}

	const goroutines = 20
	const perG = 20
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		g := g
		go func() {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				_ = pipe.Publish(ctx, &domain.UsageSettledEvent{
					RequestID:      fmt.Sprintf("emb-%d-%d", g, i),
					TenantID:       uint64(1),
					ChannelID:      1,
					ProviderType:   "openai",
					RequestedModel: "gpt-4o",
					StatusCode:     200,
					CostQuota:      10,
					FinishStatus:   "ok",
					CreatedAt:      time.Now().UTC(),
				})
			}
		}()
	}
	wg.Wait()

	if err := pipe.Flush(ctx); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if err := pipe.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	ov, _ := st.LedgerRepo().AggregateOverview(ctx, time.Now().Add(-time.Minute))
	if ov.TotalRequests != goroutines*perG || ov.TotalCostQuota != goroutines*perG*10 {
		t.Fatalf("unexpected overview after pipeline flush: %+v", ov)
	}
}

func TestKafkaPipelineFallbackToWALOnUnreachableBroker(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	walDir := t.TempDir()

	kp, err := NewKafkaPipeline(
		[]string{"127.0.0.1:1"}, // Unreachable closed port
		"fluxgate.usage.events",
		st.LedgerRepo(),
		walDir,
		50,
		20*time.Millisecond,
		logger.New("error", "text"),
		WithKafkaWriteTimeout(150*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewKafkaPipeline failed: %v", err)
	}

	for i := 0; i < 10; i++ {
		if err := kp.Publish(ctx, &domain.UsageSettledEvent{
			RequestID:      fmt.Sprintf("kafka-fb-%d", i),
			TenantID:       1,
			ChannelID:      1,
			ProviderType:   "openai",
			RequestedModel: "gpt-4o",
			StatusCode:     200,
			CostQuota:      25,
			FinishStatus:   "ok",
			CreatedAt:      time.Now().UTC(),
		}); err != nil {
			t.Fatalf("Publish %d failed: %v", i, err)
		}
	}

	_ = kp.Flush(ctx)
	_ = kp.Close()

	pending, err := kp.WAL().PendingCount()
	if err != nil || pending != 10 {
		t.Fatalf("expected all 10 events spilled safely to disk WAL, got %d err=%v", pending, err)
	}

	// Verify replaying recovered WAL into LedgerRepo persists all 10 cleanly.
	drained, err := kp.WAL().Drain(5, func(evs []domain.UsageSettledEvent) error {
		return st.LedgerRepo().BatchPersistUsage(ctx, evs)
	})
	if err != nil || drained != 10 {
		t.Fatalf("WAL drain failed: drained=%d err=%v", drained, err)
	}
	ten, _ := st.TenantRepo().GetByID(ctx, 1)
	if ten.UsedQuota != 250 {
		t.Fatalf("expected tenant UsedQuota=250 after WAL replay, got %d", ten.UsedQuota)
	}
}
