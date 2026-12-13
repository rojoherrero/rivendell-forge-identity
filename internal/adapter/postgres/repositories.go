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
	natsadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/nats"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

const pgUniqueViolationCode = "23505"

type UnitOfWork struct {
	pool     *pgxpool.Pool
	notifyCh chan<- struct{}
}

type UnitOfWorkOption func(*UnitOfWork)

// WithOutboxNotify wakes an OutboxRelay immediately after any transaction commits
// with one or more enqueued outbox events.
func WithOutboxNotify(ch chan<- struct{}) UnitOfWorkOption {
	return func(u *UnitOfWork) {
		u.notifyCh = ch
	}
}

func NewUnitOfWork(pool *pgxpool.Pool, opts ...UnitOfWorkOption) *UnitOfWork {
	u := &UnitOfWork{pool: pool}
	for _, opt := range opts {
		opt(u)
	}
	return u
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
	outbox := &outboxEventWriter{q: q}
	repos := app.TxRepositories{
		Identities:    &IdentityRepo{q: q},
		RefreshTokens: &RefreshTokenRepo{q: q},
		Events:        outbox,
	}

	if err := fn(ctx, repos); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit postgres tx: %w", err)
	}
	if outbox.enqueued > 0 && u.notifyCh != nil {
		select {
		case u.notifyCh <- struct{}{}:
		default:
		}
	}
	return nil
}

type outboxEventWriter struct {
	q        *sqlcgen.Queries
	enqueued int
}

func (w *outboxEventWriter) PublishIdentityCreated(ctx context.Context, event domain.IdentityCreatedEvent) error {
	enc, err := natsadapter.EncodeIdentityCreated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) PublishIdentityRolesUpdated(ctx context.Context, event domain.IdentityRolesUpdatedEvent) error {
	enc, err := natsadapter.EncodeIdentityRolesUpdated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) PublishIdentityDeactivated(ctx context.Context, event domain.IdentityDeactivatedEvent) error {
	enc, err := natsadapter.EncodeIdentityDeactivated(event)
	if err != nil {
		return err
	}
	return w.insert(ctx, enc, event.Meta.OccurredAt)
}

func (w *outboxEventWriter) insert(ctx context.Context, enc natsadapter.EncodedEvent, createdAt time.Time) error {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if err := w.q.InsertOutboxEvent(ctx, sqlcgen.InsertOutboxEventParams{
		EventID:       enc.EventID,
		Subject:       enc.Subject,
		CorrelationID: enc.CorrelationID,
		Payload:       enc.Payload,
		CreatedAt:     createdAt,
	}); err != nil {
		return fmt.Errorf("insert outbox event %s: %w", enc.Subject, err)
	}
	w.enqueued++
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
		items[i] = domain.Identity{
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
