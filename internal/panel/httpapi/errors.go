package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/jsonschema"
	"simulsys/internal/shared/uuidv7"
)

// Standard unified JSON error codes across Panel HTTP APIs.
const (
	CodeBadRequest               = "BAD_REQUEST"
	CodeValidationError          = "VALIDATION_ERROR"
	CodeProblemConfigInvalid     = "PROBLEM_CONFIG_INVALID"
	CodeInvalidArchive           = "INVALID_ARCHIVE"
	CodeUnauthorized             = "UNAUTHORIZED"
	CodeSessionExpired           = "SESSION_EXPIRED"
	CodeTokenInvalid             = "TOKEN_INVALID"
	CodePrincipalIsolation       = "PRINCIPAL_ISOLATION_VIOLATION"
	CodeForbidden                = "FORBIDDEN"
	CodeAccessDenied             = "ACCESS_DENIED"
	CodeCSRFInvalid              = "CSRF_INVALID"
	CodeSelfRegistrationDisabled = "SELF_REGISTRATION_DISABLED"
	CodeAccountDisabled          = "ACCOUNT_DISABLED"
	CodeNotFound                 = "NOT_FOUND"
	CodeNoPublishedRevision      = "NO_PUBLISHED_REVISION"
	CodeConflict                 = "CONFLICT"
	CodeAttemptRequired          = "ATTEMPT_REQUIRED"
	CodeDraftVersionConflict     = "DRAFT_VERSION_CONFLICT"
	CodePluginImmutable          = "PLUGIN_IMMUTABLE"
	CodeProblemKindImmutable     = "PROBLEM_KIND_IMMUTABLE"
	CodeRevisionInUse            = "REVISION_IN_USE"
	CodeInvalidStateTransition   = "INVALID_STATE_TRANSITION"
	CodeBlobDeletingRetry        = "BLOB_DELETING_RETRY"
	CodeQuotaExceeded            = "QUOTA_EXCEEDED"
	CodeRateLimited              = "RATE_LIMITED"
	CodeTransientInfraError      = "TRANSIENT_INFRA_ERROR"
	CodeServiceUnavailable       = "SERVICE_UNAVAILABLE"
	CodeNotReady                 = "NOT_READY"
	CodeInternalError            = "INTERNAL_ERROR"
)

type requestIDKey struct{}

// WithRequestID stores a request_id in context.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFromContext retrieves the request_id from context (empty string if unset).
func RequestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

// RequestIDMiddleware attaches a UUIDv7 request_id to every request context and X-Request-Id response header.
func RequestIDMiddleware(clk clock.Clock) func(http.Handler) http.Handler {
	if clk == nil {
		clk = clock.NewReal()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := uuidv7.NewAt(clk.Now()).String()
			w.Header().Set("X-Request-Id", reqID)
			next.ServeHTTP(w, r.WithContext(WithRequestID(r.Context(), reqID)))
		})
	}
}

// ErrorEnvelope is the unified JSON error response format.
type ErrorEnvelope struct {
	Error     ErrorBody `json:"error"`
	RequestID string    `json:"request_id"`
}

// ErrorBody carries machine-readable code, human-readable message, and optional structured details.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// WriteJSON writes a JSON response with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// WriteError writes a unified JSON error envelope using the request_id from r.Context().
func WriteError(w http.ResponseWriter, r *http.Request, status int, code, message string, details any) {
	reqID := RequestIDFromContext(r.Context())
	if reqID == "" {
		reqID = uuidv7.New().String()
	}
	WriteJSON(w, status, ErrorEnvelope{
		Error: ErrorBody{
			Code:    code,
			Message: message,
			Details: details,
		},
		RequestID: reqID,
	})
}

const (
	bulkJSONBodyMaxBytes    = 10 << 20 // 10 MiB for bulk JSON payloads (e.g., inline dataset files)
	defaultJSONBodyMaxBytes = 1 << 20  // 1 MiB for general structured API request bodies
	smallJSONBodyMaxBytes   = 64 << 10 // 64 KiB for control-plane action request bodies
)

// DecodeJSONBody decodes a single JSON value from r.Body with a byte limit,
// strict unknown-field rejection, and trailing-data rejection.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	body := r.Body
	if maxBytes > 0 {
		body = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON body")
	}
	return nil
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	return DecodeJSONBody(w, r, maxBytes, dst)
}

// writeServiceError translates Panel service, JSON schema, and BlobStore errors into the unified
// HTTP JSON error envelope using resource-specific wording ("problem", "submission", "assessment").
func writeServiceError(w http.ResponseWriter, r *http.Request, resource string, err error) {
	if resource == "" {
		resource = "resource"
	}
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
		WriteError(w, r, http.StatusForbidden, CodeForbidden, "insufficient permissions for this "+resource, nil)
	case errors.Is(err, service.ErrNotFound):
		WriteError(w, r, http.StatusNotFound, CodeNotFound, resource+" not found", nil)
	case errors.Is(err, service.ErrNoPublishedRevision):
		WriteError(w, r, http.StatusNotFound, CodeNoPublishedRevision, err.Error(), nil)
	case errors.Is(err, service.ErrAttemptRequired):
		WriteError(w, r, http.StatusConflict, CodeAttemptRequired, err.Error(), nil)
	case errors.Is(err, service.ErrDraftVersionConflict):
		WriteError(w, r, http.StatusConflict, CodeDraftVersionConflict, err.Error(), nil)
	case errors.Is(err, service.ErrPluginImmutable):
		WriteError(w, r, http.StatusConflict, CodePluginImmutable, err.Error(), nil)
	case errors.Is(err, service.ErrProblemKindImmutable):
		WriteError(w, r, http.StatusConflict, CodeProblemKindImmutable, err.Error(), nil)
	case errors.Is(err, service.ErrRevisionInUse):
		WriteError(w, r, http.StatusConflict, CodeRevisionInUse, err.Error(), nil)
	case errors.Is(err, service.ErrConflict):
		WriteError(w, r, http.StatusConflict, CodeConflict, resource+" conflict", nil)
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
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, resource+" operation failed", nil)
	}
}
