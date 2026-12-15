package httpadapter

import (
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
)

// DTOs aligned with openapi/identity-v1.yaml.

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

func toTokenPairResponse(pair domain.TokenPair) tokenPairResponse {
	return tokenPairResponse{
		AccessToken:  pair.AccessToken,
		TokenType:    pair.TokenType,
		ExpiresIn:    pair.ExpiresIn,
		RefreshToken: pair.RefreshToken,
	}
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
