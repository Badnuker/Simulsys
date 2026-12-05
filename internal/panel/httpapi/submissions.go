package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/jsonschema"
)

// SubmissionHandler serves open-practice Submission creation, Submission queries,
// and Evaluation + redacted Grade Report query endpoints.
type SubmissionHandler struct {
	submissions *service.SubmissionService
	middleware  *AuthMiddleware
}

func NewSubmissionHandler(submissions *service.SubmissionService, middleware *AuthMiddleware) *SubmissionHandler {
	return &SubmissionHandler{
		submissions: submissions,
		middleware:  middleware,
	}
}

func (h *SubmissionHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/problems/{problem_id}/submissions", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateFreePracticeSubmission)))
	mux.Handle("GET /api/v1/submissions/{submission_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetSubmission)))
	mux.Handle("GET /api/v1/submissions/{submission_id}/evaluations", h.middleware.RequireAuth(http.HandlerFunc(h.handleListSubmissionEvaluations)))
	mux.Handle("POST /api/v1/submissions/{submission_id}/rejudge", h.middleware.RequireAuth(http.HandlerFunc(h.handleRejudgeSubmission)))
	mux.Handle("POST /api/v1/rejudge-batches", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateRejudgeBatch)))
	mux.Handle("GET /api/v1/rejudge-batches/{batch_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetRejudgeBatch)))
	mux.Handle("GET /api/v1/evaluations/{evaluation_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetEvaluation)))
	mux.Handle("GET /api/v1/evaluations/{evaluation_id}/reviews", h.middleware.RequireAuth(http.HandlerFunc(h.handleListReviews)))
	mux.Handle("POST /api/v1/evaluations/{evaluation_id}/reviews", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateReview)))
	mux.Handle("POST /api/v1/evaluations/{evaluation_id}/cancel", h.middleware.RequireAuth(http.HandlerFunc(h.handleCancelEvaluation)))
}

func (h *SubmissionHandler) handleCreateFreePracticeSubmission(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	probID, err := uuid.Parse(strings.TrimSpace(r.PathValue("problem_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid problem_id", nil)
		return
	}

	var req struct {
		ProblemRevisionID *string                    `json:"problem_revision_id"`
		AnswerPayload     *service.AnswerPayload     `json:"answer_payload"`
		SchemaVersion     string                     `json:"schema_version"`
		Content           json.RawMessage            `json:"content"`
		Attachments       []service.AnswerAttachment `json:"attachments"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	var revIDPtr *uuid.UUID
	if req.ProblemRevisionID != nil && strings.TrimSpace(*req.ProblemRevisionID) != "" {
		revID, err := uuid.Parse(strings.TrimSpace(*req.ProblemRevisionID))
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid problem_revision_id", nil)
			return
		}
		revIDPtr = &revID
	}

	var payload service.AnswerPayload
	if req.AnswerPayload != nil {
		payload = *req.AnswerPayload
	} else {
		payload = service.AnswerPayload{
			SchemaVersion: req.SchemaVersion,
			Content:       req.Content,
			Attachments:   req.Attachments,
		}
	}

	res, err := h.submissions.CreateFreePracticeSubmission(r.Context(), p, probID, service.CreateFreePracticeSubmissionInput{
		ProblemRevisionID: revIDPtr,
		AnswerPayload:     payload,
	})
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, res)
}

func (h *SubmissionHandler) handleGetSubmission(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	subID, err := uuid.Parse(strings.TrimSpace(r.PathValue("submission_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid submission_id", nil)
		return
	}
	view, err := h.submissions.GetSubmission(r.Context(), p, subID)
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"submission": view})
}

func (h *SubmissionHandler) handleListSubmissionEvaluations(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	subID, err := uuid.Parse(strings.TrimSpace(r.PathValue("submission_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid submission_id", nil)
		return
	}
	list, err := h.submissions.ListSubmissionEvaluations(r.Context(), p, subID)
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"evaluations": list})
}

func (h *SubmissionHandler) handleGetEvaluation(w http.ResponseWriter, r *http.Request) {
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
	view, err := h.submissions.GetEvaluation(r.Context(), p, evalID)
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"evaluation": view})
}

func (h *SubmissionHandler) handleCancelEvaluation(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	evalID, err := uuid.Parse(r.PathValue("evaluation_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid evaluation_id", nil)
		return
	}
	view, err := h.submissions.CancelEvaluation(r.Context(), p, evalID, ExtractClientIP(r, h.middleware.trustedProxies))
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"evaluation": view})
}

func (h *SubmissionHandler) writeSubmissionError(w http.ResponseWriter, r *http.Request, err error) {
	var jsErr *jsonschema.ValidationError
	if errors.As(err, &jsErr) {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, jsErr.Error(), map[string]any{
			"issues": jsErr.Issues,
		})
		return
	}

	switch {
	case errors.Is(err, service.ErrForbidden):
		WriteError(w, r, http.StatusForbidden, CodeForbidden, "insufficient permissions for this submission", nil)
	case errors.Is(err, service.ErrNotFound):
		WriteError(w, r, http.StatusNotFound, CodeNotFound, "submission, evaluation, or problem not found", nil)
	case errors.Is(err, service.ErrPluginDisabled), errors.Is(err, service.ErrInvalidInput):
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
	case errors.Is(err, blobstore.ErrBlobDeleting):
		w.Header().Set("Retry-After", "1")
		WriteError(w, r, http.StatusConflict, CodeBlobDeletingRetry, err.Error(), nil)
	case errors.Is(err, service.ErrConflict):
		WriteError(w, r, http.StatusConflict, CodeConflict, "submission conflict", nil)
	default:
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "submission operation failed", nil)
	}
}
