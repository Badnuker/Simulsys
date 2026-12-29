package dataplane

import (
	"context"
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
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
)

const AuditActionDatasetDownloaded = "problem.dataset_downloaded"

type AttachmentAuthorizer interface {
	AuthorizeAttachment(context.Context, *auth.Principal, service.UploadTarget) (service.UploadAllowance, error)
}

// HandlerConfig supplies all required dependencies for constructing a fully initialized dataplane Handler.
type HandlerConfig struct {
	BlobService          *blobstore.Service
	GC                   *blobstore.GC
	TokenEngine          *TokenEngine
	AuthMiddleware       *httpapi.AuthMiddleware
	AuditService         *auth.AuditService
	TrustedProxies       []netip.Prefix
	DatasetAuthorizer    DatasetAccessAuthorizer
	SubmissionAuthorizer SubmissionArtifactAuthorizer
	AttachmentUploads    AttachmentAuthorizer
	UploadClock          clock.Clock
	WorkUnitDataActive   func(nodeID, workUnitID, leaseID uuid.UUID) bool
	ValidationDataActive func(nodeID uuid.UUID, requestID string) bool
}

// Handler serves all authenticated /data/v1/* data plane endpoints and /api/v1/admin/blobs/* ops helpers.
type Handler struct {
	blobSvc              *blobstore.Service
	gc                   *blobstore.GC
	tokenEngine          *TokenEngine
	authMW               *httpapi.AuthMiddleware
	auditSvc             *auth.AuditService
	trustedProxies       []netip.Prefix
	datasetAuthz         DatasetAccessAuthorizer
	submissionAuthz      SubmissionArtifactAuthorizer
	attachmentUploads    AttachmentAuthorizer
	uploadClock          clock.Clock
	workUnitDataActive   func(nodeID, workUnitID, leaseID uuid.UUID) bool
	validationDataActive func(nodeID uuid.UUID, requestID string) bool
}

// NewHandler constructs a fully wired dataplane Handler.
func NewHandler(cfg HandlerConfig) *Handler {
	return &Handler{
		blobSvc:              cfg.BlobService,
		gc:                   cfg.GC,
		tokenEngine:          cfg.TokenEngine,
		authMW:               cfg.AuthMiddleware,
		auditSvc:             cfg.AuditService,
		trustedProxies:       cfg.TrustedProxies,
		datasetAuthz:         cfg.DatasetAuthorizer,
		submissionAuthz:      cfg.SubmissionAuthorizer,
		attachmentUploads:    cfg.AttachmentUploads,
		uploadClock:          cfg.UploadClock,
		workUnitDataActive:   cfg.WorkUnitDataActive,
		validationDataActive: cfg.ValidationDataActive,
	}
}

// RegisterRoutes mounts /data/v1/* and /api/v1/admin/blobs/* onto the Panel HTTP ServeMux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// Human data plane endpoints
	mux.HandleFunc("POST /data/v1/uploads/attachments", h.handleUploadAttachment)
	mux.HandleFunc("GET /data/v1/uploads/attachment-limits", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.authMW.AuthenticateHuman(w, r); ok {
			httpapi.WriteJSON(w, http.StatusOK, service.AnswerFileLimits(h.blobSvc.Quotas()))
		}
	})
	mux.HandleFunc("POST /data/v1/problems/{problem_id}/revisions/{revision_id}/uploads/attachments", h.handleUploadAttachment)
	mux.HandleFunc("POST /data/v1/assessments/{assessment_id}/items/{item_id}/uploads/attachments", h.handleUploadAttachment)
	mux.HandleFunc("GET /data/v1/uploads/attachments/{sha256}", h.handleDownloadUpload)
	mux.HandleFunc("GET /data/v1/submissions/{submission_id}/artifacts/{sha256}", h.handleDownloadSubmissionArtifact)
	mux.HandleFunc("GET /data/v1/submissions/{submission_id}/attachments.zip", h.handleAttachmentArchive)

	// Dual-auth (scoped node token OR authorized human + Audit Log) dataset endpoints
	mux.HandleFunc("GET /data/v1/datasets/{dataset_digest}/manifest", h.handleDownloadDatasetManifest)
	mux.HandleFunc("GET /data/v1/datasets/{dataset_digest}/blobs/{sha256}", h.handleDownloadDatasetBlob)

	// Scoped Judge Node data plane endpoints
	mux.HandleFunc("POST /data/v1/nodes/{node_id}/staging/commit", h.handleNodeStagingCommit)
	mux.HandleFunc("GET /data/v1/nodes/{node_id}/blobs/{sha256}", h.handleNodeBlobGet)
	mux.HandleFunc("HEAD /data/v1/nodes/{node_id}/blobs/{sha256}", h.handleNodeBlobHead)
	mux.HandleFunc("PUT /data/v1/nodes/{node_id}/blobs/{sha256}", h.handleNodeBlobPut)

	// Admin ops helpers for deterministic GC and oversized report attachment pruning
	mux.Handle("POST /api/v1/admin/blobs/gc", h.authMW.RequireAdmin(http.HandlerFunc(h.handleAdminGC)))
	mux.Handle("POST /api/v1/admin/blobs/prune-reports", h.authMW.RequireAdmin(http.HandlerFunc(h.handleAdminPruneReports)))
}

func (h *Handler) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.authMW.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	if !principal.AllowsScope(rbac.ScopeSubmissionsWrite) {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "API token scope does not permit uploading attachments", map[string]string{
			"required_scope": rbac.ScopeSubmissionsWrite,
		})
		return
	}
	query := r.URL.Query()
	name := query.Get("name")
	inline := query.Get("inline_image") == "1"
	if inline && r.PathValue("problem_id") == "" && r.PathValue("assessment_id") == "" {
		httpapi.WriteError(w, r, 400, httpapi.CodeBadRequest, "inline image requires an upload target", nil)
		return
	}
	var reader io.Reader = r.Body
	mediaType := r.Header.Get("Content-Type")
	if strings.HasPrefix(strings.ToLower(mediaType), "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid multipart upload", nil)
			return
		}
		part, err := mr.NextPart()
		if err != nil {
			httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "multipart upload missing file part", nil)
			return
		}
		defer part.Close()
		reader = part
		name = part.FileName()
		if ct := part.Header.Get("Content-Type"); ct != "" {
			mediaType = ct
		} else {
			mediaType = "application/octet-stream"
		}
	}

	limit := service.UploadAllowance{MaxBytes: h.blobSvc.Quotas().MaxSubmissionAttachment}
	if r.PathValue("problem_id") != "" || r.PathValue("assessment_id") != "" {
		target := service.UploadTarget{MemberID: query.Get("member_id"), Other: query["other"], Name: name, Attached: query["attached"], InlineImage: inline, Images: query["image"]}
		for key, dst := range map[string]*uuid.UUID{"assessment_id": &target.AssessmentID, "item_id": &target.ItemID, "problem_id": &target.ProblemID, "revision_id": &target.RevisionID} {
			if raw := r.PathValue(key); raw != "" {
				id, err := uuid.Parse(raw)
				if err != nil || id == uuid.Nil {
					httpapi.WriteError(w, r, 400, httpapi.CodeBadRequest, "invalid upload target", nil)
					return
				}
				*dst = id
			}
		}
		if h.attachmentUploads == nil {
			httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "attachment upload is not permitted", nil)
			return
		}
		var err error
		limit, err = h.attachmentUploads.AuthorizeAttachment(r.Context(), principal, target)
		switch {
		case err == nil:
		case errors.Is(err, service.ErrForbidden):
			httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "attachment upload is not permitted", nil)
			return
		case errors.Is(err, service.ErrNotFound):
			httpapi.WriteError(w, r, http.StatusNotFound, httpapi.CodeNotFound, "upload target not found", nil)
			return
		case errors.Is(err, service.ErrConflict):
			httpapi.WriteError(w, r, http.StatusConflict, httpapi.CodeConflict, err.Error(), nil)
			return
		case errors.Is(err, service.ErrInvalidInput):
			httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, err.Error(), nil)
			return
		default:
			h.writeBlobError(w, r, err)
			return
		}
	}
	expectedSHA := strings.TrimSpace(r.Header.Get("X-Content-SHA256"))
	expectedSize, err := parseOptionalSizeHeader(r.Header.Get("X-Content-Length"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid X-Content-Length header", nil)
		return
	}

	staged, err := h.blobSvc.StageStream(r.Context(), reader, blobstore.PutOptions{
		ExpectedSHA256: expectedSHA,
		ExpectedSize:   expectedSize,
		MaxSize:        limit.MaxBytes,
		MediaType:      mediaType,
	})
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}
	defer staged.Cleanup()
	if inline {
		mediaType, err = inspectImage(staged.Path, true)
		if err != nil {
			httpapi.WriteError(w, r, 400, httpapi.CodeValidationError, "invalid or oversized image", nil)
			return
		}
	}
	res, err := h.blobSvc.PutStagedWithReference(r.Context(), staged, mediaType, blobstore.ReferenceSpec{
		OwnerType:   store.BlobOwnerSubmissionAttachment,
		OwnerID:     principal.User.ID.String(),
		UploadScope: limit.Scope, UploadName: name,
		Visibility: store.BlobVisibilityPublic,
		Permanent:  true,
	})
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}

	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	httpapi.WriteJSON(w, status, map[string]any{
		"sha256":       res.SHA256,
		"size_bytes":   res.SizeBytes,
		"media_type":   res.MediaType,
		"deduplicated": res.Deduplicated,
		"reference_id": res.ReferenceID,
	})
}

func (h *Handler) handleDownloadUpload(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.authMW.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	if !principal.AllowsScope(rbac.ScopeSubmissionsRead) {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "API token scope does not permit reading attachments", nil)
		return
	}
	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid attachment digest", nil)
		return
	}
	now := time.Now().UTC()
	if h.uploadClock != nil {
		now = h.uploadClock.Now().UTC()
	}
	owned, err := h.blobSvc.HasLiveUserUpload(r.Context(), principal.User.ID, digest, now)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "attachment authorization failed", nil)
		return
	}
	if !owned {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "attachment was not uploaded by this user", nil)
		return
	}
	h.serveDownloadableArtifact(w, r, digest)
}

func (h *Handler) handleDownloadSubmissionArtifact(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.authMW.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	submissionID := strings.TrimSpace(r.PathValue("submission_id"))
	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil || submissionID == "" {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid submission_id or sha256", nil)
		return
	}

	if h.submissionAuthz == nil {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "not authorized to download this submission artifact", nil)
		return
	}

	allowed, err := h.submissionAuthz.CanDownloadSubmissionArtifact(r.Context(), principal, submissionID, digest, r.URL.Query().Get("member_id"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "artifact authorization failed", nil)
		return
	}
	if !allowed {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "not authorized to download this submission artifact", nil)
		return
	}

	h.serveDownloadableArtifact(w, r, digest)
}

func (h *Handler) allowArtifactContent(w http.ResponseWriter, r *http.Request, digest string) bool {
	// Overflow reports are reserved for server-side report reconstruction.
	isOverflow, err := h.blobSvc.IsReportOverflow(r.Context(), digest)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "failed to verify artifact visibility", nil)
		return false
	}
	if isOverflow {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeAccessDenied, "internal report overflow artifacts cannot be downloaded directly", nil)
		return false
	}
	return true
}

func (h *Handler) serveDownloadableArtifact(w http.ResponseWriter, r *http.Request, digest string) {
	if !h.allowArtifactContent(w, r, digest) {
		return
	}
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	h.serveBlobWithRange(w, r, digest)
}

func (h *Handler) handleDownloadDatasetManifest(w http.ResponseWriter, r *http.Request) {
	datasetDigest, err := blobstore.NormalizeSHA256(r.PathValue("dataset_digest"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid dataset_digest", nil)
		return
	}

	humanPrincipal, ok := h.authorizeDatasetRead(w, r, datasetDigest)
	if !ok {
		return
	}

	_, _, err = h.blobSvc.GetDatasetManifest(r.Context(), datasetDigest)
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}

	if humanPrincipal != nil && !h.recordDatasetDownloadAudit(w, r, humanPrincipal, datasetDigest, "") {
		return
	}

	// Serve the exact immutable canonical manifest blob from BlobStore so sha256(body) == dataset_digest
	// (PostgreSQL JSONB reformats whitespace/key order).
	h.serveBlobWithRange(w, r, datasetDigest)
}

func (h *Handler) handleDownloadDatasetBlob(w http.ResponseWriter, r *http.Request) {
	datasetDigest, err := blobstore.NormalizeSHA256(r.PathValue("dataset_digest"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid dataset_digest", nil)
		return
	}
	blobSHA, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid blob sha256", nil)
		return
	}

	humanPrincipal, ok := h.authorizeDatasetRead(w, r, datasetDigest)
	if !ok {
		return
	}

	// Verify blobSHA is actually a member of datasetDigest's immutable manifest (prevents cross-dataset traversal).
	manifest, _, err := h.blobSvc.GetDatasetManifest(r.Context(), datasetDigest)
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}
	if blobSHA != datasetDigest && !manifest.ContainsBlob(blobSHA) {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "requested blob does not belong to this dataset manifest", nil)
		return
	}

	if humanPrincipal != nil && !h.recordDatasetDownloadAudit(w, r, humanPrincipal, datasetDigest, blobSHA) {
		return
	}

	h.serveBlobWithRange(w, r, blobSHA)
}

func (h *Handler) handleNodeStagingCommit(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.PathValue("node_id"))
	claims, ok := h.authenticateNodeDataToken(w, r)
	if !ok {
		return
	}
	if claims.NodeID != nodeID || !claims.AllowStagingCommit {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "data token is not scoped for staging commit on this node", nil)
		return
	}

	var req struct {
		StagedPath     string `json:"staged_path"`
		ExpectedSHA256 string `json:"expected_sha256"`
		ExpectedSize   *int64 `json:"expected_size"`
		MediaType      string `json:"media_type"`
	}
	if err := httpapi.DecodeJSONBody(w, r, 8<<10, &req); err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid JSON body", nil)
		return
	}

	digest, err := blobstore.NormalizeSHA256(req.ExpectedSHA256)
	if err != nil || req.ExpectedSize != nil && *req.ExpectedSize < 0 {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "staging commit requires a valid SHA-256 and nonnegative size if supplied", nil)
		return
	}
	opts := blobstore.PutOptions{ExpectedSHA256: digest, MaxSize: h.effectiveNodeUploadCap(claims), MediaType: req.MediaType}
	if req.ExpectedSize != nil {
		opts.ExpectedSize, opts.RequireExactZeroSize = *req.ExpectedSize, true
	}
	res, err := h.blobSvc.CommitStagedLeaseArtifact(r.Context(), req.StagedPath, opts, h.leaseUpload(claims))
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}

	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	httpapi.WriteJSON(w, status, map[string]any{
		"sha256":            res.SHA256,
		"size_bytes":        res.SizeBytes,
		"media_type":        res.MediaType,
		"deduplicated":      res.Deduplicated,
		"fell_back_to_copy": res.FellBackToCopy,
	})
}

func (h *Handler) handleNodeBlobGet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.authenticateNodeDataToken(w, r)
	if !ok {
		return
	}
	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid artifact digest", nil)
		return
	}
	if claims.NodeID != r.PathValue("node_id") || !claims.AllowsBlob(digest) {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "data token is not scoped for this attachment", nil)
		return
	}
	h.serveDownloadableArtifact(w, r, digest)
}

func (h *Handler) handleNodeBlobHead(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.PathValue("node_id"))
	claims, ok := h.authenticateNodeDataToken(w, r)
	if !ok {
		return
	}
	if claims.NodeID != nodeID || !claims.AllowBlobUpload {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "data token is not scoped for blob upload on this node", nil)
		return
	}
	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	obj, err := h.blobSvc.CheckLeaseArtifactStatus(r.Context(), claims.LeaseID, digest)
	if err != nil {
		switch {
		case errors.Is(err, blobstore.ErrBlobDeleting):
			w.Header().Set("Retry-After", "1")
			w.Header().Set("X-Error-Code", httpapi.CodeBlobDeletingRetry)
			w.WriteHeader(http.StatusConflict)
		case errors.Is(err, blobstore.ErrNotFound):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Length", strconv.FormatInt(obj.SizeBytes, 10))
	w.Header().Set("Content-Type", obj.MediaType)
	w.Header().Set("X-Content-SHA256", obj.SHA256)
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) handleNodeBlobPut(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.PathValue("node_id"))
	claims, ok := h.authenticateNodeDataToken(w, r)
	if !ok {
		return
	}
	if claims.NodeID != nodeID || !claims.AllowBlobUpload {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "data token is not scoped for blob upload on this node", nil)
		return
	}

	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid blob sha256", nil)
		return
	}
	expectedSize, err := parseOptionalSizeHeader(r.Header.Get("X-Content-Length"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid X-Content-Length header", nil)
		return
	}

	if r.Header.Get("X-Blob-Owner-Type") != "" || r.Header.Get("X-Blob-Owner-ID") != "" || r.Header.Get("X-Blob-Visibility") != "" {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "upload ownership and visibility are assigned by Panel", nil)
		return
	}

	opts := blobstore.PutOptions{
		ExpectedSHA256:       digest,
		ExpectedSize:         expectedSize,
		RequireExactZeroSize: strings.TrimSpace(r.Header.Get("X-Content-Length")) != "",
		MaxSize:              h.effectiveNodeUploadCap(claims),
		MediaType:            r.Header.Get("Content-Type"),
	}

	res, err := h.blobSvc.PutLeaseArtifact(r.Context(), r.Body, opts, h.leaseUpload(claims))
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}

	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	httpapi.WriteJSON(w, status, map[string]any{
		"sha256":       res.SHA256,
		"size_bytes":   res.SizeBytes,
		"media_type":   res.MediaType,
		"deduplicated": res.Deduplicated,
	})
}

func (h *Handler) handleAdminGC(w http.ResponseWriter, r *http.Request) {
	stats, err := h.gc.RunSweep(r.Context())
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "blob GC sweep failed", nil)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, stats)
}

func (h *Handler) handleAdminPruneReports(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MinSizeBytes     int64 `json:"min_size_bytes"`
		OlderThanSeconds int64 `json:"older_than_seconds"`
	}
	if err := httpapi.DecodeJSONBody(w, r, 64<<10, &req); err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid JSON body", nil)
		return
	}
	if req.MinSizeBytes < 0 || req.OlderThanSeconds < 0 {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "min_size_bytes and older_than_seconds must be non-negative", nil)
		return
	}
	pruned, err := h.blobSvc.PruneOversizedReportAttachments(r.Context(), req.MinSizeBytes, time.Duration(req.OlderThanSeconds)*time.Second)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "prune report attachments failed", nil)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"pruned_count": pruned,
	})
}

// authorizeDatasetRead authenticates either a scoped node data token (bound to datasetDigest)
// OR an authorized human principal (via DatasetAccessAuthorizer). Returns humanPrincipal != nil for human downloads.
func (h *Handler) authorizeDatasetRead(w http.ResponseWriter, r *http.Request, datasetDigest string) (*auth.Principal, bool) {
	if rawBearer, ok := extractBearer(r); ok {
		if strings.HasPrefix(rawBearer, httpapi.NodeCredentialPrefix) {
			httpapi.WriteError(w, r, http.StatusUnauthorized, httpapi.CodePrincipalIsolation, "raw node credentials are not permitted on /data/v1/; use scoped data token", nil)
			return nil, false
		}
		if strings.HasPrefix(rawBearer, DataTokenPrefix) {
			claims, ok := h.authenticateNodeDataToken(w, r)
			if !ok {
				return nil, false
			}
			if !claims.AllowsDataset(datasetDigest) {
				httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "scoped data token does not permit access to this dataset", nil)
				return nil, false
			}
			return nil, true
		}
	}

	// Otherwise authenticate as human (HumanSession or PAT) and run DatasetAccessAuthorizer.
	principal, ok := h.authMW.AuthenticateHuman(w, r)
	if !ok {
		return nil, false
	}
	if h.datasetAuthz == nil {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "not authorized to download raw dataset", nil)
		return nil, false
	}

	allowed, err := h.datasetAuthz.CanDownloadDataset(r.Context(), principal, datasetDigest)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "dataset authorization failed", nil)
		return nil, false
	}
	if !allowed {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "not authorized to download raw dataset", nil)
		return nil, false
	}
	return principal, true
}

func (h *Handler) authenticateNodeDataToken(w http.ResponseWriter, r *http.Request) (TokenClaims, bool) {
	rawBearer, ok := extractBearer(r)
	if !ok {
		// Reject cookies or missing auth clearly.
		if _, err := r.Cookie(httpapi.SessionCookieName); err == nil {
			httpapi.WriteError(w, r, http.StatusUnauthorized, httpapi.CodePrincipalIsolation, "human session credentials are not permitted on node data endpoints", nil)
			return TokenClaims{}, false
		}
		httpapi.WriteError(w, r, http.StatusUnauthorized, httpapi.CodeUnauthorized, "scoped data token required", nil)
		return TokenClaims{}, false
	}
	if strings.HasPrefix(rawBearer, httpapi.NodeCredentialPrefix) || strings.HasPrefix(rawBearer, httpapi.PATPrefix) {
		httpapi.WriteError(w, r, http.StatusUnauthorized, httpapi.CodePrincipalIsolation, "node data endpoints require a scoped sim_data_ token", nil)
		return TokenClaims{}, false
	}
	claims, err := h.tokenEngine.Verify(rawBearer)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusUnauthorized, httpapi.CodeTokenInvalid, err.Error(), nil)
		return TokenClaims{}, false
	}
	active := false
	if claims.ValidationRequestID != "" {
		active = h.validationDataActive != nil && h.validationDataActive(uuid.MustParse(claims.NodeID), claims.ValidationRequestID)
	} else if h.workUnitDataActive != nil {
		active = h.leaseUpload(claims).Active()
	}
	if !active {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "data token request is no longer active", nil)
		return TokenClaims{}, false
	}
	return claims, true
}

func (h *Handler) leaseUpload(claims TokenClaims) blobstore.LeaseUpload {
	node, work, lease := uuid.MustParse(claims.NodeID), uuid.MustParse(claims.WorkUnitID), uuid.MustParse(claims.LeaseID)
	return blobstore.LeaseUpload{NodeID: node, WorkUnitID: work, LeaseID: lease, Active: func() bool {
		return h.blobSvc.Clock().Now().Unix() < claims.ExpiresAt && h.workUnitDataActive(node, work, lease)
	}}
}

func (h *Handler) serveBlobWithRange(w http.ResponseWriter, r *http.Request, digest string) {
	rc, obj, info, err := h.blobSvc.OpenBlob(r.Context(), digest)
	if err != nil {
		h.writeBlobError(w, r, err)
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", obj.MediaType)
	w.Header().Set("ETag", `"`+obj.SHA256+`"`)
	w.Header().Set("X-Content-SHA256", obj.SHA256)
	http.ServeContent(w, r, obj.SHA256, info.ModTime, rc)
}

func (h *Handler) writeBlobError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, blobstore.ErrNotFound):
		httpapi.WriteError(w, r, http.StatusNotFound, httpapi.CodeNotFound, "blob or dataset not found", nil)
	case errors.Is(err, blobstore.ErrInactiveUploadLease):
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "upload lease is no longer active", nil)
	case errors.Is(err, blobstore.ErrBlobDeleting):
		w.Header().Set("Retry-After", "1")
		httpapi.WriteError(w, r, http.StatusConflict, httpapi.CodeBlobDeletingRetry, "blob is currently being deleted by GC; please retry", nil)
	case errors.Is(err, blobstore.ErrQuotaExceeded):
		httpapi.WriteError(w, r, http.StatusRequestEntityTooLarge, httpapi.CodeQuotaExceeded, err.Error(), nil)
	case errors.Is(err, blobstore.ErrDigestMismatch),
		errors.Is(err, blobstore.ErrSizeMismatch),
		errors.Is(err, blobstore.ErrInvalidDigest),
		errors.Is(err, blobstore.ErrInvalidPath),
		errors.Is(err, blobstore.ErrUnsupportedMode):
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, err.Error(), nil)
	case errors.Is(err, blobstore.ErrInvalidArchive):
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeInvalidArchive, err.Error(), nil)
	default:
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, fmt.Sprintf("storage operation failed: %v", err), nil)
	}
}

func (h *Handler) effectiveNodeUploadCap(claims TokenClaims) int64 {
	quotas := h.blobSvc.Quotas()
	maxAllowed := max(quotas.MaxIntermediateArtifact, quotas.MaxReportAttachment)
	if claims.MaxUploadBytes <= 0 {
		return quotas.MaxReportAttachment
	}
	if claims.MaxUploadBytes > maxAllowed {
		return maxAllowed
	}
	return claims.MaxUploadBytes
}

func (h *Handler) recordDatasetDownloadAudit(w http.ResponseWriter, r *http.Request, principal *auth.Principal, datasetDigest, blobSHA string) bool {
	if h.auditSvc == nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "dataset export audit unavailable", nil)
		return false
	}
	actorID, actorType := auth.ActorFromPrincipal(principal)
	meta := map[string]any{
		"dataset_digest": datasetDigest,
	}
	if blobSHA != "" {
		meta["blob_sha256"] = blobSHA
	}
	if err := h.auditSvc.Record(r.Context(), auth.AuditEntry{
		ActorUserID: actorID,
		ActorType:   actorType,
		Action:      AuditActionDatasetDownloaded,
		TargetType:  "dataset",
		TargetID:    datasetDigest,
		Metadata:    meta,
		IPAddress:   httpapi.ExtractClientIP(r, h.trustedProxies),
	}); err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "dataset export audit failed", nil)
		return false
	}
	return true
}

func extractBearer(r *http.Request) (string, bool) {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return "", false
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

func parseOptionalSizeHeader(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, errors.New("invalid size")
	}
	return v, nil
}
