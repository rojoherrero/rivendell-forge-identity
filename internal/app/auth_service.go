package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type AuthService struct {
	uow        UnitOfWork
	identities IdentityRepository
	tokens     RefreshTokenRepository
	hasher     PasswordHasher
	issuer     TokenIssuer
	clock      Clock
	refreshTTL time.Duration
}

func NewAuthService(
	uow UnitOfWork,
	identities IdentityRepository,
	tokens RefreshTokenRepository,
	hasher PasswordHasher,
	issuer TokenIssuer,
	clock Clock,
	refreshTTL time.Duration,
) *AuthService {
	if clock == nil {
		clock = SystemClock{}
	}
	if refreshTTL <= 0 {
		refreshTTL = 7 * 24 * time.Hour
	}
	return &AuthService{
		uow:        uow,
		identities: identities,
		tokens:     tokens,
		hasher:     hasher,
		issuer:     issuer,
		clock:      clock,
		refreshTTL: refreshTTL,
	}
}

func (s *AuthService) JWKS() domain.JWKS {
	return s.issuer.JWKS()
}

func (s *AuthService) VerifyAccessToken(token string) (domain.Claims, error) {
	return s.issuer.VerifyAccessToken(token)
}

func (s *AuthService) Login(ctx context.Context, rawEmail, password string) (domain.TokenPair, error) {
	email, err := domain.NormalizeEmail(rawEmail)
	if err != nil {
		return domain.TokenPair{}, err
	}
	if password == "" {
		return domain.TokenPair{}, domain.NewValidationError("password is required")
	}

	identity, err := s.identities.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.TokenPair{}, domain.ErrUnauthorized
		}
		return domain.TokenPair{}, fmt.Errorf("lookup identity by email: %w", err)
	}

	valid, err := s.hasher.Verify(password, identity.PasswordHash)
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("verify password: %w", err)
	}
	if !valid || !identity.IsActive() {
		return domain.TokenPair{}, domain.ErrUnauthorized
	}

	now := s.clock.Now()
	accessToken, expiresIn, err := s.issuer.IssueAccessToken(identity, now)
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("issue access token: %w", err)
	}

	rawRefresh, hashRefresh, err := s.issuer.NewRefreshToken()
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("generate refresh token: %w", err)
	}

	refreshRecord := domain.RefreshToken{
		ID:         uuid.New(),
		IdentityID: identity.ID,
		FamilyID:   uuid.New(),
		TokenHash:  hashRefresh,
		ExpiresAt:  now.Add(s.refreshTTL),
		CreatedAt:  now,
	}
	if err := s.tokens.Create(ctx, refreshRecord); err != nil {
		return domain.TokenPair{}, fmt.Errorf("store refresh token: %w", err)
	}

	return domain.TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: rawRefresh,
	}, nil
}

func (s *AuthService) Refresh(ctx context.Context, rawRefreshToken string) (domain.TokenPair, error) {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return domain.TokenPair{}, domain.NewValidationError("refresh_token is required")
	}

	now := s.clock.Now()
	presentedHash := s.issuer.HashRefreshToken(rawRefreshToken)

	var (
		unauthorized bool
		identity     domain.Identity
		newRaw       string
	)

	err := s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		tok, err := repos.RefreshTokens.GetByHashForUpdate(ctx, presentedHash)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				unauthorized = true
				return nil
			}
			return fmt.Errorf("load refresh token: %w", err)
		}

		// Reuse detection: presenting an already-revoked token revokes its entire family.
		// Return nil so the family revocation commits!
		if tok.IsRevoked() {
			if err := repos.RefreshTokens.RevokeFamily(ctx, tok.FamilyID, now); err != nil {
				return fmt.Errorf("revoke reused token family: %w", err)
			}
			unauthorized = true
			return nil
		}

		if tok.IsExpired(now) {
			if err := repos.RefreshTokens.RevokeByHash(ctx, presentedHash, now); err != nil {
				return fmt.Errorf("revoke expired refresh token: %w", err)
			}
			unauthorized = true
			return nil
		}

		id, err := repos.Identities.GetByID(ctx, tok.IdentityID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				if err := repos.RefreshTokens.RevokeFamily(ctx, tok.FamilyID, now); err != nil {
					return fmt.Errorf("revoke orphan token family: %w", err)
				}
				unauthorized = true
				return nil
			}
			return fmt.Errorf("load token owner: %w", err)
		}

		if !id.IsActive() {
			if err := repos.RefreshTokens.RevokeFamily(ctx, tok.FamilyID, now); err != nil {
				return fmt.Errorf("revoke deactivated user token family: %w", err)
			}
			unauthorized = true
			return nil
		}

		raw, hash, err := s.issuer.NewRefreshToken()
		if err != nil {
			return fmt.Errorf("generate rotated refresh token: %w", err)
		}

		newTokenID := uuid.New()
		next := domain.RefreshToken{
			ID:         newTokenID,
			IdentityID: id.ID,
			FamilyID:   tok.FamilyID,
			TokenHash:  hash,
			ExpiresAt:  now.Add(s.refreshTTL),
			CreatedAt:  now,
		}
		if err := repos.RefreshTokens.Create(ctx, next); err != nil {
			return fmt.Errorf("create rotated refresh token: %w", err)
		}
		if err := repos.RefreshTokens.MarkReplaced(ctx, tok.ID, now, newTokenID); err != nil {
			return fmt.Errorf("mark old refresh token replaced: %w", err)
		}

		identity = id
		newRaw = raw
		return nil
	})
	if err != nil {
		return domain.TokenPair{}, err
	}
	if unauthorized {
		return domain.TokenPair{}, domain.ErrUnauthorized
	}

	accessToken, expiresIn, err := s.issuer.IssueAccessToken(identity, now)
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("issue access token: %w", err)
	}

	return domain.TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: newRaw,
	}, nil
}

func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return domain.NewValidationError("refresh_token is required")
	}
	hash := s.issuer.HashRefreshToken(rawRefreshToken)
	if err := s.tokens.RevokeByHash(ctx, hash, s.clock.Now()); err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

func (s *AuthService) GetMe(ctx context.Context, caller domain.Claims) (domain.Identity, error) {
	identity, err := s.identities.GetByID(ctx, caller.Subject)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Identity{}, domain.ErrUnauthorized
		}
		return domain.Identity{}, fmt.Errorf("load caller identity: %w", err)
	}
	if !identity.IsActive() {
		return domain.Identity{}, domain.ErrUnauthorized
	}
	return identity, nil
}
