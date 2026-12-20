package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres/sqlcgen"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type stubQuerier struct {
	createIdentityErr        error
	insertRoleErr            error
	getByIDRow               sqlcgen.Identity
	getByIDErr               error
	getByEmailRow            sqlcgen.Identity
	getByEmailErr            error
	listRoles                []string
	listRolesErr             error
	countVal                 int64
	countFilteredVal         int64
	countFilteredErr         error
	listFilteredRows         []sqlcgen.Identity
	listFilteredErr          error
	listRolesByIDsRows       []sqlcgen.IdentityRole
	listRolesByIDsErr        error
	deleteRolesErr           error
	updateUpdatedAtErr       error
	deactivateErr            error
	stewardIDs               []uuid.UUID
	createTokenErr           error
	getTokenRow              sqlcgen.RefreshToken
	getTokenErr              error
	markReplacedErr          error
	revokeByHashErr          error
	revokeFamilyErr          error
	revokeAllErr             error
	insertOutboxErr          error
	markOutboxPublishedErr   error
	markOutboxFailedErr      error
	insertedOutboxParams     []sqlcgen.InsertOutboxEventParams
	markOutboxPublishedCount int
	markOutboxFailedCount    int
}

func (s *stubQuerier) ClaimPendingOutboxEvents(context.Context, sqlcgen.ClaimPendingOutboxEventsParams) ([]sqlcgen.ClaimPendingOutboxEventsRow, error) {
	return nil, nil
}
func (s *stubQuerier) CountIdentities(context.Context) (int64, error) { return s.countVal, nil }
func (s *stubQuerier) CountIdentitiesFiltered(context.Context, sqlcgen.CountIdentitiesFilteredParams) (int64, error) {
	return s.countFilteredVal, s.countFilteredErr
}
func (s *stubQuerier) CreateIdentity(context.Context, sqlcgen.CreateIdentityParams) error {
	return s.createIdentityErr
}
func (s *stubQuerier) CreateRefreshToken(context.Context, sqlcgen.CreateRefreshTokenParams) error {
	return s.createTokenErr
}
func (s *stubQuerier) DeactivateIdentity(context.Context, sqlcgen.DeactivateIdentityParams) error {
	return s.deactivateErr
}
func (s *stubQuerier) DeleteIdentityRoles(context.Context, uuid.UUID) error {
	return s.deleteRolesErr
}
func (s *stubQuerier) GetIdentityByEmail(context.Context, string) (sqlcgen.Identity, error) {
	return s.getByEmailRow, s.getByEmailErr
}
func (s *stubQuerier) GetIdentityByID(context.Context, uuid.UUID) (sqlcgen.Identity, error) {
	return s.getByIDRow, s.getByIDErr
}
func (s *stubQuerier) GetRefreshTokenByHashForUpdate(context.Context, string) (sqlcgen.RefreshToken, error) {
	return s.getTokenRow, s.getTokenErr
}
func (s *stubQuerier) InsertIdentityRole(context.Context, sqlcgen.InsertIdentityRoleParams) error {
	return s.insertRoleErr
}
func (s *stubQuerier) InsertOutboxEvent(_ context.Context, arg sqlcgen.InsertOutboxEventParams) error {
	if s.insertOutboxErr != nil {
		return s.insertOutboxErr
	}
	s.insertedOutboxParams = append(s.insertedOutboxParams, arg)
	return nil
}
func (s *stubQuerier) ListActiveStewardIDsForUpdate(context.Context) ([]uuid.UUID, error) {
	return s.stewardIDs, nil
}
func (s *stubQuerier) ListIdentitiesFiltered(context.Context, sqlcgen.ListIdentitiesFilteredParams) ([]sqlcgen.Identity, error) {
	return s.listFilteredRows, s.listFilteredErr
}
func (s *stubQuerier) ListIdentityRoles(context.Context, uuid.UUID) ([]string, error) {
	return s.listRoles, s.listRolesErr
}
func (s *stubQuerier) ListRolesByIdentityIDs(context.Context, []uuid.UUID) ([]sqlcgen.IdentityRole, error) {
	return s.listRolesByIDsRows, s.listRolesByIDsErr
}
func (s *stubQuerier) MarkOutboxEventFailed(context.Context, sqlcgen.MarkOutboxEventFailedParams) error {
	s.markOutboxFailedCount++
	return s.markOutboxFailedErr
}
func (s *stubQuerier) MarkOutboxEventPublished(context.Context, sqlcgen.MarkOutboxEventPublishedParams) error {
	s.markOutboxPublishedCount++
	return s.markOutboxPublishedErr
}
func (s *stubQuerier) MarkRefreshTokenReplaced(context.Context, sqlcgen.MarkRefreshTokenReplacedParams) error {
	return s.markReplacedErr
}
func (s *stubQuerier) RevokeAllIdentityRefreshTokens(context.Context, sqlcgen.RevokeAllIdentityRefreshTokensParams) error {
	return s.revokeAllErr
}
func (s *stubQuerier) RevokeRefreshTokenByHash(context.Context, sqlcgen.RevokeRefreshTokenByHashParams) error {
	return s.revokeByHashErr
}
func (s *stubQuerier) RevokeRefreshTokenFamily(context.Context, sqlcgen.RevokeRefreshTokenFamilyParams) error {
	return s.revokeFamilyErr
}
func (s *stubQuerier) UpdateIdentityUpdatedAt(context.Context, sqlcgen.UpdateIdentityUpdatedAtParams) error {
	return s.updateUpdatedAtErr
}

func TestIdentityRepoWithQuerier(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	id1 := uuid.New()
	id2 := uuid.New()

	q := &stubQuerier{
		getByIDRow: sqlcgen.Identity{ID: id1, Email: "elrond@rivendell.elf", DisplayName: "Elrond", Status: "active", CreatedAt: now, UpdatedAt: now},
		getByEmailRow: sqlcgen.Identity{ID: id1, Email: "elrond@rivendell.elf", DisplayName: "Elrond", Status: "active", CreatedAt: now, UpdatedAt: now},
		listRoles:  []string{"steward"},
		countVal:   2,
		stewardIDs: []uuid.UUID{id1},
	}
	repo := NewIdentityRepoWithQuerier(q)

	// Create: success, unique violation -> ErrConflict, generic error, role insert error
	domID := domain.Identity{ID: id1, Email: "elrond@rivendell.elf", Roles: []domain.Role{domain.RoleSteward}, Status: domain.StatusActive, CreatedAt: now, UpdatedAt: now}
	if err := repo.Create(ctx, domID); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	q.createIdentityErr = &pgconn.PgError{Code: pgUniqueViolationCode}
	if err := repo.Create(ctx, domID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	q.createIdentityErr = errors.New("db down")
	if err := repo.Create(ctx, domID); err == nil {
		t.Fatal("expected generic insert error")
	}
	q.createIdentityErr = nil
	q.insertRoleErr = errors.New("role fk err")
	if err := repo.Create(ctx, domID); err == nil {
		t.Fatal("expected role insert error")
	}
	q.insertRoleErr = nil

	// GetByID & GetByEmail: success, ErrNoRows -> ErrNotFound, generic error, hydrateRoles error
	if got, err := repo.GetByID(ctx, id1); err != nil || len(got.Roles) != 1 || got.Roles[0] != domain.RoleSteward {
		t.Fatalf("GetByID failed: %+v err=%v", got, err)
	}
	q.getByIDErr = pgx.ErrNoRows
	if _, err := repo.GetByID(ctx, id1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	q.getByIDErr = errors.New("boom")
	if _, err := repo.GetByID(ctx, id1); err == nil {
		t.Fatal("expected GetByID error")
	}
	q.getByIDErr = nil
	q.listRolesErr = errors.New("roles err")
	if _, err := repo.GetByID(ctx, id1); err == nil {
		t.Fatal("expected hydrateRoles error")
	}
	q.listRolesErr = nil

	if got, err := repo.GetByEmail(ctx, "elrond@rivendell.elf"); err != nil || got.ID != id1 {
		t.Fatalf("GetByEmail failed: %+v err=%v", got, err)
	}
	q.getByEmailErr = pgx.ErrNoRows
	if _, err := repo.GetByEmail(ctx, "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	q.getByEmailErr = errors.New("boom")
	if _, err := repo.GetByEmail(ctx, "x"); err == nil {
		t.Fatal("expected GetByEmail error")
	}
	q.getByEmailErr = nil

	// Count & ListActiveStewardIDsForUpdate
	if c, err := repo.Count(ctx); err != nil || c != 2 {
		t.Fatalf("unexpected count: %d err=%v", c, err)
	}
	if ids, err := repo.ListActiveStewardIDsForUpdate(ctx); err != nil || len(ids) != 1 {
		t.Fatalf("unexpected steward IDs: %v err=%v", ids, err)
	}

	// List: total==0 fast path, populated with role hydration (including identity with no roles -> empty slice), and error paths
	st := domain.StatusActive
	rl := domain.RoleSteward
	if page, err := repo.List(ctx, domain.ListIdentitiesFilter{Status: &st, Role: &rl, Limit: 10}); err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("expected empty page, got %+v err=%v", page, err)
	}
	q.countFilteredVal = 2
	q.listFilteredRows = []sqlcgen.Identity{
		{ID: id1, Email: "a@b.elf", Status: "active"},
		{ID: id2, Email: "b@b.elf", Status: "active"},
	}
	q.listRolesByIDsRows = []sqlcgen.IdentityRole{{IdentityID: id1, Role: "steward"}}
	page, err := repo.List(ctx, domain.ListIdentitiesFilter{Limit: 10, Offset: 0})
	if err != nil || page.Total != 2 || len(page.Items[0].Roles) != 1 || page.Items[1].Roles == nil {
		t.Fatalf("unexpected hydrated page: %+v err=%v", page, err)
	}

	q.countFilteredErr = errors.New("count err")
	if _, err := repo.List(ctx, domain.ListIdentitiesFilter{}); err == nil {
		t.Fatal("expected countFiltered error")
	}
	q.countFilteredErr = nil
	q.listFilteredErr = errors.New("list err")
	if _, err := repo.List(ctx, domain.ListIdentitiesFilter{}); err == nil {
		t.Fatal("expected listFiltered error")
	}
	q.listFilteredErr = nil
	q.listRolesByIDsErr = errors.New("roles err")
	if _, err := repo.List(ctx, domain.ListIdentitiesFilter{}); err == nil {
		t.Fatal("expected listRolesByIDs error")
	}
	q.listRolesByIDsErr = nil

	// ReplaceRoles: success & all 3 error points, plus Deactivate
	if err := repo.ReplaceRoles(ctx, id1, []domain.Role{domain.RoleSmith}, now); err != nil {
		t.Fatalf("ReplaceRoles failed: %v", err)
	}
	q.deleteRolesErr = errors.New("del err")
	if err := repo.ReplaceRoles(ctx, id1, []domain.Role{domain.RoleSmith}, now); err == nil {
		t.Fatal("expected deleteRoles error")
	}
	q.deleteRolesErr = nil
	q.insertRoleErr = errors.New("ins err")
	if err := repo.ReplaceRoles(ctx, id1, []domain.Role{domain.RoleSmith}, now); err == nil {
		t.Fatal("expected insertRole error")
	}
	q.insertRoleErr = nil
	q.updateUpdatedAtErr = errors.New("upd err")
	if err := repo.ReplaceRoles(ctx, id1, []domain.Role{domain.RoleSmith}, now); err == nil {
		t.Fatal("expected updateUpdatedAt error")
	}
	q.updateUpdatedAtErr = nil
	if err := repo.Deactivate(ctx, id1, now); err != nil {
		t.Fatalf("Deactivate failed: %v", err)
	}
}

func TestRefreshTokenRepoOutboxWriterAndUnitOfWorkOptions(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	tokID := uuid.New()
	q := &stubQuerier{
		getTokenRow: sqlcgen.RefreshToken{ID: tokID, IdentityID: uuid.New(), FamilyID: uuid.New(), TokenHash: "h1", ExpiresAt: now.Add(time.Hour)},
	}
	tokRepo := NewRefreshTokenRepoWithQuerier(q)

	if err := tokRepo.Create(ctx, domain.RefreshToken{ID: tokID, TokenHash: "h1"}); err != nil {
		t.Fatalf("Create token failed: %v", err)
	}
	if got, err := tokRepo.GetByHashForUpdate(ctx, "h1"); err != nil || got.ID != tokID {
		t.Fatalf("GetByHashForUpdate failed: %+v err=%v", got, err)
	}
	q.getTokenErr = pgx.ErrNoRows
	if _, err := tokRepo.GetByHashForUpdate(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	q.getTokenErr = errors.New("boom")
	if _, err := tokRepo.GetByHashForUpdate(ctx, "err"); err == nil {
		t.Fatal("expected GetByHashForUpdate error")
	}
	q.getTokenErr = nil

	if err := tokRepo.MarkReplaced(ctx, tokID, now, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if err := tokRepo.RevokeByHash(ctx, "h1", now); err != nil {
		t.Fatal(err)
	}
	if err := tokRepo.RevokeFamily(ctx, uuid.New(), now); err != nil {
		t.Fatal(err)
	}
	if err := tokRepo.RevokeAllForIdentity(ctx, uuid.New(), now); err != nil {
		t.Fatal(err)
	}

	// outboxEventWriter & pgOutboxBatch
	writer := &outboxEventWriter{q: q}
	if err := writer.PublishIdentityCreated(ctx, domain.IdentityCreatedEvent{
		Meta:       domain.EventMeta{EventID: uuid.New(), Producer: domain.ServiceProducerName},
		IdentityID: uuid.New(), Email: "a@b.elf", Roles: []domain.Role{domain.RoleSmith},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writer.PublishIdentityRolesUpdated(ctx, domain.IdentityRolesUpdatedEvent{
		Meta:       domain.EventMeta{EventID: uuid.New(), OccurredAt: now, Producer: domain.ServiceProducerName},
		IdentityID: uuid.New(), CurrentRoles: []domain.Role{domain.RoleSteward},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writer.PublishIdentityDeactivated(ctx, domain.IdentityDeactivatedEvent{
		Meta:       domain.EventMeta{EventID: uuid.New(), OccurredAt: now, Producer: domain.ServiceProducerName},
		IdentityID: uuid.New(), Reason: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if writer.enqueued != 3 || len(q.insertedOutboxParams) != 3 {
		t.Fatalf("expected 3 enqueued outbox events, got %d", writer.enqueued)
	}

	q.insertOutboxErr = errors.New("insert failed")
	if err := writer.PublishIdentityDeactivated(ctx, domain.IdentityDeactivatedEvent{
		Meta: domain.EventMeta{EventID: uuid.New()},
	}); err == nil {
		t.Fatal("expected outbox insert error")
	}

	batch := &pgOutboxBatch{q: q, records: []outboxRecord{{ID: 1}}}
	if len(batch.Records()) != 1 {
		t.Fatal("expected 1 batch record")
	}
	if err := batch.MarkPublished(ctx, 1, now); err != nil || q.markOutboxPublishedCount != 1 {
		t.Fatalf("MarkPublished failed: %v", err)
	}
	if err := batch.MarkFailed(ctx, 1, "err", now); err != nil || q.markOutboxFailedCount != 1 {
		t.Fatalf("MarkFailed failed: %v", err)
	}

	// UnitOfWork option constructor wiring
	ch := make(chan struct{}, 1)
	uow := NewUnitOfWork(nil, WithOutboxNotify(ch))
	if uow.notifyCh == nil {
		t.Fatal("expected notifyCh to be set")
	}
	_ = NewIdentityRepo(nil)
	_ = NewRefreshTokenRepo(nil)
	_ = NewOutboxRelay(nil, nil, nil, WithPollInterval(time.Second), WithBatchSize(10), WithNotifyChannel(ch))
}

func TestOutboxEventWriterCapturesW3CTraceContext(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	parentCtx := observability.ExtractTraceContext(
		context.Background(),
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"forge=smiths",
	)
	spanCtx, span := otel.Tracer(observability.TracerName).Start(parentCtx, "http-create-identity")
	defer span.End()

	q := &stubQuerier{}
	writer := &outboxEventWriter{q: q}
	if err := writer.PublishIdentityCreated(spanCtx, domain.IdentityCreatedEvent{
		Meta:       domain.EventMeta{EventID: uuid.New(), Producer: domain.ServiceProducerName, CorrelationID: "corr-trace"},
		IdentityID: uuid.New(),
		Email:      "celebrimbor@rivendell.elf",
		Roles:      []domain.Role{domain.RoleSmith},
	}); err != nil {
		t.Fatalf("PublishIdentityCreated failed: %v", err)
	}

	if len(q.insertedOutboxParams) != 1 {
		t.Fatalf("expected 1 outbox insert, got %d", len(q.insertedOutboxParams))
	}
	got := q.insertedOutboxParams[0]
	wantTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-" + span.SpanContext().SpanID().String() + "-01"
	if got.Traceparent != wantTP || got.Tracestate != "forge=smiths" {
		t.Fatalf("unexpected captured outbox trace context: tp=%q ts=%q (want tp=%q)", got.Traceparent, got.Tracestate, wantTP)
	}
}
