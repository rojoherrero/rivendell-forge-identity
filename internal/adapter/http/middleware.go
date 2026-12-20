package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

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

func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", reqID)
		ctx := app.WithCorrelationID(r.Context(), reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) withRequestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		s.logger.InfoContext(r.Context(), "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", app.CorrelationIDFromContext(r.Context()),
		)
	})
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				reqID := app.CorrelationIDFromContext(r.Context())
				s.logger.ErrorContext(r.Context(), "panic recovered", "panic", rec, "request_id", reqID)
				writeJSON(w, http.StatusInternalServerError, errorResponse{
					Code:      "internal_error",
					Message:   "internal server error",
					RequestID: reqID,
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
