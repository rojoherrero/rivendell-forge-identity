package crypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

const (
	TokenIssuerName   = "rivendell-forge-identity"
	TokenAudienceName = "rivendell-forge"
)

type accessClaims struct {
	Email string   `json:"email"`
	Roles []string `json:"roles"`
	jwt.RegisteredClaims
}

type Ed25519TokenIssuer struct {
	issuer     string
	audience   string
	keyID      string
	privateKey ed25519.PrivateKey
	publicKeys map[string]ed25519.PublicKey
	accessTTL  time.Duration
}

type TokenIssuerOption func(*Ed25519TokenIssuer)

func WithIssuer(issuer string) TokenIssuerOption {
	return func(i *Ed25519TokenIssuer) {
		i.issuer = strings.TrimSpace(issuer)
	}
}

func WithAudience(audience string) TokenIssuerOption {
	return func(i *Ed25519TokenIssuer) {
		i.audience = strings.TrimSpace(audience)
	}
}

func NewEd25519TokenIssuer(keyID string, privateKey ed25519.PrivateKey, accessTTL time.Duration, opts ...TokenIssuerOption) (*Ed25519TokenIssuer, error) {
	if strings.TrimSpace(keyID) == "" {
		return nil, errors.New("jwt key id is required")
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid ed25519 private key length")
	}
	if accessTTL <= 0 {
		accessTTL = 15 * time.Minute
	}

	pub := privateKey.Public().(ed25519.PublicKey)
	ti := &Ed25519TokenIssuer{
		issuer:     TokenIssuerName,
		audience:   TokenAudienceName,
		keyID:      keyID,
		privateKey: privateKey,
		publicKeys: map[string]ed25519.PublicKey{keyID: pub},
		accessTTL:  accessTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(ti)
		}
	}
	if ti.issuer == "" {
		return nil, errors.New("jwt issuer is required")
	}
	if ti.audience == "" {
		return nil, errors.New("jwt audience is required")
	}
	return ti, nil
}

// ParseEd25519PrivateKey accepts either a PEM-encoded PKCS#8 Ed25519 key
// or a base64-encoded 32-byte seed / 64-byte private key.
func ParseEd25519PrivateKey(raw string) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "-----BEGIN") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, errors.New("failed to decode PEM private key")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS8 private key: %w", err)
		}
		key, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("PKCS8 key is not Ed25519")
		}
		return key, nil
	}

	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("decode base64 Ed25519 key: %w", err)
		}
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, fmt.Errorf("unexpected Ed25519 key length: %d bytes", len(decoded))
	}
}

func GenerateEd25519PrivateKey() (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	return priv, nil
}

func (i *Ed25519TokenIssuer) IssueAccessToken(identity domain.Identity, now time.Time) (string, int64, error) {
	roles := make([]string, len(identity.Roles))
	for idx, r := range identity.Roles {
		roles[idx] = string(r)
	}

	expiresAt := now.Add(i.accessTTL)
	claims := accessClaims{
		Email: identity.Email,
		Roles: roles,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    i.issuer,
			Subject:   identity.ID.String(),
			Audience:  jwt.ClaimStrings{i.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			ID:        uuid.NewString(),
		},
	}

	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = i.keyID

	signed, err := tok.SignedString(i.privateKey)
	if err != nil {
		return "", 0, fmt.Errorf("sign access jwt: %w", err)
	}
	return signed, int64(i.accessTTL.Seconds()), nil
}

func (i *Ed25519TokenIssuer) VerifyAccessToken(tokenString string) (domain.Claims, error) {
	var parsedClaims accessClaims
	token, err := jwt.ParseWithClaims(
		tokenString,
		&parsedClaims,
		func(t *jwt.Token) (any, error) {
			if t.Method.Alg() != jwt.SigningMethodEdDSA.Alg() {
				return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
			}
			kid, _ := t.Header["kid"].(string)
			pub, ok := i.publicKeys[kid]
			if !ok {
				return nil, errors.New("unknown signing key id")
			}
			return pub, nil
		},
		jwt.WithIssuer(i.issuer),
		jwt.WithAudience(i.audience),
		jwt.WithExpirationRequired(),
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
	)
	if err != nil || !token.Valid {
		return domain.Claims{}, domain.ErrUnauthorized
	}

	sub, err := uuid.Parse(parsedClaims.Subject)
	if err != nil {
		return domain.Claims{}, domain.ErrUnauthorized
	}
	roles, err := domain.NormalizeRoles(parsedClaims.Roles)
	if err != nil {
		return domain.Claims{}, domain.ErrUnauthorized
	}
	if parsedClaims.ExpiresAt == nil || parsedClaims.IssuedAt == nil {
		return domain.Claims{}, domain.ErrUnauthorized
	}

	return domain.Claims{
		Subject:   sub,
		Email:     parsedClaims.Email,
		Roles:     roles,
		IssuedAt:  parsedClaims.IssuedAt.Time,
		ExpiresAt: parsedClaims.ExpiresAt.Time,
		TokenID:   parsedClaims.ID,
	}, nil
}

func (i *Ed25519TokenIssuer) JWKS() domain.JWKS {
	keys := make([]domain.JWK, 0, len(i.publicKeys))
	for kid, pub := range i.publicKeys {
		keys = append(keys, domain.JWK{
			Kty: "OKP",
			Crv: "Ed25519",
			Kid: kid,
			Use: "sig",
			Alg: "EdDSA",
			X:   base64.RawURLEncoding.EncodeToString(pub),
		})
	}
	return domain.JWKS{Keys: keys}
}

func (i *Ed25519TokenIssuer) NewRefreshToken() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate refresh token bytes: %w", err)
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	return raw, i.HashRefreshToken(raw), nil
}

func (i *Ed25519TokenIssuer) HashRefreshToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
