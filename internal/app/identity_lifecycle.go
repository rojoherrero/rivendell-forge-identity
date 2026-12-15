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

		if current.IsActive() && current.HasRole(domain.RoleSteward) && !slices.Contains(newRoles, domain.RoleSteward) {
			if err := ensureNotLastActiveSteward(ctx, repos.Identities); err != nil {
				return err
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
			Meta:          newEventMeta(ctx, now),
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

		if current.HasRole(domain.RoleSteward) {
			if err := ensureNotLastActiveSteward(ctx, repos.Identities); err != nil {
				return err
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
			Meta:       newEventMeta(ctx, now),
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
