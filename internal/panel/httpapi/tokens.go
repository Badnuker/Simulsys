package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
)

// TokenHandler serves /api/v1/tokens endpoints for Personal API Token (PAT) lifecycle management.
type TokenHandler struct {
	patSvc     *auth.PATService
	middleware *AuthMiddleware
	clk        clock.Clock
}

func NewTokenHandler(patSvc *auth.PATService, middleware *AuthMiddleware, clk clock.Clock) *TokenHandler {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &TokenHandler{
		patSvc:     patSvc,
		middleware: middleware,
		clk:        clk,
	}
}

// RegisterRoutes mounts PAT endpoints on the business ServeMux.
// Creating and revoking PATs requires a HumanSession so a leaked PAT cannot mint broader tokens.
func (h *TokenHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/tokens", h.middleware.RequireHumanSession(http.HandlerFunc(h.handleCreateToken)))
	mux.Handle("GET /api/v1/tokens", h.middleware.RequireAuth(http.HandlerFunc(h.handleListTokens)))
	mux.Handle("DELETE /api/v1/tokens/{token_id}", h.middleware.RequireHumanSession(http.HandlerFunc(h.handleRevokeToken)))
}

type apiTokenResponse struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	TokenPrefix string   `json:"token_prefix"`
	Scopes      []string `json:"scopes"`
	ExpiresAt   string   `json:"expires_at"`
	LastUsedAt  *string  `json:"last_used_at,omitempty"`
	RevokedAt   *string  `json:"revoked_at,omitempty"`
	CreatedAt   string   `json:"created_at"`
}

func toAPITokenResponse(tok store.APIToken) apiTokenResponse {
	var lastUsed, revoked *string
	if tok.LastUsedAt != nil {
		s := tok.LastUsedAt.UTC().Format(time.RFC3339)
		lastUsed = &s
	}
	if tok.RevokedAt != nil {
		s := tok.RevokedAt.UTC().Format(time.RFC3339)
		revoked = &s
	}
	return apiTokenResponse{
		ID:          tok.ID.String(),
		Name:        tok.Name,
		TokenPrefix: tok.TokenPrefix,
		Scopes:      tok.Scopes,
		ExpiresAt:   tok.ExpiresAt.UTC().Format(time.RFC3339),
		LastUsedAt:  lastUsed,
		RevokedAt:   revoked,
		CreatedAt:   tok.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (h *TokenHandler) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	var req struct {
		Name             string   `json:"name"`
		Scopes           []string `json:"scopes"`
		ExpiresAt        string   `json:"expires_at"`
		ExpiresInSeconds int64    `json:"expires_in_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	var expiresAt time.Time
	switch {
	case strings.TrimSpace(req.ExpiresAt) != "":
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid expires_at (expected RFC3339)", nil)
			return
		}
		expiresAt = parsed.UTC()
	case req.ExpiresInSeconds > 0:
		expiresAt = h.clk.Now().UTC().Add(time.Duration(req.ExpiresInSeconds) * time.Second)
	default:
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "expires_at or positive expires_in_seconds is required", nil)
		return
	}

	res, err := h.patSvc.Create(r.Context(), p.User.ID, req.Name, req.Scopes, expiresAt)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidInput) {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to create API token", nil)
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"token":     res.RawToken,
		"api_token": toAPITokenResponse(res.Token),
	})
}

func (h *TokenHandler) handleListTokens(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	tokens, err := h.patSvc.List(r.Context(), p.User.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to list API tokens", nil)
		return
	}

	resp := make([]apiTokenResponse, 0, len(tokens))
	for _, tok := range tokens {
		resp = append(resp, toAPITokenResponse(tok))
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"api_tokens": resp,
	})
}

func (h *TokenHandler) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	tokenID, err := uuid.Parse(strings.TrimSpace(r.PathValue("token_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid token_id", nil)
		return
	}

	if err := h.patSvc.Revoke(r.Context(), p.User.ID, tokenID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "API token not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to revoke API token", nil)
		return
	}

	WriteJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}
