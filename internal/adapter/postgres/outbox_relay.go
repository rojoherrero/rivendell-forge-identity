package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
)

// RawEventPublisher publishes pre-encoded Protobuf payloads to NATS JetStream.
type RawEventPublisher interface {
	PublishRaw(ctx context.Context, subject string, eventID uuid.UUID, correlationID string, payload []byte) error
}

type outboxRecord struct {
	ID            int64
	EventID       uuid.UUID
	Subject       string
	CorrelationID string
	Payload       []byte
	Attempts      int32
}

type outboxBatchHandle interface {
	Records() []outboxRecord
	MarkPublished(ctx context.Context, id int64, publishedAt time.Time) error
	MarkFailed(ctx context.Context, id int64, lastErr string, nextAttemptAt time.Time) error
}

type outboxBatchStore interface {
	WithPendingBatch(ctx context.Context, now time.Time, limit int32, fn func(ctx context.Context, batch outboxBatchHandle) error) error
}

type pgOutboxStore struct {
	pool *pgxpool.Pool
}

type pgOutboxBatch struct {
	q       *sqlcgen.Queries
	records []outboxRecord
}

func (b *pgOutboxBatch) Records() []outboxRecord { return b.records }

func (b *pgOutboxBatch) MarkPublished(ctx context.Context, id int64, publishedAt time.Time) error {
	ts := publishedAt
	return b.q.MarkOutboxEventPublished(ctx, sqlcgen.MarkOutboxEventPublishedParams{
		ID:          id,
		PublishedAt: &ts,
	})
}

func (b *pgOutboxBatch) MarkFailed(ctx context.Context, id int64, lastErr string, nextAttemptAt time.Time) error {
	return b.q.MarkOutboxEventFailed(ctx, sqlcgen.MarkOutboxEventFailedParams{
		ID:            id,
		LastError:     pgtype.Text{String: lastErr, Valid: true},
		NextAttemptAt: nextAttemptAt,
	})
}

func (s *pgOutboxStore) WithPendingBatch(
	ctx context.Context,
	now time.Time,
	limit int32,
	fn func(ctx context.Context, batch outboxBatchHandle) error,
) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin outbox relay tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	q := sqlcgen.New(tx)
	rows, err := q.ClaimPendingOutboxEvents(ctx, sqlcgen.ClaimPendingOutboxEventsParams{
		NextAttemptAt: now,
		Limit:         limit,
	})
	if err != nil {
		return fmt.Errorf("claim pending outbox events: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}

	records := make([]outboxRecord, len(rows))
	for i, r := range rows {
		records[i] = outboxRecord{
			ID:            r.ID,
			EventID:       r.EventID,
			Subject:       r.Subject,
			CorrelationID: r.CorrelationID,
			Payload:       r.Payload,
			Attempts:      r.Attempts,
		}
	}

	batch := &pgOutboxBatch{q: q, records: records}
	if err := fn(ctx, batch); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit outbox relay tx: %w", err)
	}
	return nil
}

// OutboxRelay polls outbox_events (using FOR UPDATE SKIP LOCKED) and publishes
// pending Protobuf messages to NATS JetStream with bounded exponential backoff.
type OutboxRelay struct {
	store          outboxBatchStore
	publisher      RawEventPublisher
	logger         *slog.Logger
	pollInterval   time.Duration
	batchSize      int32
	publishTimeout time.Duration
	baseBackoff    time.Duration
	maxBackoff     time.Duration
	notifyCh       <-chan struct{}
	now            func() time.Time
}

type OutboxRelayOption func(*OutboxRelay)

func WithPollInterval(d time.Duration) OutboxRelayOption {
	return func(r *OutboxRelay) {
		if d > 0 {
			r.pollInterval = d
		}
	}
}

func WithBatchSize(n int32) OutboxRelayOption {
	return func(r *OutboxRelay) {
		if n > 0 {
			r.batchSize = n
		}
	}
}

func WithNotifyChannel(ch <-chan struct{}) OutboxRelayOption {
	return func(r *OutboxRelay) {
		r.notifyCh = ch
	}
}

func NewOutboxRelay(pool *pgxpool.Pool, publisher RawEventPublisher, logger *slog.Logger, opts ...OutboxRelayOption) *OutboxRelay {
	return newOutboxRelayWithStore(&pgOutboxStore{pool: pool}, publisher, logger, opts...)
}

func newOutboxRelayWithStore(store outboxBatchStore, publisher RawEventPublisher, logger *slog.Logger, opts ...OutboxRelayOption) *OutboxRelay {
	if logger == nil {
		logger = slog.Default()
	}
	r := &OutboxRelay{
		store:          store,
		publisher:      publisher,
		logger:         logger,
		pollInterval:   250 * time.Millisecond,
		batchSize:      50,
		publishTimeout: 5 * time.Second,
		baseBackoff:    1 * time.Second,
		maxBackoff:     30 * time.Second,
		now:            func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Run processes pending outbox events until ctx is canceled.
func (r *OutboxRelay) Run(ctx context.Context) {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	// Drain any events left pending from a prior run immediately on startup.
	r.drain(ctx)

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("outbox relay stopped")
			return
		case <-r.notifyCh:
			r.drain(ctx)
		case <-ticker.C:
			r.drain(ctx)
		}
	}
}

func (r *OutboxRelay) drain(ctx context.Context) {
	for ctx.Err() == nil {
		processed, err := r.ProcessBatch(ctx)
		if err != nil {
			if ctx.Err() == nil {
				r.logger.Error("outbox relay batch error", "error", err)
			}
			return
		}
		if processed < int(r.batchSize) {
			return
		}
	}
}

// ProcessBatch claims up to batchSize ready outbox rows and attempts to publish
// each to NATS JetStream, returning the number of claimed rows.
func (r *OutboxRelay) ProcessBatch(ctx context.Context) (int, error) {
	now := r.now()
	claimed := 0

	err := r.store.WithPendingBatch(ctx, now, r.batchSize, func(ctx context.Context, batch outboxBatchHandle) error {
		records := batch.Records()
		claimed = len(records)

		for _, rec := range records {
			pubCtx, cancel := context.WithTimeout(ctx, r.publishTimeout)
			pubErr := r.publisher.PublishRaw(pubCtx, rec.Subject, rec.EventID, rec.CorrelationID, rec.Payload)
			cancel()

			if pubErr != nil {
				backoff := backoffDuration(rec.Attempts, r.baseBackoff, r.maxBackoff)
				nextAttempt := r.now().Add(backoff)
				r.logger.Warn("failed to publish outbox event; scheduled retry",
					"outbox_id", rec.ID,
					"event_id", rec.EventID,
					"subject", rec.Subject,
					"attempts", rec.Attempts+1,
					"next_attempt_at", nextAttempt,
					"error", pubErr,
				)
				if err := batch.MarkFailed(ctx, rec.ID, pubErr.Error(), nextAttempt); err != nil {
					return fmt.Errorf("mark outbox event %d failed: %w", rec.ID, err)
				}
				continue
			}

			if err := batch.MarkPublished(ctx, rec.ID, r.now()); err != nil {
				return fmt.Errorf("mark outbox event %d published: %w", rec.ID, err)
			}
		}
		return nil
	})
	return claimed, err
}

func backoffDuration(attempts int32, base, max time.Duration) time.Duration {
	if attempts < 0 {
		attempts = 0
	}
	shift := attempts
	if shift > 10 {
		shift = 10
	}
	d := base << shift
	if d > max || d <= 0 {
		return max
	}
	return d
}
