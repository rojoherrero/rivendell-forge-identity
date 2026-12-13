package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

type ReadinessCheck func(ctx context.Context) error

type Server struct {
	auth       *app.AuthService
	identities *app.IdentityService
	readyCheck ReadinessCheck
	logger     *slog.Logger
}

func NewServer(auth *app.AuthService, identities *app.IdentityService, readyCheck ReadinessCheck, logger *slog.Logger) *Server {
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

	return s.withRequestLogging(s.withRecovery(mux))
}

// --- DTOs (aligned with openapi/identity-v1.yaml) ---

type identityResponse struct {
	ID            string     `json:"id"`
	Email         string     `json:"email"`
	DisplayName   string     `json:"display_name"`
	Roles         []string   `json:"roles"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	DeactivatedAt *time.Time `json:"deactivated_at"`
}

func toIdentityResponse(id domain.Identity) identityResponse {
	roles := make([]string, len(id.Roles))
	for i, r := range id.Roles {
		roles[i] = string(r)
	}
	return identityResponse{
		ID:            id.ID.String(),
		Email:         id.Email,
		DisplayName:   id.DisplayName,
		Roles:         roles,
		Status:        string(id.Status),
		CreatedAt:     id.CreatedAt.UTC(),
		UpdatedAt:     id.UpdatedAt.UTC(),
		DeactivatedAt: id.DeactivatedAt,
	}
}

type identityListResponse struct {
	Items []identityResponse `json:"items"`
	Total int64              `json:"total"`
}

type tokenPairResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

type errorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type createIdentityRequest struct {
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Password    string   `json:"password"`
	Roles       []string `json:"roles"`
}

type updateRolesRequest struct {
	Roles []string `json:"roles"`
}

type deactivateIdentityRequest struct {
	Reason string `json:"reason"`
}

// --- Handlers ---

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

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	pair, err := s.auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenPairResponse{
		AccessToken:  pair.AccessToken,
		TokenType:    pair.TokenType,
		ExpiresIn:    pair.ExpiresIn,
		RefreshToken: pair.RefreshToken,
	})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	pair, err := s.auth.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenPairResponse{
		AccessToken:  pair.AccessToken,
		TokenType:    pair.TokenType,
		ExpiresIn:    pair.ExpiresIn,
		RefreshToken: pair.RefreshToken,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	if err := s.auth.Logout(r.Context(), req.RefreshToken); err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}
	identity, err := s.auth.GetMe(r.Context(), claims)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIdentityResponse(identity))
}

func (s *Server) handleListIdentities(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	q := r.URL.Query()
	var filter domain.ListIdentitiesFilter

	if rawStatus := strings.TrimSpace(q.Get("status")); rawStatus != "" {
		st, err := domain.ParseStatus(rawStatus)
		if err != nil {
			s.writeDomainError(w, r, err)
			return
		}
		filter.Status = &st
	}
	if rawRole := strings.TrimSpace(q.Get("role")); rawRole != "" {
		role, err := domain.ParseRole(rawRole)
		if err != nil {
			s.writeDomainError(w, r, err)
			return
		}
		filter.Role = &role
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 100 {
			s.writeDomainError(w, r, domain.NewValidationError("limit must be an integer between 1 and 100"))
			return
		}
		filter.Limit = limit
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		offset, err := strconv.Atoi(rawOffset)
		if err != nil || offset < 0 {
			s.writeDomainError(w, r, domain.NewValidationError("offset must be an integer greater than or equal to 0"))
			return
		}
		filter.Offset = offset
	}

	page, err := s.identities.ListIdentities(r.Context(), claims, filter)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	items := make([]identityResponse, len(page.Items))
	for i, id := range page.Items {
		items[i] = toIdentityResponse(id)
	}
	writeJSON(w, http.StatusOK, identityListResponse{
		Items: items,
		Total: page.Total,
	})
}

func (s *Server) handleCreateIdentity(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	var req createIdentityRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	created, err := s.identities.CreateIdentity(r.Context(), claims, app.CreateIdentityInput{
		Email:       req.Email,
		DisplayName: req.DisplayName,
		Password:    req.Password,
		Roles:       req.Roles,
	})
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toIdentityResponse(created))
}

func (s *Server) handleGetIdentity(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	targetID, err := uuid.Parse(r.PathValue("identity_id"))
	if err != nil {
		s.writeDomainError(w, r, domain.NewValidationError("invalid identity_id UUID"))
		return
	}

	identity, err := s.identities.GetIdentity(r.Context(), claims, targetID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIdentityResponse(identity))
}

func (s *Server) handleUpdateRoles(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	targetID, err := uuid.Parse(r.PathValue("identity_id"))
	if err != nil {
		s.writeDomainError(w, r, domain.NewValidationError("invalid identity_id UUID"))
		return
	}

	var req updateRolesRequest
	if err := decodeJSON(w, r, &req, false); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	updated, err := s.identities.UpdateRoles(r.Context(), claims, targetID, req.Roles)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIdentityResponse(updated))
}

func (s *Server) handleDeactivateIdentity(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	targetID, err := uuid.Parse(r.PathValue("identity_id"))
	if err != nil {
		s.writeDomainError(w, r, domain.NewValidationError("invalid identity_id UUID"))
		return
	}

	var req deactivateIdentityRequest
	if err := decodeJSON(w, r, &req, true); err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	updated, err := s.identities.DeactivateIdentity(r.Context(), claims, targetID, req.Reason)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIdentityResponse(updated))
}

// --- Middleware & helpers ---

type claimsContextKey struct{}

func claimsFromContext(ctx context.Context) (domain.Claims, bool) {
	c, ok := ctx.Value(claimsContextKey{}).(domain.Claims)
	return c, ok
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authz := r.Header.Get("Authorization")
		if !strings.HasPrefix(authz, "Bearer ") {
			s.writeDomainError(w, r, domain.ErrUnauthorized)
			return
		}
		rawToken := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if rawToken == "" {
			s.writeDomainError(w, r, domain.ErrUnauthorized)
			return
		}
		claims, err := s.auth.VerifyAccessToken(rawToken)
		if err != nil {
			s.writeDomainError(w, r, domain.ErrUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), claimsContextKey{}, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) withRequestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", reqID)
		ctx := app.WithCorrelationID(r.Context(), reqID)

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r.WithContext(ctx))

		s.logger.InfoContext(ctx, "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", reqID,
		)
	})
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.ErrorContext(r.Context(), "panic recovered", "panic", rec, "request_id", app.CorrelationIDFromContext(r.Context()))
				writeJSON(w, http.StatusInternalServerError, errorResponse{
					Code:      "internal_error",
					Message:   "internal server error",
					RequestID: app.CorrelationIDFromContext(r.Context()),
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return domain.NewValidationError("invalid JSON request body")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return domain.NewValidationError("request body must contain a single JSON object")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) writeDomainError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := app.CorrelationIDFromContext(r.Context())
	switch {
	case errors.Is(err, domain.ErrValidation):
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Code:      "bad_request",
			Message:   err.Error(),
			RequestID: reqID,
		})
	case errors.Is(err, domain.ErrUnauthorized):
		writeJSON(w, http.StatusUnauthorized, errorResponse{
			Code:      "unauthorized",
			Message:   "authentication required or credentials invalid",
			RequestID: reqID,
		})
	case errors.Is(err, domain.ErrForbidden):
		writeJSON(w, http.StatusForbidden, errorResponse{
			Code:      "forbidden",
			Message:   "insufficient permissions",
			RequestID: reqID,
		})
	case errors.Is(err, domain.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{
			Code:      "not_found",
			Message:   "resource not found",
			RequestID: reqID,
		})
	case errors.Is(err, domain.ErrLastSteward):
		writeJSON(w, http.StatusConflict, errorResponse{
			Code:      "conflict",
			Message:   "cannot remove or deactivate the last active steward",
			RequestID: reqID,
		})
	case errors.Is(err, domain.ErrConflict):
		writeJSON(w, http.StatusConflict, errorResponse{
			Code:      "conflict",
			Message:   "resource conflict",
			RequestID: reqID,
		})
	default:
		s.logger.ErrorContext(r.Context(), "internal error", "error", err, "request_id", reqID)
		writeJSON(w, http.StatusInternalServerError, errorResponse{
			Code:      "internal_error",
			Message:   "internal server error",
			RequestID: reqID,
		})
	}
}
