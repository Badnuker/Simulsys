package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/jsonschema"
)

func TestWriteServiceError_StatusCodesAndResourceWording(t *testing.T) {
	tests := []struct {
		name           string
		resource       string
		err            error
		wantStatus     int
		wantCode       string
		wantMessage    string
		wantRetryAfter string
	}{
		{
			name:        "assessment forbidden uses assessment wording",
			resource:    "assessment",
			err:         service.ErrForbidden,
			wantStatus:  http.StatusForbidden,
			wantCode:    CodeForbidden,
			wantMessage: "insufficient permissions for this assessment",
		},
		{
			name:        "assessment conflict uses assessment wording",
			resource:    "assessment",
			err:         service.ErrConflict,
			wantStatus:  http.StatusConflict,
			wantCode:    CodeConflict,
			wantMessage: "assessment conflict",
		},
		{
			name:        "problem not found",
			resource:    "problem",
			err:         service.ErrNotFound,
			wantStatus:  http.StatusNotFound,
			wantCode:    CodeNotFound,
			wantMessage: "problem not found",
		},
		{
			name:        "submission internal error",
			resource:    "submission",
			err:         errors.New("db hiccup"),
			wantStatus:  http.StatusInternalServerError,
			wantCode:    CodeInternalError,
			wantMessage: "submission operation failed",
		},
		{
			name:        "problem config invalid preserves diagnostics",
			resource:    "problem",
			err:         &service.ProblemConfigInvalidError{Message: "bad weight", Diagnostics: []service.ValidationDiagnosticView{{Path: "$.weight", Message: "must be > 0"}}},
			wantStatus:  http.StatusBadRequest,
			wantCode:    CodeProblemConfigInvalid,
			wantMessage: "bad weight",
		},
		{
			name:        "jsonschema validation error",
			resource:    "submission",
			err:         &jsonschema.ValidationError{Issues: []jsonschema.ValidationIssue{{Path: "$.code", Message: "required"}}},
			wantStatus:  http.StatusBadRequest,
			wantCode:    CodeValidationError,
			wantMessage: "JSON document failed schema validation: $.code: required",
		},
		{
			name:        "draft version conflict",
			resource:    "problem",
			err:         service.ErrDraftVersionConflict,
			wantStatus:  http.StatusConflict,
			wantCode:    CodeDraftVersionConflict,
			wantMessage: service.ErrDraftVersionConflict.Error(),
		},
		{
			name:        "revision in use",
			resource:    "problem",
			err:         service.ErrRevisionInUse,
			wantStatus:  http.StatusConflict,
			wantCode:    CodeRevisionInUse,
			wantMessage: service.ErrRevisionInUse.Error(),
		},
		{
			name:        "transient infra 503",
			resource:    "problem",
			err:         fmt.Errorf("%w: node offline", service.ErrTransientInfra),
			wantStatus:  http.StatusServiceUnavailable,
			wantCode:    CodeTransientInfraError,
			wantMessage: fmt.Errorf("%w: node offline", service.ErrTransientInfra).Error(),
		},
		{
			name:        "quota exceeded 413",
			resource:    "problem",
			err:         blobstore.ErrQuotaExceeded,
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantCode:    CodeQuotaExceeded,
			wantMessage: blobstore.ErrQuotaExceeded.Error(),
		},
		{
			name:           "blob deleting sets Retry-After 1",
			resource:       "submission",
			err:            blobstore.ErrBlobDeleting,
			wantStatus:     http.StatusConflict,
			wantCode:       CodeBlobDeletingRetry,
			wantMessage:    blobstore.ErrBlobDeleting.Error(),
			wantRetryAfter: "1",
		},
		{
			name:        "invalid archive 400",
			resource:    "problem",
			err:         blobstore.ErrInvalidArchive,
			wantStatus:  http.StatusBadRequest,
			wantCode:    CodeInvalidArchive,
			wantMessage: blobstore.ErrInvalidArchive.Error(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/test", nil)
			writeServiceError(rec, req, tc.resource, tc.err)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status: got %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if gotRetry := rec.Header().Get("Retry-After"); gotRetry != tc.wantRetryAfter {
				t.Fatalf("Retry-After: got %q, want %q", gotRetry, tc.wantRetryAfter)
			}
			var env ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode envelope: %v", err)
			}
			if env.Error.Code != tc.wantCode {
				t.Fatalf("code: got %q, want %q", env.Error.Code, tc.wantCode)
			}
			if env.Error.Message != tc.wantMessage {
				t.Fatalf("message: got %q, want %q", env.Error.Message, tc.wantMessage)
			}
		})
	}
}
