package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
)

// AdminHandler serves /api/v1/admin/* endpoints for settings, user management, and audit logs.
type AdminHandler struct {
	authSvc        *auth.Service
	userAdminSvc   *auth.UserAdminService
	auditSvc       *auth.AuditService
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewAdminHandler(
	authSvc *auth.Service,
	userAdminSvc *auth.UserAdminService,
	auditSvc *auth.AuditService,
	middleware *AuthMiddleware,
	trustedProxies []netip.Prefix,
) *AdminHandler {
	return &AdminHandler{
		authSvc:        authSvc,
		userAdminSvc:   userAdminSvc,
		auditSvc:       auditSvc,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

// RegisterRoutes mounts Admin endpoints on the business ServeMux.
// Note: audit-logs exposes ONLY GET (strictly append-only in application layer; no PUT/PATCH/DELETE).
func (h *AdminHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/settings", h.middleware.RequireAdmin(http.HandlerFunc(h.handleGetSettings)))
	mux.Handle("PATCH /api/v1/admin/settings", h.middleware.RequireAdmin(http.HandlerFunc(h.handlePatchSettings)))

	mux.Handle("POST /api/v1/admin/users/import", h.middleware.RequireAdmin(http.HandlerFunc(h.handleImportUsers)))
	mux.Handle("GET /api/v1/admin/users", h.middleware.RequireAdmin(http.HandlerFunc(h.handleListUsers)))
	mux.Handle("PATCH /api/v1/admin/users/{user_id}", h.middleware.RequireAdmin(http.HandlerFunc(h.handlePatchUser)))

	mux.Handle("GET /api/v1/admin/audit-logs", h.middleware.RequireAdmin(http.HandlerFunc(h.handleListAuditLogs)))
}

func (h *AdminHandler) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	enabled, err := h.authSvc.GetSelfRegistrationEnabled(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to load settings", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"self_registration_enabled": enabled,
	})
}

func (h *AdminHandler) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	var req struct {
		SelfRegistrationEnabled *bool `json:"self_registration_enabled"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	if req.SelfRegistrationEnabled == nil {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "self_registration_enabled is required", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	if err := h.authSvc.SetSelfRegistrationEnabled(r.Context(), p, *req.SelfRegistrationEnabled, ip); err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to update settings", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"self_registration_enabled": *req.SelfRegistrationEnabled,
	})
}

func (h *AdminHandler) handleImportUsers(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20)) // 10 MiB safety cap
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "failed to read request body", nil)
		return
	}

	var inputs []auth.BatchUserInput
	format := "json"
	if ct == "text/csv" || ct == "application/csv" {
		format = "csv"
		inputs, err = parseUsersCSV(body)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
			return
		}
	} else {
		inputs, err = parseUsersJSON(body)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
			return
		}
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	created, err := h.userAdminSvc.BatchImport(r.Context(), p, inputs, format, ip)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidInput), errors.Is(err, auth.ErrWeakPassword):
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		case errors.Is(err, auth.ErrConflict):
			WriteError(w, r, http.StatusConflict, CodeConflict, err.Error(), nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "batch import failed", nil)
		}
		return
	}

	usersResp := make([]userResponse, 0, len(created))
	for _, u := range created {
		usersResp = append(usersResp, toUserResponse(u))
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"imported_count": len(usersResp),
		"users":          usersResp,
	})
}

func parseUsersJSON(body []byte) ([]auth.BatchUserInput, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty JSON body")
	}
	if trimmed[0] == '[' {
		var list []auth.BatchUserInput
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("invalid JSON array: %w", err)
		}
		return list, nil
	}
	var wrapper struct {
		Users []auth.BatchUserInput `json:"users"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	return wrapper.Users, nil
}

func parseUsersCSV(body []byte) ([]auth.BatchUserInput, error) {
	reader := csv.NewReader(bytes.NewReader(body))
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("invalid CSV: %w", err)
	}
	if len(records) < 2 {
		return nil, errors.New("CSV must include a header row and at least one user row")
	}

	colIdx := make(map[string]int, len(records[0]))
	for i, h := range records[0] {
		name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		colIdx[name] = i
	}
	if _, ok := colIdx["username"]; !ok {
		return nil, errors.New("CSV header missing required column: username")
	}
	if _, ok := colIdx["email"]; !ok {
		return nil, errors.New("CSV header missing required column: email")
	}

	getCol := func(row []string, name string) string {
		idx, ok := colIdx[name]
		if !ok || idx < 0 || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	inputs := make([]auth.BatchUserInput, 0, len(records)-1)
	for _, row := range records[1:] {
		if len(row) == 0 {
			continue
		}
		inputs = append(inputs, auth.BatchUserInput{
			Username:         getCol(row, "username"),
			Email:            getCol(row, "email"),
			DisplayName:      getCol(row, "display_name"),
			Password:         getCol(row, "password"),
			GlobalRole:       getCol(row, "global_role"),
			ExternalProvider: getCol(row, "external_provider"),
			ExternalSubject:  getCol(row, "external_subject"),
		})
	}
	return inputs, nil
}

func (h *AdminHandler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var filter store.UserListFilter
	if role := strings.TrimSpace(q.Get("role")); role != "" {
		filter.GlobalRole = strings.ToLower(role)
	}
	if activeRaw := strings.TrimSpace(q.Get("is_active")); activeRaw != "" {
		b, err := strconv.ParseBool(activeRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid is_active query parameter", nil)
			return
		}
		filter.IsActive = &b
	}

	users, err := h.userAdminSvc.ListUsers(r.Context(), filter)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidInput) {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to list users", nil)
		return
	}

	resp := make([]userResponse, 0, len(users))
	for _, u := range users {
		resp = append(resp, toUserResponse(u))
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"users": resp,
	})
}

func (h *AdminHandler) handlePatchUser(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	targetID, err := uuid.Parse(strings.TrimSpace(r.PathValue("user_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid user_id", nil)
		return
	}

	var req auth.UserPatchInput
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	updated, err := h.userAdminSvc.UpdateUser(r.Context(), p, targetID, req, ip)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "user not found", nil)
		case errors.Is(err, auth.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to update user", nil)
		}
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"user": toUserResponse(updated),
	})
}

type auditLogResponse struct {
	ID          string          `json:"id"`
	ActorUserID *string         `json:"actor_user_id,omitempty"`
	ActorType   string          `json:"actor_type"`
	Action      string          `json:"action"`
	TargetType  string          `json:"target_type"`
	TargetID    string          `json:"target_id"`
	Metadata    json.RawMessage `json:"metadata"`
	IPAddress   *string         `json:"ip_address,omitempty"`
	CreatedAt   string          `json:"created_at"`
}

func toAuditLogResponse(rec store.AuditLog) auditLogResponse {
	var actorID *string
	if rec.ActorUserID != nil {
		s := rec.ActorUserID.String()
		actorID = &s
	}
	meta := rec.MetadataJSON
	if len(meta) == 0 {
		meta = []byte("{}")
	}
	return auditLogResponse{
		ID:          rec.ID.String(),
		ActorUserID: actorID,
		ActorType:   rec.ActorType,
		Action:      rec.Action,
		TargetType:  rec.TargetType,
		TargetID:    rec.TargetID,
		Metadata:    json.RawMessage(meta),
		IPAddress:   rec.IPAddress,
		CreatedAt:   rec.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func (h *AdminHandler) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var filter store.AuditQueryFilter

	if fromRaw := strings.TrimSpace(q.Get("from")); fromRaw != "" {
		t, err := time.Parse(time.RFC3339, fromRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid from timestamp (expected RFC3339)", nil)
			return
		}
		filter.From = &t
	}
	if toRaw := strings.TrimSpace(q.Get("to")); toRaw != "" {
		t, err := time.Parse(time.RFC3339, toRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid to timestamp (expected RFC3339)", nil)
			return
		}
		filter.To = &t
	}
	filter.Action = strings.TrimSpace(q.Get("action"))
	filter.TargetType = strings.TrimSpace(q.Get("target_type"))
	filter.TargetID = strings.TrimSpace(q.Get("target_id"))

	if actorRaw := strings.TrimSpace(q.Get("actor_user_id")); actorRaw != "" {
		uid, err := uuid.Parse(actorRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid actor_user_id", nil)
			return
		}
		filter.ActorUserID = &uid
	}
	if limitRaw := strings.TrimSpace(q.Get("limit")); limitRaw != "" {
		lim, err := strconv.Atoi(limitRaw)
		if err != nil || lim <= 0 {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid limit", nil)
			return
		}
		filter.Limit = lim
	}

	logs, err := h.auditSvc.Query(r.Context(), filter)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to query audit logs", nil)
		return
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	switch format {
	case "", "json":
		items := make([]auditLogResponse, 0, len(logs))
		for _, rec := range logs {
			items = append(items, toAuditLogResponse(rec))
		}
		WriteJSON(w, http.StatusOK, map[string]any{
			"audit_logs": items,
		})
	case "ndjson":
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-logs.ndjson"`)
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		for _, rec := range logs {
			_ = enc.Encode(toAuditLogResponse(rec))
		}
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-logs.csv"`)
		w.WriteHeader(http.StatusOK)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "created_at", "actor_user_id", "actor_type", "action", "target_type", "target_id", "ip_address", "metadata_json"})
		for _, rec := range logs {
			actorID := ""
			if rec.ActorUserID != nil {
				actorID = rec.ActorUserID.String()
			}
			ip := ""
			if rec.IPAddress != nil {
				ip = *rec.IPAddress
			}
			_ = cw.Write([]string{
				rec.ID.String(),
				rec.CreatedAt.UTC().Format(time.RFC3339Nano),
				actorID,
				rec.ActorType,
				rec.Action,
				rec.TargetType,
				rec.TargetID,
				ip,
				string(rec.MetadataJSON),
			})
		}
		cw.Flush()
	default:
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "unsupported format (expected json, ndjson, or csv)", nil)
	}
}
