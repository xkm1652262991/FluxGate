package billing

import (
	"context"

	"github.com/xukunming/fluxgate/internal/domain"
)

// DirectSink persists settled usage events directly to LedgerRepo.
// Used in embedded/Stage-2 mode; Stage 3 introduces Kafka + WAL async batching.
type DirectSink struct {
	repo domain.LedgerRepo
}

// NewDirectSink constructs a DirectSink backed by repo.
func NewDirectSink(repo domain.LedgerRepo) *DirectSink {
	return &DirectSink{repo: repo}
}

func (s *DirectSink) Publish(ctx context.Context, ev *domain.UsageSettledEvent) error {
	if ev == nil || s.repo == nil {
		return nil
	}
	return s.repo.BatchPersistUsage(ctx, []domain.UsageSettledEvent{*ev})
}

func (s *DirectSink) Close() error {
	return nil
}
