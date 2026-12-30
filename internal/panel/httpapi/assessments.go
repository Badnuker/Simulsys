package httpapi

import (
	"net/http"
	"net/netip"

	"github.com/google/uuid"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

type AssessmentHandler struct {
	assessments    *service.AssessmentService
	submissions    *service.SubmissionService
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewAssessmentHandler(assessments *service.AssessmentService, submissions *service.SubmissionService, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *AssessmentHandler {
	return &AssessmentHandler{
		assessments:    assessments,
		submissions:    submissions,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

func (h *AssessmentHandler) RegisterRoutes(mux *http.ServeMux) {
	register := func(route string, status int, item bool, run assessmentOperation) {
		mux.Handle(route, h.middleware.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actor, _ := auth.PrincipalFromContext(r.Context())
			var id, itemID uuid.UUID
			var err error
			if raw := r.PathValue("assessment_id"); raw != "" {
				id, err = uuid.Parse(raw)
			}
			if err == nil && item {
				itemID, err = uuid.Parse(r.PathValue("item_id"))
			}
			if err != nil {
				writeServiceError(w, r, "assessment", service.ErrInvalidInput)
				return
			}
			result, err := run(w, r, actor, id, itemID)
			if err != nil {
				writeServiceError(w, r, "assessment", err)
				return
			}
			if status == http.StatusNoContent {
				w.WriteHeader(status)
				return
			}
			WriteJSON(w, status, result)
		})))
	}
	register("POST /api/v1/assessments", http.StatusCreated, false, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		var in service.CreateAssessmentInput
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		a, err := h.assessments.Create(r.Context(), p, in)
		return map[string]any{"assessment": a}, err
	})
	register("GET /api/v1/assessments", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		after, limit, err := parseCursorPagination(r)
		if err != nil {
			return nil, service.ErrInvalidInput
		}
		in := service.ListAssessmentsInput{View: r.URL.Query().Get("view"), After: after, Limit: limit}
		list, next, err := h.assessments.List(r.Context(), p, in)
		return map[string]any{"assessments": list, "next_cursor": next}, err
	})
	register("GET /api/v1/home/assessments", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		pending, err := h.assessments.Pending(r.Context(), p)
		return map[string]any{"assessments": pending}, err
	})
	register("GET /api/v1/home/teaching", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		assessments, err := h.assessments.Teaching(r.Context(), p)
		return map[string]any{"assessments": assessments}, err
	})
	register("GET /api/v1/home/management", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		assessments, err := h.assessments.RecentManagement(r.Context(), p)
		return map[string]any{"assessments": assessments}, err
	})
	register("GET /api/v1/assessments/collaboration", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, _, _ uuid.UUID) (any, error) {
		return h.assessments.Collaboration(r.Context(), p)
	})
	register("GET /api/v1/assessments/{assessment_id}", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		return h.assessments.Get(r.Context(), p, id)
	})
	register("PATCH /api/v1/assessments/{assessment_id}", http.StatusOK, false, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		var in service.UpdateAssessmentInput
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		a, err := h.assessments.Update(r.Context(), p, id, in)
		return map[string]any{"assessment": a}, err
	})
	register("POST /api/v1/assessments/{assessment_id}/close", http.StatusNoContent, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		return nil, h.assessments.Close(r.Context(), p, id)
	})
	register("GET /api/v1/assessments/{assessment_id}/members", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		members, err := h.assessments.Members(r.Context(), p, id)
		return map[string]any{"members": members}, err
	})
	register("POST /api/v1/assessments/{assessment_id}/members", http.StatusCreated, false, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		var in struct {
			User uuid.UUID `json:"user_id"`
			Role string    `json:"role"`
		}
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		return map[string]any{"member": in}, h.assessments.SetMember(r.Context(), p, id, in.User, in.Role, true, ExtractClientIP(r, h.trustedProxies))
	})
	register("DELETE /api/v1/assessments/{assessment_id}/members/{user_id}", http.StatusNoContent, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		user, err := uuid.Parse(r.PathValue("user_id"))
		if err != nil {
			return nil, service.ErrInvalidInput
		}
		return nil, h.assessments.SetMember(r.Context(), p, id, user, r.URL.Query().Get("role"), false, ExtractClientIP(r, h.trustedProxies))
	})
	register("POST /api/v1/assessments/{assessment_id}/items", http.StatusCreated, false, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		var in service.AddAssessmentItemInput
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		item, err := h.assessments.AddItem(r.Context(), p, id, in)
		return map[string]any{"item": item}, err
	})
	register("PATCH /api/v1/assessments/{assessment_id}/items/{item_id}", http.StatusOK, true, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, itemID uuid.UUID) (any, error) {
		var in service.UpdateAssessmentItemInput
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		item, err := h.assessments.UpdateItem(r.Context(), p, id, itemID, in)
		return map[string]any{"item": item}, err
	})
	register("GET /api/v1/assessments/{assessment_id}/items/{item_id}/revision", http.StatusOK, true, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, item uuid.UUID) (any, error) {
		solve, err := solveView(r)
		if err != nil {
			return nil, err
		}
		rev, err := h.assessments.ItemRevision(r.Context(), p, id, item, solve)
		return map[string]any{"revision": rev}, err
	})
	register("POST /api/v1/assessments/{assessment_id}/join", http.StatusOK, false, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		var in struct {
			InviteCode string `json:"invite_code"`
		}
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		return map[string]bool{"joined": true}, h.assessments.Join(r.Context(), p, id, in.InviteCode)
	})
	register("GET /api/v1/assessments/{assessment_id}/progress", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		return h.assessments.MyProgress(r.Context(), p, id)
	})
	register("POST /api/v1/assessments/{assessment_id}/attempts", http.StatusCreated, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		attempt, err := h.assessments.Start(r.Context(), p, id)
		return map[string]any{"attempt": attempt}, err
	})
	register("POST /api/v1/assessments/{assessment_id}/items/{item_id}/submissions", http.StatusCreated, true, func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id, item uuid.UUID) (any, error) {
		var in struct {
			service.AnswerPayload
			Payload   *service.AnswerPayload `json:"answer_payload"`
			AttemptID *uuid.UUID             `json:"assessment_attempt_id"`
		}
		if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &in); err != nil {
			return nil, service.ErrInvalidInput
		}
		if in.Payload != nil {
			in.AnswerPayload = *in.Payload
		}
		return h.submissions.CreateAssessmentSubmission(r.Context(), p, id, item, in.AttemptID, in.AnswerPayload)
	})
	register("GET /api/v1/assessments/{assessment_id}/submissions", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		var after *uuid.UUID
		if raw := r.URL.Query().Get("after"); raw != "" {
			cursor, err := uuid.Parse(raw)
			if err != nil {
				return nil, service.ErrInvalidInput
			}
			after = &cursor
		}
		submissions, next, err := h.submissions.ListAssessmentSubmissions(r.Context(), p, id, after)
		return map[string]any{"submissions": submissions, "next_cursor": next}, err
	})
	register("GET /api/v1/assessments/{assessment_id}/gradebook", http.StatusOK, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		scores, err := h.assessments.Gradebook(r.Context(), p, id)
		return map[string]any{"scores": scores}, err
	})
	register("POST /api/v1/assessments/{assessment_id}/gradebook/rebuild", http.StatusNoContent, false, func(_ http.ResponseWriter, r *http.Request, p *auth.Principal, id, _ uuid.UUID) (any, error) {
		return nil, h.assessments.RebuildGradebook(r.Context(), p, id)
	})
}

type assessmentOperation func(http.ResponseWriter, *http.Request, *auth.Principal, uuid.UUID, uuid.UUID) (any, error)
