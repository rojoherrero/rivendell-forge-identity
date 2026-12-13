package domain

import (
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Role string

const (
	RoleSteward     Role = "steward"
	RoleMasterSmith Role = "master_smith"
	RoleSmith       Role = "smith"
	RolePatron      Role = "patron"
)

func ParseRole(raw string) (Role, error) {
	switch Role(raw) {
	case RoleSteward, RoleMasterSmith, RoleSmith, RolePatron:
		return Role(raw), nil
	default:
		return "", NewValidationError("invalid role: " + raw)
	}
}

// NormalizeRoles validates, deduplicates, and sorts roles deterministically.
func NormalizeRoles(raw []string) ([]Role, error) {
	if len(raw) == 0 {
		return nil, NewValidationError("at least one role is required")
	}
	seen := make(map[Role]struct{}, len(raw))
	roles := make([]Role, 0, len(raw))
	for _, r := range raw {
		parsed, err := ParseRole(strings.TrimSpace(r))
		if err != nil {
			return nil, err
		}
		if _, exists := seen[parsed]; exists {
			continue
		}
		seen[parsed] = struct{}{}
		roles = append(roles, parsed)
	}
	slices.Sort(roles)
	return roles, nil
}

func RolesEqual(a, b []Role) bool {
	if len(a) != len(b) {
		return false
	}
	ac := slices.Clone(a)
	bc := slices.Clone(b)
	slices.Sort(ac)
	slices.Sort(bc)
	return slices.Equal(ac, bc)
}

type Status string

const (
	StatusActive      Status = "active"
	StatusDeactivated Status = "deactivated"
)

func ParseStatus(raw string) (Status, error) {
	switch Status(raw) {
	case StatusActive, StatusDeactivated:
		return Status(raw), nil
	default:
		return "", NewValidationError("invalid status: " + raw)
	}
}

func NormalizeEmail(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", NewValidationError("email is required")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed {
		return "", NewValidationError("invalid email format")
	}
	return trimmed, nil
}

func ValidateDisplayName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(trimmed)
	if n < 1 || n > 120 {
		return "", NewValidationError("display_name must be between 1 and 120 characters")
	}
	return trimmed, nil
}

func ValidatePassword(raw string) error {
	n := utf8.RuneCountInString(raw)
	if n < 12 || n > 128 {
		return NewValidationError("password must be between 12 and 128 characters")
	}
	return nil
}

type Identity struct {
	ID            uuid.UUID
	Email         string
	DisplayName   string
	PasswordHash  string
	Roles         []Role
	Status        Status
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeactivatedAt *time.Time
}

func (i Identity) IsActive() bool {
	return i.Status == StatusActive
}

func (i Identity) HasRole(role Role) bool {
	return slices.Contains(i.Roles, role)
}

type ListIdentitiesFilter struct {
	Status *Status
	Role   *Role
	Limit  int
	Offset int
}

type IdentityPage struct {
	Items []Identity
	Total int64
}
