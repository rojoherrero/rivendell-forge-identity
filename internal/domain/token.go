package domain

import (
	"slices"
	"time"

	"github.com/google/uuid"
)

type RefreshToken struct {
	ID           uuid.UUID
	IdentityID   uuid.UUID
	FamilyID     uuid.UUID
	TokenHash    string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	ReplacedByID *uuid.UUID
	CreatedAt    time.Time
}

func (t RefreshToken) IsRevoked() bool {
	return t.RevokedAt != nil
}

func (t RefreshToken) IsExpired(now time.Time) bool {
	return !now.Before(t.ExpiresAt)
}

type TokenPair struct {
	AccessToken  string
	TokenType    string
	ExpiresIn    int64
	RefreshToken string
}

type Claims struct {
	Subject   uuid.UUID
	Email     string
	Roles     []Role
	IssuedAt  time.Time
	ExpiresAt time.Time
	TokenID   string
}

func (c Claims) HasRole(role Role) bool {
	return slices.Contains(c.Roles, role)
}

// JWK represents an Ed25519 public key in JSON Web Key format.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	X   string `json:"x"`
}

type JWKS struct {
	Keys []JWK `json:"keys"`
}
