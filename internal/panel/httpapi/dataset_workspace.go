package httpapi

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
)

func (h *ProblemHandler) handleChangeDataset(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(strings.TrimSpace(r.PathValue("problem_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid problem_id", nil)
		return
	}
	var req struct {
		Delete            []string                `json:"delete"`
		Moves             []blobstore.DatasetMove `json:"moves"`
		CreateDirectories []string                `json:"create_directories"`
	}
	if err := decodeJSONBody(w, r, bulkJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid changes", nil)
		return
	}
	result, version, err := h.problems.ChangeDraftDataset(r.Context(), p, id, nil, req.Delete, req.Moves, req.CreateDirectories)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"dataset_digest": result.DatasetDigest, "file_count": result.FileCount, "total_bytes": result.TotalBytes, "manifest": result.Manifest, "draft_version": version})
}

func (h *ProblemHandler) handleReadDatasetFile(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	id, err := uuid.Parse(strings.TrimSpace(r.PathValue("problem_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid problem_id", nil)
		return
	}
	query := r.URL.Query()
	content, err := h.problems.ReadDraftDatasetFile(r.Context(), p, id, query.Get("path"), query.Get("dataset_digest"), ExtractClientIP(r, h.trustedProxies))
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"content_base64": base64.StdEncoding.EncodeToString(content)})
}
