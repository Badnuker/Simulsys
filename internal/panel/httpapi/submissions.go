package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

// SubmissionHandler serves open-practice Submission creation, Submission queries,
// and Evaluation + redacted Grade Report query endpoints.
type SubmissionHandler struct {
	submissions          *service.SubmissionService
	middleware           *AuthMiddleware
	sseKeepaliveInterval time.Duration
}

func NewSubmissionHandler(submissions *service.SubmissionService, middleware *AuthMiddleware) *SubmissionHandler {
	return &SubmissionHandler{
		submissions: submissions,
		middleware:  middleware,
	}
}

func (h *SubmissionHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/home/practice", h.middleware.RequireAuth(http.HandlerFunc(h.handleRecentPractice)))
	mux.Handle("GET /api/v1/home/feedback", h.middleware.RequireAuth(http.HandlerFunc(h.handleRecentFeedback)))
	mux.Handle("POST /api/v1/problems/{problem_id}/submissions", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateFreePracticeSubmission)))
	mux.Handle("GET /api/v1/submissions", h.middleware.RequireAuth(http.HandlerFunc(h.handleListSubmissions)))
	mux.Handle("GET /api/v1/submissions/{submission_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetSubmission)))
	mux.Handle("GET /api/v1/submissions/{submission_id}/evaluations", h.middleware.RequireAuth(http.HandlerFunc(h.handleListSubmissionEvaluations)))
	mux.Handle("POST /api/v1/submissions/{submission_id}/rejudge", h.middleware.RequireAuth(http.HandlerFunc(h.handleRejudgeSubmission)))
	mux.Handle("POST /api/v1/rejudge-batches", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateRejudgeBatch)))
	mux.Handle("GET /api/v1/rejudge-batches/{batch_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetRejudgeBatch)))
	mux.Handle("GET /api/v1/evaluations/{evaluation_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetEvaluation)))
	mux.Handle("GET /api/v1/evaluations/{evaluation_id}/events", h.middleware.RequireAuth(http.HandlerFunc(h.handleEvaluationEvents)))
	mux.Handle("GET /api/v1/evaluations/{evaluation_id}/reviews", h.middleware.RequireAuth(http.HandlerFunc(h.handleListReviews)))
	mux.Handle("POST /api/v1/evaluations/{evaluation_id}/reviews", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateReview)))
	mux.Handle("POST /api/v1/evaluations/{evaluation_id}/cancel", h.middleware.RequireAuth(http.HandlerFunc(h.handleCancelEvaluation)))
}

func (h *SubmissionHandler) handleRecentFeedback(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	feedback, err := h.submissions.RecentFeedback(r.Context(), actor)
	if err != nil {
		writeServiceError(w, r, "submission", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"feedback": feedback})
}

func (h *SubmissionHandler) handleRecentPractice(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	problems, err := h.submissions.RecentPractice(r.Context(), actor)
	if err != nil {
		writeServiceError(w, r, "submission", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problems": problems})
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
		writeServiceError(w, r, "submission", err)
		return
	}
	WriteJSON(w, http.StatusCreated, res)
}

func (h *SubmissionHandler) handleListSubmissions(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	q := r.URL.Query()
	var in service.ListSubmissionsInput

	if raw := strings.TrimSpace(q.Get("problem_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid problem_id", nil)
			return
		}
		in.ProblemID = &id
	}
	if raw := strings.TrimSpace(q.Get("assessment_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid assessment_id", nil)
			return
		}
		in.AssessmentID = &id
	}
	in.View = q.Get("view")
	in.Status = strings.TrimSpace(q.Get("status"))
	in.Verdict = strings.TrimSpace(q.Get("verdict"))

	after, limit, err := parseCursorPagination(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
		return
	}
	in.After = after
	in.Limit = limit

	submissions, nextCursor, err := h.submissions.ListSubmissions(r.Context(), p, in)
	if err != nil {
		writeServiceError(w, r, "submission", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"submissions": submissions,
		"next_cursor": nextCursor,
	})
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
		writeServiceError(w, r, "submission", err)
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
		writeServiceError(w, r, "submission", err)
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
		writeServiceError(w, r, "submission", err)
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
		writeServiceError(w, r, "submission", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"evaluation": view})
}
