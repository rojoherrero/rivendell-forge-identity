package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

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

// BootstrapSteward creates the initial active steward if no identities exist.
func (s *IdentityService) BootstrapSteward(ctx context.Context, rawEmail, rawDisplayName, password string) (bool, error) {
	email, err := domain.NormalizeEmail(rawEmail)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(rawDisplayName) == "" {
		rawDisplayName = "Rivendell Steward"
	}
	displayName, err := domain.ValidateDisplayName(rawDisplayName)
	if err != nil {
		return false, err
	}
	if err := domain.ValidatePassword(password); err != nil {
		return false, err
	}

	hash, err := s.hasher.Hash(password)
	if err != nil {
		return false, fmt.Errorf("hash bootstrap steward password: %w", err)
	}

	var (
		created  bool
		identity domain.Identity
	)

	err = s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		count, err := repos.Identities.Count(ctx)
		if err != nil {
			return fmt.Errorf("count identities: %w", err)
		}
		if count > 0 {
			return nil
		}

		now := s.clock.Now()
		identity = domain.Identity{
			ID:           uuid.New(),
			Email:        email,
			DisplayName:  displayName,
			PasswordHash: hash,
			Roles:        []domain.Role{domain.RoleSteward},
			Status:       domain.StatusActive,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := repos.Identities.Create(ctx, identity); err != nil {
			return fmt.Errorf("create bootstrap steward: %w", err)
		}
		evt := domain.IdentityCreatedEvent{
			Meta: domain.EventMeta{
				EventID:       uuid.New(),
				OccurredAt:    now,
				Producer:      domain.ServiceProducerName,
				CorrelationID: CorrelationIDFromContext(ctx),
			},
			IdentityID:  identity.ID,
			Email:       identity.Email,
			DisplayName: identity.DisplayName,
			Roles:       identity.Roles,
		}
		if err := repos.Events.PublishIdentityCreated(ctx, evt); err != nil {
			return fmt.Errorf("enqueue bootstrap identity created event: %w", err)
		}
		created = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return created, nil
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
			Meta: domain.EventMeta{
				EventID:       uuid.New(),
				OccurredAt:    now,
				Producer:      domain.ServiceProducerName,
				CorrelationID: CorrelationIDFromContext(ctx),
			},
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

func (s *IdentityService) UpdateRoles(ctx context.Context, caller domain.Claims, targetID uuid.UUID, rawRoles []string) (domain.Identity, error) {
	if !caller.HasRole(domain.RoleSteward) {
		return domain.Identity{}, domain.ErrForbidden
	}

	newRoles, err := domain.NormalizeRoles(rawRoles)
	if err != nil {
		return domain.Identity{}, err
	}

	var updated domain.Identity

	err = s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		current, err := repos.Identities.GetByID(ctx, targetID)
		if err != nil {
			return err
		}

		if domain.RolesEqual(current.Roles, newRoles) {
			updated = current
			return nil
		}

		// Last active steward guard.
		if current.IsActive() && current.HasRole(domain.RoleSteward) && !slices.Contains(newRoles, domain.RoleSteward) {
			stewardIDs, err := repos.Identities.ListActiveStewardIDsForUpdate(ctx)
			if err != nil {
				return fmt.Errorf("check active stewards: %w", err)
			}
			if len(stewardIDs) <= 1 {
				return domain.ErrLastSteward
			}
		}

		now := s.clock.Now()
		if err := repos.Identities.ReplaceRoles(ctx, targetID, newRoles, now); err != nil {
			return fmt.Errorf("replace identity roles: %w", err)
		}

		previousRoles := slices.Clone(current.Roles)
		current.Roles = newRoles
		current.UpdatedAt = now
		updated = current

		evt := domain.IdentityRolesUpdatedEvent{
			Meta: domain.EventMeta{
				EventID:       uuid.New(),
				OccurredAt:    now,
				Producer:      domain.ServiceProducerName,
				CorrelationID: CorrelationIDFromContext(ctx),
			},
			IdentityID:    updated.ID,
			PreviousRoles: previousRoles,
			CurrentRoles:  updated.Roles,
		}
		if err := repos.Events.PublishIdentityRolesUpdated(ctx, evt); err != nil {
			return fmt.Errorf("enqueue identity roles updated event (identity_id=%s, event_id=%s): %w", updated.ID, evt.Meta.EventID, err)
		}
		return nil
	})
	if err != nil {
		return domain.Identity{}, err
	}

	return updated, nil
}

func (s *IdentityService) DeactivateIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID, reason string) (domain.Identity, error) {
	if !caller.HasRole(domain.RoleSteward) {
		return domain.Identity{}, domain.ErrForbidden
	}

	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 256 {
		return domain.Identity{}, domain.NewValidationError("reason must be at most 256 characters")
	}

	var updated domain.Identity

	err := s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		current, err := repos.Identities.GetByID(ctx, targetID)
		if err != nil {
			return err
		}

		// Idempotent if already deactivated.
		if !current.IsActive() {
			updated = current
			return nil
		}

		// Last active steward guard.
		if current.HasRole(domain.RoleSteward) {
			stewardIDs, err := repos.Identities.ListActiveStewardIDsForUpdate(ctx)
			if err != nil {
				return fmt.Errorf("check active stewards: %w", err)
			}
			if len(stewardIDs) <= 1 {
				return domain.ErrLastSteward
			}
		}

		now := s.clock.Now()
		if err := repos.Identities.Deactivate(ctx, targetID, now); err != nil {
			return fmt.Errorf("deactivate identity: %w", err)
		}
		if err := repos.RefreshTokens.RevokeAllForIdentity(ctx, targetID, now); err != nil {
			return fmt.Errorf("revoke identity refresh tokens: %w", err)
		}

		current.Status = domain.StatusDeactivated
		current.UpdatedAt = now
		current.DeactivatedAt = &now
		updated = current

		evt := domain.IdentityDeactivatedEvent{
			Meta: domain.EventMeta{
				EventID:       uuid.New(),
				OccurredAt:    now,
				Producer:      domain.ServiceProducerName,
				CorrelationID: CorrelationIDFromContext(ctx),
			},
			IdentityID: updated.ID,
			Reason:     reason,
		}
		if err := repos.Events.PublishIdentityDeactivated(ctx, evt); err != nil {
			return fmt.Errorf("enqueue identity deactivated event (identity_id=%s, event_id=%s): %w", updated.ID, evt.Meta.EventID, err)
		}
		return nil
	})
	if err != nil {
		return domain.Identity{}, err
	}

	return updated, nil
}
