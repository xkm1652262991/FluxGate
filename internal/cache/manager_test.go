package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/repo/memory"
)

type spyKeyRepo struct {
	domain.APIKeyRepo
	getByHashCalls atomic.Int64
	gate           chan struct{}
}

func (s *spyKeyRepo) GetByHash(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	s.getByHashCalls.Add(1)
	if s.gate != nil {
		<-s.gate
	}
	return s.APIKeyRepo.GetByHash(ctx, keyHash)
}

func TestSingleflightCoalescesAndNegativeCaches(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	st := memory.NewStore()
	ctx := context.Background()
	k := &domain.APIKey{
		TenantID:  1,
		Name:      "sf-key",
		KeyPrefix: "sk-fg-sf12",
		KeyHash:   "hash-sf-123",
	}
	if err := st.APIKeyRepo().Create(ctx, k); err != nil {
		t.Fatalf("create key: %v", err)
	}

	spy := &spyKeyRepo{
		APIKeyRepo: st.APIKeyRepo(),
		gate:       make(chan struct{}),
	}
	mgr := NewManager(rdb, st.TenantRepo(), spy, st.ChannelRepo(), logger.New("info", "text"))

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			got, err := mgr.GetAPIKeyByHash(ctx, "hash-sf-123")
			if err != nil || got == nil || got.ID != k.ID {
				t.Errorf("unexpected GetAPIKeyByHash result: got=%+v err=%v", got, err)
			}
		}()
	}

	// Ensure concurrent callers queue behind singleflight, then release gate.
	time.Sleep(20 * time.Millisecond)
	close(spy.gate)
	wg.Wait()

	if calls := spy.getByHashCalls.Load(); calls != 1 {
		t.Fatalf("expected singleflight to hit repo exactly once, got %d calls", calls)
	}

	// Verify negative cache avoids repeated repo hits on nonexistent keys.
	spy.gate = nil
	for i := 0; i < 5; i++ {
		got, err := mgr.GetAPIKeyByHash(ctx, "nonexistent-hash")
		if err != nil || got != nil {
			t.Fatalf("expected nil,nil for missing key, got %+v err=%v", got, err)
		}
	}
	if calls := spy.getByHashCalls.Load(); calls != 2 {
		t.Fatalf("expected negative cache after 1 miss (total 2 calls), got %d calls", calls)
	}
}

func TestPubSubCrossInstanceInvalidation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdbA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdbA.Close()
	rdbB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdbB.Close()

	st := memory.NewStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	k := &domain.APIKey{
		TenantID:  1,
		Name:      "pubsub-key",
		KeyPrefix: "sk-fg-ps12",
		KeyHash:   "hash-pubsub",
		Status:    domain.APIKeyStatusEnabled,
	}
	_ = st.APIKeyRepo().Create(ctx, k)

	ch := &domain.Channel{
		Name:         "c1",
		ProviderType: "openai",
		BaseURL:      "http://127.0.0.1:19090",
		APIKeyCipher: "cipher",
		Models:       []string{"gpt-4o"},
		TierGroups:   []string{"default"},
	}
	_ = st.ChannelRepo().Create(ctx, ch)

	mgrA := NewManager(rdbA, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("info", "text"))
	mgrB := NewManager(rdbB, st.TenantRepo(), st.APIKeyRepo(), st.ChannelRepo(), logger.New("info", "text"))

	if err := mgrB.StartSubscriber(ctx); err != nil {
		t.Fatalf("StartSubscriber failed: %v", err)
	}

	// Warm L1 caches on instance B.
	gotKey, _ := mgrB.GetAPIKeyByHash(ctx, "hash-pubsub")
	if gotKey == nil || gotKey.Status != domain.APIKeyStatusEnabled {
		t.Fatalf("warm B key failed: %+v", gotKey)
	}
	snapB, _ := mgrB.GetRoutingSnapshot(ctx)
	if len(snapB.LookupChannels("default", "gpt-4o")) != 1 {
		t.Fatalf("expected 1 channel on B before invalidation")
	}

	// Mutate DB and invalidate from instance A.
	k.Status = domain.APIKeyStatusDisabled
	_ = st.APIKeyRepo().Update(ctx, k)
	mgrA.InvalidateAPIKey(ctx, "hash-pubsub")

	_ = st.ChannelRepo().MarkHardTripped(ctx, ch.ID, "401")
	mgrA.InvalidateRoutes(ctx)

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		curKey, _ := mgrB.GetAPIKeyByHash(ctx, "hash-pubsub")
		curSnap, _ := mgrB.GetRoutingSnapshot(ctx)
		if curKey != nil && curKey.Status == domain.APIKeyStatusDisabled && len(curSnap.LookupChannels("default", "gpt-4o")) == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("instance B did not evict L1 key/routes via Redis Pub/Sub within 500ms")
}
