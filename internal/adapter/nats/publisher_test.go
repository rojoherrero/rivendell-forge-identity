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
