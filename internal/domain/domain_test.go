package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

func TestValidationErrorAndParsers(t *testing.T) {
	err := domain.NewValidationError("bad input")
	if !errors.Is(err, domain.ErrValidation) || err.Error() != "bad input" {
		t.Fatalf("unexpected validation error: %v", err)
	}

	for _, r := range []string{"steward", "master_smith", "smith", "patron"} {
		if _, err := domain.ParseRole(r); err != nil {
			t.Fatalf("expected valid role %q, got %v", r, err)
		}
	}
	if _, err := domain.ParseRole("orc"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid role, got %v", err)
	}

	roles, err := domain.NormalizeRoles([]string{" smith ", "steward", "smith"})
	if err != nil || len(roles) != 2 || roles[0] != domain.RoleSmith || roles[1] != domain.RoleSteward {
		t.Fatalf("unexpected normalized roles: %v err=%v", roles, err)
	}
	if _, err := domain.NormalizeRoles(nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty roles, got %v", err)
	}
	if _, err := domain.NormalizeRoles([]string{"bogus"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid role in slice, got %v", err)
	}

	if domain.RolesEqual([]domain.Role{domain.RoleSmith}, []domain.Role{domain.RoleSmith, domain.RolePatron}) {
		t.Fatal("expected unequal lengths to return false")
	}
	if !domain.RolesEqual([]domain.Role{domain.RoleSteward, domain.RoleSmith}, []domain.Role{domain.RoleSmith, domain.RoleSteward}) {
		t.Fatal("expected same role sets in different order to be equal")
	}

	if st, err := domain.ParseStatus("active"); err != nil || st != domain.StatusActive {
		t.Fatalf("expected active status, got %q err=%v", st, err)
	}
	if st, err := domain.ParseStatus("deactivated"); err != nil || st != domain.StatusDeactivated {
		t.Fatalf("expected deactivated status, got %q err=%v", st, err)
	}
	if _, err := domain.ParseStatus("retired"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid status, got %v", err)
	}
}

func TestEmailDisplayNamePasswordAndTokenHelpers(t *testing.T) {
	email, err := domain.NormalizeEmail("  Elrond@Rivendell.ELF ")
	if err != nil || email != "elrond@rivendell.elf" {
		t.Fatalf("unexpected email: %q err=%v", email, err)
	}
	if _, err := domain.NormalizeEmail("   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for blank email, got %v", err)
	}
	if _, err := domain.NormalizeEmail("Elrond <elrond@rivendell.elf>"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for display-name email format, got %v", err)
	}

	if name, err := domain.ValidateDisplayName("  Celebrimbor "); err != nil || name != "Celebrimbor" {
		t.Fatalf("unexpected display name: %q err=%v", name, err)
	}
	if _, err := domain.ValidateDisplayName("   "); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty display name, got %v", err)
	}
	if _, err := domain.ValidateDisplayName(strings.Repeat("x", 121)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >120 display name, got %v", err)
	}

	if err := domain.ValidatePassword("123456789012"); err != nil {
		t.Fatalf("expected valid password, got %v", err)
	}
	if err := domain.ValidatePassword("short"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for short password, got %v", err)
	}
	if err := domain.ValidatePassword(strings.Repeat("p", 129)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >128 password, got %v", err)
	}

	now := time.Now().UTC()
	tok := domain.RefreshToken{ExpiresAt: now.Add(time.Minute)}
	if tok.IsRevoked() || tok.IsExpired(now) {
		t.Fatal("expected token not revoked and not expired")
	}
	if !tok.IsExpired(now.Add(time.Minute)) {
		t.Fatal("expected token expired at exact expiry boundary")
	}
	tok.RevokedAt = &now
	if !tok.IsRevoked() {
		t.Fatal("expected token revoked")
	}
}
