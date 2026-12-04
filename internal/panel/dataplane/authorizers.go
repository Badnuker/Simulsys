package dataplane

import (
	"context"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
)

// DatasetAccessAuthorizer determines whether a human principal may download raw dataset files
// in the authoring context (Ticket 05 plugs in Problem Maintainer checks; Admin is always allowed).
type DatasetAccessAuthorizer interface {
	CanDownloadDataset(ctx context.Context, principal *auth.Principal, datasetDigest string) (bool, error)
}

// SubmissionArtifactAuthorizer enforces two-step human submission artifact authorization:
// (1) submission access check + (2) role and two-phase visibility intersection.
// The data plane independently blocks internal report overflow references.
type SubmissionArtifactAuthorizer interface {
	CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256 string) (bool, error)
}

// DefaultDatasetAuthorizer permits Admin (respecting PAT scopes) and denies all other human principals
// until Ticket 05 wires Problem Maintainer dataset authorization.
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
