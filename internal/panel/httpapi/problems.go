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
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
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
	mux.Handle("GET /api/v1/home/maintenance", h.middleware.RequireAuth(http.HandlerFunc(h.handleRecentMaintenance)))
	mux.Handle("GET /api/v1/problems/{problem_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetProblem)))
	mux.Handle("PATCH /api/v1/problems/{problem_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleUpdateDraft)))
	mux.Handle("POST /api/v1/problems/{problem_id}/draft/discard", h.middleware.RequireAuth(http.HandlerFunc(h.handleDiscardDraft)))
	mux.Handle("PUT /api/v1/problems/{problem_id}/group/members", h.middleware.RequireAuth(http.HandlerFunc(h.handleReplaceGroupMembers)))
	mux.Handle("POST /api/v1/problems/{problem_id}/group/members", h.middleware.RequireAuth(http.HandlerFunc(h.handleAppendGroupMembers)))
	mux.Handle("POST /api/v1/problems/{problem_id}/group/inline-members", h.middleware.RequireAuth(http.HandlerFunc(h.handleCreateInlineGroupMembers)))
	mux.Handle("POST /api/v1/problems/{problem_id}/group/members/{member_id}/promote", h.middleware.RequireAuth(http.HandlerFunc(h.handlePromoteGroupMember)))
	mux.Handle("POST /api/v1/problems/{problem_id}/group/members/sync", h.middleware.RequireAuth(http.HandlerFunc(h.handleSyncGroupMembers)))

	mux.Handle("GET /api/v1/problems/{problem_id}/maintainers", h.middleware.RequireAuth(http.HandlerFunc(h.handleListMaintainers)))
	mux.Handle("POST /api/v1/problems/{problem_id}/maintainers", h.middleware.RequireAuth(http.HandlerFunc(h.handleGrantMaintainer)))
	mux.Handle("DELETE /api/v1/problems/{problem_id}/maintainers/{user_id}", h.middleware.RequireAuth(http.HandlerFunc(h.handleRevokeMaintainer)))

	mux.Handle("POST /api/v1/problems/{problem_id}/dataset", h.middleware.RequireAuth(http.HandlerFunc(h.handleUploadDataset)))
	mux.Handle("GET /api/v1/problems/{problem_id}/dataset", h.middleware.RequireAuth(http.HandlerFunc(h.handleDownloadDataset)))
	mux.Handle("GET /api/v1/problems/{problem_id}/dataset/summary", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetDatasetSummary)))
	mux.Handle("POST /api/v1/problems/{problem_id}/dataset/changes", h.middleware.RequireAuth(http.HandlerFunc(h.handleChangeDataset)))
	mux.Handle("GET /api/v1/problems/{problem_id}/dataset/file", h.middleware.RequireAuth(http.HandlerFunc(h.handleReadDatasetFile)))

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
		ProblemKind   string          `json:"problem_kind"`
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
		ProblemKind:   req.ProblemKind,
		PluginID:      req.PluginID,
		PluginVersion: req.PluginVersion,
		DraftConfig:   req.DraftConfig,
		IPAddress:     ExtractClientIP(r, h.trustedProxies),
	})
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"problem": view})
}

func solveView(r *http.Request) (bool, error) {
	if err := r.ParseForm(); err != nil {
		return false, service.ErrInvalidInput
	}
	views, solve := r.Form["view"]
	if solve && (len(views) != 1 || views[0] != "solve") {
		return false, service.ErrInvalidInput
	}
	return solve, nil
}

func parseSolveView(w http.ResponseWriter, r *http.Request) (solve, ok bool) {
	solve, err := solveView(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "view must be 'solve' or omitted", nil)
	}
	return solve, err == nil
}

func (h *ProblemHandler) handleRecentMaintenance(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	problems, err := h.problems.RecentMaintenance(r.Context(), p)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problems": problems})
}

func (h *ProblemHandler) handleListProblems(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	solve, ok := parseSolveView(w, r)
	if !ok {
		return
	}
	if solve && r.Form.Get("practice") == "1" {
		filter := store.PracticeFilter{
			Query: strings.TrimSpace(r.Form.Get("q")), Type: r.Form.Get("type"), Status: r.Form.Get("status"), Limit: 25,
		}
		var err error
		if r.Form.Has("limit") {
			filter.Limit, err = strconv.Atoi(r.Form.Get("limit"))
		}
		if err == nil && r.Form.Has("offset") {
			filter.Offset, err = strconv.Atoi(r.Form.Get("offset"))
		}
		if err != nil || filter.Limit < 1 || filter.Limit > 100 || filter.Offset < 0 {
			writeServiceError(w, r, "problem", service.ErrInvalidInput)
			return
		}
		page, err := h.problems.PracticeCatalog(r.Context(), p, filter)
		if err != nil {
			writeServiceError(w, r, "problem", err)
			return
		}
		WriteJSON(w, http.StatusOK, page)
		return
	}
	list, err := h.problems.ListProblems(r.Context(), p, solve)
	if err != nil {
		writeServiceError(w, r, "problem", err)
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
	solve, ok := parseSolveView(w, r)
	if !ok {
		return
	}
	view, err := h.problems.GetProblem(r.Context(), p, probID, solve)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

// A nil slice means the field was omitted; an empty array removes all pairs.
type datasetCaseSources []int

func (s *datasetCaseSources) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, (*[]int)(s)); err != nil {
		return err
	}
	// encoding/json otherwise accepts null as a nil slice or a zero (new case).
	if bytes.Contains(raw, []byte("null")) {
		return errors.New("dataset_case_sources must be an array of integers")
	}
	return nil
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
		Slug                 *string            `json:"slug"`
		Title                *string            `json:"title"`
		StatementMD          *string            `json:"statement_md"`
		Visibility           *string            `json:"visibility"`
		ProblemKind          *string            `json:"problem_kind"`
		PluginID             *string            `json:"plugin_id"`
		PluginVersion        *string            `json:"plugin_version"`
		DraftConfig          json.RawMessage    `json:"draft_config"`
		ExpectedDraftVersion *int64             `json:"expected_draft_version"`
		DatasetCaseSources   datasetCaseSources `json:"dataset_case_sources"`
		DatasetFiles         []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"dataset_files"`
	}
	if err := decodeJSONBody(w, r, bulkJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}

	files := make([]blobstore.DatasetFileInput, 0, len(req.DatasetFiles))
	for _, f := range req.DatasetFiles {
		files = append(files, blobstore.DatasetFileInput{Path: f.Path, Mode: 0o644, Reader: strings.NewReader(f.Content)})
	}
	view, err := h.problems.UpdateProblemDraft(r.Context(), p, probID, service.UpdateProblemDraftInput{
		Slug:                 req.Slug,
		Title:                req.Title,
		StatementMD:          req.StatementMD,
		Visibility:           req.Visibility,
		ProblemKind:          req.ProblemKind,
		PluginID:             req.PluginID,
		PluginVersion:        req.PluginVersion,
		DraftConfig:          req.DraftConfig,
		ExpectedDraftVersion: req.ExpectedDraftVersion,
		DatasetCaseSources:   req.DatasetCaseSources,
		DatasetFiles:         files,
	})
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleDiscardDraft(w http.ResponseWriter, r *http.Request) {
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
		LatestRevisionID *uuid.UUID `json:"latest_revision_id"`
	}
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	deleted, err := h.problems.DiscardDraft(r.Context(), p, probID, req.LatestRevisionID, ExtractClientIP(r, h.trustedProxies))
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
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
		writeServiceError(w, r, "problem", err)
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
		writeServiceError(w, r, "problem", err)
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
		writeServiceError(w, r, "problem", err)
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
		dsRes           blobstore.DatasetResult
		draftVer        int64
		config          json.RawMessage
		expectedVersion *int64
	)
	if version := r.URL.Query().Get("expected_draft_version"); version != "" {
		n, err := strconv.ParseInt(version, 10, 64)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid expected_draft_version", nil)
			return
		}
		expectedVersion = &n
	}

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
		dsRes, draftVer, err = h.problems.ChangeDraftDataset(r.Context(), p, probID, files, nil, nil, nil)

	case strings.HasPrefix(ct, "application/zip"):
		dsRes, draftVer, config, err = h.problems.BindDraftDatasetArchive(r.Context(), p, probID, r.Body, "zip", expectedVersion)

	case strings.HasPrefix(ct, "application/gzip"),
		strings.HasPrefix(ct, "application/x-gzip"),
		strings.HasPrefix(ct, "application/tar+gzip"):
		dsRes, draftVer, config, err = h.problems.BindDraftDatasetArchive(r.Context(), p, probID, r.Body, "tgz", expectedVersion)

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
		format := "tar"
		if strings.HasSuffix(fn, ".zip") || strings.HasPrefix(part.Header.Get("Content-Type"), "application/zip") {
			format = "zip"
		} else if gzipped {
			format = "tgz"
		}
		dsRes, draftVer, config, err = h.problems.BindDraftDatasetArchive(r.Context(), p, probID, part, format, expectedVersion)

	default:
		// Default binary stream: raw tar archive ("application/x-tar" or "application/octet-stream").
		dsRes, draftVer, config, err = h.problems.BindDraftDatasetArchive(r.Context(), p, probID, r.Body, "tar", expectedVersion)
	}

	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}

	response := map[string]any{
		"dataset_digest": dsRes.DatasetDigest,
		"file_count":     dsRes.FileCount,
		"total_bytes":    dsRes.TotalBytes,
		"manifest":       dsRes.Manifest,
		"draft_version":  draftVer,
	}
	if config != nil {
		response["draft_config"] = config
	}
	WriteJSON(w, http.StatusCreated, response)
}

func (h *ProblemHandler) handleGetDatasetSummary(w http.ResponseWriter, r *http.Request) {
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

	summary, err := h.problems.GetDatasetSummary(r.Context(), p, probID, revIDPtr)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, summary)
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

	var packageVersion *int64
	if raw := r.URL.Query().Get("package_version"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid package_version", nil)
			return
		}
		packageVersion = &n
	}
	format := r.URL.Query().Get("format")
	contentType := "application/x-tar"
	switch format {
	case "", "tar":
		format = "tar"
	case "zip":
		contentType = "application/zip"
	default:
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "unsupported dataset export format", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	// A failed read must not look like a successful partial download.
	archive, err := os.CreateTemp("", "simulsys-export-*")
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	digest, err := h.problems.WriteProblemDatasetArchive(r.Context(), p, probID, revIDPtr, packageVersion, format, archive, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Dataset-Digest", digest)
	w.Header().Set("Content-Disposition", `attachment; filename="dataset-`+digest[:12]+`.`+format+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, archive)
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
		DefaultScoring         json.RawMessage  `json:"default_scoring"`
		DeadlineMs             int64            `json:"deadline_ms"`
		ExpectedDraftVersion   *int64           `json:"expected_draft_version"`
		ExpectedInlineVersions map[string]int64 `json:"expected_inline_versions"`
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
		DefaultScoring:         req.DefaultScoring,
		Deadline:               time.Duration(req.DeadlineMs) * time.Millisecond,
		ExpectedDraftVersion:   req.ExpectedDraftVersion,
		ExpectedInlineVersions: req.ExpectedInlineVersions,
	}, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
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
		writeServiceError(w, r, "problem", err)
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
	solve, ok := parseSolveView(w, r)
	if !ok {
		return
	}
	rev, err := h.problems.GetRevision(r.Context(), p, probID, revID, solve)
	if err != nil {
		writeServiceError(w, r, "problem", err)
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
		writeServiceError(w, r, "problem", err)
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
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (h *ProblemHandler) handleReplaceGroupMembers(w http.ResponseWriter, r *http.Request) {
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
	var req service.ReplaceGroupMembersInput
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	view, err := h.problems.ReplaceGroupDraftMembers(r.Context(), p, probID, req, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleAppendGroupMembers(w http.ResponseWriter, r *http.Request) {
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
	var req service.ReplaceGroupMembersInput
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	view, err := h.problems.AppendGroupDraftMembers(r.Context(), p, probID, req, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"problem": view})
}

func (h *ProblemHandler) handleCreateInlineGroupMembers(w http.ResponseWriter, r *http.Request) {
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
	var req service.CreateInlineGroupMembersInput
	if err := decodeJSONBody(w, r, bulkJSONBodyMaxBytes, &req); err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	res, err := h.problems.CreateInlineGroupMembers(r.Context(), p, probID, req, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusCreated, res)
}

func (h *ProblemHandler) handlePromoteGroupMember(w http.ResponseWriter, r *http.Request) {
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
	memberID := strings.TrimSpace(r.PathValue("member_id"))
	if memberID == "" {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid member_id", nil)
		return
	}
	var req service.PromoteGroupMemberInput
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	res, err := h.problems.PromoteGroupMember(r.Context(), p, probID, memberID, req, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h *ProblemHandler) handleSyncGroupMembers(w http.ResponseWriter, r *http.Request) {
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
	var req service.SyncGroupMembersInput
	if err := decodeJSONBody(w, r, defaultJSONBodyMaxBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON body", nil)
		return
	}
	ip := ExtractClientIP(r, h.trustedProxies)
	res, err := h.problems.SyncGroupMembers(r.Context(), p, probID, req, ip)
	if err != nil {
		writeServiceError(w, r, "problem", err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}
