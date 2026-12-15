package app_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time { return c.now }

type memStore struct {
	mu         sync.Mutex
	identities map[uuid.UUID]domain.Identity
	tokens     map[uuid.UUID]domain.RefreshToken
}

func newMemStore() *memStore {
	return &memStore{
		identities: make(map[uuid.UUID]domain.Identity),
		tokens:     make(map[uuid.UUID]domain.RefreshToken),
	}
}

func (s *memStore) cloneData() (map[uuid.UUID]domain.Identity, map[uuid.UUID]domain.RefreshToken) {
	ids := make(map[uuid.UUID]domain.Identity, len(s.identities))
	for k, v := range s.identities {
		v.Roles = slices.Clone(v.Roles)
		ids[k] = v
	}
	toks := make(map[uuid.UUID]domain.RefreshToken, len(s.tokens))
	for k, v := range s.tokens {
		toks[k] = v
	}
	return ids, toks
}

func (s *memStore) GetByID(ctx context.Context, id uuid.UUID) (domain.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return (&memTx{identities: s.identities, tokens: s.tokens}).GetByID(ctx, id)
}

func (s *memStore) GetByEmail(ctx context.Context, email string) (domain.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return (&memTx{identities: s.identities, tokens: s.tokens}).GetByEmail(ctx, email)
}

func (s *memStore) Count(_ context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.identities)), nil
}

func (s *memStore) ListActiveStewardIDsForUpdate(ctx context.Context) ([]uuid.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return (&memTx{identities: s.identities, tokens: s.tokens}).ListActiveStewardIDsForUpdate(ctx)
}

type memTx struct {
	identities map[uuid.UUID]domain.Identity
	tokens     map[uuid.UUID]domain.RefreshToken
}

func (m *memTx) Create(_ context.Context, id domain.Identity) error {
	for _, existing := range m.identities {
		if existing.Email == id.Email {
			return domain.ErrConflict
		}
	}
	id.Roles = slices.Clone(id.Roles)
	m.identities[id.ID] = id
	return nil
}

func (m *memTx) GetByID(_ context.Context, id uuid.UUID) (domain.Identity, error) {
	found, ok := m.identities[id]
	if !ok {
		return domain.Identity{}, domain.ErrNotFound
	}
	found.Roles = slices.Clone(found.Roles)
	return found, nil
}

func (m *memTx) GetByEmail(_ context.Context, email string) (domain.Identity, error) {
	for _, id := range m.identities {
		if id.Email == email {
			id.Roles = slices.Clone(id.Roles)
			return id, nil
		}
	}
	return domain.Identity{}, domain.ErrNotFound
}

func (m *memTx) Count(_ context.Context) (int64, error) {
	return int64(len(m.identities)), nil
}

func (m *memTx) List(_ context.Context, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
	var all []domain.Identity
	for _, id := range m.identities {
		if filter.Status != nil && id.Status != *filter.Status {
			continue
		}
		if filter.Role != nil && !id.HasRole(*filter.Role) {
			continue
		}
		id.Roles = slices.Clone(id.Roles)
		all = append(all, id)
	}
	slices.SortFunc(all, func(a, b domain.Identity) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})
	total := int64(len(all))
	start := min(filter.Offset, len(all))
	end := min(start+filter.Limit, len(all))
	return domain.IdentityPage{Items: all[start:end], Total: total}, nil
}

func (m *memTx) ReplaceRoles(_ context.Context, id uuid.UUID, roles []domain.Role, updatedAt time.Time) error {
	found, ok := m.identities[id]
	if !ok {
		return domain.ErrNotFound
	}
	found.Roles = slices.Clone(roles)
	found.UpdatedAt = updatedAt
	m.identities[id] = found
	return nil
}

func (m *memTx) Deactivate(_ context.Context, id uuid.UUID, deactivatedAt time.Time) error {
	found, ok := m.identities[id]
	if !ok {
		return domain.ErrNotFound
	}
	found.Status = domain.StatusDeactivated
	found.UpdatedAt = deactivatedAt
	t := deactivatedAt
	found.DeactivatedAt = &t
	m.identities[id] = found
	return nil
}

func (m *memTx) ListActiveStewardIDsForUpdate(_ context.Context) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	for _, id := range m.identities {
		if id.IsActive() && id.HasRole(domain.RoleSteward) {
			ids = append(ids, id.ID)
		}
	}
	return ids, nil
}

type memTxTokens struct{ m *memTx }

func (t memTxTokens) Create(_ context.Context, token domain.RefreshToken) error {
	t.m.tokens[token.ID] = token
	return nil
}

func (t memTxTokens) GetByHashForUpdate(_ context.Context, hash string) (domain.RefreshToken, error) {
	for _, tok := range t.m.tokens {
		if tok.TokenHash == hash {
			return tok, nil
		}
	}
	return domain.RefreshToken{}, domain.ErrNotFound
}

func (t memTxTokens) MarkReplaced(_ context.Context, id uuid.UUID, revokedAt time.Time, replacedByID uuid.UUID) error {
	tok, ok := t.m.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	rt := revokedAt
	rep := replacedByID
	tok.RevokedAt = &rt
	tok.ReplacedByID = &rep
	t.m.tokens[id] = tok
	return nil
}

func (t memTxTokens) RevokeByHash(_ context.Context, hash string, revokedAt time.Time) error {
	for id, tok := range t.m.tokens {
		if tok.TokenHash == hash && tok.RevokedAt == nil {
			rt := revokedAt
			tok.RevokedAt = &rt
			t.m.tokens[id] = tok
		}
	}
	return nil
}

func (t memTxTokens) RevokeFamily(_ context.Context, familyID uuid.UUID, revokedAt time.Time) error {
	for id, tok := range t.m.tokens {
		if tok.FamilyID == familyID && tok.RevokedAt == nil {
			rt := revokedAt
			tok.RevokedAt = &rt
			t.m.tokens[id] = tok
		}
	}
	return nil
}

func (t memTxTokens) RevokeAllForIdentity(_ context.Context, identityID uuid.UUID, revokedAt time.Time) error {
	for id, tok := range t.m.tokens {
		if tok.IdentityID == identityID && tok.RevokedAt == nil {
			rt := revokedAt
			tok.RevokedAt = &rt
			t.m.tokens[id] = tok
		}
	}
	return nil
}

type fakeHasher struct{}

func (fakeHasher) Hash(pw string) (string, error)    { return "hashed:" + pw, nil }
func (fakeHasher) Verify(pw, h string) (bool, error) { return h == "hashed:"+pw, nil }

type fakeIssuer struct {
	seq int
}

func (f *fakeIssuer) IssueAccessToken(id domain.Identity, _ time.Time) (string, int64, error) {
	return "jwt:" + id.ID.String(), 900, nil
}
func (f *fakeIssuer) VerifyAccessToken(tok string) (domain.Claims, error) {
	return domain.Claims{Email: tok}, nil
}
func (f *fakeIssuer) JWKS() domain.JWKS {
	return domain.JWKS{Keys: []domain.JWK{{Kid: "fake-kid"}}}
}
func (f *fakeIssuer) NewRefreshToken() (string, string, error) {
	f.seq++
	raw := fmt.Sprintf("refresh-%d", f.seq)
	return raw, "sha:" + raw, nil
}
func (f *fakeIssuer) HashRefreshToken(raw string) string { return "sha:" + raw }

type fakePublisher struct {
	created      []domain.IdentityCreatedEvent
	rolesUpdated []domain.IdentityRolesUpdatedEvent
	deactivated  []domain.IdentityDeactivatedEvent
}

func (p *fakePublisher) PublishIdentityCreated(_ context.Context, e domain.IdentityCreatedEvent) error {
	p.created = append(p.created, e)
	return nil
}
func (p *fakePublisher) PublishIdentityRolesUpdated(_ context.Context, e domain.IdentityRolesUpdatedEvent) error {
	p.rolesUpdated = append(p.rolesUpdated, e)
	return nil
}
func (p *fakePublisher) PublishIdentityDeactivated(_ context.Context, e domain.IdentityDeactivatedEvent) error {
	p.deactivated = append(p.deactivated, e)
	return nil
}

type testHarness struct {
	store     *memStore
	clock     *fakeClock
	publisher *fakePublisher
	auth      *app.AuthService
	ident     *app.IdentityService
}

type uowAdapter struct {
	s   *memStore
	pub *fakePublisher
}

func (u uowAdapter) WithinTx(ctx context.Context, fn func(ctx context.Context, repos app.TxRepositories) error) error {
	u.s.mu.Lock()
	defer u.s.mu.Unlock()

	origIDs, origToks := u.s.cloneData()
	tx := &memTx{identities: origIDs, tokens: origToks}
	txEvents := &fakePublisher{}
	err := fn(ctx, app.TxRepositories{
		Identities:    tx,
		RefreshTokens: memTxTokens{m: tx},
		Events:        txEvents,
	})
	if err != nil {
		return err
	}
	u.s.identities = tx.identities
	u.s.tokens = tx.tokens
	if u.pub != nil {
		u.pub.created = append(u.pub.created, txEvents.created...)
		u.pub.rolesUpdated = append(u.pub.rolesUpdated, txEvents.rolesUpdated...)
		u.pub.deactivated = append(u.pub.deactivated, txEvents.deactivated...)
	}
	return nil
}

func newHarness() *testHarness {
	store := newMemStore()
	pub := &fakePublisher{}
	uow := uowAdapter{s: store, pub: pub}
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	issuer := &fakeIssuer{}
	tokRepo := memTokenRepoFixed{u: uow, s: store}
	idRepo := memIdentityRepoFixed{u: uow, s: store}

	return &testHarness{
		store:     store,
		clock:     clock,
		publisher: pub,
		auth:      app.NewAuthService(uow, idRepo, tokRepo, fakeHasher{}, issuer, clock, 7*24*time.Hour),
		ident:     app.NewIdentityService(uow, idRepo, fakeHasher{}, clock),
	}
}

type memIdentityRepoFixed struct {
	u uowAdapter
	s *memStore
}

func (r memIdentityRepoFixed) Create(ctx context.Context, id domain.Identity) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error { return repos.Identities.Create(ctx, id) })
}
func (r memIdentityRepoFixed) GetByID(ctx context.Context, id uuid.UUID) (domain.Identity, error) {
	return r.s.GetByID(ctx, id)
}
func (r memIdentityRepoFixed) GetByEmail(ctx context.Context, email string) (domain.Identity, error) {
	return r.s.GetByEmail(ctx, email)
}
func (r memIdentityRepoFixed) Count(ctx context.Context) (int64, error) {
	return r.s.Count(ctx)
}
func (r memIdentityRepoFixed) List(ctx context.Context, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return (&memTx{identities: r.s.identities, tokens: r.s.tokens}).List(ctx, filter)
}
func (r memIdentityRepoFixed) ReplaceRoles(ctx context.Context, id uuid.UUID, roles []domain.Role, updatedAt time.Time) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.Identities.ReplaceRoles(ctx, id, roles, updatedAt)
	})
}
func (r memIdentityRepoFixed) Deactivate(ctx context.Context, id uuid.UUID, deactivatedAt time.Time) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.Identities.Deactivate(ctx, id, deactivatedAt)
	})
}
func (r memIdentityRepoFixed) ListActiveStewardIDsForUpdate(ctx context.Context) ([]uuid.UUID, error) {
	return r.s.ListActiveStewardIDsForUpdate(ctx)
}

type memTokenRepoFixed struct {
	u uowAdapter
	s *memStore
}

func (r memTokenRepoFixed) Create(ctx context.Context, token domain.RefreshToken) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.RefreshTokens.Create(ctx, token)
	})
}
func (r memTokenRepoFixed) GetByHashForUpdate(ctx context.Context, hash string) (domain.RefreshToken, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return memTxTokens{m: &memTx{identities: r.s.identities, tokens: r.s.tokens}}.GetByHashForUpdate(ctx, hash)
}
func (r memTokenRepoFixed) MarkReplaced(ctx context.Context, id uuid.UUID, revokedAt time.Time, replacedByID uuid.UUID) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.RefreshTokens.MarkReplaced(ctx, id, revokedAt, replacedByID)
	})
}
func (r memTokenRepoFixed) RevokeByHash(ctx context.Context, hash string, revokedAt time.Time) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.RefreshTokens.RevokeByHash(ctx, hash, revokedAt)
	})
}
func (r memTokenRepoFixed) RevokeFamily(ctx context.Context, familyID uuid.UUID, revokedAt time.Time) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.RefreshTokens.RevokeFamily(ctx, familyID, revokedAt)
	})
}
func (r memTokenRepoFixed) RevokeAllForIdentity(ctx context.Context, identityID uuid.UUID, revokedAt time.Time) error {
	return r.u.WithinTx(ctx, func(ctx context.Context, repos app.TxRepositories) error {
		return repos.RefreshTokens.RevokeAllForIdentity(ctx, identityID, revokedAt)
	})
}

type failingOutboxPublisher struct{ err error }

func (f failingOutboxPublisher) PublishIdentityCreated(context.Context, domain.IdentityCreatedEvent) error {
	return f.err
}
func (f failingOutboxPublisher) PublishIdentityRolesUpdated(context.Context, domain.IdentityRolesUpdatedEvent) error {
	return f.err
}
func (f failingOutboxPublisher) PublishIdentityDeactivated(context.Context, domain.IdentityDeactivatedEvent) error {
	return f.err
}

type failingOutboxUoW struct {
	s   *memStore
	err error
}

func (u failingOutboxUoW) WithinTx(ctx context.Context, fn func(ctx context.Context, repos app.TxRepositories) error) error {
	u.s.mu.Lock()
	defer u.s.mu.Unlock()

	origIDs, origToks := u.s.cloneData()
	tx := &memTx{identities: origIDs, tokens: origToks}
	if err := fn(ctx, app.TxRepositories{
		Identities:    tx,
		RefreshTokens: memTxTokens{m: tx},
		Events:        failingOutboxPublisher{err: u.err},
	}); err != nil {
		return err
	}
	u.s.identities = tx.identities
	u.s.tokens = tx.tokens
	return nil
}
