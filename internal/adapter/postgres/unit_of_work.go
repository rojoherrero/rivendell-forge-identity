package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
)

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
