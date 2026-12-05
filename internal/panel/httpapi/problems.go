package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/jsonschema"
)

// ProblemHandler serves Problem draft CRUD, Problem Maintainer RBAC, CAS dataset binding/download,
// ValidateProblem publishing, immutable Problem Revisions, archive, and delete-protection endpoints.
type ProblemHandler struct {
	problems       *service.ProblemService
	middleware     *AuthMiddleware
	trustedProxies []netip.Prefix
}

func NewProblemHandler(problems *service.ProblemService, middleware *AuthMiddleware, trustedProxies []netip.Prefix) *ProblemHandler {
	return &ProblemHandler{
		problems:       problems,
		middleware:     middleware,
		trustedProxies: trustedProxies,
	}
}

func (h *ProblemHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/problems", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateProblem)))
	mux.Handle("GET /api/v1/problems", h.middleware.RequireAuth(http.HandlerFunc(h.handleListProblems)))
	mux.Handle("GET /api/v1/problems/{problem_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetProblem)))
	mux.Handle("PATCH /api/v1/problems/{problem_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleUpdateDraft)))

	mux.Handle("GET /api/v1/problems/{problem_id}/maintainers", h.middleware.RequireAuth(http.HandlerFunc(h.handleListMaintainers)))
	mux.Handle("POST /api/v1/problems/{problem_id}/maintainers", h.middleware.RequireAuth(http.HandlerFunc(h.handleGrantMaintainer)))
	mux.Handle("DELETE /api/v1/problems/{problem_id}/maintainers/{user_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleRevokeMaintainer)))

	mux.Handle("POST /api/v1/problems/{problem_id}/dataset", h.middleware.RequireAuth(http.HandlerFunc(h.handleUploadDataset)))
	mux.Handle("GET /api/v1/problems/{problem_id}/dataset", h.middleware.RequireAuth(http.HandlerFunc(h.handleDownloadDataset)))

	mux.Handle("POST /api/v1/problems/{problem_id}/publish", h.middleware.RequireAuth(http.HandlerFunc(h.handlePublish)))
	mux.Handle("GET /api/v1/problems/{problem_id}/revisions", h.middleware.RequireAuth(http.HandlerFunc(h.handleListRevisions)))
	mux.Handle("GET /api/v1/problems/{problem_id}/revisions/{revision_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetRevision)))
	mux.Handle("POST /api/v1/problems/{problem_id}/revisions/{revision_id}/archive", h.middleware.RequireAuth(http.HandlerFunc(h.handleArchiveRevision)))
	mux.Handle("DELETE /api/v1/problems/{problem_id}/revisions/{revision_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleDeleteRevision)))
}

func (h *ProblemHandler) handleCreateProblem(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	var req struct {
		Slug          *string         `json:"slug"`
		Title         string          `json:"title"`
		StatementMD   string          `json:"statement_md"`
		Visibility    string          `json:"visibility"`
		PluginID      string          `json:"plugin_id"`
		PluginVersion string          `json:"plugin_version"`
		DraftConfig   json.RawMessage `json:"draft_config"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	view, err := h.problems.CreateProblem(r.Context(), p, service.CreateProblemInput{
		Slug:          req.Slug,
		Title:         req.Title,
		StatementMD:   req.StatementMD,
		Visibility:    req.Visibility,
		PluginID:      req.PluginID,
		PluginVersion: req.PluginVersion,
		DraftConfig:   req.DraftConfig,
	})
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleListProblems(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	list, err := h.problems.ListProblems(r.Context(), p)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problems": list})
}

func (h *ProblemHandler) handleGetProblem(w http.ResponseWriter, r *http.Request) {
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
	view, err := h.problems.GetProblem(r.Context(), p, probID)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleUpdateDraft(w http.ResponseWriter, r *http.Request) {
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
		Slug                 *string         `json:"slug"`
		Title                *string         `json:"title"`
		StatementMD          *string         `json:"statement_md"`
		Visibility           *string         `json:"visibility"`
		PluginID             *string         `json:"plugin_id"`
		PluginVersion        *string         `json:"plugin_version"`
		DraftConfig          json.RawMessage `json:"draft_config"`
		ExpectedDraftVersion *int64          `json:"expected_draft_version"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	view, err := h.problems.UpdateProblemDraft(r.Context(), p, probID, service.UpdateProblemDraftInput{
		Slug:                 req.Slug,
		Title:                req.Title,
		StatementMD:          req.StatementMD,
		Visibility:           req.Visibility,
		PluginID:             req.PluginID,
		PluginVersion:        req.PluginVersion,
		DraftConfig:          req.DraftConfig,
		ExpectedDraftVersion: req.ExpectedDraftVersion,
	})
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleListMaintainers(w http.ResponseWriter, r *http.Request) {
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
	list, err := h.problems.ListMaintainers(r.Context(), p, probID)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"maintainers": list})
}

func (h *ProblemHandler) handleGrantMaintainer(w http.ResponseWriter, r *http.Request) {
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
		UserID string `json:"user_id"`
	}
	if err := decodeJSONBody(w, r, smallJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	targetID, err := uuid.Parse(strings.TrimSpace(req.UserID))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid user_id", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	view, err := h.problems.GrantMaintainer(r.Context(), p, probID, targetID, ip)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"maintainer": view})
}

func (h *ProblemHandler) handleRevokeMaintainer(w http.ResponseWriter, r *http.Request) {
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
	targetID, err := uuid.Parse(strings.TrimSpace(r.PathValue("user_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid user_id", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	if err := h.problems.RevokeMaintainer(r.Context(), p, probID, targetID, ip); err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "revoked"})
}

func (h *ProblemHandler) handleUploadDataset(w http.ResponseWriter, r *http.Request) {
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

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var (
		dsRes    blobstore.DatasetResult
		draftVer int64
	)

	switch {
	case strings.HasPrefix(ct, "application/json"):
		var req struct {
			Files []struct {
				Path          string `json:"path"`
				Content       string `json:"content"`
				ContentBase64 string `json:"content_base64"`
				Mode          string `json:"mode"`
			} `json:"files"`
		}
		if err := decodeJSONBody(w, r, bulkJSONBodyMaxBytes, &req); err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON dataset payload", nil)
			return
		}
		files := make([]blobstore.DatasetFileInput, 0, len(req.Files))
		for _, f := range req.Files {
			var body []byte
			if f.ContentBase64 != "" {
				body, err = base64.StdEncoding.DecodeString(f.ContentBase64)
				if err != nil {
					WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid content_base64", nil)
					return
				}
			} else {
				body = []byte(f.Content)
			}
			mode := os.FileMode(0o644)
			if f.Mode == "0755" {
				mode = 0o755
			}
			files = append(files, blobstore.DatasetFileInput{
				Path:   f.Path,
				Mode:   mode,
				Reader: bytes.NewReader(body),
			})
		}
		dsRes, draftVer, err = h.problems.BindDraftDatasetFromFiles(r.Context(), p, probID, files)

	case strings.HasPrefix(ct, "application/gzip"),
		strings.HasPrefix(ct, "application/x-gzip"),
		strings.HasPrefix(ct, "application/tar+gzip"):
		dsRes, draftVer, err = h.problems.BindDraftDatasetFromTar(r.Context(), p, probID, r.Body, true)

	case strings.HasPrefix(ct, "multipart/form-data"):
		mr, mErr := r.MultipartReader()
		if mErr != nil {
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid multipart dataset upload", nil)
			return
		}
		part, pErr := mr.NextPart()
		if pErr != nil {
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "multipart dataset upload missing file part", nil)
			return
		}
		defer part.Close()
		fn := strings.ToLower(part.FileName())
		gzipped := strings.HasSuffix(fn, ".tar.gz") || strings.HasSuffix(fn, ".tgz") ||
			strings.Contains(strings.ToLower(part.Header.Get("Content-Type")), "gzip")
		dsRes, draftVer, err = h.problems.BindDraftDatasetFromTar(r.Context(), p, probID, part, gzipped)

	default:
		// Default binary stream: raw tar archive ("application/x-tar" or "application/octet-stream").
		dsRes, draftVer, err = h.problems.BindDraftDatasetFromTar(r.Context(), p, probID, r.Body, false)
	}

	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"dataset_digest": dsRes.DatasetDigest,
		"file_count":     dsRes.FileCount,
		"total_bytes":    dsRes.TotalBytes,
		"manifest":       dsRes.Manifest,
		"draft_version":  draftVer,
	})
}

func (h *ProblemHandler) handleDownloadDataset(w http.ResponseWriter, r *http.Request) {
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
	var revIDPtr *uuid.UUID
	if rawRev := strings.TrimSpace(r.URL.Query().Get("revision_id")); rawRev != "" {
		revID, err := uuid.Parse(rawRev)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid revision_id", nil)
			return
		}
		revIDPtr = &revID
	}

	var buf bytes.Buffer
	ip := ExtractClientIP(r, h.trustedProxies)
	digest, err := h.problems.WriteProblemDatasetTar(r.Context(), p, probID, revIDPtr, &buf, ip)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Dataset-Digest", digest)
	w.Header().Set("Content-Disposition", `attachment; filename="dataset-`+digest[:12]+`.tar"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (h *ProblemHandler) handlePublish(w http.ResponseWriter, r *http.Request) {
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
		DefaultScoring json.RawMessage `json:"default_scoring"`
		DeadlineMs     int64           `json:"deadline_ms"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	if req.DeadlineMs < 0 {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "deadline_ms must be non-negative", nil)
		return
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	res, err := h.problems.PublishRevision(r.Context(), p, probID, service.PublishRevisionInput{
		DefaultScoring: req.DefaultScoring,
		Deadline:       time.Duration(req.DeadlineMs) * time.Millisecond,
	}, ip)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, res)
}

func (h *ProblemHandler) handleListRevisions(w http.ResponseWriter, r *http.Request) {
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
	list, err := h.problems.ListRevisions(r.Context(), p, probID)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"revisions": list})
}

func (h *ProblemHandler) handleGetRevision(w http.ResponseWriter, r *http.Request) {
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
	revID, err := uuid.Parse(strings.TrimSpace(r.PathValue("revision_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid revision_id", nil)
		return
	}
	rev, err := h.problems.GetRevision(r.Context(), p, probID, revID)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"revision": rev})
}

func (h *ProblemHandler) handleArchiveRevision(w http.ResponseWriter, r *http.Request) {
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
	revID, err := uuid.Parse(strings.TrimSpace(r.PathValue("revision_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid revision_id", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	rev, err := h.problems.ArchiveRevision(r.Context(), p, probID, revID, ip)
	if err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"revision": rev})
}

func (h *ProblemHandler) handleDeleteRevision(w http.ResponseWriter, r *http.Request) {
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
	revID, err := uuid.Parse(strings.TrimSpace(r.PathValue("revision_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid revision_id", nil)
		return
	}
	if err := h.problems.DeleteRevision(r.Context(), p, probID, revID); err != nil {
		h.writeProblemError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (h *ProblemHandler) writeProblemError(w http.ResponseWriter, r *http.Request, err error) {
	var cfgInvalid *service.ProblemConfigInvalidError
	if errors.As(err, &cfgInvalid) {
		WriteError(w, r, http.StatusBadRequest, CodeProblemConfigInvalid, cfgInvalid.Message, map[string]any{
			"diagnostics": cfgInvalid.Diagnostics,
			"details":     cfgInvalid.Details,
		})
		return
	}
	var jsErr *jsonschema.ValidationError
	if errors.As(err, &jsErr) {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, jsErr.Error(), map[string]any{
			"issues": jsErr.Issues,
		})
		return
	}

	switch {
	case errors.Is(err, service.ErrForbidden):
		WriteError(w, r, http.StatusForbidden, CodeForbidden, "insufficient permissions for this problem", nil)
	case errors.Is(err, service.ErrNotFound):
		WriteError(w, r, http.StatusNotFound, CodeNotFound, "problem or revision not found", nil)
	case errors.Is(err, service.ErrDraftVersionConflict):
		WriteError(w, r, http.StatusConflict, CodeDraftVersionConflict, err.Error(), nil)
	case errors.Is(err, service.ErrRevisionInUse):
		WriteError(w, r, http.StatusConflict, CodeRevisionInUse, err.Error(), nil)
	case errors.Is(err, service.ErrConflict):
		WriteError(w, r, http.StatusConflict, CodeConflict, "resource conflict", nil)
	case errors.Is(err, service.ErrPluginDisabled), errors.Is(err, service.ErrInvalidInput):
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, err.Error(), nil)
	case errors.Is(err, service.ErrTransientInfra):
		WriteError(w, r, http.StatusServiceUnavailable, CodeTransientInfraError, err.Error(), nil)
	case errors.Is(err, blobstore.ErrQuotaExceeded):
		WriteError(w, r, http.StatusRequestEntityTooLarge, CodeQuotaExceeded, err.Error(), nil)
	case errors.Is(err, blobstore.ErrBlobDeleting):
		w.Header().Set("Retry-After", "1")
		WriteError(w, r, http.StatusConflict, CodeBlobDeletingRetry, err.Error(), nil)
	case errors.Is(err, blobstore.ErrInvalidArchive),
		errors.Is(err, blobstore.ErrInvalidPath),
		errors.Is(err, blobstore.ErrUnsupportedMode),
		errors.Is(err, blobstore.ErrDigestMismatch),
		errors.Is(err, blobstore.ErrSizeMismatch):
		WriteError(w, r, http.StatusBadRequest, CodeInvalidArchive, err.Error(), nil)
	default:
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "problem operation failed", nil)
	}
}
