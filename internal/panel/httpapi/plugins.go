package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/service"
)

// PluginHandler serves Panel Plugin Manifest management (Admin) and read-only enabled summary (Instructor/Admin).
type PluginHandler struct {
	plugins        *service.PluginService
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewPluginHandler(plugins *service.PluginService, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *PluginHandler {
	return &PluginHandler{
		plugins:        plugins,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

func (h *PluginHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/admin/plugins", h.middleware.RequireAdmin(http.HandlerFunc(h.handleRegister)))
	mux.Handle("PATCH /api/v1/admin/plugins/{plugin_id}/{version}", h.middleware.RequireAdmin(http.HandlerFunc(h.handleSetEnabled)))
	mux.Handle("DELETE /api/v1/admin/plugins/{plugin_id}/{version}", h.middleware.RequireAdmin(http.HandlerFunc(h.handleUninstall)))
	mux.Handle("GET /api/v1/plugins", h.middleware.RequireAuth(
		h.middleware.RequireGlobalRole(rbac.RoleAdmin, rbac.RoleInstructor)(http.HandlerFunc(h.handleList)),
	))
}

func (h *PluginHandler) handleRegister(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	var req struct {
		Manifest json.RawMessage `json:"manifest"`
		Enabled  *bool           `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	view, err := h.plugins.Register(r.Context(), p, req.Manifest, enabled, ip)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		case errors.Is(err, service.ErrConflict):
			WriteError(w, r, http.StatusConflict, CodeConflict, "plugin manifest with this plugin_id and version already exists", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to register plugin manifest", nil)
		}
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"plugin": view,
	})
}

func (h *PluginHandler) handleList(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	if p.Type == auth.PrincipalPersonalAPIToken &&
		!rbac.HasScope(p.TokenScopes, rbac.ScopeAdmin) &&
		!rbac.HasScope(p.TokenScopes, rbac.ScopeProblemsRead) {
		WriteError(w, r, http.StatusForbidden, CodeForbidden, "API token scope does not permit listing plugins", map[string]string{
			"required_scope": rbac.ScopeProblemsRead,
		})
		return
	}

	onlyEnabled := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("enabled")), "true")
	items, err := h.plugins.List(r.Context(), p, onlyEnabled)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to list plugins", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"plugins": items,
	})
}

func (h *PluginHandler) handleSetEnabled(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	pluginID := strings.TrimSpace(r.PathValue("plugin_id"))
	version := strings.TrimSpace(r.PathValue("version"))
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil || req.Enabled == nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body: boolean field 'enabled' is required", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	view, err := h.plugins.SetEnabled(r.Context(), p, pluginID, version, *req.Enabled, ip)
	if err != nil {
		if errors.Is(err, service.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "plugin manifest not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to update plugin enabled state", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"plugin": view,
	})
}

func (h *PluginHandler) handleUninstall(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	pluginID := strings.TrimSpace(r.PathValue("plugin_id"))
	version := strings.TrimSpace(r.PathValue("version"))

	ip := ExtractClientIP(r, h.trustedProxies)
	err := h.plugins.Uninstall(r.Context(), p, pluginID, version, ip)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "plugin manifest not found", nil)
		case errors.Is(err, service.ErrPluginInUse):
			WriteError(w, r, http.StatusConflict, CodeConflict, err.Error(), nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to uninstall plugin manifest", nil)
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"status":    "uninstalled",
		"plugin_id": pluginID,
		"version":   version,
	})
}
