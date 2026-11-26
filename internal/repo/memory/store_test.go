package memory

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

func TestStoreSeedAbilitiesAndIdempotentBatchPersist(t *testing.T) {
	ctx := context.Background()
	st := NewStore()

	defTenant, err := st.TenantRepo().GetByID(ctx, 1)
	if err != nil || defTenant == nil || defTenant.TotalQuota != 50_000_000 {
		t.Fatalf("unexpected seed tenant: %+v err=%v", defTenant, err)
	}

	ch := &domain.Channel{
		Name:         "openai-primary",
		ProviderType: "openai",
		BaseURL:      "http://127.0.0.1:19090",
		APIKeyCipher: "cipher",
		Models:       []string{"gpt-4o", "gpt-4o-mini"},
		TierGroups:   []string{"default", "vip"},
		Priority:     10,
		Weight:       100,
		Status:       domain.ChannelStatusEnabled,
	}
	if err := st.ChannelRepo().Create(ctx, ch); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	abilities, err := st.ChannelRepo().ListEnabledAbilities(ctx)
	if err != nil || len(abilities) != 4 {
		t.Fatalf("expected 4 abilities, got %d err=%v", len(abilities), err)
	}

	// Hard trip disables abilities
	if err := st.ChannelRepo().MarkHardTripped(ctx, ch.ID, "401 unauthorized"); err != nil {
		t.Fatalf("MarkHardTripped: %v", err)
	}
	abilities, _ = st.ChannelRepo().ListEnabledAbilities(ctx)
	if len(abilities) != 0 {
		t.Fatalf("expected 0 enabled abilities after trip, got %d", len(abilities))
	}
	if err := st.ChannelRepo().ResetBreaker(ctx, ch.ID); err != nil {
		t.Fatalf("ResetBreaker: %v", err)
	}
	abilities, _ = st.ChannelRepo().ListEnabledAbilities(ctx)
	if len(abilities) != 4 {
		t.Fatalf("expected 4 abilities after reset, got %d", len(abilities))
	}

	key := &domain.APIKey{
		TenantID: 1,
		Name:     "dev-key",
		KeyPrefix: "sk-fg-dev1",
		KeyHash:  "hash-1",
	}
	if err := st.APIKeyRepo().Create(ctx, key); err != nil {
		t.Fatalf("create key: %v", err)
	}

	ev := domain.UsageSettledEvent{
		RequestID:        "req-1",
		TenantID:         1,
		APIKeyID:         key.ID,
		ChannelID:        ch.ID,
		ProviderType:     "openai",
		RequestedModel:   "gpt-4o",
		ActualModel:      "gpt-4o",
		IsStream:         true,
		StatusCode:       200,
		PromptTokens:     100,
		CompletionTokens: 50,
		CostQuota:        1250,
		TTFTMs:           90,
		TotalLatencyMs:   300,
		FinishStatus:     "ok",
		CreatedAt:        time.Now().UTC(),
	}
	// Persist twice to verify strict idempotency
	if err := st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{ev, ev}); err != nil {
		t.Fatalf("BatchPersistUsage: %v", err)
	}
	if err := st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{ev}); err != nil {
		t.Fatalf("BatchPersistUsage duplicate call: %v", err)
	}

	updatedTenant, _ := st.TenantRepo().GetByID(ctx, 1)
	if updatedTenant.UsedQuota != 1250 {
		t.Fatalf("expected tenant used_quota=1250, got %d", updatedTenant.UsedQuota)
	}
	updatedKey, _ := st.APIKeyRepo().GetByID(ctx, key.ID)
	if updatedKey.UsedQuota != 1250 {
		t.Fatalf("expected key used_quota=1250, got %d", updatedKey.UsedQuota)
	}
	logs, _ := st.LedgerRepo().ListUsageLogs(ctx, domain.UsageLogFilter{Limit: 10})
	if len(logs) != 1 {
		t.Fatalf("expected 1 deduplicated usage log, got %d", len(logs))
	}
}

func TestStoreConcurrentBatchPersistAndMetrics(t *testing.T) {
	ctx := context.Background()
	st := NewStore()

	const workers = 20
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			ev := domain.UsageSettledEvent{
				RequestID:      fmt.Sprintf("req-conc-%d", i),
				TenantID:       1,
				APIKeyID:       0,
				ChannelID:      1,
				ProviderType:   "openai",
				RequestedModel: "gpt-4o-mini",
				ActualModel:    "gpt-4o-mini",
				StatusCode:     200,
				CostQuota:      100,
				TTFTMs:         (i + 1) * 10,
				FinishStatus:   "ok",
				CreatedAt:      time.Now().UTC(),
			}
			if err := st.LedgerRepo().BatchPersistUsage(ctx, []domain.UsageSettledEvent{ev}); err != nil {
				t.Errorf("concurrent persist failed: %v", err)
			}
		}()
	}
	wg.Wait()

	ov, err := st.LedgerRepo().AggregateOverview(ctx, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("AggregateOverview failed: %v", err)
	}
	if ov.TotalRequests != workers || ov.TotalCostQuota != workers*100 {
		t.Fatalf("unexpected overview: %+v", ov)
	}
	if ov.P95TTFTMs < 180 || ov.P99TTFTMs < ov.P95TTFTMs {
		t.Fatalf("unexpected TTFT percentiles: %+v", ov)
	}
}
