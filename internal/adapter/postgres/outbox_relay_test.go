package postgres

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeOutboxRow struct {
	rec           outboxRecord
	publishedAt   *time.Time
	lastError     string
	nextAttemptAt time.Time
}

type fakeOutboxStore struct {
	mu   sync.Mutex
	rows []*fakeOutboxRow
}

type fakeOutboxBatch struct {
	store   *fakeOutboxStore
	records []outboxRecord
}

func (b *fakeOutboxBatch) Records() []outboxRecord { return b.records }

func (b *fakeOutboxBatch) MarkPublished(_ context.Context, id int64, publishedAt time.Time) error {
	for _, r := range b.store.rows {
		if r.rec.ID == id {
			ts := publishedAt
			r.publishedAt = &ts
			r.lastError = ""
			return nil
		}
	}
	return errors.New("row not found")
}

func (b *fakeOutboxBatch) MarkFailed(_ context.Context, id int64, lastErr string, nextAttemptAt time.Time) error {
	for _, r := range b.store.rows {
		if r.rec.ID == id {
			r.rec.Attempts++
			r.lastError = lastErr
			r.nextAttemptAt = nextAttemptAt
			return nil
		}
	}
	return errors.New("row not found")
}

func (s *fakeOutboxStore) WithPendingBatch(
	ctx context.Context,
	now time.Time,
	limit int32,
	fn func(ctx context.Context, batch outboxBatchHandle) error,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var ready []outboxRecord
	for _, r := range s.rows {
		if r.publishedAt == nil && !r.nextAttemptAt.After(now) {
			ready = append(ready, r.rec)
			if int32(len(ready)) >= limit {
				break
			}
		}
	}
	if len(ready) == 0 {
		return nil
	}
	return fn(ctx, &fakeOutboxBatch{store: s, records: ready})
}

type fakeRawPublisher struct {
	mu         sync.Mutex
	failEvents map[uuid.UUID]error
	published  []uuid.UUID
}

func (p *fakeRawPublisher) PublishRaw(_ context.Context, _ string, eventID uuid.UUID, _ string, _ []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err, ok := p.failEvents[eventID]; ok {
		return err
	}
	p.published = append(p.published, eventID)
	return nil
}

func TestOutboxRelay_PublishesAndRetriesWithBackoff(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	ev1 := uuid.New()
	ev2 := uuid.New()

	store := &fakeOutboxStore{
		rows: []*fakeOutboxRow{
			{
				rec:           outboxRecord{ID: 1, EventID: ev1, Subject: "forge.identity.v1.created", Payload: []byte("a")},
				nextAttemptAt: now,
			},
			{
				rec:           outboxRecord{ID: 2, EventID: ev2, Subject: "forge.identity.v1.deactivated", Payload: []byte("b")},
				nextAttemptAt: now,
			},
		},
	}

	pub := &fakeRawPublisher{
		failEvents: map[uuid.UUID]error{
			ev2: errors.New("nats temporarily unavailable"),
		},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	relay := newOutboxRelayWithStore(store, pub, logger)
	relay.now = func() time.Time { return now }

	// First pass: ev1 publishes, ev2 fails and gets backed off by 1s.
	n, err := relay.ProcessBatch(context.Background())
	if err != nil {
		t.Fatalf("ProcessBatch 1: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 claimed rows, got %d", n)
	}
	if store.rows[0].publishedAt == nil {
		t.Fatalf("expected ev1 to be marked published")
	}
	if store.rows[1].publishedAt != nil || store.rows[1].rec.Attempts != 1 {
		t.Fatalf("expected ev2 unpublished with attempts=1, got published=%v attempts=%d", store.rows[1].publishedAt, store.rows[1].rec.Attempts)
	}
	if !store.rows[1].nextAttemptAt.Equal(now.Add(1 * time.Second)) {
		t.Fatalf("expected 1s backoff, got %v", store.rows[1].nextAttemptAt)
	}

	// Immediately retrying before backoff expires claims nothing.
	n, err = relay.ProcessBatch(context.Background())
	if err != nil || n != 0 {
		t.Fatalf("expected 0 claimed before backoff elapsed, got n=%d err=%v", n, err)
	}

	// Advance clock past backoff and heal NATS -> ev2 publishes.
	now = now.Add(2 * time.Second)
	delete(pub.failEvents, ev2)

	n, err = relay.ProcessBatch(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("expected 1 claimed after backoff, got n=%d err=%v", n, err)
	}
	if store.rows[1].publishedAt == nil {
		t.Fatalf("expected ev2 to be published on retry")
	}
	if len(pub.published) != 2 {
		t.Fatalf("expected 2 published events total, got %d", len(pub.published))
	}
}

func TestBackoffDuration_ExponentialAndCapped(t *testing.T) {
	t.Parallel()

	base := 1 * time.Second
	max := 30 * time.Second

	cases := []struct {
		attempts int32
		want     time.Duration
	}{
		{0, 1 * time.Second},
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{5, 30 * time.Second},
		{20, 30 * time.Second},
	}

	for _, tc := range cases {
		if got := backoffDuration(tc.attempts, base, max); got != tc.want {
			t.Errorf("attempts=%d: got %v, want %v", tc.attempts, got, tc.want)
		}
	}
}
