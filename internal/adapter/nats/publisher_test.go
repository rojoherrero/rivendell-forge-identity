package nats

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	identityv1 "github.com/rojoherrero/rivendell-forge-identity/internal/gen/proto/forge/identity/v1"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/protobuf/proto"
)

type fakeJSPublisher struct {
	msgs []*nats.Msg
	err  error
}

func (f *fakeJSPublisher) PublishMsg(_ context.Context, msg *nats.Msg, _ ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.msgs = append(f.msgs, msg)
	return &jetstream.PubAck{Stream: StreamName, Sequence: uint64(len(f.msgs))}, nil
}

func TestEncodeAndPublishAllIdentityEvents(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	id := uuid.New()
	meta := domain.EventMeta{
		EventID:       uuid.New(),
		OccurredAt:    now,
		Producer:      domain.ServiceProducerName,
		CorrelationID: "corr-nats-1",
	}

	js := &fakeJSPublisher{}
	pub := &Publisher{js: js}

	// 1. Created
	createdEvt := domain.IdentityCreatedEvent{
		Meta:        meta,
		IdentityID:  id,
		Email:       "elrond@rivendell.elf",
		DisplayName: "Elrond",
		Roles:       []domain.Role{domain.RoleSteward, domain.RoleMasterSmith, domain.RoleSmith, domain.RolePatron, domain.Role("unknown")},
	}
	if err := pub.PublishIdentityCreated(context.Background(), createdEvt); err != nil {
		t.Fatalf("PublishIdentityCreated failed: %v", err)
	}
	var pbCreated identityv1.IdentityCreated
	if err := proto.Unmarshal(js.msgs[0].Data, &pbCreated); err != nil {
		t.Fatalf("unmarshal IdentityCreated: %v", err)
	}
	if pbCreated.Email != "elrond@rivendell.elf" || len(pbCreated.Roles) != 5 || pbCreated.Roles[4] != identityv1.Role_ROLE_UNSPECIFIED {
		t.Fatalf("unexpected created proto: %+v", &pbCreated)
	}
	if js.msgs[0].Header.Get("Nats-Msg-Id") != meta.EventID.String() ||
		js.msgs[0].Header.Get("X-Event-Type") != SubjectIdentityCreated ||
		js.msgs[0].Header.Get("X-Correlation-Id") != "corr-nats-1" {
		t.Fatalf("unexpected headers: %+v", js.msgs[0].Header)
	}

	// 2. RolesUpdated (empty correlationID omits header)
	rolesEvt := domain.IdentityRolesUpdatedEvent{
		Meta:          domain.EventMeta{EventID: uuid.New(), OccurredAt: now, Producer: domain.ServiceProducerName},
		IdentityID:    id,
		PreviousRoles: []domain.Role{domain.RoleSmith},
		CurrentRoles:  []domain.Role{domain.RoleMasterSmith},
	}
	if err := pub.PublishIdentityRolesUpdated(context.Background(), rolesEvt); err != nil {
		t.Fatalf("PublishIdentityRolesUpdated failed: %v", err)
	}
	var pbRoles identityv1.IdentityRolesUpdated
	if err := proto.Unmarshal(js.msgs[1].Data, &pbRoles); err != nil {
		t.Fatalf("unmarshal IdentityRolesUpdated: %v", err)
	}
	if pbRoles.IdentityId != id.String() || js.msgs[1].Header.Get("X-Correlation-Id") != "" {
		t.Fatalf("unexpected roles proto or headers: %+v", js.msgs[1].Header)
	}

	// 3. Deactivated
	deactEvt := domain.IdentityDeactivatedEvent{
		Meta:       meta,
		IdentityID: id,
		Reason:     "departed",
	}
	if err := pub.PublishIdentityDeactivated(context.Background(), deactEvt); err != nil {
		t.Fatalf("PublishIdentityDeactivated failed: %v", err)
	}
	var pbDeact identityv1.IdentityDeactivated
	if err := proto.Unmarshal(js.msgs[2].Data, &pbDeact); err != nil {
		t.Fatalf("unmarshal IdentityDeactivated: %v", err)
	}
	if pbDeact.Reason != "departed" || js.msgs[2].Subject != SubjectIdentityDeactivated {
		t.Fatalf("unexpected deactivated proto: %+v", &pbDeact)
	}

	// 4. Publish error wraps cleanly
	js.err = errors.New("jetstream timeout")
	if err := pub.PublishRaw(context.Background(), SubjectIdentityCreated, uuid.New(), "", []byte("x")); err == nil {
		t.Fatal("expected publish error")
	}
}

func TestPublishRawInjectsLowercaseW3CTraceHeaders(t *testing.T) {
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

	js := &fakeJSPublisher{}
	pub := &Publisher{js: js}
	evID := uuid.New()

	// 1. Without span: traceparent & tracestate keys must be absent
	if err := pub.PublishRaw(context.Background(), SubjectIdentityCreated, evID, "corr-1", []byte("a")); err != nil {
		t.Fatalf("PublishRaw without span failed: %v", err)
	}
	if _, ok := js.msgs[0].Header["traceparent"]; ok {
		t.Fatalf("expected traceparent omitted without span, got %+v", js.msgs[0].Header)
	}
	if _, ok := js.msgs[0].Header["tracestate"]; ok {
		t.Fatalf("expected tracestate omitted without span, got %+v", js.msgs[0].Header)
	}

	// 2. With active span + tracestate: exact lowercase keys must be set alongside Nats-Msg-Id
	parentCtx := observability.ExtractTraceContext(
		context.Background(),
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"forge=elrond",
	)
	spanCtx, span := otel.Tracer(observability.TracerName).Start(parentCtx, "producer")
	defer span.End()

	if err := pub.PublishRaw(spanCtx, SubjectIdentityCreated, evID, "corr-2", []byte("b")); err != nil {
		t.Fatalf("PublishRaw with span failed: %v", err)
	}
	hdr := js.msgs[1].Header
	if hdr.Get("Nats-Msg-Id") != evID.String() {
		t.Fatalf("expected Nats-Msg-Id preserved, got %+v", hdr)
	}
	wantTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-" + span.SpanContext().SpanID().String() + "-01"
	if got := hdr["traceparent"]; len(got) != 1 || got[0] != wantTP {
		t.Fatalf("expected exact lowercase traceparent %q, got %+v", wantTP, hdr)
	}
	if got := hdr["tracestate"]; len(got) != 1 || got[0] != "forge=elrond" {
		t.Fatalf("expected exact lowercase tracestate, got %+v", hdr)
	}
}
