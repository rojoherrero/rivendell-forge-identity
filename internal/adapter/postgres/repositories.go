package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

const pgUniqueViolationCode = "23505"

type UnitOfWork struct {
	pool *pgxpool.Pool
}

func NewUnitOfWork(pool *pgxpool.Pool) *UnitOfWork {
	return &UnitOfWork{pool: pool}
}

func (u *UnitOfWork) WithinTx(ctx context.Context, fn func(ctx context.Context, repos app.TxRepositories) error) error {
	tx, err := u.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin postgres tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	q := sqlcgen.New(tx)
	repos := app.TxRepositories{
		Identities:    &IdentityRepo{q: q},
		RefreshTokens: &RefreshTokenRepo{q: q},
	}

	if err := fn(ctx, repos); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit postgres tx: %w", err)
	}
	return nil
}

type IdentityRepo struct {
	q *sqlcgen.Queries
}

func NewIdentityRepo(pool *pgxpool.Pool) *IdentityRepo {
	return &IdentityRepo{q: sqlcgen.New(pool)}
}

func (r *IdentityRepo) Create(ctx context.Context, id domain.Identity) error {
	err := r.q.CreateIdentity(ctx, sqlcgen.CreateIdentityParams{
		ID:            id.ID,
		Email:         id.Email,
		DisplayName:   id.DisplayName,
		PasswordHash:  id.PasswordHash,
		Status:        string(id.Status),
		CreatedAt:     id.CreatedAt,
		UpdatedAt:     id.UpdatedAt,
		DeactivatedAt: id.DeactivatedAt,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolationCode {
			return domain.ErrConflict
		}
		return fmt.Errorf("insert identity: %w", err)
	}

	for _, role := range id.Roles {
		if err := r.q.InsertIdentityRole(ctx, sqlcgen.InsertIdentityRoleParams{
			IdentityID: id.ID,
			Role:       string(role),
		}); err != nil {
			return fmt.Errorf("insert identity role: %w", err)
		}
	}
	return nil
}

func (r *IdentityRepo) GetByID(ctx context.Context, id uuid.UUID) (domain.Identity, error) {
	row, err := r.q.GetIdentityByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Identity{}, domain.ErrNotFound
		}
		return domain.Identity{}, fmt.Errorf("select identity by id: %w", err)
	}
	return r.hydrateRoles(ctx, row)
}

func (r *IdentityRepo) GetByEmail(ctx context.Context, email string) (domain.Identity, error) {
	row, err := r.q.GetIdentityByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Identity{}, domain.ErrNotFound
		}
		return domain.Identity{}, fmt.Errorf("select identity by email: %w", err)
	}
	return r.hydrateRoles(ctx, row)
}

func (r *IdentityRepo) Count(ctx context.Context) (int64, error) {
	return r.q.CountIdentities(ctx)
}

func (r *IdentityRepo) ReplaceRoles(ctx context.Context, id uuid.UUID, roles []domain.Role, updatedAt time.Time) error {
	if err := r.q.DeleteIdentityRoles(ctx, id); err != nil {
		return fmt.Errorf("delete identity roles: %w", err)
	}
	for _, role := range roles {
		if err := r.q.InsertIdentityRole(ctx, sqlcgen.InsertIdentityRoleParams{
			IdentityID: id,
			Role:       string(role),
		}); err != nil {
			return fmt.Errorf("insert identity role: %w", err)
		}
	}
	if err := r.q.UpdateIdentityUpdatedAt(ctx, sqlcgen.UpdateIdentityUpdatedAtParams{
		ID:        id,
		UpdatedAt: updatedAt,
	}); err != nil {
		return fmt.Errorf("update identity updated_at: %w", err)
	}
	return nil
}

func (r *IdentityRepo) Deactivate(ctx context.Context, id uuid.UUID, deactivatedAt time.Time) error {
	return r.q.DeactivateIdentity(ctx, sqlcgen.DeactivateIdentityParams{
		ID:        id,
		UpdatedAt: deactivatedAt,
	})
}

func (r *IdentityRepo) ListActiveStewardIDsForUpdate(ctx context.Context) ([]uuid.UUID, error) {
	return r.q.ListActiveStewardIDsForUpdate(ctx)
}

func (r *IdentityRepo) hydrateRoles(ctx context.Context, row sqlcgen.Identity) (domain.Identity, error) {
	rawRoles, err := r.q.ListIdentityRoles(ctx, row.ID)
	if err != nil {
		return domain.Identity{}, fmt.Errorf("list identity roles: %w", err)
	}
	roles := make([]domain.Role, len(rawRoles))
	for i, rr := range rawRoles {
		roles[i] = domain.Role(rr)
	}
	return domain.Identity{
		ID:            row.ID,
		Email:         row.Email,
		DisplayName:   row.DisplayName,
		PasswordHash:  row.PasswordHash,
		Roles:         roles,
		Status:        domain.Status(row.Status),
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
		DeactivatedAt: row.DeactivatedAt,
	}, nil
}

type RefreshTokenRepo struct {
	q *sqlcgen.Queries
}

func NewRefreshTokenRepo(pool *pgxpool.Pool) *RefreshTokenRepo {
	return &RefreshTokenRepo{q: sqlcgen.New(pool)}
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
