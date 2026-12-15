package httpadapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	httpadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/http"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type stubAuth struct {
	jwks       domain.JWKS
	verifyFn   func(token string) (domain.Claims, error)
	loginFn    func(ctx context.Context, email, password string) (domain.TokenPair, error)
	refreshFn  func(ctx context.Context, token string) (domain.TokenPair, error)
	logoutFn   func(ctx context.Context, token string) error
	getMeFn    func(ctx context.Context, caller domain.Claims) (domain.Identity, error)
}

func (s *stubAuth) JWKS() domain.JWKS { return s.jwks }
func (s *stubAuth) VerifyAccessToken(token string) (domain.Claims, error) {
	if s.verifyFn != nil {
		return s.verifyFn(token)
	}
	return domain.Claims{}, domain.ErrUnauthorized
}
func (s *stubAuth) Login(ctx context.Context, email, password string) (domain.TokenPair, error) {
	return s.loginFn(ctx, email, password)
}
func (s *stubAuth) Refresh(ctx context.Context, token string) (domain.TokenPair, error) {
	return s.refreshFn(ctx, token)
}
func (s *stubAuth) Logout(ctx context.Context, token string) error {
	return s.logoutFn(ctx, token)
}
func (s *stubAuth) GetMe(ctx context.Context, caller domain.Claims) (domain.Identity, error) {
	return s.getMeFn(ctx, caller)
}

type stubIdentities struct {
	listFn       func(ctx context.Context, caller domain.Claims, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error)
	createFn     func(ctx context.Context, caller domain.Claims, input app.CreateIdentityInput) (domain.Identity, error)
	getFn        func(ctx context.Context, caller domain.Claims, targetID uuid.UUID) (domain.Identity, error)
	updateFn     func(ctx context.Context, caller domain.Claims, targetID uuid.UUID, rawRoles []string) (domain.Identity, error)
	deactivateFn func(ctx context.Context, caller domain.Claims, targetID uuid.UUID, reason string) (domain.Identity, error)
}

func (s *stubIdentities) ListIdentities(ctx context.Context, caller domain.Claims, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
	return s.listFn(ctx, caller, filter)
}
func (s *stubIdentities) CreateIdentity(ctx context.Context, caller domain.Claims, input app.CreateIdentityInput) (domain.Identity, error) {
	return s.createFn(ctx, caller, input)
}
func (s *stubIdentities) GetIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID) (domain.Identity, error) {
	return s.getFn(ctx, caller, targetID)
}
func (s *stubIdentities) UpdateRoles(ctx context.Context, caller domain.Claims, targetID uuid.UUID, rawRoles []string) (domain.Identity, error) {
	return s.updateFn(ctx, caller, targetID, rawRoles)
}
func (s *stubIdentities) DeactivateIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID, reason string) (domain.Identity, error) {
	return s.deactivateFn(ctx, caller, targetID, reason)
}

func sampleIdentity() domain.Identity {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	return domain.Identity{
		ID:          uuid.New(),
		Email:       "elrond@rivendell.elf",
		DisplayName: "Elrond",
		Roles:       []domain.Role{domain.RoleSteward},
		Status:      domain.StatusActive,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func doReq(h http.Handler, method, target, body, authz, reqID string) *httptest.ResponseRecorder {
	var rBody io.Reader
	if body != "" {
		rBody = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rBody)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	if reqID != "" {
		req.Header.Set("X-Request-Id", reqID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSystemEndpointsAndRequestIDMiddleware(t *testing.T) {
	auth := &stubAuth{
		jwks: domain.JWKS{Keys: []domain.JWK{{Kty: "OKP", Crv: "Ed25519", Kid: "k1", Use: "sig", Alg: "EdDSA", X: "abc"}}},
	}
	// nil logger defaults safely
	srv := httpadapter.NewServer(auth, &stubIdentities{}, func(context.Context) error { return nil }, nil)
	h := srv.Handler()

	rec := doReq(h, http.MethodGet, "/healthz", "", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("unexpected healthz: status=%d reqID=%q", rec.Code, rec.Header().Get("X-Request-Id"))
	}

	rec = doReq(h, http.MethodGet, "/readyz", "", "", "corr-ready-1")
	if rec.Code != http.StatusOK || rec.Header().Get("X-Request-Id") != "corr-ready-1" {
		t.Fatalf("unexpected readyz: status=%d reqID=%q", rec.Code, rec.Header().Get("X-Request-Id"))
	}

	rec = doReq(h, http.MethodGet, "/.well-known/jwks.json", "", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("unexpected jwks: status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// Unhealthy readyz -> 503
	unhealthy := httpadapter.NewServer(auth, &stubIdentities{}, func(context.Context) error {
		return errors.New("pg down")
	}, discardLogger()).Handler()
	rec = doReq(unhealthy, http.MethodGet, "/readyz", "", "", "corr-503")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}
}

func TestAuthEndpointsAndJSONValidation(t *testing.T) {
	id := sampleIdentity()
	claims := domain.Claims{Subject: id.ID, Email: id.Email, Roles: id.Roles}
	pair := domain.TokenPair{AccessToken: "acc", TokenType: "Bearer", ExpiresIn: 900, RefreshToken: "ref"}

	auth := &stubAuth{
		verifyFn: func(tok string) (domain.Claims, error) {
			if tok == "valid-tok" {
				return claims, nil
			}
			return domain.Claims{}, domain.ErrUnauthorized
		},
		loginFn: func(_ context.Context, email, password string) (domain.TokenPair, error) {
			if email == "elrond@rivendell.elf" && password == "secret" {
				return pair, nil
			}
			return domain.TokenPair{}, domain.ErrUnauthorized
		},
		refreshFn: func(_ context.Context, tok string) (domain.TokenPair, error) {
			if tok == "ref-ok" {
				return pair, nil
			}
			return domain.TokenPair{}, domain.ErrUnauthorized
		},
		logoutFn: func(_ context.Context, tok string) error {
			if tok == "bad" {
				return domain.NewValidationError("bad token")
			}
			return nil
		},
		getMeFn: func(_ context.Context, c domain.Claims) (domain.Identity, error) {
			if c.Subject == id.ID {
				return id, nil
			}
			return domain.Identity{}, domain.ErrUnauthorized
		},
	}
	h := httpadapter.NewServer(auth, &stubIdentities{}, nil, discardLogger()).Handler()

	// Login: valid, invalid JSON, trailing JSON, unknown field, wrong creds
	if rec := doReq(h, http.MethodPost, "/v1/auth/login", `{"email":"elrond@rivendell.elf","password":"secret"}`, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 login, got %d", rec.Code)
	}
	for _, bad := range []string{`{bad`, `{"email":"a","password":"b"}{"extra":1}`, `{"unknown":"field"}`} {
		if rec := doReq(h, http.MethodPost, "/v1/auth/login", bad, "", ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for body %q, got %d", bad, rec.Code)
		}
	}
	if rec := doReq(h, http.MethodPost, "/v1/auth/login", `{"email":"elrond@rivendell.elf","password":"wrong"}`, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 login, got %d", rec.Code)
	}

	// Refresh: valid, bad JSON, unauthorized
	if rec := doReq(h, http.MethodPost, "/v1/auth/refresh", `{"refresh_token":"ref-ok"}`, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 refresh, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/auth/refresh", `{bad`, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 refresh, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/auth/refresh", `{"refresh_token":"bad"}`, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 refresh, got %d", rec.Code)
	}

	// Logout: valid 204, bad JSON 400, service error 400
	if rec := doReq(h, http.MethodPost, "/v1/auth/logout", `{"refresh_token":"ok"}`, "", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 logout, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/auth/logout", `{bad`, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 logout bad json, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/auth/logout", `{"refresh_token":"bad"}`, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 logout error, got %d", rec.Code)
	}

	// /v1/auth/me: missing auth, empty bearer, invalid token, valid 200
	for _, authz := range []string{"", "Basic abc", "Bearer   ", "Bearer bad-tok"} {
		if rec := doReq(h, http.MethodGet, "/v1/auth/me", "", authz, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for authz %q, got %d", authz, rec.Code)
		}
	}
	if rec := doReq(h, http.MethodGet, "/v1/auth/me", "", "Bearer valid-tok", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 /v1/auth/me, got %d", rec.Code)
	}
}

func TestIdentityEndpointsErrorMappingAndPanicRecovery(t *testing.T) {
	id := sampleIdentity()
	claims := domain.Claims{Subject: id.ID, Email: id.Email, Roles: id.Roles}
	var gotFilter domain.ListIdentitiesFilter
	var gotReason string
	var nextErr error

	auth := &stubAuth{
		verifyFn: func(string) (domain.Claims, error) { return claims, nil },
	}
	idents := &stubIdentities{
		listFn: func(_ context.Context, _ domain.Claims, f domain.ListIdentitiesFilter) (domain.IdentityPage, error) {
			gotFilter = f
			if nextErr != nil {
				return domain.IdentityPage{}, nextErr
			}
			return domain.IdentityPage{Items: []domain.Identity{id}, Total: 1}, nil
		},
		createFn: func(_ context.Context, _ domain.Claims, _ app.CreateIdentityInput) (domain.Identity, error) {
			if nextErr != nil {
				return domain.Identity{}, nextErr
			}
			return id, nil
		},
		getFn: func(_ context.Context, _ domain.Claims, _ uuid.UUID) (domain.Identity, error) {
			if nextErr != nil {
				return domain.Identity{}, nextErr
			}
			return id, nil
		},
		updateFn: func(_ context.Context, _ domain.Claims, _ uuid.UUID, _ []string) (domain.Identity, error) {
			if nextErr != nil {
				return domain.Identity{}, nextErr
			}
			return id, nil
		},
		deactivateFn: func(_ context.Context, _ domain.Claims, _ uuid.UUID, reason string) (domain.Identity, error) {
			gotReason = reason
			if nextErr != nil {
				return domain.Identity{}, nextErr
			}
			return id, nil
		},
	}
	h := httpadapter.NewServer(auth, idents, nil, discardLogger()).Handler()

	// List with valid filters
	rec := doReq(h, http.MethodGet, "/v1/identities?status=active&role=steward&limit=25&offset=5", "", "Bearer ok", "")
	if rec.Code != http.StatusOK || gotFilter.Limit != 25 || gotFilter.Offset != 5 || *gotFilter.Status != domain.StatusActive || *gotFilter.Role != domain.RoleSteward {
		t.Fatalf("unexpected list response: code=%d filter=%+v", rec.Code, gotFilter)
	}

	// List invalid query params -> 400
	for _, q := range []string{"status=bad", "role=bad", "limit=0", "limit=101", "limit=abc", "offset=-1", "offset=abc"} {
		if rec := doReq(h, http.MethodGet, "/v1/identities?"+q, "", "Bearer ok", ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for query %q, got %d", q, rec.Code)
		}
	}

	// Create 201 & bad JSON 400
	if rec := doReq(h, http.MethodPost, "/v1/identities", `{"email":"a@b.elf","display_name":"A","password":"password12345","roles":["smith"]}`, "Bearer ok", ""); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/identities", `{bad`, "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 create bad json, got %d", rec.Code)
	}

	// Get / Update / Deactivate happy paths & bad UUIDs
	if rec := doReq(h, http.MethodGet, "/v1/identities/"+id.ID.String(), "", "Bearer ok", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 get, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodGet, "/v1/identities/not-a-uuid", "", "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 get bad uuid, got %d", rec.Code)
	}

	if rec := doReq(h, http.MethodPut, "/v1/identities/"+id.ID.String()+"/roles", `{"roles":["smith"]}`, "Bearer ok", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 update roles, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPut, "/v1/identities/bad-uuid/roles", `{"roles":["smith"]}`, "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 update bad uuid, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPut, "/v1/identities/"+id.ID.String()+"/roles", `{bad`, "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 update bad json, got %d", rec.Code)
	}

	// Deactivate allows empty body (allowEmpty=true) AND JSON reason
	if rec := doReq(h, http.MethodPost, "/v1/identities/"+id.ID.String()+"/deactivate", "", "Bearer ok", ""); rec.Code != http.StatusOK || gotReason != "" {
		t.Fatalf("expected 200 deactivate empty body, got code=%d reason=%q", rec.Code, gotReason)
	}
	if rec := doReq(h, http.MethodPost, "/v1/identities/"+id.ID.String()+"/deactivate", `{"reason":"retired"}`, "Bearer ok", ""); rec.Code != http.StatusOK || gotReason != "retired" {
		t.Fatalf("expected 200 deactivate with reason, got code=%d reason=%q", rec.Code, gotReason)
	}
	if rec := doReq(h, http.MethodPost, "/v1/identities/bad-uuid/deactivate", "", "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deactivate bad uuid, got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/v1/identities/"+id.ID.String()+"/deactivate", `{bad`, "Bearer ok", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deactivate bad json, got %d", rec.Code)
	}

	// Error status mapping across all domain error types
	errCases := []struct {
		err  error
		want int
	}{
		{domain.NewValidationError("bad"), http.StatusBadRequest},
		{domain.ErrUnauthorized, http.StatusUnauthorized},
		{domain.ErrForbidden, http.StatusForbidden},
		{domain.ErrNotFound, http.StatusNotFound},
		{domain.ErrLastSteward, http.StatusConflict},
		{domain.ErrConflict, http.StatusConflict},
		{errors.New("boom"), http.StatusInternalServerError},
	}
	for _, tc := range errCases {
		nextErr = tc.err
		rec := doReq(h, http.MethodGet, "/v1/identities/"+id.ID.String(), "", "Bearer ok", "req-err")
		if rec.Code != tc.want {
			t.Fatalf("for err %v expected status %d, got %d", tc.err, tc.want, rec.Code)
		}
		var body map[string]any
		if err := json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&body); err != nil || body["request_id"] != "req-err" {
			t.Fatalf("unexpected error JSON body: %s", rec.Body.String())
		}
	}

	// Panic recovery middleware -> 500 JSON
	nextErr = nil
	idents.getFn = func(context.Context, domain.Claims, uuid.UUID) (domain.Identity, error) {
		panic("unexpected nil deref")
	}
	rec = doReq(h, http.MethodGet, "/v1/identities/"+id.ID.String(), "", "Bearer ok", "req-panic")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic recovery, got %d", rec.Code)
	}
}
