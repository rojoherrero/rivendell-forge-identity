package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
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
	mu           sync.Mutex
	failEvents   map[uuid.UUID]error
	published    []uuid.UUID
	publishedCtx map[uuid.UUID]trace.SpanContext
}

func (p *fakeRawPublisher) PublishRaw(ctx context.Context, _ string, eventID uuid.UUID, _ string, _ []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.publishedCtx == nil {
		p.publishedCtx = make(map[uuid.UUID]trace.SpanContext)
	}
	p.publishedCtx[eventID] = trace.SpanContextFromContext(ctx)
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
		{-1, 1 * time.Second},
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

type errorBatchStore struct {
	err error
}

func (s errorBatchStore) WithPendingBatch(context.Context, time.Time, int32, func(context.Context, outboxBatchHandle) error) error {
	return s.err
}

type failingMarkBatch struct {
	records        []outboxRecord
	markPubErr     error
	markFailErr    error
}

func (b failingMarkBatch) Records() []outboxRecord { return b.records }
func (b failingMarkBatch) MarkPublished(context.Context, int64, time.Time) error {
	return b.markPubErr
}
func (b failingMarkBatch) MarkFailed(context.Context, int64, string, time.Time) error {
	return b.markFailErr
}

type staticBatchStore struct{ batch outboxBatchHandle }

func (s staticBatchStore) WithPendingBatch(ctx context.Context, _ time.Time, _ int32, fn func(context.Context, outboxBatchHandle) error) error {
	return fn(ctx, s.batch)
}

func TestOutboxRelay_RunNotifyTickerAndErrorPaths(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	store := &fakeOutboxStore{}
	pub := &fakeRawPublisher{}
	notifyCh := make(chan struct{}, 1)
	relay := newOutboxRelayWithStore(
		store,
		pub,
		nil, // exercise nil logger default
		WithPollInterval(15*time.Millisecond),
		WithBatchSize(1),
		WithNotifyChannel(notifyCh),
	)
	relay.now = func() time.Time { return now }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay.Run(ctx)
	}()

	// Enqueue 2 records (batchSize=1 forces drain loop iteration) and wake via notifyCh
	store.mu.Lock()
	store.rows = append(store.rows,
		&fakeOutboxRow{rec: outboxRecord{ID: 10, EventID: uuid.New(), Subject: "s1"}, nextAttemptAt: now},
		&fakeOutboxRow{rec: outboxRecord{ID: 11, EventID: uuid.New(), Subject: "s2"}, nextAttemptAt: now},
	)
	store.mu.Unlock()
	notifyCh <- struct{}{}

	time.Sleep(45 * time.Millisecond)
	cancel()
	<-done

	pub.mu.Lock()
	publishedCount := len(pub.published)
	pub.mu.Unlock()
	if publishedCount != 2 {
		t.Fatalf("expected 2 published via Run/notify/ticker, got %d", publishedCount)
	}

	// drain logs store error without panicking
	errRelay := newOutboxRelayWithStore(errorBatchStore{err: errors.New("db down")}, pub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	errRelay.drain(context.Background())

	// MarkPublished error bubbles up
	ev := uuid.New()
	rPubErr := newOutboxRelayWithStore(
		staticBatchStore{batch: failingMarkBatch{records: []outboxRecord{{ID: 1, EventID: ev, Subject: "s"}}, markPubErr: errors.New("mark pub fail")}},
		&fakeRawPublisher{},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if _, err := rPubErr.ProcessBatch(context.Background()); err == nil {
		t.Fatal("expected MarkPublished error")
	}

	// MarkFailed error bubbles up
	rFailErr := newOutboxRelayWithStore(
		staticBatchStore{batch: failingMarkBatch{records: []outboxRecord{{ID: 2, EventID: ev, Subject: "s"}}, markFailErr: errors.New("mark fail err")}},
		&fakeRawPublisher{failEvents: map[uuid.UUID]error{ev: errors.New("nats down")}},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if _, err := rFailErr.ProcessBatch(context.Background()); err == nil {
		t.Fatal("expected MarkFailed error")
	}

	// Custom timing options apply cleanly
	custom := newOutboxRelayWithStore(
		&fakeOutboxStore{},
		&fakeRawPublisher{},
		nil,
		WithPollInterval(500*time.Millisecond),
		WithBatchSize(25),
		WithPublishTimeout(3*time.Second),
		WithBaseBackoff(2*time.Second),
		WithMaxBackoff(45*time.Second),
	)
	if custom.pollInterval != 500*time.Millisecond || custom.batchSize != 25 ||
		custom.publishTimeout != 3*time.Second || custom.baseBackoff != 2*time.Second ||
		custom.maxBackoff != 45*time.Second {
		t.Fatalf("unexpected custom relay options: %+v", custom)
	}
}

func TestOutboxRelayCreatesProducerSpanChildOfCapturedContext(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	evOK := uuid.New()
	evFail := uuid.New()
	parentTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	parentSpanID := "00f067aa0ba902b7"
	parentTP := "00-" + parentTraceID + "-" + parentSpanID + "-01"

	store := &fakeOutboxStore{
		rows: []*fakeOutboxRow{
			{
				rec: outboxRecord{
					ID:            1,
					EventID:       evOK,
					Subject:       "forge.identity.v1.created",
					CorrelationID: "corr-ok",
					Payload:       []byte("ok"),
					Traceparent:   parentTP,
					Tracestate:    "forge=identity",
				},
				nextAttemptAt: now,
			},
			{
				rec: outboxRecord{
					ID:            2,
					EventID:       evFail,
					Subject:       "forge.identity.v1.deactivated",
					CorrelationID: "corr-fail",
					Payload:       []byte("fail"),
					Traceparent:   parentTP,
				},
				nextAttemptAt: now,
			},
		},
	}

	pub := &fakeRawPublisher{
		failEvents: map[uuid.UUID]error{
			evFail: errors.New("nats down"),
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(observability.NewTraceLogHandler(slog.NewJSONHandler(&logBuf, nil)))
	relay := newOutboxRelayWithStore(store, pub, logger)
	relay.now = func() time.Time { return now }

	n, err := relay.ProcessBatch(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("ProcessBatch: n=%d err=%v", n, err)
	}

	ended := sr.Ended()
	if len(ended) != 2 {
		t.Fatalf("expected 2 producer spans, got %d", len(ended))
	}

	// Verify 1st span (success)
	sp1 := ended[0]
	if sp1.Name() != "forge.identity.v1.created publish" || sp1.SpanKind() != trace.SpanKindProducer {
		t.Fatalf("unexpected span 1 name/kind: %q / %v", sp1.Name(), sp1.SpanKind())
	}
	if sp1.SpanContext().TraceID().String() != parentTraceID || sp1.Parent().SpanID().String() != parentSpanID {
		t.Fatalf("span 1 not child-of parent: trace=%s parent=%s", sp1.SpanContext().TraceID(), sp1.Parent().SpanID())
	}
	if pub.publishedCtx[evOK].SpanID() != sp1.SpanContext().SpanID() {
		t.Fatalf("publisher did not receive producer span ctx: got %v want %v", pub.publishedCtx[evOK], sp1.SpanContext())
	}
	attrs1 := make(map[string]any, len(sp1.Attributes()))
	for _, a := range sp1.Attributes() {
		attrs1[string(a.Key)] = a.Value.AsInterface()
	}
	if attrs1["messaging.system"] != "nats" ||
		attrs1["messaging.destination.name"] != "forge.identity.v1.created" ||
		attrs1["messaging.message.id"] != evOK.String() ||
		attrs1["forge.correlation_id"] != "corr-ok" {
		t.Fatalf("unexpected producer span attributes: %+v", attrs1)
	}
	if sp1.Status().Code == codes.Error {
		t.Fatalf("expected non-error status on span 1, got %+v", sp1.Status())
	}

	// Verify 2nd span (error) + correlated warn log
	sp2 := ended[1]
	if sp2.Status().Code != codes.Error {
		t.Fatalf("expected codes.Error on failed publish span, got %+v", sp2.Status())
	}
	var warnLog map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &warnLog); err != nil {
		t.Fatalf("unmarshal warn log: %v", err)
	}
	if warnLog["trace_id"] != parentTraceID || warnLog["span_id"] != sp2.SpanContext().SpanID().String() {
		t.Fatalf("expected warn log to carry producer trace_id/span_id, got %+v", warnLog)
	}
}
