package httpadapter

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type ReadinessCheck func(ctx context.Context) error

// AuthUseCases defines the authentication operations required by the HTTP adapter.
type AuthUseCases interface {
	JWKS() domain.JWKS
	VerifyAccessToken(token string) (domain.Claims, error)
	Login(ctx context.Context, rawEmail, password string) (domain.TokenPair, error)
	Refresh(ctx context.Context, rawRefreshToken string) (domain.TokenPair, error)
	Logout(ctx context.Context, rawRefreshToken string) error
	GetMe(ctx context.Context, caller domain.Claims) (domain.Identity, error)
}

// IdentityUseCases defines the identity management operations required by the HTTP adapter.
type IdentityUseCases interface {
	ListIdentities(ctx context.Context, caller domain.Claims, filter domain.ListIdentitiesFilter) (domain.IdentityPage, error)
	CreateIdentity(ctx context.Context, caller domain.Claims, input app.CreateIdentityInput) (domain.Identity, error)
	GetIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID) (domain.Identity, error)
	UpdateRoles(ctx context.Context, caller domain.Claims, targetID uuid.UUID, rawRoles []string) (domain.Identity, error)
	DeactivateIdentity(ctx context.Context, caller domain.Claims, targetID uuid.UUID, reason string) (domain.Identity, error)
}

type Server struct {
	auth       AuthUseCases
	identities IdentityUseCases
	readyCheck ReadinessCheck
	logger     *slog.Logger
}

func NewServer(auth AuthUseCases, identities IdentityUseCases, readyCheck ReadinessCheck, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		auth:       auth,
		identities: identities,
		readyCheck: readyCheck,
		logger:     logger,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// System & public endpoints
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /.well-known/jwks.json", s.handleJWKS)

	// Auth endpoints
	mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /v1/auth/refresh", s.handleRefresh)
	mux.HandleFunc("POST /v1/auth/logout", s.handleLogout)
	mux.Handle("GET /v1/auth/me", s.requireAuth(http.HandlerFunc(s.handleMe)))

	// Identities endpoints
	mux.Handle("GET /v1/identities", s.requireAuth(http.HandlerFunc(s.handleListIdentities)))
	mux.Handle("POST /v1/identities", s.requireAuth(http.HandlerFunc(s.handleCreateIdentity)))
	mux.Handle("GET /v1/identities/{identity_id}", s.requireAuth(http.HandlerFunc(s.handleGetIdentity)))
	mux.Handle("PUT /v1/identities/{identity_id}/roles", s.requireAuth(http.HandlerFunc(s.handleUpdateRoles)))
	mux.Handle("POST /v1/identities/{identity_id}/deactivate", s.requireAuth(http.HandlerFunc(s.handleDeactivateIdentity)))

	return s.withRequestID(s.withTracing(s.withRequestLogging(s.withRecovery(mux))))
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.readyCheck != nil {
		if err := s.readyCheck(r.Context()); err != nil {
			s.logger.WarnContext(r.Context(), "readiness check failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, errorResponse{
				Code:      "service_unavailable",
				Message:   "dependencies are not ready",
				RequestID: app.CorrelationIDFromContext(r.Context()),
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, s.auth.JWKS())
}
