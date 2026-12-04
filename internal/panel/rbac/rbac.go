package rbac

import "slices"

// Global roles (ADR-0007 two-tier RBAC).
const (
	RoleAdmin      = "admin"
	RoleInstructor = "instructor"
	RoleStudent    = "student"
)

// Coarse-grained Personal API Token (PAT) scopes.
const (
	ScopeProblemsRead     = "problems:read"
	ScopeProblemsWrite    = "problems:write"
	ScopeAssessmentsRead  = "assessments:read"
	ScopeAssessmentsWrite = "assessments:write"
	ScopeSubmissionsRead  = "submissions:read"
	ScopeSubmissionsWrite = "submissions:write"
	ScopeReviewsWrite     = "reviews:write"
	ScopeAdmin            = "admin"
)

var allValidScopes = []string{
	ScopeProblemsRead,
	ScopeProblemsWrite,
	ScopeAssessmentsRead,
	ScopeAssessmentsWrite,
	ScopeSubmissionsRead,
	ScopeSubmissionsWrite,
	ScopeReviewsWrite,
	ScopeAdmin,
}

// IsValidGlobalRole reports whether role is one of admin, instructor, student.
func IsValidGlobalRole(role string) bool {
	switch role {
	case RoleAdmin, RoleInstructor, RoleStudent:
		return true
	default:
		return false
	}
}

// IsValidScope reports whether scope is a recognized coarse PAT scope.
func IsValidScope(scope string) bool {
	return slices.Contains(allValidScopes, scope)
}

// HasScope reports whether scopes contains required.
func HasScope(scopes []string, required string) bool {
	return slices.Contains(scopes, required)
}

// CanManageUsers reports whether the global role is permitted to manage users and settings.
func CanManageUsers(globalRole string) bool {
	return globalRole == RoleAdmin
}

// CanExportAuditLogs reports whether the global role is permitted to query/export audit logs.
func CanExportAuditLogs(globalRole string) bool {
	return globalRole == RoleAdmin
}

// CanCreateProblemOrAssessment reports whether the global role may author new Problems or Assessments.
func CanCreateProblemOrAssessment(globalRole string) bool {
	return globalRole == RoleAdmin || globalRole == RoleInstructor
}
