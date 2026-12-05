package httpapi

import (
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/rbac"
)

// NodeHandler serves Admin Judge Node management and read-only capability summary HTTP endpoints.
type NodeHandler struct {
	control        *controlplane.Service
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewNodeHandler(control *controlplane.Service, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *NodeHandler {
	return &NodeHandler{
		control:        control,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

// RegisterRoutes mounts Judge Node management routes on the business ServeMux.
func (h *NodeHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/admin/nodes/enrollment-tokens", h.middleware.RequireAdmin(http.HandlerFunc(h.handleIssueEnrollmentToken)))
	mux.Handle("GET /api/v1/admin/nodes", h.middleware.RequireAdmin(http.HandlerFunc(h.handleListNodes)))
	mux.Handle("POST /api/v1/admin/nodes/{node_id}/drain", h.middleware.RequireAdmin(http.HandlerFunc(h.handleDrainNode)))
	mux.Handle("POST /api/v1/admin/nodes/{node_id}/revoke", h.middleware.RequireAdmin(http.HandlerFunc(h.handleRevokeNode)))
	mux.Handle("GET /api/v1/admin/ops/status", h.middleware.RequireAdmin(http.HandlerFunc(h.handleOpsStatus)))
	mux.Handle("GET /api/v1/capabilities/summary", h.middleware.RequireAuth(
		h.middleware.RequireGlobalRole(rbac.RoleAdmin, rbac.RoleInstructor)(http.HandlerFunc(h.handleCapabilitiesSummary)),
	))
}

func (h *NodeHandler) handleIssueEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	var req struct {
		Note       string `json:"note"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	if req.TTLSeconds < 0 {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "ttl_seconds must be positive", nil)
		return
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	ip := ExtractClientIP(r, h.trustedProxies)
	issued, err := h.control.IssueEnrollmentToken(r.Context(), p, req.Note, ttl, ip)
	if err != nil {
		if errors.Is(err, controlplane.ErrInvalidInput) {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to issue enrollment token", nil)
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"token_id":         issued.Token.ID.String(),
		"enrollment_token": issued.RawToken,
		"note":             issued.Token.Note,
		"expires_at":       issued.Token.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *NodeHandler) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := h.control.ListNodes(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to list judge nodes", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"nodes": nodes,
	})
}

func (h *NodeHandler) handleDrainNode(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	nodeID, err := uuid.Parse(strings.TrimSpace(r.PathValue("node_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid node_id", nil)
		return
	}

	var req struct {
		Draining *bool `json:"draining"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	draining := true
	if req.Draining != nil {
		draining = *req.Draining
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	updated, err := h.control.SetNodeDraining(r.Context(), p, nodeID, draining, ip)
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrNodeNotFound):
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "judge node not found", nil)
		case errors.Is(err, controlplane.ErrNodeRevoked):
			WriteError(w, r, http.StatusConflict, CodeInvalidStateTransition, "cannot change draining state of a revoked judge node", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to update judge node draining state", nil)
		}
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"node": updated,
	})
}

func (h *NodeHandler) handleRevokeNode(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	nodeID, err := uuid.Parse(strings.TrimSpace(r.PathValue("node_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid node_id", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	revoked, err := h.control.RevokeNode(r.Context(), p, nodeID, ip)
	if err != nil {
		if errors.Is(err, controlplane.ErrNodeNotFound) {
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "judge node not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to revoke judge node", nil)
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"node": revoked,
	})
}

func (h *NodeHandler) handleOpsStatus(w http.ResponseWriter, r *http.Request) {
	summary, err := h.control.OpsStatus(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to compute ops status", nil)
		return
	}
	WriteJSON(w, http.StatusOK, summary)
}

func (h *NodeHandler) handleCapabilitiesSummary(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, h.control.CapabilitiesSummary())
}
