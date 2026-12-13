package domain

import (
	"time"

	"github.com/google/uuid"
)

const ServiceProducerName = "rivendell-forge-identity"

type EventMeta struct {
	EventID       uuid.UUID
	OccurredAt    time.Time
	Producer      string
	CorrelationID string
}

type IdentityCreatedEvent struct {
	Meta        EventMeta
	IdentityID  uuid.UUID
	Email       string
	DisplayName string
	Roles       []Role
}

type IdentityRolesUpdatedEvent struct {
	Meta          EventMeta
	IdentityID    uuid.UUID
	PreviousRoles []Role
	CurrentRoles  []Role
}

type IdentityDeactivatedEvent struct {
	Meta       EventMeta
	IdentityID uuid.UUID
	Reason     string
}
