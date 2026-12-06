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

// impliedBy maps a read scope to the narrower write scope that also satisfies it.
var impliedBy = map[string]string{
	ScopeProblemsRead:    ScopeProblemsWrite,
	ScopeAssessmentsRead: ScopeAssessmentsWrite,
	ScopeSubmissionsRead: ScopeSubmissionsWrite,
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

// HasScope reports whether scopes literally contains required.
func HasScope(scopes []string, required string) bool {
	return slices.Contains(scopes, required)
}

// AllowsScope reports whether a Personal API Token carrying scopes satisfies required.
// ScopeAdmin satisfies every recognized scope; each *:write scope implies its matching *:read scope.
func AllowsScope(scopes []string, required string) bool {
	if !IsValidScope(required) {
		return false
	}
	if slices.Contains(scopes, ScopeAdmin) || slices.Contains(scopes, required) {
		return true
	}
	if writer, ok := impliedBy[required]; ok && slices.Contains(scopes, writer) {
		return true
	}
	return false
}

// AllowsAnyScope reports whether scopes satisfies at least one scope in required.
func AllowsAnyScope(scopes []string, required ...string) bool {
	for _, req := range required {
		if AllowsScope(scopes, req) {
			return true
		}
	}
	return false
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
