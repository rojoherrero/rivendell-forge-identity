package crypto_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/crypto"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

func TestArgon2idHashVerifyAndErrorPaths(t *testing.T) {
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

	badHashes := []string{
		"not-argon2",
		"$bcrypt$v=19$m=65536,t=3,p=4$aaaa$bbbb",
		"$argon2id$v=bad$m=65536,t=3,p=4$aaaa$bbbb",
		"$argon2id$v=1$m=65536,t=3,p=4$aaaa$bbbb",
		"$argon2id$v=19$badparams$aaaa$bbbb",
		"$argon2id$v=19$m=65536,t=3,p=4$!!!$bbbb",
		"$argon2id$v=19$m=65536,t=3,p=4$AAAA$!!!",
	}
	for _, encoded := range badHashes {
		if _, err := hasher.Verify("pw", encoded); err == nil {
			t.Fatalf("expected error for malformed argon2id hash %q", encoded)
		}
	}
}

func TestParseEd25519PrivateKeyFormatsAndErrors(t *testing.T) {
	priv, err := crypto.GenerateEd25519PrivateKey()
	if err != nil {
		t.Fatal(err)
	}

	// PKCS#8 PEM
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	if parsed, err := crypto.ParseEd25519PrivateKey(pemStr); err != nil || !parsed.Equal(priv) {
		t.Fatalf("expected PEM key to parse: err=%v", err)
	}

	// Non-Ed25519 PKCS#8 PEM (ECDSA)
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKCS8PrivateKey(ecKey)
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}))
	if _, err := crypto.ParseEd25519PrivateKey(ecPEM); err == nil {
		t.Fatal("expected error for non-Ed25519 PKCS8 key")
	}

	// Bad PEM block & bad PKCS8 bytes
	if _, err := crypto.ParseEd25519PrivateKey("-----BEGIN INVALID"); err == nil {
		t.Fatal("expected error for malformed PEM")
	}
	badDER := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("corrupt")}))
	if _, err := crypto.ParseEd25519PrivateKey(badDER); err == nil {
		t.Fatal("expected error for corrupt PKCS8 DER")
	}

	// Base64 32-byte seed, 64-byte private key, RawURL base64, invalid base64, wrong length
	seedB64 := base64.StdEncoding.EncodeToString(priv.Seed())
	if parsed, err := crypto.ParseEd25519PrivateKey(seedB64); err != nil || !parsed.Equal(priv) {
		t.Fatalf("expected 32-byte seed to parse: err=%v", err)
	}
	fullRawURL := base64.RawURLEncoding.EncodeToString(priv)
	if parsed, err := crypto.ParseEd25519PrivateKey(fullRawURL); err != nil || !parsed.Equal(priv) {
		t.Fatalf("expected 64-byte rawurl key to parse: err=%v", err)
	}
	if _, err := crypto.ParseEd25519PrivateKey("%%%not-base64%%%"); err == nil {
		t.Fatal("expected error for invalid base64")
	}
	if _, err := crypto.ParseEd25519PrivateKey(base64.StdEncoding.EncodeToString([]byte("too-short"))); err == nil {
		t.Fatal("expected error for unexpected key length")
	}
}

func TestEd25519TokenIssuerVerificationRefreshAndEdgeCases(t *testing.T) {
	priv, err := crypto.GenerateEd25519PrivateKey()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := crypto.NewEd25519TokenIssuer(" ", priv, time.Minute); err == nil {
		t.Fatal("expected error for empty kid")
	}
	if _, err := crypto.NewEd25519TokenIssuer("k1", ed25519.PrivateKey("short"), time.Minute); err == nil {
		t.Fatal("expected error for short private key")
	}

	// Non-positive TTL defaults to 15m (900s)
	issuer, err := crypto.NewEd25519TokenIssuer("rivendell-key-1", priv, 0)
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
	if err != nil || expiresIn != 900 {
		t.Fatalf("issue token failed: expiresIn=%d err=%v", expiresIn, err)
	}

	claims, err := issuer.VerifyAccessToken(signed)
	if err != nil || claims.Subject != id.ID || claims.Email != id.Email || !claims.HasRole(domain.RoleSteward) {
		t.Fatalf("unexpected claims: %+v err=%v", claims, err)
	}

	// Independent verification via exported JWKS
	jwks := issuer.JWKS()
	if len(jwks.Keys) != 1 || jwks.Keys[0].Kty != "OKP" || jwks.Keys[0].Crv != "Ed25519" {
		t.Fatalf("unexpected JWKS: %+v", jwks)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(jwks.Keys[0].X)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jwt.Parse(signed, func(*jwt.Token) (any, error) {
		return ed25519.PublicKey(pubBytes), nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("expected independent JWKS verification to succeed: err=%v", err)
	}

	// Expired token rejected
	expired, _, err := issuer.IssueAccessToken(id, now.Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.VerifyAccessToken(expired); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for expired token, got %v", err)
	}

	// Unknown kid rejected
	otherIssuer, _ := crypto.NewEd25519TokenIssuer("other-kid", priv, time.Minute)
	otherTok, _, _ := otherIssuer.IssueAccessToken(id, now)
	if _, err := issuer.VerifyAccessToken(otherTok); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for unknown kid, got %v", err)
	}

	// Bad subject UUID and invalid roles in signed token rejected
	makeCustom := func(sub string, roles []string) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
			"iss":   crypto.TokenIssuerName,
			"aud":   []string{crypto.TokenAudienceName},
			"sub":   sub,
			"email": "a@b.elf",
			"roles": roles,
			"exp":   now.Add(time.Hour).Unix(),
		})
		tok.Header["kid"] = "rivendell-key-1"
		s, _ := tok.SignedString(priv)
		return s
	}
	if _, err := issuer.VerifyAccessToken(makeCustom("not-a-uuid", []string{"steward"})); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for bad sub UUID, got %v", err)
	}
	if _, err := issuer.VerifyAccessToken(makeCustom(uuid.NewString(), []string{"invalid_role"})); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for invalid role claim, got %v", err)
	}

	// Validly signed token missing exp must be rejected without panic
	noExpTok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss":   crypto.TokenIssuerName,
		"aud":   []string{crypto.TokenAudienceName},
		"sub":   uuid.NewString(),
		"email": "elrond@rivendell.elf",
		"roles": []string{"steward"},
		"iat":   now.Unix(),
	})
	noExpTok.Header["kid"] = "rivendell-key-1"
	noExpSigned, err := noExpTok.SignedString(priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.VerifyAccessToken(noExpSigned); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for token missing exp, got %v", err)
	}

	// Validly signed token missing iat (with valid exp) must not panic and is rejected
	noIatTok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss":   crypto.TokenIssuerName,
		"aud":   []string{crypto.TokenAudienceName},
		"sub":   uuid.NewString(),
		"email": "elrond@rivendell.elf",
		"roles": []string{"steward"},
		"exp":   now.Add(time.Hour).Unix(),
	})
	noIatTok.Header["kid"] = "rivendell-key-1"
	noIatSigned, err := noIatTok.SignedString(priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.VerifyAccessToken(noIatSigned); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for token missing iat, got %v", err)
	}

	// HS256 token rejected (wrong alg)
	hsTok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": crypto.TokenIssuerName, "aud": []string{crypto.TokenAudienceName}, "exp": now.Add(time.Hour).Unix(),
	}).SignedString([]byte("secret"))
	if _, err := issuer.VerifyAccessToken(hsTok); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for HS256 token, got %v", err)
	}

	// Refresh token generation & deterministic SHA-256 hashing
	raw1, hash1, err := issuer.NewRefreshToken()
	if err != nil || raw1 == "" || len(hash1) != 64 || issuer.HashRefreshToken(raw1) != hash1 {
		t.Fatalf("unexpected refresh token: raw=%q hash=%q err=%v", raw1, hash1, err)
	}
	raw2, _, _ := issuer.NewRefreshToken()
	if raw1 == raw2 {
		t.Fatal("expected distinct random refresh tokens")
	}
}

func TestEd25519TokenIssuerCustomIssuerAndAudience(t *testing.T) {
	priv, err := crypto.GenerateEd25519PrivateKey()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := crypto.NewEd25519TokenIssuer("kid-1", priv, time.Minute, crypto.WithIssuer("")); err == nil {
		t.Fatal("expected error for empty issuer")
	}
	if _, err := crypto.NewEd25519TokenIssuer("kid-1", priv, time.Minute, crypto.WithAudience("")); err == nil {
		t.Fatal("expected error for empty audience")
	}

	customIssuer, err := crypto.NewEd25519TokenIssuer(
		"kid-custom",
		priv,
		time.Minute,
		crypto.WithIssuer("custom-issuer"),
		crypto.WithAudience("custom-audience"),
	)
	if err != nil {
		t.Fatalf("NewEd25519TokenIssuer with custom issuer/audience failed: %v", err)
	}
	defaultIssuer, err := crypto.NewEd25519TokenIssuer("kid-custom", priv, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	id := domain.Identity{
		ID:    uuid.New(),
		Email: "elrond@rivendell.elf",
		Roles: []domain.Role{domain.RoleSteward},
	}
	tok, _, err := customIssuer.IssueAccessToken(id, time.Now().UTC())
	if err != nil {
		t.Fatalf("IssueAccessToken failed: %v", err)
	}
	if _, err := customIssuer.VerifyAccessToken(tok); err != nil {
		t.Fatalf("expected custom issuer to verify its own token: %v", err)
	}
	if _, err := defaultIssuer.VerifyAccessToken(tok); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected default issuer to reject mismatched iss/aud token, got %v", err)
	}
}
