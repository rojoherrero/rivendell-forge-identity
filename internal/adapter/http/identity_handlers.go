package httpadapter

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

func (s *Server) handleListIdentities(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		s.writeDomainError(w, r, domain.ErrUnauthorized)
		return
	}

	filter, err := parseListIdentitiesFilter(r)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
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

func parseListIdentitiesFilter(r *http.Request) (domain.ListIdentitiesFilter, error) {
	q := r.URL.Query()
	var filter domain.ListIdentitiesFilter

	if rawStatus := strings.TrimSpace(q.Get("status")); rawStatus != "" {
		st, err := domain.ParseStatus(rawStatus)
		if err != nil {
			return filter, err
		}
		filter.Status = &st
	}
	if rawRole := strings.TrimSpace(q.Get("role")); rawRole != "" {
		role, err := domain.ParseRole(rawRole)
		if err != nil {
			return filter, err
		}
		filter.Role = &role
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 100 {
			return filter, domain.NewValidationError("limit must be an integer between 1 and 100")
		}
		filter.Limit = limit
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		offset, err := strconv.Atoi(rawOffset)
		if err != nil || offset < 0 {
			return filter, domain.NewValidationError("offset must be an integer greater than or equal to 0")
		}
		filter.Offset = offset
	}
	return filter, nil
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

	targetID, err := parseIdentityID(r)
	if err != nil {
		s.writeDomainError(w, r, err)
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

	targetID, err := parseIdentityID(r)
	if err != nil {
		s.writeDomainError(w, r, err)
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

	targetID, err := parseIdentityID(r)
	if err != nil {
		s.writeDomainError(w, r, err)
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

func parseIdentityID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("identity_id"))
	if err != nil {
		return uuid.Nil, domain.NewValidationError("invalid identity_id UUID")
	}
	return id, nil
}
