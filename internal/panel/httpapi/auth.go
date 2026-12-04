package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
)

const (
	SessionCookieName = "simulsys_session"
	CSRFCookieName    = "simulsys_csrf"
	CSRFHeaderName    = "X-CSRF-Token"

	NodeCredentialPrefix = "sim_node_"
	PATPrefix            = "sim_pat_"
)

// AuthMiddleware enforces principal isolation, HumanSession Cookie authentication + CSRF checks,
// and delegates PersonalAPIToken authentication to an optional TokenAuthenticator seam.
type AuthMiddleware struct {
	authSvc        *auth.Service
	tokenAuth      auth.TokenAuthenticator
	trustedProxies []netip.Prefix
}

func NewAuthMiddleware(authSvc *auth.Service, tokenAuth auth.TokenAuthenticator, trustedProxies []netip.Prefix) *AuthMiddleware {
	return &AuthMiddleware{
		authSvc:        authSvc,
		tokenAuth:      tokenAuth,
		trustedProxies: trustedProxies,
	}
}

// RequireAuth wraps an http.Handler requiring an authenticated human principal (HumanSession or PAT).
func (m *AuthMiddleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := m.authenticateRequest(w, r)
		if !ok {
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.ContextWithPrincipal(r.Context(), p)))
	})
}

func (m *AuthMiddleware) authenticateRequest(w http.ResponseWriter, r *http.Request) (*auth.Principal, bool) {
	// 1. Check Authorization: Bearer header first (PAT or forbidden Node Credential).
	if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
		rawToken, ok := parseBearer(authHeader)
		if !ok {
			WriteError(w, r, http.StatusUnauthorized, CodeTokenInvalid, "invalid authorization header", nil)
			return nil, false
		}
		// Hard Principal Isolation (ADR-0007): Node Credential MUST NEVER access /api/v1/*.
		if strings.HasPrefix(rawToken, NodeCredentialPrefix) {
			WriteError(w, r, http.StatusUnauthorized, CodePrincipalIsolation, "node credentials are not permitted on human API endpoints", nil)
			return nil, false
		}
		if m.tokenAuth != nil {
			p, err := m.tokenAuth.AuthenticatePAT(r.Context(), rawToken)
			if err != nil {
				if errors.Is(err, auth.ErrAccountDisabled) {
					WriteError(w, r, http.StatusForbidden, CodeAccountDisabled, "user account is disabled", nil)
					return nil, false
				}
				WriteError(w, r, http.StatusUnauthorized, CodeTokenInvalid, "invalid or expired API token", nil)
				return nil, false
			}
			return p, true
		}
		WriteError(w, r, http.StatusUnauthorized, CodeTokenInvalid, "unsupported bearer token", nil)
		return nil, false
	}

	// 2. Otherwise authenticate via HumanSession Cookie.
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return nil, false
	}

	principal, err := m.authSvc.AuthenticateSession(r.Context(), cookie.Value)
	if err != nil {
		if errors.Is(err, auth.ErrAccountDisabled) {
			WriteError(w, r, http.StatusForbidden, CodeAccountDisabled, "user account is disabled", nil)
			return nil, false
		}
		if errors.Is(err, auth.ErrSessionInvalid) {
			WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "invalid or expired session", nil)
			return nil, false
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "authentication check failed", nil)
		return nil, false
	}

	// 3. Enforce CSRF header on all state-changing methods for HumanSession Cookie auth.
	if isMutatingMethod(r.Method) {
		csrfHeader := r.Header.Get(CSRFHeaderName)
		if csrfHeader == "" || subtle.ConstantTimeCompare([]byte(csrfHeader), []byte(principal.CSRFToken)) != 1 {
			WriteError(w, r, http.StatusForbidden, CodeCSRFInvalid, "missing or invalid CSRF token", nil)
			return nil, false
		}
	}

	return principal, true
}

func parseBearer(header string) (string, bool) {
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// AuthHandler serves /api/v1/auth/* endpoints.
type AuthHandler struct {
	authSvc        *auth.Service
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewAuthHandler(authSvc *auth.Service, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *AuthHandler {
	return &AuthHandler{
		authSvc:        authSvc,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

// RegisterRoutes mounts the auth endpoints on the business ServeMux.
func (h *AuthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login", h.handleLogin)
	mux.Handle("POST /api/v1/auth/logout", h.middleware.RequireAuth(http.HandlerFunc(h.handleLogout)))
	mux.Handle("GET /api/v1/auth/me", h.middleware.RequireAuth(http.HandlerFunc(h.handleMe)))
	mux.Handle("POST /api/v1/auth/change-password", h.middleware.RequireAuth(http.HandlerFunc(h.handleChangePassword)))
}

type userResponse struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	GlobalRole  string `json:"global_role"`
	IsActive    bool   `json:"is_active"`
}

func toUserResponse(u store.User) userResponse {
	return userResponse{
		ID:          u.ID.String(),
		Username:    u.Username,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		GlobalRole:  u.GlobalRole,
		IsActive:    u.IsActive,
	}
}

func (h *AuthHandler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	res, err := h.authSvc.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidCredentials):
			WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "invalid username or password", nil)
		case errors.Is(err, auth.ErrAccountDisabled):
			WriteError(w, r, http.StatusForbidden, CodeAccountDisabled, "user account is disabled", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "login failed", nil)
		}
		return
	}

	secure := IsSecureRequest(r, h.trustedProxies)
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    res.RawToken,
		Path:     "/",
		Expires:  res.ExpiresAt,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    res.CSRFToken,
		Path:     "/",
		Expires:  res.ExpiresAt,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})

	WriteJSON(w, http.StatusOK, map[string]any{
		"user":       toUserResponse(res.User),
		"csrf_token": res.CSRFToken,
		"expires_at": res.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *AuthHandler) handleMe(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	resp := map[string]any{
		"user":           toUserResponse(p.User),
		"principal_type": string(p.Type),
	}
	if p.Type == auth.PrincipalHumanSession {
		resp["csrf_token"] = p.CSRFToken
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *AuthHandler) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	if p.Type != auth.PrincipalHumanSession {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "logout requires a HumanSession", nil)
		return
	}

	if err := h.authSvc.Logout(r.Context(), p.SessionID, p.TokenHash); err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "logout failed", nil)
		return
	}

	secure := IsSecureRequest(r, h.trustedProxies)
	clearAuthCookies(w, secure)
	WriteJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (h *AuthHandler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	err := h.authSvc.ChangePassword(r.Context(), p.User.ID, req.CurrentPassword, req.NewPassword)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidCredentials):
			WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "current password is incorrect", nil)
		case errors.Is(err, auth.ErrWeakPassword):
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		case errors.Is(err, auth.ErrAccountDisabled):
			WriteError(w, r, http.StatusForbidden, CodeAccountDisabled, "user account is disabled", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "change password failed", nil)
		}
		return
	}

	secure := IsSecureRequest(r, h.trustedProxies)
	clearAuthCookies(w, secure)
	WriteJSON(w, http.StatusOK, map[string]string{"status": "password_changed"})
}

func clearAuthCookies(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// IsSecureRequest determines whether cookies should set the Secure attribute.
// It trusts X-Forwarded-Proto: https ONLY when the direct peer IP matches TRUSTED_PROXIES.
func IsSecureRequest(r *http.Request, trustedProxies []netip.Prefix) bool {
	if r.TLS != nil {
		return true
	}
	if len(trustedProxies) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	trusted := false
	for _, prefix := range trustedProxies {
		if prefix.Contains(addr) {
			trusted = true
			break
		}
	}
	if !trusted {
		return false
	}
	xfp := r.Header.Get("X-Forwarded-Proto")
	if xfp == "" {
		return false
	}
	first := strings.TrimSpace(strings.Split(xfp, ",")[0])
	return strings.EqualFold(first, "https")
}
