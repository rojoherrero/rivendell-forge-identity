package app

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type IdentityRepository interface {
	Create(ctx context.Context, identity domain.Identity) error
	GetByID(ctx context.Context, id uuid.UUID) (domain.Identity, error)
	GetByEmail(ctx context.Context, email string) (domain.Identity, error)
	List(ctx context.Context, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error)
	Count(ctx context.Context) (int64, error)
	ReplaceRoles(ctx context.Context, id uuid.UUID, roles []domain.Role, updatedAt time.Time) error
	Deactivate(ctx context.Context, id uuid.UUID, deactivatedAt time.Time) error
	ListActiveStewardIDsForUpdate(ctx context.Context) ([]uuid.UUID, error)
}

type RefreshTokenRepository interface {
	Create(ctx context.Context, token domain.RefreshToken) error
	GetByHashForUpdate(ctx context.Context, tokenHash string) (domain.RefreshToken, error)
	MarkReplaced(ctx context.Context, id uuid.UUID, revokedAt time.Time, replacedByID uuid.UUID) error
	RevokeByHash(ctx context.Context, tokenHash string, revokedAt time.Time) error
	RevokeFamily(ctx context.Context, familyID uuid.UUID, revokedAt time.Time) error
	RevokeAllForIdentity(ctx context.Context, identityID uuid.UUID, revokedAt time.Time) error
}

type TxRepositories struct {
	Identities    IdentityRepository
	RefreshTokens RefreshTokenRepository
	Events        EventPublisher
}

type UnitOfWork interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context, repos TxRepositories) error) error
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, hash string) (bool, error)
}

type TokenIssuer interface {
	IssueAccessToken(identity domain.Identity, now time.Time) (token string, expiresIn int64, err error)
	VerifyAccessToken(token string) (domain.Claims, error)
	JWKS() domain.JWKS
	NewRefreshToken() (raw string, hash string, err error)
	HashRefreshToken(raw string) string
}

type EventPublisher interface {
	PublishIdentityCreated(ctx context.Context, event domain.IdentityCreatedEvent) error
	PublishIdentityRolesUpdated(ctx context.Context, event domain.IdentityRolesUpdatedEvent) error
	PublishIdentityDeactivated(ctx context.Context, event domain.IdentityDeactivatedEvent) error
}

type Clock interface {
	Now() time.Time
}

type SystemClock struct{}

func (SystemClock) Now() time.Time {
	return time.Now().UTC()
}
