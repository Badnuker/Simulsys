package rbac

import (
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

// Two-phase Assessment feedback visibility levels.
const (
	VisibilityNone                = "none"
	VisibilityScoreAndVerdictOnly = "score_and_verdict_only"
	VisibilityCaseSummary         = "case_summary"
	VisibilityFullFeedback        = "full_feedback"
)

// IsValidVisibilityLevel reports whether level is a recognized Assessment feedback visibility level.
func IsValidVisibilityLevel(level string) bool {
	switch level {
	case VisibilityNone, VisibilityScoreAndVerdictOnly, VisibilityCaseSummary, VisibilityFullFeedback:
		return true
	default:
		return false
	}
}

// VisibilityPolicy encapsulates the active visibility level and assessment-closure state
// governing Grade Report, live progress, Evaluation summary, and artifact access.
type VisibilityPolicy struct {
	Level      string
	AfterClose bool
}

// FullVisibility returns an unrestricted feedback visibility policy (used for staff and free practice).
func FullVisibility() VisibilityPolicy {
	return VisibilityPolicy{Level: VisibilityFullFeedback}
}

// HiddenVisibility returns a fail-closed visibility policy hiding all feedback details.
func HiddenVisibility() VisibilityPolicy {
	return VisibilityPolicy{Level: VisibilityNone}
}

// ResolveVisibility computes the effective VisibilityPolicy for role in a Submission's context.
func ResolveVisibility(role SubmissionRole, inAssessment bool, duringLevel, afterLevel string, afterClose bool) VisibilityPolicy {
	if role != SubmissionRoleOwnerStudent || !inAssessment {
		return FullVisibility()
	}
	if afterClose {
		return VisibilityPolicy{Level: afterLevel, AfterClose: true}
	}
	return VisibilityPolicy{Level: duringLevel, AfterClose: false}
}

// AllowsTag reports whether an individual Case Run, Score Item, or ArtifactRef visibility tag
// is visible to a student under this policy.
func (v VisibilityPolicy) AllowsTag(tag string) bool {
	switch gradereport.NormalizeVisibility(tag) {
	case gradereport.VisibilityPublic:
		return true
	case gradereport.VisibilityAfterClose:
		return v.AfterClose
	default:
		return false
	}
}

// AllowsReportLoad reports whether loading the Grade Report is permitted under this policy.
func (v VisibilityPolicy) AllowsReportLoad() bool {
	return v.Level != VisibilityNone
}

// AllowsDiagnosticLoad reports whether loading the DiagnosticSummary is permitted under this policy.
func (v VisibilityPolicy) AllowsDiagnosticLoad() bool {
	return v.Level != VisibilityNone
}

// AllowsSubmissionArtifactDownload reports whether role satisfies the visibility gate for
// downloading a Submission artifact (before checking blob reference presence).
func (v VisibilityPolicy) AllowsSubmissionArtifactDownload(role SubmissionRole) bool {
	if !role.CanReadSubmission() {
		return false
	}
	if role == SubmissionRoleOwnerStudent && v.Level != VisibilityFullFeedback {
		return false
	}
	return true
}

// EvaluationSummaryFields holds the mutable visibility-sensitive top-level Evaluation fields.
type EvaluationSummaryFields struct {
	Summary                  string
	Verdict                  *string
	AutoNormalizedScore      *float64
	EffectiveNormalizedScore *float64
	DiagnosticSummary        any
}

// RedactEvaluationFields zeroes top-level Evaluation fields hidden by this VisibilityPolicy.
func (v VisibilityPolicy) RedactEvaluationFields(fields EvaluationSummaryFields, reviewed bool) EvaluationSummaryFields {
	if v.Level != VisibilityFullFeedback {
		fields.Summary = ""
	}
	if v.Level == VisibilityScoreAndVerdictOnly && reviewed {
		fields.AutoNormalizedScore = nil
	}
	if v.Level == VisibilityNone {
		fields.Verdict = nil
		fields.AutoNormalizedScore = nil
		fields.EffectiveNormalizedScore = nil
		fields.DiagnosticSummary = nil
	}
	return fields
}

// RedactGradeReport strips server-internal overflow pointers and applies role/visibility filtering
// to report in place (returning nil when hidden).
func (v VisibilityPolicy) RedactGradeReport(role SubmissionRole, report *gradereport.GradeReport) *gradereport.GradeReport {
	if report == nil {
		return nil
	}
	report.InternalFullReportRef = nil
	if role != SubmissionRoleOwnerStudent {
		return report
	}
	if v.Level == VisibilityNone {
		return nil
	}
	if v.Level == VisibilityScoreAndVerdictOnly {
		return &gradereport.GradeReport{
			Verdict:         report.Verdict,
			NormalizedScore: report.NormalizedScore,
		}
	}
	casesOnly := v.Level == VisibilityCaseSummary
	for i := range report.Stages {
		stage := &report.Stages[i]
		cases := stage.CaseRuns[:0]
		for _, c := range stage.CaseRuns {
			if !v.AllowsTag(c.Visibility) {
				continue
			}
			if casesOnly {
				c.Note = ""
				c.Metrics = nil
				c.DispatchAttempt = 0
			}
			cases = append(cases, c)
		}
		if len(cases) != len(stage.CaseRuns) {
			stage.Verdict = ""
		}
		if casesOnly {
			stage.MaxAttemptNo = 0
		}
		stage.CaseRuns = cases
	}
	stages := report.Stages[:0]
	for _, stage := range report.Stages {
		if len(stage.CaseRuns) > 0 {
			stages = append(stages, stage)
		}
	}
	report.Stages = stages

	items := report.ScoreItems[:0]
	for _, item := range report.ScoreItems {
		if !v.AllowsTag(item.Visibility) {
			continue
		}
		if casesOnly {
			item.Comment = ""
		}
		items = append(items, item)
	}
	report.ScoreItems = items

	if casesOnly {
		report.Artifacts = nil
		report.ReviewComment = ""
		report.ReferenceAnswerMD = ""
		report.RawMaxScore = nil
		report.RawScore = nil
		report.Metrics = nil
		report.Summary = ""
	} else {
		artifacts := report.Artifacts[:0]
		for _, artifact := range report.Artifacts {
			if v.AllowsTag(artifact.Visibility) {
				artifacts = append(artifacts, artifact)
			}
		}
		report.Artifacts = artifacts
	}
	return report
}

// RedactLiveProgress enforces role and visibility filtering over an in-memory LiveProgressSnapshot.
func (v VisibilityPolicy) RedactLiveProgress(role SubmissionRole, snap *stageddag.LiveProgressSnapshot) *stageddag.LiveProgressSnapshot {
	if snap == nil {
		return nil
	}
	if role.IsStaffViewer() {
		return snap
	}
	if role != SubmissionRoleOwnerStudent {
		return nil
	}
	switch v.Level {
	case VisibilityNone, VisibilityScoreAndVerdictOnly:
		return nil
	case VisibilityCaseSummary:
		out := &stageddag.LiveProgressSnapshot{
			CompletedCases: snap.CompletedCases,
			TotalCases:     snap.TotalCases,
			UpdatedAt:      snap.UpdatedAt,
		}
		if len(snap.Stages) > 0 {
			out.Stages = make([]stageddag.LiveStageProgress, len(snap.Stages))
			for i, st := range snap.Stages {
				out.Stages[i] = stageddag.LiveStageProgress{
					StageID:        st.StageID,
					CompletedCases: st.CompletedCases,
					TotalCases:     st.TotalCases,
				}
			}
		}
		return out
	case VisibilityFullFeedback:
		out := &stageddag.LiveProgressSnapshot{
			CompletedCases: snap.CompletedCases,
			TotalCases:     snap.TotalCases,
			UpdatedAt:      snap.UpdatedAt,
		}
		if len(snap.Stages) > 0 {
			out.Stages = make([]stageddag.LiveStageProgress, len(snap.Stages))
			for i, st := range snap.Stages {
				units := make([]stageddag.LiveUnitProgress, len(st.Units))
				for j, u := range st.Units {
					units[j] = stageddag.LiveUnitProgress{
						UnitID:         u.UnitID,
						CompletedCases: u.CompletedCases,
						TotalCases:     u.TotalCases,
						UpdatedAt:      u.UpdatedAt,
					}
				}
				out.Stages[i] = stageddag.LiveStageProgress{
					StageID:        st.StageID,
					CompletedCases: st.CompletedCases,
					TotalCases:     st.TotalCases,
					Units:          units,
				}
			}
		}
		return out
	default:
		return nil
	}
}

// RedactDiagnosticSummary applies 3-tier redaction to a failed Evaluation's diagnostic payload:
//   - Tier 1 (Admin): full parsed payload (or safe fallback if parsed is nil).
//   - Tier 2 (Problem Maintainer / Assessment Manager): full details ONLY for PROBLEM_CONFIG_INVALID;
//     otherwise sanitized {evaluation_id, error_category}.
//   - Tier 3 (Assessment Grader / Owner Student): safe generic SystemError envelope only.
func RedactDiagnosticSummary(role SubmissionRole, evaluationID string, parsed map[string]any, fallbackMessage string) map[string]any {
	safe := map[string]any{
		"evaluation_id": evaluationID,
		"verdict":       gradereport.VerdictSystemError,
		"message":       fallbackMessage,
	}
	if !role.IsDiagnosticStaff() || parsed == nil {
		return safe
	}
	if role == SubmissionRoleAdmin {
		return parsed
	}
	cat, _ := parsed["error_category"].(string)
	if cat == "PROBLEM_CONFIG_INVALID" {
		return map[string]any{
			"evaluation_id":  evaluationID,
			"error_category": cat,
			"message":        parsed["message"],
			"details":        parsed["details"],
		}
	}
	return map[string]any{
		"evaluation_id":  evaluationID,
		"error_category": cat,
	}
}
