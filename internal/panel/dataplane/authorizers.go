package dataplane

import (
	"context"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

// DatasetAccessAuthorizer determines whether a human principal may download raw dataset files
// in the authoring context (Admin or Problem Maintainer).
type DatasetAccessAuthorizer interface {
	CanDownloadDataset(ctx context.Context, principal *auth.Principal, datasetDigest string) (bool, error)
}

// SubmissionArtifactAuthorizer enforces two-step human submission artifact authorization:
// (1) submission access check + (2) role and two-phase visibility intersection.
// The data plane independently blocks internal report overflow references.
type SubmissionArtifactAuthorizer interface {
	CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256, memberID string) (bool, error)
	DownloadableAttachments(ctx context.Context, principal *auth.Principal, submissionID, memberID string, refs []string) ([]service.AnswerAttachment, error)
}
