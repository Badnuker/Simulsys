package rbac

import "simulsys/internal/panel/store"

// SubmissionRole classifies an actor's effective role on a specific Submission,
// aligned with GLOSSARY.md resource collaboration roles (ADR-0007).
type SubmissionRole string

const (
	SubmissionRoleNone              SubmissionRole = ""
	SubmissionRoleAdmin             SubmissionRole = "admin"
	SubmissionRoleProblemMaintainer SubmissionRole = "problem_maintainer"
	SubmissionRoleAssessmentManager SubmissionRole = "assessment_manager"
	SubmissionRoleAssessmentGrader  SubmissionRole = "assessment_grader"
	SubmissionRoleOwnerStudent      SubmissionRole = "owner_student"
)

// SubmissionRoleInput captures the pure authorization facts needed to resolve a SubmissionRole.
type SubmissionRoleInput struct {
	GlobalRole          string
	InAssessment        bool
	AssessmentStaffRole string // "manager" | "grader" | ""
	IsProblemMaintainer bool   // only grants access outside an Assessment (free practice)
	IsOwner             bool
}

// AssessmentStaffSubmissionRole maps an Assessment staff membership role ("manager" / "grader")
// to its corresponding SubmissionRole.
func AssessmentStaffSubmissionRole(staffRole string) SubmissionRole {
	switch staffRole {
	case store.AssessmentRoleManager:
		return SubmissionRoleAssessmentManager
	case store.AssessmentRoleGrader:
		return SubmissionRoleAssessmentGrader
	default:
		return SubmissionRoleNone
	}
}

// ResolveSubmissionRole resolves an actor's effective role on a Submission.
// Inside an Assessment, Problem Maintainer ownership NEVER confers submission visibility (ADR-0007).
func ResolveSubmissionRole(in SubmissionRoleInput) SubmissionRole {
	if in.GlobalRole == RoleAdmin {
		return SubmissionRoleAdmin
	}
	if in.InAssessment {
		if staff := AssessmentStaffSubmissionRole(in.AssessmentStaffRole); staff != SubmissionRoleNone {
			return staff
		}
	} else if in.IsProblemMaintainer {
		return SubmissionRoleProblemMaintainer
	}
	if in.IsOwner {
		return SubmissionRoleOwnerStudent
	}
	return SubmissionRoleNone
}

// CanReadSubmission reports whether the role permits reading the Submission and its Evaluations.
func (r SubmissionRole) CanReadSubmission() bool {
	return r != SubmissionRoleNone
}

// IsStaffViewer reports whether the role sees unredacted Grade Reports, live progress, and artifacts.
func (r SubmissionRole) IsStaffViewer() bool {
	switch r {
	case SubmissionRoleAdmin, SubmissionRoleProblemMaintainer, SubmissionRoleAssessmentManager, SubmissionRoleAssessmentGrader:
		return true
	default:
		return false
	}
}

// CanManageEvaluation reports whether the role permits canceling or rejudging an Evaluation.
// Assessment Grader is explicitly excluded per ADR-0007.
func (r SubmissionRole) CanManageEvaluation() bool {
	switch r {
	case SubmissionRoleAdmin, SubmissionRoleProblemMaintainer, SubmissionRoleAssessmentManager:
		return true
	default:
		return false
	}
}

// CanListReviews reports whether the role permits listing Review Records on an Evaluation.
// Assessment Grader cannot inspect reviews on their own Submission.
func (r SubmissionRole) CanListReviews(isSelf bool) bool {
	if !r.IsStaffViewer() {
		return false
	}
	if r == SubmissionRoleAssessmentGrader && isSelf {
		return false
	}
	return true
}

// CanCreateReview reports whether the role permits appending a Review Record (and optionally
// waiving late penalties). Assessment Grader cannot grade their own Submission or waive late penalties.
func (r SubmissionRole) CanCreateReview(isSelf, waiveLatePenalty bool) bool {
	if !r.CanListReviews(isSelf) {
		return false
	}
	if waiveLatePenalty && r != SubmissionRoleAdmin && r != SubmissionRoleAssessmentManager {
		return false
	}
	return true
}

// IsDiagnosticStaff reports whether the role belongs to Tier 1 (Admin) or Tier 2 (Problem Maintainer / Assessment Manager)
// for 3-tier DiagnosticSummary redaction.
func (r SubmissionRole) IsDiagnosticStaff() bool {
	return r.CanManageEvaluation()
}

// CanReadDiagnosticOverflow reports whether the role may hydrate an overflow DiagnosticSummary blob
// for the given error category.
func (r SubmissionRole) CanReadDiagnosticOverflow(errorCategory string) bool {
	if r == SubmissionRoleAdmin {
		return true
	}
	return r.IsDiagnosticStaff() && errorCategory == "PROBLEM_CONFIG_INVALID"
}
