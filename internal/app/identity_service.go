package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type CreateIdentityInput struct {
	Email       string
	DisplayName string
	Password    string
	Roles       []string
}

type IdentityService struct {
	uow        UnitOfWork
	identities IdentityRepository
	hasher     PasswordHasher
	clock      Clock
}

func NewIdentityService(
	uow UnitOfWork,
	identities IdentityRepository,
	hasher PasswordHasher,
	clock Clock,
) *IdentityService {
	if clock == nil {
		clock = SystemClock{}
	}
	return &IdentityService{
		uow:        uow,
		identities: identities,
		hasher:     hasher,
		clock:      clock,
	}
}

func (s *IdentityService) CreateIdentity(ctx context.Context, caller domain.Claims, input CreateIdentityInput) (domain.Identity, error) {
	if !caller.HasRole(domain.RoleSteward) {
		return domain.Identity{}, domain.ErrForbidden
	}

	email, err := domain.NormalizeEmail(input.Email)
	if err != nil {
		return domain.Identity{}, err
	}
	displayName, err := domain.ValidateDisplayName(input.DisplayName)
	if err != nil {
		return domain.Identity{}, err
	}
	if err := domain.ValidatePassword(input.Password); err != nil {
		return domain.Identity{}, err
	}
	roles, err := domain.NormalizeRoles(input.Roles)
	if err != nil {
		return domain.Identity{}, err
	}

	hash, err := s.hasher.Hash(input.Password)
	if err != nil {
		return domain.Identity{}, fmt.Errorf("hash password: %w", err)
	}

	now := s.clock.Now()
	identity := domain.Identity{
		ID:           uuid.New(),
		Email:        email,
		DisplayName:  displayName,
		PasswordHash: hash,
		Roles:        roles,
		Status:       domain.StatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	err = s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		if err := repos.Identities.Create(ctx, identity); err != nil {
			return err
		}
		evt := domain.IdentityCreatedEvent{
			Meta:        newEventMeta(ctx, now),
			IdentityID:  identity.ID,
			Email:       identity.Email,
			DisplayName: identity.DisplayName,
			Roles:       identity.Roles,
		}
		if err := repos.Events.PublishIdentityCreated(ctx, evt); err != nil {
			return fmt.Errorf("enqueue identity created event (identity_id=%s, event_id=%s): %w", identity.ID, evt.Meta.EventID, err)
		}
		return nil
	})
	if err != nil {
		return domain.Identity{}, err
	}
	return identity, nil
}

func (s *IdentityService) GetIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID) (domain.Identity, error) {
	if !caller.HasRole(domain.RoleSteward) && caller.Subject != targetID {
		return domain.Identity{}, domain.ErrForbidden
	}
	return s.identities.GetByID(ctx, targetID)
}

func (s *IdentityService) ListIdentities(ctx context.Context, caller domain.Claims, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
	if !caller.HasRole(domain.RoleSteward) {
		return domain.IdentityPage{}, domain.ErrForbidden
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	if filter.Limit < 1 || filter.Limit > 100 {
		return domain.IdentityPage{}, domain.NewValidationError("limit must be between 1 and 100")
	}
	if filter.Offset < 0 {
		return domain.IdentityPage{}, domain.NewValidationError("offset must be greater than or equal to 0")
	}
	return s.identities.List(ctx, filter)
}

func ensureNotLastActiveSteward(ctx context.Context, repo IdentityRepository) error {
	stewardIDs, err := repo.ListActiveStewardIDsForUpdate(ctx)
	if err != nil {
		return fmt.Errorf("check active stewards: %w", err)
	}
	if len(stewardIDs) <= 1 {
		return domain.ErrLastSteward
	}
	return nil
}

func newEventMeta(ctx context.Context, occurredAt time.Time) domain.EventMeta {
	return domain.EventMeta{
		EventID:       uuid.New(),
		OccurredAt:    occurredAt,
		Producer:      domain.ServiceProducerName,
		CorrelationID: CorrelationIDFromContext(ctx),
	}
}
