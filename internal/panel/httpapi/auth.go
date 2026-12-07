package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

const (
	SessionCookieName = "simulsys_session"
	CSRFCookieName    = "simulsys_csrf"
	CSRFHeaderName    = "X-CSRF-Token"

	NodeCredentialPrefix = "sim_node_"
	PATPrefix            = "sim_pat_"
	DataTokenPrefix      = "sim_data_"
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

// RequireGlobalRole enforces that the authenticated principal holds one of the allowed global roles.
// Must be layered inside RequireAuth (or will authenticate if not yet present in context).
func (m *AuthMiddleware) RequireGlobalRole(roles ...string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		allowed[role] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFromContext(r.Context())
			if !ok {
				p, ok = m.authenticateRequest(w, r)
				if !ok {
					return
				}
				r = r.WithContext(auth.ContextWithPrincipal(r.Context(), p))
			}
			if _, ok := allowed[p.User.GlobalRole]; !ok {
				WriteError(w, r, http.StatusForbidden, CodeForbidden, "insufficient global role permissions", nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireScope enforces coarse PAT scope narrowing when the request is authenticated via PersonalAPIToken.
// HumanSession principals pass through without PAT scope narrowing.
func (m *AuthMiddleware) RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFromContext(r.Context())
			if !ok {
				p, ok = m.authenticateRequest(w, r)
				if !ok {
					return
				}
				r = r.WithContext(auth.ContextWithPrincipal(r.Context(), p))
			}
			if !p.AllowsScope(scope) {
				WriteError(w, r, http.StatusForbidden, CodeForbidden, "API token scope does not permit this operation", map[string]string{
					"required_scope": scope,
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAdmin enforces authenticated Admin global role plus the "admin" PAT scope when using a PAT.
func (m *AuthMiddleware) RequireAdmin(next http.Handler) http.Handler {
	return m.RequireAuth(
		m.RequireGlobalRole(rbac.RoleAdmin)(
			m.RequireScope(rbac.ScopeAdmin)(next),
		),
	)
}

// RequireHumanSession enforces that the caller authenticated via a HumanSession cookie (not a PAT).
func (m *AuthMiddleware) RequireHumanSession(next http.Handler) http.Handler {
	return m.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFromContext(r.Context())
		if !ok || p.Type != auth.PrincipalHumanSession {
			WriteError(w, r, http.StatusForbidden, CodeForbidden, "HumanSession authentication is required for this endpoint", nil)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// AuthenticateHuman authenticates a HumanSession Cookie (+ CSRF on mutating methods) or PersonalAPIToken,
// writing the standard error envelope and returning false on failure.
func (m *AuthMiddleware) AuthenticateHuman(w http.ResponseWriter, r *http.Request) (*auth.Principal, bool) {
	return m.authenticateRequest(w, r)
}

func (m *AuthMiddleware) authenticateRequest(w http.ResponseWriter, r *http.Request) (*auth.Principal, bool) {
	// 1. Check Authorization: Bearer header first (PAT or forbidden Node Credential).
	if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
		rawToken, ok := parseBearer(authHeader)
		if !ok {
			WriteError(w, r, http.StatusUnauthorized, CodeTokenInvalid, "invalid authorization header", nil)
			return nil, false
		}
		// Hard Principal Isolation (ADR-0007): Node Credentials and scoped data tokens MUST NEVER access human API endpoints.
		if strings.HasPrefix(rawToken, NodeCredentialPrefix) {
			WriteError(w, r, http.StatusUnauthorized, CodePrincipalIsolation, "node credentials are not permitted on human API endpoints", nil)
			return nil, false
		}
		if strings.HasPrefix(rawToken, DataTokenPrefix) {
			WriteError(w, r, http.StatusUnauthorized, CodePrincipalIsolation, "scoped data tokens are not permitted on human API endpoints", nil)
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
	// Hard Principal Isolation (ADR-0007): reject Node Credentials, PATs, or data tokens smuggled into session cookies.
	if strings.HasPrefix(cookie.Value, NodeCredentialPrefix) || strings.HasPrefix(cookie.Value, PATPrefix) || strings.HasPrefix(cookie.Value, DataTokenPrefix) {
		WriteError(w, r, http.StatusUnauthorized, CodePrincipalIsolation, "non-session credentials are not permitted in HumanSession cookie", nil)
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
	rateLimiter    auth.RateLimiter
	trustedProxies []netip.Prefix
}

func NewAuthHandler(authSvc *auth.Service, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *AuthHandler {
	return &AuthHandler{
		authSvc:        authSvc,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

// SetRateLimiter attaches a RateLimiter (interface-isolated per ADR-0009) to protect login.
func (h *AuthHandler) SetRateLimiter(rl auth.RateLimiter) {
	h.rateLimiter = rl
}

// RegisterRoutes mounts the auth endpoints on the business ServeMux.
func (h *AuthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/config", h.handleAuthConfig)
	mux.HandleFunc("POST /api/v1/auth/login", h.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/register", h.handleRegister)
	mux.Handle("POST /api/v1/auth/logout", h.middleware.RequireAuth(http.HandlerFunc(h.handleLogout)))
	mux.Handle("GET /api/v1/auth/me", h.middleware.RequireAuth(http.HandlerFunc(h.handleMe)))
	mux.Handle("POST /api/v1/auth/change-password", h.middleware.RequireAuth(http.HandlerFunc(h.handleChangePassword)))
}

func (h *AuthHandler) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	enabled, err := h.authSvc.GetSelfRegistrationEnabled(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to load auth config", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]bool{
		"self_registration_enabled": enabled,
	})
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
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	rateKey := "login:" + ExtractClientIP(r, h.trustedProxies) + ":" + strings.ToLower(strings.TrimSpace(req.Username))
	if h.rateLimiter != nil {
		allowed, retryAfter, err := h.rateLimiter.Allow(r.Context(), rateKey)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "rate limit check failed", nil)
			return
		}
		if !allowed {
			secs := int(math.Ceil(retryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			WriteError(w, r, http.StatusTooManyRequests, CodeRateLimited, "too many login attempts, please retry later", map[string]any{
				"retry_after_seconds": secs,
			})
			return
		}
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

	if resetter, ok := h.rateLimiter.(auth.RateLimiterResetter); ok {
		resetter.Reset(rateKey)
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

func (h *AuthHandler) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string          `json:"username"`
		Email       string          `json:"email"`
		DisplayName string          `json:"display_name"`
		Password    string          `json:"password"`
		// Explicitly accepted and ignored so self-registration always forces the student role.
		IgnoredGlobalRole json.RawMessage `json:"global_role"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	user, err := h.authSvc.Register(r.Context(), req.Username, req.Email, req.DisplayName, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrSelfRegistrationDisabled):
			WriteError(w, r, http.StatusForbidden, CodeSelfRegistrationDisabled, "self-registration is disabled", nil)
		case errors.Is(err, auth.ErrWeakPassword), errors.Is(err, auth.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		case errors.Is(err, auth.ErrConflict):
			WriteError(w, r, http.StatusConflict, CodeConflict, "username or email already exists", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "registration failed", nil)
		}
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"user": toUserResponse(user),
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
	if p.Type == auth.PrincipalPersonalAPIToken {
		resp["scopes"] = p.TokenScopes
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
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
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

// ExtractClientIP extracts the caller IP, trusting X-Forwarded-For only from TRUSTED_PROXIES.
func ExtractClientIP(r *http.Request, trustedProxies []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.Unmap()
	for _, prefix := range trustedProxies {
		if prefix.Contains(addr) {
			if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
				first := strings.TrimSpace(strings.Split(xff, ",")[0])
				if first != "" {
					return first
				}
			}
			break
		}
	}
	return addr.String()
}
