package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

func TestAuthServiceDefaultsAndAccessors(t *testing.T) {
	store := newMemStore()
	uow := uowAdapter{s: store}
	svc := app.NewAuthService(uow, memIdentityRepoFixed{u: uow, s: store}, memTokenRepoFixed{u: uow, s: store}, fakeHasher{}, &fakeIssuer{}, nil, 0)

	if jwks := svc.JWKS(); len(jwks.Keys) != 1 || jwks.Keys[0].Kid != "fake-kid" {
		t.Fatalf("unexpected jwks: %+v", jwks)
	}
	if claims, err := svc.VerifyAccessToken("tok-1"); err != nil || claims.Email != "tok-1" {
		t.Fatalf("unexpected verify result: %+v err=%v", claims, err)
	}
	clk := app.SystemClock{}
	if clk.Now().IsZero() {
		t.Fatal("expected non-zero SystemClock.Now()")
	}
}

func TestLoginValidationAndFailurePaths(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}

	if _, err := h.auth.Login(ctx, "bad-email", "super-secret-pass-123"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for bad email, got %v", err)
	}
	if _, err := h.auth.Login(ctx, "elrond@rivendell.elf", ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for empty password, got %v", err)
	}
	if _, err := h.auth.Login(ctx, "unknown@rivendell.elf", "super-secret-pass-123"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for unknown email, got %v", err)
	}
	if _, err := h.auth.Login(ctx, "elrond@rivendell.elf", "wrong-password-123"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for wrong password, got %v", err)
	}
}

type recordingHasher struct {
	hashErr      error
	hashedInputs []string
	verifyCalls  []struct {
		password string
		hash     string
	}
}

func (r *recordingHasher) Hash(pw string) (string, error) {
	r.hashedInputs = append(r.hashedInputs, pw)
	if r.hashErr != nil {
		return "", r.hashErr
	}
	return "dummy-hash:" + pw, nil
}

func (r *recordingHasher) Verify(pw, hash string) (bool, error) {
	r.verifyCalls = append(r.verifyCalls, struct {
		password string
		hash     string
	}{password: pw, hash: hash})
	return hash == "dummy-hash:"+pw, nil
}

func TestLoginUnknownEmailRunsDummyPasswordVerify(t *testing.T) {
	store := newMemStore()
	uow := uowAdapter{s: store}
	spy := &recordingHasher{}
	svc := app.NewAuthService(
		uow,
		memIdentityRepoFixed{u: uow, s: store},
		memTokenRepoFixed{u: uow, s: store},
		spy,
		&fakeIssuer{},
		&fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)},
		7*24*time.Hour,
	)

	if len(spy.hashedInputs) != 1 {
		t.Fatalf("expected NewAuthService to precompute 1 dummy hash, got %d", len(spy.hashedInputs))
	}
	expectedDummyHash := "dummy-hash:" + spy.hashedInputs[0]

	// Even if the presented password matches the dummy input, unknown email must fail unauthorized.
	_, err := svc.Login(context.Background(), "missing@rivendell.elf", spy.hashedInputs[0])
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for unknown email, got %v", err)
	}
	if len(spy.verifyCalls) != 1 {
		t.Fatalf("expected 1 Verify call on unknown email, got %d", len(spy.verifyCalls))
	}
	if spy.verifyCalls[0].password != spy.hashedInputs[0] || spy.verifyCalls[0].hash != expectedDummyHash {
		t.Fatalf("unexpected Verify call: %+v", spy.verifyCalls[0])
	}

	// Fallback static Argon2id hash when Hash fails at construction time.
	failingSpy := &recordingHasher{hashErr: errors.New("rng error")}
	fallbackSvc := app.NewAuthService(
		uow,
		memIdentityRepoFixed{u: uow, s: store},
		memTokenRepoFixed{u: uow, s: store},
		failingSpy,
		&fakeIssuer{},
		&fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)},
		7*24*time.Hour,
	)
	if _, err := fallbackSvc.Login(context.Background(), "missing@rivendell.elf", "any-password"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for unknown email with fallback hash, got %v", err)
	}
	if len(failingSpy.verifyCalls) != 1 || !strings.HasPrefix(failingSpy.verifyCalls[0].hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("expected fallback Argon2id hash in Verify call, got %+v", failingSpy.verifyCalls)
	}
}

func TestRefreshRotationAndReuseRevokesFamily(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}

	pair1, err := h.auth.Login(ctx, "ELROND@rivendell.elf", "super-secret-pass-123")
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}

	// Rotate token 1 -> token 2
	pair2, err := h.auth.Refresh(ctx, pair1.RefreshToken)
	if err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}
	if pair2.RefreshToken == pair1.RefreshToken {
		t.Fatalf("expected refresh token rotation")
	}

	// Replay revoked token 1 -> ErrUnauthorized AND revoke family (including token 2)
	if _, err := h.auth.Refresh(ctx, pair1.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized on replay, got %v", err)
	}
	if _, err := h.auth.Refresh(ctx, pair2.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected token 2 to be revoked after family reuse detection, got %v", err)
	}
}

func TestRefreshExpiredUnknownOrphanAndDeactivated(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.auth.Refresh(ctx, "   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for blank refresh token, got %v", err)
	}
	if _, err := h.auth.Refresh(ctx, "nonexistent"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for unknown refresh token, got %v", err)
	}

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}
	elrond, _ := h.store.GetByEmail(ctx, "elrond@rivendell.elf")

	// Expired refresh token
	pair, err := h.auth.Login(ctx, elrond.Email, "super-secret-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	h.clock.now = h.clock.now.Add(8 * 24 * time.Hour)
	if _, err := h.auth.Refresh(ctx, pair.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for expired refresh token, got %v", err)
	}

	// Orphan token (owner missing from store)
	pairOrphan, err := h.auth.Login(ctx, elrond.Email, "super-secret-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	delete(h.store.identities, elrond.ID)
	h.store.mu.Unlock()
	if _, err := h.auth.Refresh(ctx, pairOrphan.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for orphan refresh token, got %v", err)
	}
}

func TestLogoutAndGetMe(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if err := h.auth.Logout(ctx, "  "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for blank logout token, got %v", err)
	}

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}
	elrond, _ := h.store.GetByEmail(ctx, "elrond@rivendell.elf")
	pair, err := h.auth.Login(ctx, elrond.Email, "super-secret-pass-123")
	if err != nil {
		t.Fatal(err)
	}

	if err := h.auth.Logout(ctx, pair.RefreshToken); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	if _, err := h.auth.Refresh(ctx, pair.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected logged out token to fail refresh, got %v", err)
	}

	// GetMe: active, not found, deactivated
	claims := domain.Claims{Subject: elrond.ID, Email: elrond.Email, Roles: elrond.Roles}
	me, err := h.auth.GetMe(ctx, claims)
	if err != nil || me.ID != elrond.ID {
		t.Fatalf("expected GetMe to return elrond, got %+v err=%v", me, err)
	}
	if _, err := h.auth.GetMe(ctx, domain.Claims{Subject: uuid.New()}); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for missing GetMe identity, got %v", err)
	}

	// Mark deactivated in store -> GetMe returns ErrUnauthorized
	h.store.mu.Lock()
	id := h.store.identities[elrond.ID]
	id.Status = domain.StatusDeactivated
	h.store.identities[elrond.ID] = id
	h.store.mu.Unlock()
	if _, err := h.auth.GetMe(ctx, claims); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for deactivated GetMe identity, got %v", err)
	}
}
