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
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

const pgUniqueViolationCode = "23505"

type IdentityRepo struct {
	q sqlcgen.Querier
}

func NewIdentityRepo(pool *pgxpool.Pool) *IdentityRepo {
	return NewIdentityRepoWithQuerier(sqlcgen.New(pool))
}

func NewIdentityRepoWithQuerier(q sqlcgen.Querier) *IdentityRepo {
	return &IdentityRepo{q: q}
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

func (r *IdentityRepo) List(ctx context.Context, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
	statusFilter := ""
	if filter.Status != nil {
		statusFilter = string(*filter.Status)
	}
	roleFilter := ""
	if filter.Role != nil {
		roleFilter = string(*filter.Role)
	}

	total, err := r.q.CountIdentitiesFiltered(ctx, sqlcgen.CountIdentitiesFilteredParams{
		Column1: statusFilter,
		Column2: roleFilter,
	})
	if err != nil {
		return domain.IdentityPage{}, fmt.Errorf("count filtered identities: %w", err)
	}
	if total == 0 {
		return domain.IdentityPage{Items: []domain.Identity{}, Total: 0}, nil
	}

	rows, err := r.q.ListIdentitiesFiltered(ctx, sqlcgen.ListIdentitiesFilteredParams{
		Column1: statusFilter,
		Column2: roleFilter,
		Limit:   int32(filter.Limit),
		Offset:  int32(filter.Offset),
	})
	if err != nil {
		return domain.IdentityPage{}, fmt.Errorf("list filtered identities: %w", err)
	}

	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	roleRows, err := r.q.ListRolesByIdentityIDs(ctx, ids)
	if err != nil {
		return domain.IdentityPage{}, fmt.Errorf("list roles for identities: %w", err)
	}

	rolesByID := make(map[uuid.UUID][]domain.Role, len(rows))
	for _, rr := range roleRows {
		rolesByID[rr.IdentityID] = append(rolesByID[rr.IdentityID], domain.Role(rr.Role))
	}

	items := make([]domain.Identity, len(rows))
	for i, row := range rows {
		roles := rolesByID[row.ID]
		if roles == nil {
			roles = []domain.Role{}
		}
		items[i] = mapIdentityRow(row, roles)
	}

	return domain.IdentityPage{Items: items, Total: total}, nil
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
	return mapIdentityRow(row, roles), nil
}

func mapIdentityRow(row sqlcgen.Identity, roles []domain.Role) domain.Identity {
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
	}
}
