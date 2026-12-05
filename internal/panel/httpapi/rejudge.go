package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

func (h *SubmissionHandler) handleRejudgeSubmission(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(r.PathValue("submission_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid submission_id", nil)
		return
	}
	var in service.RejudgeInput
	if err := decodeRejudgeRequest(w, r, &in); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ev, err := h.submissions.Rejudge(r.Context(), actor, id, in, ExtractClientIP(r, h.middleware.trustedProxies))
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/evaluations/"+ev.ID.String())
	WriteJSON(w, http.StatusAccepted, map[string]any{"evaluation": ev})
}

func (h *SubmissionHandler) handleCreateRejudgeBatch(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	var in service.RejudgeBatchInput
	if err := decodeRejudgeRequest(w, r, &in); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	batch, err := h.submissions.CreateRejudgeBatch(r.Context(), actor, in, ExtractClientIP(r, h.middleware.trustedProxies))
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/rejudge-batches/"+batch.ID.String())
	WriteJSON(w, http.StatusAccepted, map[string]any{"batch": batch})
}

func (h *SubmissionHandler) handleGetRejudgeBatch(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(r.PathValue("batch_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid batch_id", nil)
		return
	}
	batch, err := h.submissions.GetRejudgeBatch(r.Context(), actor, id)
	if err != nil {
		h.writeSubmissionError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"batch": batch})
}

func decodeRejudgeRequest(w http.ResponseWriter, r *http.Request, out any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after request object")
	}
	return nil
}
