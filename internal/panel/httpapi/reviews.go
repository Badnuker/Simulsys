package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

func (h *SubmissionHandler) handleListReviews(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(r.PathValue("evaluation_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid evaluation_id", nil)
		return
	}
	reviews, err := h.submissions.ListReviews(r.Context(), p, id)
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"reviews": reviews})
}

func (h *SubmissionHandler) handleCreateReview(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(r.PathValue("evaluation_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid evaluation_id", nil)
		return
	}
	var input service.ReviewInput
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid Review Record body", nil)
		return
	}
	review, err := h.submissions.CreateReview(r.Context(), p, id, input, ExtractClientIP(r, h.middleware.trustedProxies))
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"review": review})
}
