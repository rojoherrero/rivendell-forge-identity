package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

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

	created := false
	err = s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		count, err := repos.Identities.Count(ctx)
		if err != nil {
			return fmt.Errorf("count identities: %w", err)
		}
		if count > 0 {
			return nil
		}

		now := s.clock.Now()
		identity := domain.Identity{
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
			Meta:        newEventMeta(ctx, now),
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
