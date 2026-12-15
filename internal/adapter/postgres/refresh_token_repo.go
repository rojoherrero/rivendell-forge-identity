package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type RefreshTokenRepo struct {
	q sqlcgen.Querier
}

func NewRefreshTokenRepo(pool *pgxpool.Pool) *RefreshTokenRepo {
	return NewRefreshTokenRepoWithQuerier(sqlcgen.New(pool))
}

func NewRefreshTokenRepoWithQuerier(q sqlcgen.Querier) *RefreshTokenRepo {
	return &RefreshTokenRepo{q: q}
}

func (r *RefreshTokenRepo) Create(ctx context.Context, token domain.RefreshToken) error {
	return r.q.CreateRefreshToken(ctx, sqlcgen.CreateRefreshTokenParams{
		ID:           token.ID,
		IdentityID:   token.IdentityID,
		FamilyID:     token.FamilyID,
		TokenHash:    token.TokenHash,
		ExpiresAt:    token.ExpiresAt,
		RevokedAt:    token.RevokedAt,
		ReplacedByID: token.ReplacedByID,
		CreatedAt:    token.CreatedAt,
	})
}

func (r *RefreshTokenRepo) GetByHashForUpdate(ctx context.Context, tokenHash string) (domain.RefreshToken, error) {
	row, err := r.q.GetRefreshTokenByHashForUpdate(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.RefreshToken{}, domain.ErrNotFound
		}
		return domain.RefreshToken{}, fmt.Errorf("select refresh token for update: %w", err)
	}
	return domain.RefreshToken{
		ID:           row.ID,
		IdentityID:   row.IdentityID,
		FamilyID:     row.FamilyID,
		TokenHash:    row.TokenHash,
		ExpiresAt:    row.ExpiresAt,
		RevokedAt:    row.RevokedAt,
		ReplacedByID: row.ReplacedByID,
		CreatedAt:    row.CreatedAt,
	}, nil
}

func (r *RefreshTokenRepo) MarkReplaced(ctx context.Context, id uuid.UUID, revokedAt time.Time, replacedByID uuid.UUID) error {
	rt := revokedAt
	rep := replacedByID
	return r.q.MarkRefreshTokenReplaced(ctx, sqlcgen.MarkRefreshTokenReplacedParams{
		ID:           id,
		RevokedAt:    &rt,
		ReplacedByID: &rep,
	})
}

func (r *RefreshTokenRepo) RevokeByHash(ctx context.Context, tokenHash string, revokedAt time.Time) error {
	rt := revokedAt
	return r.q.RevokeRefreshTokenByHash(ctx, sqlcgen.RevokeRefreshTokenByHashParams{
		TokenHash: tokenHash,
		RevokedAt: &rt,
	})
}

func (r *RefreshTokenRepo) RevokeFamily(ctx context.Context, familyID uuid.UUID, revokedAt time.Time) error {
	rt := revokedAt
	return r.q.RevokeRefreshTokenFamily(ctx, sqlcgen.RevokeRefreshTokenFamilyParams{
		FamilyID:  familyID,
		RevokedAt: &rt,
	})
}

func (r *RefreshTokenRepo) RevokeAllForIdentity(ctx context.Context, identityID uuid.UUID, revokedAt time.Time) error {
	rt := revokedAt
	return r.q.RevokeAllIdentityRefreshTokens(ctx, sqlcgen.RevokeAllIdentityRefreshTokensParams{
		IdentityID: identityID,
		RevokedAt:  &rt,
	})
}
