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

const (
	dummyTimingGuardPassword = "rivendell-forge-dummy-timing-guard"
	// fallbackDummyPasswordHash matches Argon2idHasher defaults (v=19, m=65536, t=3, p=4, 16-byte salt, 32-byte key).
	fallbackDummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=4$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

type AuthService struct {
	uow               UnitOfWork
	identities        IdentityRepository
	tokens            RefreshTokenRepository
	hasher            PasswordHasher
	issuer            TokenIssuer
	clock             Clock
	refreshTTL        time.Duration
	dummyPasswordHash string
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
	dummyHash := fallbackDummyPasswordHash
	if hasher != nil {
		if h, err := hasher.Hash(dummyTimingGuardPassword); err == nil && h != "" {
			dummyHash = h
		}
	}
	return &AuthService{
		uow:               uow,
		identities:        identities,
		tokens:            tokens,
		hasher:            hasher,
		issuer:            issuer,
		clock:             clock,
		refreshTTL:        refreshTTL,
		dummyPasswordHash: dummyHash,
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
			if s.hasher != nil {
				_, _ = s.hasher.Verify(password, s.dummyPasswordHash)
			}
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

type refreshTxOutcome struct {
	unauthorized bool
	identity     domain.Identity
	newRawToken  string
}

func (s *AuthService) Refresh(ctx context.Context, rawRefreshToken string) (domain.TokenPair, error) {
	if strings.TrimSpace(rawRefreshToken) == "" {
		return domain.TokenPair{}, domain.NewValidationError("refresh_token is required")
	}

	now := s.clock.Now()
	presentedHash := s.issuer.HashRefreshToken(rawRefreshToken)

	var outcome refreshTxOutcome
	err := s.uow.WithinTx(ctx, func(ctx context.Context, repos TxRepositories) error {
		var txErr error
		outcome, txErr = s.rotateRefreshTokenTx(ctx, repos, presentedHash, now)
		return txErr
	})
	if err != nil {
		return domain.TokenPair{}, err
	}
	if outcome.unauthorized {
		return domain.TokenPair{}, domain.ErrUnauthorized
	}

	accessToken, expiresIn, err := s.issuer.IssueAccessToken(outcome.identity, now)
	if err != nil {
		return domain.TokenPair{}, fmt.Errorf("issue access token: %w", err)
	}

	return domain.TokenPair{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: outcome.newRawToken,
	}, nil
}

func (s *AuthService) rotateRefreshTokenTx(
	ctx context.Context,
	repos TxRepositories,
	presentedHash string,
	now time.Time,
) (refreshTxOutcome, error) {
	tok, err := repos.RefreshTokens.GetByHashForUpdate(ctx, presentedHash)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return refreshTxOutcome{unauthorized: true}, nil
		}
		return refreshTxOutcome{}, fmt.Errorf("load refresh token: %w", err)
	}

	// Reuse detection: presenting an already-revoked token revokes its entire family.
	// Return nil error so the family revocation commits.
	if tok.IsRevoked() {
		return revokeFamilyAndReject(ctx, repos.RefreshTokens, tok.FamilyID, now, "revoke reused token family")
	}

	if tok.IsExpired(now) {
		if err := repos.RefreshTokens.RevokeByHash(ctx, presentedHash, now); err != nil {
			return refreshTxOutcome{}, fmt.Errorf("revoke expired refresh token: %w", err)
		}
		return refreshTxOutcome{unauthorized: true}, nil
	}

	id, err := repos.Identities.GetByID(ctx, tok.IdentityID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return revokeFamilyAndReject(ctx, repos.RefreshTokens, tok.FamilyID, now, "revoke orphan token family")
		}
		return refreshTxOutcome{}, fmt.Errorf("load token owner: %w", err)
	}
	if !id.IsActive() {
		return revokeFamilyAndReject(ctx, repos.RefreshTokens, tok.FamilyID, now, "revoke deactivated user token family")
	}

	raw, hash, err := s.issuer.NewRefreshToken()
	if err != nil {
		return refreshTxOutcome{}, fmt.Errorf("generate rotated refresh token: %w", err)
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
		return refreshTxOutcome{}, fmt.Errorf("create rotated refresh token: %w", err)
	}
	if err := repos.RefreshTokens.MarkReplaced(ctx, tok.ID, now, newTokenID); err != nil {
		return refreshTxOutcome{}, fmt.Errorf("mark old refresh token replaced: %w", err)
	}

	return refreshTxOutcome{identity: id, newRawToken: raw}, nil
}

func revokeFamilyAndReject(
	ctx context.Context,
	tokens RefreshTokenRepository,
	familyID uuid.UUID,
	now time.Time,
	errContext string,
) (refreshTxOutcome, error) {
	if err := tokens.RevokeFamily(ctx, familyID, now); err != nil {
		return refreshTxOutcome{}, fmt.Errorf("%s: %w", errContext, err)
	}
	return refreshTxOutcome{unauthorized: true}, nil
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
