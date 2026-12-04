package dataplane

import (
	"context"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

// DatasetAccessAuthorizer determines whether a human principal may download raw dataset files
// in the authoring context (check Problem Maintainer permissions; Admin is always allowed).
type DatasetAccessAuthorizer interface {
	CanDownloadDataset(ctx context.Context, principal *auth.Principal, datasetDigest string) (bool, error)
}

// SubmissionArtifactAuthorizer enforces two-step human submission artifact authorization:
// (1) submission access check + (2) role & two-phase visibility intersection.
// Note: internal report_overflow artifacts are ALWAYS blocked unconditionally by the dataplane gateway before calling this seam.
type SubmissionArtifactAuthorizer interface {
	CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256 string) (bool, error)
}

// DefaultDatasetAuthorizer permits Admin (respecting PAT scopes) and denies all other human principals
// unless a dataset authorizer grants access.
type DefaultDatasetAuthorizer struct{}

func (DefaultDatasetAuthorizer) CanDownloadDataset(_ context.Context, principal *auth.Principal, _ string) (bool, error) {
	if principal == nil {
		return false, nil
	}
	if principal.User.GlobalRole != rbac.RoleAdmin {
		return false, nil
	}
	if principal.Type == auth.PrincipalPersonalAPIToken && !rbac.HasScope(principal.TokenScopes, rbac.ScopeAdmin) && !rbac.HasScope(principal.TokenScopes, rbac.ScopeProblemsRead) {
		return false, nil
	}
	return true, nil
}

// DefaultSubmissionArtifactAuthorizer permits Admin (respecting PAT scopes) for non-overflow references,
// and denies other human principals unless authorized to view the submission.
type DefaultSubmissionArtifactAuthorizer struct {
	blobStore *store.BlobStore
}

func NewDefaultSubmissionArtifactAuthorizer(bs *store.BlobStore) *DefaultSubmissionArtifactAuthorizer {
	return &DefaultSubmissionArtifactAuthorizer{blobStore: bs}
}

func (a *DefaultSubmissionArtifactAuthorizer) CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256 string) (bool, error) {
	if principal == nil {
		return false, nil
	}
	if principal.Type == auth.PrincipalPersonalAPIToken && !rbac.HasScope(principal.TokenScopes, rbac.ScopeSubmissionsRead) && !rbac.HasScope(principal.TokenScopes, rbac.ScopeAdmin) {
		return false, nil
	}
	refs, err := a.blobStore.ListReferencesByBlob(ctx, sha256)
	if err != nil {
		return false, err
	}
	if principal.User.GlobalRole == rbac.RoleAdmin {
		for _, r := range refs {
			if r.PrunedAt != nil {
				continue
			}
			if (r.OwnerType == store.BlobOwnerSubmissionAttachment || r.OwnerType == store.BlobOwnerReportAttachment) &&
				(r.OwnerID == submissionID || submissionID != "") {
				return true, nil
			}
		}
		return false, nil
	}
	// Allow the uploading user to read back their own public submission attachment.
	for _, r := range refs {
		if r.PrunedAt != nil {
			continue
		}
		if r.OwnerType == store.BlobOwnerSubmissionAttachment && r.OwnerID == principal.User.ID.String() && r.Visibility == store.BlobVisibilityPublic {
			return true, nil
		}
	}
	return false, nil
}
