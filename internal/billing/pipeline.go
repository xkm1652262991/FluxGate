package billing

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/xukunming/fluxgate/internal/domain"
)

// FlushableSink extends domain.UsageEventSink with an explicit flush barrier for graceful shutdown and tests.
type FlushableSink interface {
	domain.UsageEventSink
	Flush(ctx context.Context) error
}

// LagReporter exposes unpersisted billing backlog for recovery degradation and balance drift checks.
type LagReporter interface {
	BillingLag(ctx context.Context) (pendingEvents int64, lagDuration time.Duration)
}

type pipelineItem struct {
	ev    *domain.UsageSettledEvent
	flush chan struct{}
}

// EmbeddedPipeline partitions events by tenant_id across dedicated worker goroutines,
// batch-persists via LedgerRepo, and falls back to disk WAL on queue saturation.
type EmbeddedPipeline struct {
	repo          domain.LedgerRepo
	wal           *WAL
	log           *slog.Logger
	batchSize     int
	flushInterval time.Duration

	queues []chan pipelineItem
	closed atomic.Bool
	wg     sync.WaitGroup
}

// NewEmbeddedPipeline constructs and starts a partitioned async batching pipeline.
func NewEmbeddedPipeline(
	repo domain.LedgerRepo,
	walDir string,
	partitions int,
	batchSize int,
	flushInterval time.Duration,
	log *slog.Logger,
) (*EmbeddedPipeline, error) {
	if partitions <= 0 {
		partitions = 4
	}
	if batchSize <= 0 {
		batchSize = 200
	}
	if flushInterval <= 0 {
		flushInterval = 200 * time.Millisecond
	}
	if log == nil {
		log = slog.Default()
	}
	wal, err := NewWAL(walDir)
	if err != nil {
		return nil, err
	}

	p := &EmbeddedPipeline{
		repo:          repo,
		wal:           wal,
		log:           log,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		queues:        make([]chan pipelineItem, partitions),
	}
	for i := 0; i < partitions; i++ {
		p.queues[i] = make(chan pipelineItem, 2048)
		p.wg.Add(1)
		go p.runWorker(i, p.queues[i])
	}
	return p, nil
}

func (p *EmbeddedPipeline) Publish(_ context.Context, ev *domain.UsageSettledEvent) error {
	if ev == nil {
		return nil
	}
	if p.closed.Load() {
		return p.wal.Append(ev)
	}
	idx := int(ev.TenantID % uint64(len(p.queues)))
	select {
	case p.queues[idx] <- pipelineItem{ev: ev}:
		return nil
	default:
		// Queue saturated: spill cleanly to disk WAL so zero events are dropped.
		return p.wal.Append(ev)
	}
}

func (p *EmbeddedPipeline) Flush(ctx context.Context) error {
	if p.closed.Load() {
		return nil
	}
	barriers := make([]chan struct{}, len(p.queues))
	for i := range p.queues {
		ch := make(chan struct{})
		barriers[i] = ch
		select {
		case p.queues[i] <- pipelineItem{flush: ch}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, ch := range barriers {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	_, err := p.wal.Drain(p.batchSize, func(batch []domain.UsageSettledEvent) error {
		return p.repo.BatchPersistUsage(ctx, batch)
	})
	return err
}

func (p *EmbeddedPipeline) BillingLag(_ context.Context) (int64, time.Duration) {
	var queued int64
	for _, q := range p.queues {
		queued += int64(len(q))
	}
	if p.wal != nil {
		if n, err := p.wal.PendingCount(); err == nil {
			queued += int64(n)
		}
	}
	if queued <= 0 {
		return 0, 0
	}
	return queued, p.flushInterval
}

func (p *EmbeddedPipeline) Close() error {
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	for _, q := range p.queues {
		close(q)
	}
	p.wg.Wait()
	_, err := p.wal.Drain(p.batchSize, func(batch []domain.UsageSettledEvent) error {
		return p.repo.BatchPersistUsage(context.Background(), batch)
	})
	return err
}

func (p *EmbeddedPipeline) runWorker(workerIdx int, ch <-chan pipelineItem) {
	defer p.wg.Done()
	ticker := time.NewTicker(p.flushInterval)
	defer ticker.Stop()

	var walTicker *time.Ticker
	var walTickCh <-chan time.Time
	if workerIdx == 0 {
		walTicker = time.NewTicker(5 * time.Second)
		defer walTicker.Stop()
		walTickCh = walTicker.C
	}

	batch := make([]domain.UsageSettledEvent, 0, p.batchSize)
	flushBatch := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := p.repo.BatchPersistUsage(ctx, batch)
		cancel()
		if err != nil {
			p.log.Error("embedded billing batch persist failed; spilling to WAL", slog.Any("err", err))
			for i := range batch {
				_ = p.wal.Append(&batch[i])
			}
		}
		batch = batch[:0]
	}

	for {
		select {
		case item, ok := <-ch:
			if !ok {
				flushBatch()
				return
			}
			if item.flush != nil {
				flushBatch()
				close(item.flush)
				continue
			}
			if item.ev != nil {
				batch = append(batch, *item.ev)
				if len(batch) >= p.batchSize {
					flushBatch()
				}
			}
		case <-ticker.C:
			flushBatch()
		case <-walTickCh:
			_, _ = p.wal.Drain(p.batchSize, func(evs []domain.UsageSettledEvent) error {
				return p.repo.BatchPersistUsage(context.Background(), evs)
			})
		}
	}
}

// KafkaPipeline streams tenant-partitioned UsageSettledEvents to Kafka with disk WAL fallback
// and provides a batched consumer worker group for MySQL persistence.
type KafkaPipeline struct {
	brokers       []string
	topic         string
	repo          domain.LedgerRepo
	wal           *WAL
	writer        *kafka.Writer
	log           *slog.Logger
	batchSize     int
	flushInterval time.Duration
	writeTimeout  time.Duration

	queue         chan pipelineItem
	closed        atomic.Bool
	wg            sync.WaitGroup
	consumerWg    sync.WaitGroup
	publishedCnt  atomic.Int64
	persistedCnt  atomic.Int64
	oldestLagNano atomic.Int64
}

// KafkaOption customizes KafkaPipeline behavior (mainly timeouts in tests).
type KafkaOption func(*KafkaPipeline)

// WithKafkaWriteTimeout overrides the per-batch Kafka produce timeout.
func WithKafkaWriteTimeout(d time.Duration) KafkaOption {
	return func(k *KafkaPipeline) {
		if d > 0 {
			k.writeTimeout = d
		}
	}
}

// NewKafkaPipeline initializes a Kafka-backed UsageEventSink with local WAL fallback.
func NewKafkaPipeline(
	brokers []string,
	topic string,
	repo domain.LedgerRepo,
	walDir string,
	batchSize int,
	flushInterval time.Duration,
	log *slog.Logger,
	opts ...KafkaOption,
) (*KafkaPipeline, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka brokers must not be empty")
	}
	if topic == "" {
		topic = "fluxgate.usage.events"
	}
	if batchSize <= 0 {
		batchSize = 200
	}
	if flushInterval <= 0 {
		flushInterval = 200 * time.Millisecond
	}
	if log == nil {
		log = slog.Default()
	}

	wal, err := NewWAL(walDir)
	if err != nil {
		return nil, err
	}

	kp := &KafkaPipeline{
		brokers:       brokers,
		topic:         topic,
		repo:          repo,
		wal:           wal,
		log:           log,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		writeTimeout:  2 * time.Second,
		queue:         make(chan pipelineItem, 4096),
	}
	for _, opt := range opts {
		opt(kp)
	}

	kp.writer = &kafka.Writer{
		Addr:                   kafka.TCP(brokers...),
		Topic:                  topic,
		Balancer:               &kafka.Hash{}, // Preserves per-tenant_id ordering across partitions.
		RequiredAcks:           kafka.RequireOne,
		BatchTimeout:           20 * time.Millisecond,
		WriteTimeout:           kp.writeTimeout,
		MaxAttempts:            1,
		AllowAutoTopicCreation: true,
	}

	kp.wg.Add(1)
	go kp.runProducer()
	return kp, nil
}

// WAL returns the backing local disk WAL instance.
func (k *KafkaPipeline) WAL() *WAL {
	return k.wal
}

func (k *KafkaPipeline) Publish(_ context.Context, ev *domain.UsageSettledEvent) error {
	if ev == nil {
		return nil
	}
	k.publishedCnt.Add(1)
	k.oldestLagNano.CompareAndSwap(0, time.Now().UnixNano())
	if k.closed.Load() {
		return k.wal.Append(ev)
	}
	select {
	case k.queue <- pipelineItem{ev: ev}:
		return nil
	default:
		return k.wal.Append(ev)
	}
}

// BillingLag reports estimated unpersisted billing events across memory queue, WAL, and Kafka consumer.
func (k *KafkaPipeline) BillingLag(_ context.Context) (int64, time.Duration) {
	pending := k.publishedCnt.Load() - k.persistedCnt.Load()
	if pending < 0 {
		pending = 0
	}
	if k.wal != nil {
		if walCnt, err := k.wal.PendingCount(); err == nil && int64(walCnt) > pending {
			pending = int64(walCnt)
		}
	}
	if pending == 0 {
		k.oldestLagNano.Store(0)
		return 0, 0
	}
	startNano := k.oldestLagNano.Load()
	if startNano <= 0 {
		return pending, k.flushInterval
	}
	lagDur := time.Since(time.Unix(0, startNano))
	if lagDur < 0 {
		lagDur = 0
	}
	return pending, lagDur
}

func (k *KafkaPipeline) Flush(ctx context.Context) error {
	if k.closed.Load() {
		return nil
	}
	done := make(chan struct{})
	select {
	case k.queue <- pipelineItem{flush: done}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close gracefully drains in-memory producer queues, flushes disk WAL (via Kafka with direct-repo fallback),
// and waits boundedly for the consumer worker to commit its final batch.
func (k *KafkaPipeline) Close() error {
	if !k.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(k.queue)
	k.wg.Wait()

	var drainErr error
	if k.wal != nil {
		drained, err := k.wal.Drain(k.batchSize, func(evs []domain.UsageSettledEvent) error {
			msgs := make([]kafka.Message, 0, len(evs))
			for i := range evs {
				payload, mErr := json.Marshal(&evs[i])
				if mErr != nil {
					continue
				}
				msgs = append(msgs, kafka.Message{
					Key:   []byte(strconv.FormatUint(evs[i].TenantID, 10)),
					Value: payload,
					Time:  evs[i].CreatedAt,
				})
			}
			ctx, cancel := context.WithTimeout(context.Background(), k.writeTimeout)
			defer cancel()
			return k.writer.WriteMessages(ctx, msgs...)
		})
		if drained > 0 {
			k.log.Info("kafka pipeline drained disk WAL on shutdown", slog.Int("events", drained))
		}
		if err != nil {
			drainErr = err
			k.log.Warn("kafka pipeline WAL preserved on disk for next startup (broker unreachable during shutdown)", slog.Any("err", err))
		}
	}

	writerErr := k.writer.Close()

	doneCh := make(chan struct{})
	go func() {
		k.consumerWg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		k.log.Warn("timed out waiting for kafka billing consumer shutdown")
	}

	if writerErr != nil {
		return writerErr
	}
	return drainErr
}

func (k *KafkaPipeline) runProducer() {
	defer k.wg.Done()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	walTicker := time.NewTicker(10 * time.Second)
	defer walTicker.Stop()

	batch := make([]domain.UsageSettledEvent, 0, 100)
	sendBatch := func() {
		if len(batch) == 0 {
			return
		}
		msgs := make([]kafka.Message, 0, len(batch))
		for i := range batch {
			payload, err := json.Marshal(&batch[i])
			if err != nil {
				continue
			}
			msgs = append(msgs, kafka.Message{
				Key:   []byte(strconv.FormatUint(batch[i].TenantID, 10)),
				Value: payload,
				Time:  batch[i].CreatedAt,
			})
		}

		ctx, cancel := context.WithTimeout(context.Background(), k.writeTimeout)
		err := k.writer.WriteMessages(ctx, msgs...)
		cancel()
		if err != nil {
			k.log.Warn("kafka write failed; spilling batch to WAL", slog.Int("count", len(batch)), slog.Any("err", err))
			for i := range batch {
				_ = k.wal.Append(&batch[i])
			}
		}
		batch = batch[:0]
	}

	for {
		select {
		case item, ok := <-k.queue:
			if !ok {
				sendBatch()
				return
			}
			if item.flush != nil {
				sendBatch()
				close(item.flush)
				continue
			}
			if item.ev != nil {
				batch = append(batch, *item.ev)
				if len(batch) >= 100 {
					sendBatch()
				}
			}
		case <-ticker.C:
			sendBatch()
		case <-walTicker.C:
			_, _ = k.wal.Drain(k.batchSize, func(evs []domain.UsageSettledEvent) error {
				msgs := make([]kafka.Message, 0, len(evs))
				for i := range evs {
					payload, err := json.Marshal(&evs[i])
					if err != nil {
						continue
					}
					msgs = append(msgs, kafka.Message{
						Key:   []byte(strconv.FormatUint(evs[i].TenantID, 10)),
						Value: payload,
					})
				}
				ctx, cancel := context.WithTimeout(context.Background(), k.writeTimeout)
				defer cancel()
				return k.writer.WriteMessages(ctx, msgs...)
			})
		}
	}
}

// StartConsumer runs a batched Kafka consumer worker persisting events to LedgerRepo until ctx cancels.
func (k *KafkaPipeline) StartConsumer(ctx context.Context) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        k.brokers,
		Topic:          k.topic,
		GroupID:        "fluxgate-billing-workers",
		MinBytes:       1,
		MaxBytes:       10e6,
		MaxWait:        k.flushInterval,
		CommitInterval: 0,
	})

	k.consumerWg.Add(1)
	go func() {
		defer k.consumerWg.Done()
		defer func() { _ = reader.Close() }()

		var pendingMsgs []kafka.Message
		var pendingEvents []domain.UsageSettledEvent
		lastFlush := time.Now()

		commitBatch := func() {
			if len(pendingEvents) == 0 {
				return
			}
			pCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := k.repo.BatchPersistUsage(pCtx, pendingEvents)
			cancel()
			if err != nil {
				k.log.Error("kafka consumer batch persist failed", slog.Any("err", err))
				return
			}
			if err := reader.CommitMessages(context.Background(), pendingMsgs...); err != nil {
				k.log.Warn("kafka commit offsets failed", slog.Any("err", err))
			}
			persisted := k.persistedCnt.Add(int64(len(pendingEvents)))
			if persisted >= k.publishedCnt.Load() {
				k.oldestLagNano.Store(0)
			}
			pendingMsgs = pendingMsgs[:0]
			pendingEvents = pendingEvents[:0]
			lastFlush = time.Now()
		}

		for {
			if ctx.Err() != nil {
				commitBatch()
				return
			}
			fetchCtx, cancel := context.WithTimeout(ctx, k.flushInterval)
			msg, err := reader.FetchMessage(fetchCtx)
			cancel()
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					if time.Since(lastFlush) >= k.flushInterval {
						commitBatch()
					}
					continue
				}
				k.log.Warn("kafka fetch error", slog.Any("err", err))
				time.Sleep(500 * time.Millisecond)
				continue
			}

			var ev domain.UsageSettledEvent
			if uErr := json.Unmarshal(msg.Value, &ev); uErr != nil {
				k.log.Warn("skip invalid kafka usage event", slog.Any("err", uErr))
				_ = reader.CommitMessages(context.Background(), msg)
				continue
			}
			pendingMsgs = append(pendingMsgs, msg)
			pendingEvents = append(pendingEvents, ev)

			if len(pendingEvents) >= k.batchSize || time.Since(lastFlush) >= k.flushInterval {
				commitBatch()
			}
		}
	}()
}
