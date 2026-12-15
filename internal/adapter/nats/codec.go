package nats

import (
	"fmt"

	"github.com/google/uuid"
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

// EncodedEvent is a wire-ready Protobuf event suitable for storing in outbox_events
// or publishing directly to NATS JetStream.
type EncodedEvent struct {
	EventID       uuid.UUID
	Subject       string
	CorrelationID string
	Payload       []byte
}

func EncodeIdentityCreated(event domain.IdentityCreatedEvent) (EncodedEvent, error) {
	msg := &identityv1.IdentityCreated{
		Metadata:    toProtoMeta(event.Meta, SubjectIdentityCreated),
		IdentityId:  event.IdentityID.String(),
		Email:       event.Email,
		DisplayName: event.DisplayName,
		Roles:       toProtoRoles(event.Roles),
	}
	return encodeProto(SubjectIdentityCreated, event.Meta, msg)
}

func EncodeIdentityRolesUpdated(event domain.IdentityRolesUpdatedEvent) (EncodedEvent, error) {
	msg := &identityv1.IdentityRolesUpdated{
		Metadata:      toProtoMeta(event.Meta, SubjectIdentityRolesUpdate),
		IdentityId:    event.IdentityID.String(),
		PreviousRoles: toProtoRoles(event.PreviousRoles),
		CurrentRoles:  toProtoRoles(event.CurrentRoles),
	}
	return encodeProto(SubjectIdentityRolesUpdate, event.Meta, msg)
}

func EncodeIdentityDeactivated(event domain.IdentityDeactivatedEvent) (EncodedEvent, error) {
	msg := &identityv1.IdentityDeactivated{
		Metadata:   toProtoMeta(event.Meta, SubjectIdentityDeactivated),
		IdentityId: event.IdentityID.String(),
		Reason:     event.Reason,
	}
	return encodeProto(SubjectIdentityDeactivated, event.Meta, msg)
}

func encodeProto(subject string, meta domain.EventMeta, payload proto.Message) (EncodedEvent, error) {
	raw, err := proto.Marshal(payload)
	if err != nil {
		return EncodedEvent{}, fmt.Errorf("marshal proto %s: %w", subject, err)
	}
	return EncodedEvent{
		EventID:       meta.EventID,
		Subject:       subject,
		CorrelationID: meta.CorrelationID,
		Payload:       raw,
	}, nil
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
