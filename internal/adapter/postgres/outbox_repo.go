package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	natsadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/nats"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
)

type outboxRecord struct {
	ID            int64
	EventID       uuid.UUID
	Subject       string
	CorrelationID string
	Payload       []byte
	Traceparent   string
	Tracestate    string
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

type outboxEventWriter struct {
	q        sqlcgen.Querier
	enqueued int
}

func (w *outboxEventWriter) PublishIdentityCreated(ctx context.Context, event domain.IdentityCreatedEvent) error {
	enc, err := natsadapter.EncodeIdentityCreated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) PublishIdentityRolesUpdated(ctx context.Context, event domain.IdentityRolesUpdatedEvent) error {
	enc, err := natsadapter.EncodeIdentityRolesUpdated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) PublishIdentityDeactivated(ctx context.Context, event domain.IdentityDeactivatedEvent) error {
	enc, err := natsadapter.EncodeIdentityDeactivated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) insert(ctx context.Context, enc natsadapter.EncodedEvent, createdAt time.Time) error {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	traceparent, tracestate := observability.CaptureTraceContext(ctx)
	if err := w.q.InsertOutboxEvent(ctx, sqlcgen.InsertOutboxEventParams{
		EventID:       enc.EventID,
		Subject:       enc.Subject,
		CorrelationID: enc.CorrelationID,
		Payload:       enc.Payload,
		Traceparent:   traceparent,
		Tracestate:    tracestate,
		CreatedAt:     createdAt,
	}); err != nil {
		return fmt.Errorf("insert outbox event %s: %w", enc.Subject, err)
	}
	w.enqueued++
	return nil
}

type pgOutboxStore struct {
	pool *pgxpool.Pool
}

type pgOutboxBatch struct {
	q       sqlcgen.Querier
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
			Traceparent:   r.Traceparent,
			Tracestate:    r.Tracestate,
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
