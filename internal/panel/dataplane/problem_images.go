package dataplane

import (
	"bufio"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"

	"github.com/google/uuid"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
)

func ProblemImageRoutes(auth *httpapi.AuthMiddleware, blobs *blobstore.Service, problems *service.ProblemService, assessments *service.AssessmentService, submissions *service.SubmissionService) httpapi.RouteRegistrar {
	return func(mux *http.ServeMux) {
		h := problemImageHandler{auth, blobs, problems, assessments, submissions}
		mux.HandleFunc("GET /data/v1/problems/{problem_id}/revisions/{revision_id}/images/{sha256}", h.download)
		mux.HandleFunc("GET /data/v1/assessments/{assessment_id}/items/{item_id}/images/{sha256}", h.download)
		mux.HandleFunc("GET /data/v1/evaluations/{evaluation_id}/problem-images/{sha256}", h.download)
		mux.HandleFunc("POST /data/v1/problems/{problem_id}/images", h.upload)
		mux.HandleFunc("GET /data/v1/problems/{problem_id}/images/{sha256}", h.download)
	}
}

type problemImageHandler struct {
	auth        *httpapi.AuthMiddleware
	blobs       *blobstore.Service
	problems    *service.ProblemService
	assessments *service.AssessmentService
	submissions *service.SubmissionService
}

func (h problemImageHandler) upload(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.auth.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("problem_id"))
	if err != nil || h.problems.AuthorizeImageUpload(r.Context(), actor, id) != nil {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "problem not editable", nil)
		return
	}
	temp, err := h.blobs.StageStream(r.Context(), r.Body, blobstore.PutOptions{MaxSize: h.blobs.Quotas().MaxSubmissionAttachment})
	if err != nil {
		if errors.Is(err, blobstore.ErrQuotaExceeded) {
			httpapi.WriteError(w, r, http.StatusRequestEntityTooLarge, httpapi.CodeQuotaExceeded, "image too large", nil)
		} else {
			httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "image upload failed", nil)
		}
		return
	}
	defer temp.Cleanup()
	media, err := inspectImage(temp.Path, false)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeValidationError, "invalid or oversized image", nil)
		return
	}
	if err := h.problems.SaveDraftImage(r.Context(), actor, id, temp, media); err != nil {
		if errors.Is(err, service.ErrForbidden) {
			httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "problem not editable", nil)
			return
		}
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "image upload failed", nil)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]string{"sha256": temp.SHA256})
}

func inspectImage(path string, decode bool) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	config, kind, err := image.DecodeConfig(file)
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40000000 || (kind != "png" && kind != "jpeg" && kind != "gif") {
		return "", errors.New("invalid or oversized image")
	}
	if decode {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		if _, _, err := image.Decode(file); err != nil {
			return "", err
		}
	}
	return "image/" + kind, nil
}

func (h problemImageHandler) download(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.auth.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	digest, err := blobstore.NormalizeSHA256(r.PathValue("sha256"))
	if err != nil {
		httpapi.WriteError(w, r, http.StatusBadRequest, httpapi.CodeBadRequest, "invalid digest", nil)
		return
	}
	var allowed bool
	query := r.URL.Query()
	member := query.Get("member_id")
	switch {
	case r.PathValue("assessment_id") != "":
		id, aErr := uuid.Parse(r.PathValue("assessment_id"))
		item, iErr := uuid.Parse(r.PathValue("item_id"))
		if aErr == nil && iErr == nil {
			allowed, err = h.assessments.CanReadItemImage(r.Context(), actor, id, item, member, digest)
		}
	case r.PathValue("evaluation_id") != "":
		id, eErr := uuid.Parse(r.PathValue("evaluation_id"))
		if eErr == nil {
			allowed, err = h.submissions.CanReadEvaluationImage(r.Context(), actor, id, digest)
		}
	default:
		id, idErr := uuid.Parse(r.PathValue("problem_id"))
		if idErr == nil {
			if raw := r.PathValue("revision_id"); raw != "" {
				rev, rErr := uuid.Parse(raw)
				if rErr == nil {
					allowed, err = h.problems.CanReadRevisionImage(r.Context(), actor, id, rev, member, digest, query.Get("view") == "author")
				}
			} else {
				allowed, err = h.problems.CanReadDraftImage(r.Context(), actor, id, digest)
			}
		}
	}
	if !allowed || err != nil {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "image not accessible", nil)
		return
	}
	rc, obj, _, err := h.blobs.OpenBlob(r.Context(), digest)
	if err != nil {
		httpapi.WriteError(w, r, http.StatusNotFound, httpapi.CodeNotFound, "image unavailable", nil)
		return
	}
	defer rc.Close()
	// CAS metadata can come from a different upload of the same bytes. Never
	// trust that upload's Content-Type when rendering an image inline.
	reader := bufio.NewReader(rc)
	header, _ := reader.Peek(512)
	w.Header().Set("Content-Type", http.DetectContentType(header))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if err := copyVerifiedBlob(w, reader, obj.SizeBytes, digest); err != nil {
		panic(http.ErrAbortHandler)
	}
}
