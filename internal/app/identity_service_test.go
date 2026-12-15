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

func TestBootstrapStewardIsIdempotentAndValidates(t *testing.T) {
	h := newHarness()
	ctx := app.WithCorrelationID(context.Background(), "corr-boot-1")

	if _, err := h.ident.BootstrapSteward(ctx, "not-an-email", "Elrond", "super-secret-pass-123"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected email validation error, got %v", err)
	}
	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", strings.Repeat("a", 121), "super-secret-pass-123"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected display name validation error, got %v", err)
	}
	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "short"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected password validation error, got %v", err)
	}

	// Blank display name defaults to "Rivendell Steward"
	created, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "  ", "super-secret-pass-123")
	if err != nil || !created {
		t.Fatalf("expected initial bootstrap to succeed: created=%v err=%v", created, err)
	}
	if len(h.publisher.created) != 1 || h.publisher.created[0].DisplayName != "Rivendell Steward" || h.publisher.created[0].Meta.CorrelationID != "corr-boot-1" {
		t.Fatalf("unexpected bootstrap event: %+v", h.publisher.created)
	}

	created2, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123")
	if err != nil || created2 {
		t.Fatalf("expected second bootstrap to be no-op: created=%v err=%v", created2, err)
	}
	if len(h.publisher.created) != 1 {
		t.Fatalf("expected still 1 created event, got %d", len(h.publisher.created))
	}
}

func TestLastActiveStewardGuardAndDeactivation(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}
	elrond, err := h.store.GetByEmail(ctx, "elrond@rivendell.elf")
	if err != nil {
		t.Fatal(err)
	}
	stewardCaller := domain.Claims{Subject: elrond.ID, Email: elrond.Email, Roles: elrond.Roles}

	// Cannot demote or deactivate the last active steward
	if _, err := h.ident.UpdateRoles(ctx, stewardCaller, elrond.ID, []string{"master_smith"}); !errors.Is(err, domain.ErrLastSteward) {
		t.Fatalf("expected ErrLastSteward on demoting last steward, got %v", err)
	}
	if _, err := h.ident.DeactivateIdentity(ctx, stewardCaller, elrond.ID, "leaving for Valinor"); !errors.Is(err, domain.ErrLastSteward) {
		t.Fatalf("expected ErrLastSteward on deactivating last steward, got %v", err)
	}

	// Overlong reason rejected
	if _, err := h.ident.DeactivateIdentity(ctx, stewardCaller, elrond.ID, strings.Repeat("x", 257)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for overlong reason, got %v", err)
	}

	// Create a second steward -> now Elrond can be deactivated
	glorfindel, err := h.ident.CreateIdentity(ctx, stewardCaller, app.CreateIdentityInput{
		Email:       "glorfindel@rivendell.elf",
		DisplayName: "Glorfindel",
		Password:    "another-secret-pass-123",
		Roles:       []string{"steward", "master_smith"},
	})
	if err != nil {
		t.Fatalf("create second steward failed: %v", err)
	}

	pair, err := h.auth.Login(ctx, elrond.Email, "super-secret-pass-123")
	if err != nil {
		t.Fatal(err)
	}

	glorfindelCaller := domain.Claims{Subject: glorfindel.ID, Email: glorfindel.Email, Roles: glorfindel.Roles}
	deactivated, err := h.ident.DeactivateIdentity(ctx, glorfindelCaller, elrond.ID, "sailed west")
	if err != nil || deactivated.Status != domain.StatusDeactivated || len(h.publisher.deactivated) != 1 {
		t.Fatalf("deactivate elrond failed: %+v err=%v events=%d", deactivated, err, len(h.publisher.deactivated))
	}

	// Idempotent second deactivation must NOT emit another event
	if _, err := h.ident.DeactivateIdentity(ctx, glorfindelCaller, elrond.ID, "again"); err != nil {
		t.Fatalf("idempotent deactivate failed: %v", err)
	}
	if len(h.publisher.deactivated) != 1 {
		t.Fatalf("expected still 1 deactivated event, got %d", len(h.publisher.deactivated))
	}

	// Deactivated user's refresh token and login must fail
	if _, err := h.auth.Refresh(ctx, pair.RefreshToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized on refresh after deactivation, got %v", err)
	}
	if _, err := h.auth.Login(ctx, elrond.Email, "super-secret-pass-123"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized on login after deactivation, got %v", err)
	}
}

func TestCreateIdentityValidationDuplicateAndRBAC(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	// Default nil clock path
	defaultSvc := app.NewIdentityService(uowAdapter{s: h.store}, memIdentityRepoFixed{u: uowAdapter{s: h.store}, s: h.store}, fakeHasher{}, nil)

	smithCaller := domain.Claims{Subject: uuid.New(), Roles: []domain.Role{domain.RoleSmith}}
	stewardCaller := domain.Claims{Subject: uuid.New(), Roles: []domain.Role{domain.RoleSteward}}

	if _, err := h.ident.CreateIdentity(ctx, smithCaller, app.CreateIdentityInput{
		Email: "other@rivendell.elf", DisplayName: "Other", Password: "valid-password-123", Roles: []string{"patron"},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-steward create, got %v", err)
	}
	if _, err := h.ident.GetIdentity(ctx, smithCaller, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-steward getting another identity, got %v", err)
	}
	if _, err := h.ident.ListIdentities(ctx, smithCaller, domain.ListIdentitiesFilter{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-steward listing identities, got %v", err)
	}
	if _, err := h.ident.UpdateRoles(ctx, smithCaller, uuid.New(), []string{"smith"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-steward update roles, got %v", err)
	}
	if _, err := h.ident.DeactivateIdentity(ctx, smithCaller, uuid.New(), "no"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-steward deactivate, got %v", err)
	}

	// Input validation cases
	badInputs := []app.CreateIdentityInput{
		{Email: "bad", DisplayName: "Ok", Password: "valid-password-123", Roles: []string{"smith"}},
		{Email: "a@b.elf", DisplayName: " ", Password: "valid-password-123", Roles: []string{"smith"}},
		{Email: "a@b.elf", DisplayName: "Ok", Password: "short", Roles: []string{"smith"}},
		{Email: "a@b.elf", DisplayName: "Ok", Password: "valid-password-123", Roles: []string{}},
	}
	for _, in := range badInputs {
		if _, err := defaultSvc.CreateIdentity(ctx, stewardCaller, in); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for %+v, got %v", in, err)
		}
	}

	created, err := defaultSvc.CreateIdentity(ctx, stewardCaller, app.CreateIdentityInput{
		Email: "smith@rivendell.elf", DisplayName: "Smith", Password: "valid-password-123", Roles: []string{"smith"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Self read allowed
	selfCaller := domain.Claims{Subject: created.ID, Roles: []domain.Role{domain.RoleSmith}}
	gotSelf, err := defaultSvc.GetIdentity(ctx, selfCaller, created.ID)
	if err != nil || gotSelf.ID != created.ID {
		t.Fatalf("expected self GetIdentity to succeed, got %+v err=%v", gotSelf, err)
	}

	// Duplicate email -> ErrConflict
	if _, err := defaultSvc.CreateIdentity(ctx, stewardCaller, app.CreateIdentityInput{
		Email: "SMITH@rivendell.elf", DisplayName: "Dup", Password: "valid-password-123", Roles: []string{"smith"},
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate email, got %v", err)
	}
}

func TestUpdateRolesNoOpAndErrors(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}
	elrond, _ := h.store.GetByEmail(ctx, "elrond@rivendell.elf")
	caller := domain.Claims{Subject: elrond.ID, Email: elrond.Email, Roles: elrond.Roles}

	if _, err := h.ident.UpdateRoles(ctx, caller, elrond.ID, []string{"invalid_role"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid role, got %v", err)
	}
	if _, err := h.ident.UpdateRoles(ctx, caller, uuid.New(), []string{"smith"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown target, got %v", err)
	}
	if _, err := h.ident.DeactivateIdentity(ctx, caller, uuid.New(), "bye"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for deactivate unknown target, got %v", err)
	}

	smith, err := h.ident.CreateIdentity(ctx, caller, app.CreateIdentityInput{
		Email: "celebrimbor@rivendell.elf", DisplayName: "Celebrimbor", Password: "mithril-forging-1234", Roles: []string{"smith"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Same roles -> no event
	if _, err := h.ident.UpdateRoles(ctx, caller, smith.ID, []string{"smith"}); err != nil {
		t.Fatal(err)
	}
	if len(h.publisher.rolesUpdated) != 0 {
		t.Fatalf("expected 0 rolesUpdated events on no-op, got %d", len(h.publisher.rolesUpdated))
	}

	// Promote to master_smith -> 1 event
	updated, err := h.ident.UpdateRoles(ctx, caller, smith.ID, []string{"master_smith"})
	if err != nil || !updated.HasRole(domain.RoleMasterSmith) || len(h.publisher.rolesUpdated) != 1 {
		t.Fatalf("expected role update and 1 event, got roles=%v events=%d err=%v", updated.Roles, len(h.publisher.rolesUpdated), err)
	}
}

func TestListIdentitiesFiltersAndPagination(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	if _, err := h.ident.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err != nil {
		t.Fatal(err)
	}
	elrond, _ := h.store.GetByEmail(ctx, "elrond@rivendell.elf")
	caller := domain.Claims{Subject: elrond.ID, Email: elrond.Email, Roles: elrond.Roles}

	if _, err := h.ident.ListIdentities(ctx, caller, domain.ListIdentitiesFilter{Limit: 101}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for limit > 100, got %v", err)
	}
	if _, err := h.ident.ListIdentities(ctx, caller, domain.ListIdentitiesFilter{Limit: 10, Offset: -1}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected validation error for offset < 0, got %v", err)
	}

	h.clock.now = h.clock.now.Add(time.Minute)
	smith, err := h.ident.CreateIdentity(ctx, caller, app.CreateIdentityInput{
		Email: "celebrimbor@rivendell.elf", DisplayName: "Celebrimbor", Password: "mithril-forging-1234", Roles: []string{"smith"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.now = h.clock.now.Add(time.Minute)
	if _, err := h.ident.DeactivateIdentity(ctx, caller, smith.ID, "retired"); err != nil {
		t.Fatal(err)
	}

	all, err := h.ident.ListIdentities(ctx, caller, domain.ListIdentitiesFilter{})
	if err != nil || all.Total != 2 || len(all.Items) != 2 {
		t.Fatalf("expected 2 identities, got total=%d len=%d err=%v", all.Total, len(all.Items), err)
	}

	deactivated := domain.StatusDeactivated
	onlyDeactivated, err := h.ident.ListIdentities(ctx, caller, domain.ListIdentitiesFilter{Status: &deactivated})
	if err != nil || onlyDeactivated.Total != 1 || onlyDeactivated.Items[0].ID != smith.ID {
		t.Fatalf("expected 1 deactivated identity, got %+v err=%v", onlyDeactivated, err)
	}

	stewardRole := domain.RoleSteward
	onlyStewards, err := h.ident.ListIdentities(ctx, caller, domain.ListIdentitiesFilter{Role: &stewardRole})
	if err != nil || onlyStewards.Total != 1 || onlyStewards.Items[0].ID != elrond.ID {
		t.Fatalf("expected 1 steward identity, got %+v err=%v", onlyStewards, err)
	}
}

func TestTransactionalOutboxRollbackLeavesNoState(t *testing.T) {
	store := newMemStore()
	uow := failingOutboxUoW{s: store, err: errors.New("outbox insert failed")}
	clock := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	svc := app.NewIdentityService(uow, nil, fakeHasher{}, clock)

	if _, err := svc.BootstrapSteward(context.Background(), "elrond@rivendell.elf", "Elrond", "super-secret-pass-123"); err == nil {
		t.Fatal("expected error when outbox insert fails")
	}
	count, _ := store.Count(context.Background())
	if count != 0 {
		t.Fatalf("expected transaction rollback to leave 0 identities, got %d", count)
	}

	stewardCaller := domain.Claims{Subject: uuid.New(), Roles: []domain.Role{domain.RoleSteward}}
	if _, err := svc.CreateIdentity(context.Background(), stewardCaller, app.CreateIdentityInput{
		Email: "a@rivendell.elf", DisplayName: "A", Password: "valid-password-123", Roles: []string{"smith"},
	}); err == nil {
		t.Fatal("expected error when create outbox insert fails")
	}
}
