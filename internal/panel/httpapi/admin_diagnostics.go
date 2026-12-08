package httpapi

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

// AdminDiagnosticsHandler serves Admin-only Evaluation Work Unit troubleshooting timeline endpoints.
type AdminDiagnosticsHandler struct {
	submissions *service.SubmissionService
	middleware  *AuthMiddleware
}

// NewAdminDiagnosticsHandler constructs an AdminDiagnosticsHandler.
func NewAdminDiagnosticsHandler(submissions *service.SubmissionService, middleware *AuthMiddleware) *AdminDiagnosticsHandler {
	return &AdminDiagnosticsHandler{
		submissions: submissions,
		middleware:  middleware,
	}
}

// RegisterRoutes mounts Admin diagnostics endpoints on the Panel business ServeMux.
func (h *AdminDiagnosticsHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/evaluations/{evaluation_id}/work-units",
		h.middleware.RequireAdmin(http.HandlerFunc(h.handleListEvaluationWorkUnits)),
	)
}

func (h *AdminDiagnosticsHandler) handleListEvaluationWorkUnits(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	evalID, err := uuid.Parse(strings.TrimSpace(r.PathValue("evaluation_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid evaluation_id", nil)
		return
	}
	view, err := h.submissions.ListEvaluationWorkUnitsAdmin(r.Context(), p, evalID)
	if err != nil {
		writeServiceError(w, r, "evaluation", err)
		return
	}
	WriteJSON(w, http.StatusOK, view)
}
