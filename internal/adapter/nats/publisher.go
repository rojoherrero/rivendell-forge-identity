package nats

import (
	"context"
	"fmt"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	commonv1 "github.com/rojoherrero/rivendell-forge-identity/internal/gen/proto/forge/common/v1"
	identityv1 "github.com/rojoherrero/rivendell-forge-identity/internal/gen/proto/forge/identity/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	StreamName                 = "FORGE_IDENTITY"
	SubjectIdentityCreated     = "forge.identity.v1.created"
	SubjectIdentityRolesUpdate = "forge.identity.v1.roles_updated"
	SubjectIdentityDeactivated = "forge.identity.v1.deactivated"
)

type Publisher struct {
	js jetstream.JetStream
}

func NewPublisher(ctx context.Context, nc *nats.Conn) (*Publisher, error) {
	js, err := jetstream.New(nc)
	if err != nil {
		return nil, fmt.Errorf("create jetstream context: %w", err)
	}

	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     StreamName,
		Subjects: []string{"forge.identity.v1.>"},
		Storage:  jetstream.FileStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("ensure jetstream stream %s: %w", StreamName, err)
	}

	return &Publisher{js: js}, nil
}

func (p *Publisher) PublishIdentityCreated(ctx context.Context, event domain.IdentityCreatedEvent) error {
	msg := &identityv1.IdentityCreated{
		Metadata:    toProtoMeta(event.Meta, SubjectIdentityCreated),
		IdentityId:  event.IdentityID.String(),
		Email:       event.Email,
		DisplayName: event.DisplayName,
		Roles:       toProtoRoles(event.Roles),
	}
	return p.publishProto(ctx, SubjectIdentityCreated, event.Meta, msg)
}

func (p *Publisher) PublishIdentityRolesUpdated(ctx context.Context, event domain.IdentityRolesUpdatedEvent) error {
	msg := &identityv1.IdentityRolesUpdated{
		Metadata:      toProtoMeta(event.Meta, SubjectIdentityRolesUpdate),
		IdentityId:    event.IdentityID.String(),
		PreviousRoles: toProtoRoles(event.PreviousRoles),
		CurrentRoles:  toProtoRoles(event.CurrentRoles),
	}
	return p.publishProto(ctx, SubjectIdentityRolesUpdate, event.Meta, msg)
}

func (p *Publisher) PublishIdentityDeactivated(ctx context.Context, event domain.IdentityDeactivatedEvent) error {
	msg := &identityv1.IdentityDeactivated{
		Metadata:   toProtoMeta(event.Meta, SubjectIdentityDeactivated),
		IdentityId: event.IdentityID.String(),
		Reason:     event.Reason,
	}
	return p.publishProto(ctx, SubjectIdentityDeactivated, event.Meta, msg)
}

func (p *Publisher) publishProto(ctx context.Context, subject string, meta domain.EventMeta, payload proto.Message) error {
	raw, err := proto.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal proto %s: %w", subject, err)
	}

	natsMsg := nats.NewMsg(subject)
	natsMsg.Data = raw
	natsMsg.Header.Set("Nats-Msg-Id", meta.EventID.String())
	natsMsg.Header.Set("X-Event-Type", subject)
	if meta.CorrelationID != "" {
		natsMsg.Header.Set("X-Correlation-Id", meta.CorrelationID)
	}

	if _, err := p.js.PublishMsg(ctx, natsMsg); err != nil {
		return fmt.Errorf("publish jetstream %s: %w", subject, err)
	}
	return nil
}

func toProtoMeta(meta domain.EventMeta, eventType string) *commonv1.EventMetadata {
	return &commonv1.EventMetadata{
		EventId:       meta.EventID.String(),
		EventType:     eventType,
		OccurredAt:    timestamppb.New(meta.OccurredAt),
		Producer:      meta.Producer,
		CorrelationId: meta.CorrelationID,
	}
}

func toProtoRoles(roles []domain.Role) []identityv1.Role {
	out := make([]identityv1.Role, len(roles))
	for i, r := range roles {
		switch r {
		case domain.RoleSteward:
			out[i] = identityv1.Role_ROLE_STEWARD
		case domain.RoleMasterSmith:
			out[i] = identityv1.Role_ROLE_MASTER_SMITH
		case domain.RoleSmith:
			out[i] = identityv1.Role_ROLE_SMITH
		case domain.RolePatron:
			out[i] = identityv1.Role_ROLE_PATRON
		default:
			out[i] = identityv1.Role_ROLE_UNSPECIFIED
		}
	}
	return out
}
