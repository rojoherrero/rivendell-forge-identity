package crypto_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/crypto"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

func TestArgon2idHashAndVerify(t *testing.T) {
	hasher := crypto.NewArgon2idHasher()

	hash, err := hasher.Hash("mithril-blade-password")
	if err != nil {
		t.Fatalf("hash failed: %v", err)
	}
	if ok, err := hasher.Verify("mithril-blade-password", hash); err != nil || !ok {
		t.Fatalf("expected valid password verification: ok=%v err=%v", ok, err)
	}
	if ok, err := hasher.Verify("wrong-password", hash); err != nil || ok {
		t.Fatalf("expected invalid password to fail: ok=%v err=%v", ok, err)
	}
}

func TestEd25519JWTAndJWKSVerification(t *testing.T) {
	priv, err := crypto.GenerateEd25519PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := crypto.NewEd25519TokenIssuer("rivendell-key-1", priv, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	id := domain.Identity{
		ID:    uuid.New(),
		Email: "elrond@rivendell.elf",
		Roles: []domain.Role{domain.RoleSteward},
	}

	now := time.Now().UTC()
	signed, expiresIn, err := issuer.IssueAccessToken(id, now)
	if err != nil {
		t.Fatalf("issue token failed: %v", err)
	}
	if expiresIn != 900 {
		t.Fatalf("expected 900s ttl, got %d", expiresIn)
	}

	claims, err := issuer.VerifyAccessToken(signed)
	if err != nil {
		t.Fatalf("verify token failed: %v", err)
	}
	if claims.Subject != id.ID || claims.Email != id.Email || !claims.HasRole(domain.RoleSteward) {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Independently verify using the public JWK exported by JWKS() (just like smiths in Slice 2 will!).
	jwks := issuer.JWKS()
	if len(jwks.Keys) != 1 || jwks.Keys[0].Kty != "OKP" || jwks.Keys[0].Crv != "Ed25519" {
		t.Fatalf("unexpected JWKS: %+v", jwks)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(jwks.Keys[0].X)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jwt.Parse(signed, func(tok *jwt.Token) (any, error) {
		return ed25519.PublicKey(pubBytes), nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("expected independent JWKS verification to succeed: err=%v", err)
	}
}
