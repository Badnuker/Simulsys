package gradereport

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

// Canonical Evaluation lifecycle statuses (six states).
const (
	StatusPending        = "Pending"
	StatusRunning        = "Running"
	StatusAwaitingReview = "AwaitingReview"
	StatusCompleted      = "Completed"
	StatusFailed         = "Failed"
	StatusCanceled       = "Canceled"
)

// Canonical Verdict values (independent of the Evaluation lifecycle).
const (
	VerdictAccepted            = "Accepted"
	VerdictPartial             = "Partial"
	VerdictWrongAnswer         = "WrongAnswer"
	VerdictCompileError        = "CompileError"
	VerdictTimeLimitExceeded   = "TimeLimitExceeded"
	VerdictMemoryLimitExceeded = "MemoryLimitExceeded"
	VerdictOutputLimitExceeded = "OutputLimitExceeded"
	VerdictRuntimeError        = "RuntimeError"
	VerdictSystemError         = "SystemError"
	VerdictSkipped             = "Skipped"
	VerdictGraded              = "Graded"
	VerdictSelfCheck           = "SelfCheck"
)

// Canonical visibility tags for Case Runs, Score Items, and ArtifactRefs.
const (
	VisibilityPublic     = "public"
	VisibilityHidden     = "hidden"
	VisibilityAfterClose = "after_close"
)

var (
	ErrReportTooLarge = errors.New("grade_report_json exceeds 64 MiB")
	// ErrInvalidOutput indicates a violation of dual-side plugin output invariants.
	ErrInvalidOutput = errors.New("invalid plugin grade report output")
)

// MaxAutoReportBytes bounds automatic report payloads at both control-plane peers.
const MaxAutoReportBytes = 64 * 1024 * 1024

// GradeReport is the canonical immutable Grade Report JSON structure produced by an Evaluation.
type GradeReport struct {
	Verdict               *string             `json:"verdict"`
	NormalizedScore       *float64            `json:"normalized_score"`
	RawScore              *float64            `json:"raw_score,omitempty"`
	RawMaxScore           *float64            `json:"raw_max_score,omitempty"`
	Summary               string              `json:"summary,omitempty"`
	Stages                []StageReport       `json:"stages,omitempty"`
	ScoreItems            []ScoreItemReport   `json:"score_items,omitempty"`
	Metrics               map[string]any      `json:"metrics,omitempty"`
	Artifacts             []ArtifactRefReport `json:"artifacts,omitempty"`
	InternalFullReportRef *ArtifactRefReport  `json:"internal_full_report_ref,omitempty"`
	ScoreOverriddenBy     *string             `json:"score_overridden_by,omitempty"`
	ReviewComment         string              `json:"review_comment,omitempty"`
	ReferenceAnswerMD     string              `json:"reference_answer_md,omitempty"`
	SelfCheck             *SelfCheckFeedback  `json:"self_check,omitempty"`
}

// SelfCheckFeedback is projected from the submitted revision, including after archival.
type SelfCheckFeedback struct {
	StatementMD         string          `json:"statement_md"`
	PublicProblemConfig json.RawMessage `json:"public_problem_config"`
	ReferenceStatus     string          `json:"reference_status"`
}

// StageReport represents a logical Stage inside a Grade Report.
type StageReport struct {
	StageID      string          `json:"stage_id"`
	Kind         string          `json:"kind,omitempty"`
	Verdict      string          `json:"verdict,omitempty"`
	MaxAttemptNo int32           `json:"max_attempt_no,omitempty"`
	CaseRuns     []CaseRunReport `json:"case_runs,omitempty"`
}

// CaseRunReport represents a single atomic Case Run inside a Stage.
type CaseRunReport struct {
	CaseID          string         `json:"case_id"`
	Verdict         string         `json:"verdict"`
	Visibility      string         `json:"visibility,omitempty"`
	DispatchAttempt int32          `json:"dispatch_attempt,omitempty"`
	Note            string         `json:"note,omitempty"`
	Metrics         map[string]any `json:"metrics,omitempty"`
}

// ScoreItemReport represents a logical Score Item breakdown (objective item, subtask, or rubric item).
type ScoreItemReport struct {
	ID         string   `json:"id"`
	Label      string   `json:"label,omitempty"`
	Score      *float64 `json:"score"`
	MaxScore   float64  `json:"max_score"`
	Verdict    *string  `json:"verdict,omitempty"`
	Comment    string   `json:"comment,omitempty"`
	Visibility string   `json:"visibility,omitempty"`
}

// ArtifactRefReport is the JSON representation of an immutable ArtifactRef inside a Grade Report.
type ArtifactRefReport struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Kind       string `json:"kind,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Label      string `json:"label,omitempty"`
}

// IsValidAutoTopLevelVerdict reports whether v is one of the 9 automatic top-level Verdicts
// (excluding Skipped and the Panel-assigned Graded and SelfCheck).
func IsValidAutoTopLevelVerdict(v string) bool {
	switch v {
	case VerdictAccepted,
		VerdictPartial,
		VerdictWrongAnswer,
		VerdictCompileError,
		VerdictTimeLimitExceeded,
		VerdictMemoryLimitExceeded,
		VerdictOutputLimitExceeded,
		VerdictRuntimeError,
		VerdictSystemError:
		return true
	default:
		return false
	}
}

// IsValidEvaluationTopLevelVerdict reports whether v is a legal top-level Evaluation Verdict
// (including Panel-assigned verdicts; Skipped is strictly Stage/Case Run only).
func IsValidEvaluationTopLevelVerdict(v string) bool {
	return IsValidAutoTopLevelVerdict(v) || v == VerdictGraded || v == VerdictSelfCheck
}

// IsValidVisibility reports whether vis is empty (default public) or one of public, hidden, after_close.
func IsValidVisibility(vis string) bool {
	switch vis {
	case "", VisibilityPublic, VisibilityHidden, VisibilityAfterClose:
		return true
	default:
		return false
	}
}

// NormalizeVisibility defaults empty visibility to "public".
func NormalizeVisibility(vis string) string {
	if vis == "" {
		return VisibilityPublic
	}
	return vis
}

// ValidateAutoOutput parses reportJSON and enforces dual-side (Judge Node & Panel) plugin output invariants.
func ValidateAutoOutput(mode simulsysv1.CompletionMode, reportJSON []byte) (*GradeReport, error) {
	if len(reportJSON) > MaxAutoReportBytes {
		return nil, ErrReportTooLarge
	}
	if len(reportJSON) == 0 {
		return nil, fmt.Errorf("%w: empty grade_report_json", ErrInvalidOutput)
	}
	var rep GradeReport
	if err := json.Unmarshal(reportJSON, &rep); err != nil {
		return nil, fmt.Errorf("%w: malformed grade_report_json: %v", ErrInvalidOutput, err)
	}
	if err := ValidateReportInvariants(mode, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

// ValidateReportInvariants enforces dual-side invariants on a parsed GradeReport for an automatic plugin response:
//   - COMPLETED: verdict MUST be non-null and one of the 9 automatic verdicts;
//     normalized_score MUST be non-null, finite, and in [0, 1].
//   - AWAITING_REVIEW: verdict MUST be null AND normalized_score MUST be null.
func ValidateReportInvariants(mode simulsysv1.CompletionMode, rep *GradeReport) error {
	if rep == nil {
		return fmt.Errorf("%w: nil grade report", ErrInvalidOutput)
	}
	switch mode {
	case simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED:
		if rep.Verdict == nil {
			return fmt.Errorf("%w: COMPLETED evaluation must have non-null verdict", ErrInvalidOutput)
		}
		if *rep.Verdict == VerdictSkipped || *rep.Verdict == VerdictGraded || *rep.Verdict == VerdictSelfCheck {
			return fmt.Errorf("%w: automatic top-level result must not return verdict %q", ErrInvalidOutput, *rep.Verdict)
		}
		if !IsValidAutoTopLevelVerdict(*rep.Verdict) {
			return fmt.Errorf("%w: unrecognized top-level verdict %q", ErrInvalidOutput, *rep.Verdict)
		}
		if rep.NormalizedScore == nil {
			return fmt.Errorf("%w: COMPLETED evaluation must have non-null normalized_score", ErrInvalidOutput)
		}
		score := *rep.NormalizedScore
		if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 1 {
			return fmt.Errorf("%w: normalized_score %v must be finite and within [0, 1]", ErrInvalidOutput, score)
		}

	case simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW:
		if rep.Verdict != nil {
			return fmt.Errorf("%w: AWAITING_REVIEW evaluation must have verdict = null, got %q", ErrInvalidOutput, *rep.Verdict)
		}
		if rep.NormalizedScore != nil {
			return fmt.Errorf("%w: AWAITING_REVIEW evaluation must have normalized_score = null, got %v", ErrInvalidOutput, *rep.NormalizedScore)
		}

	default:
		return fmt.Errorf("%w: unsupported completion_mode %v", ErrInvalidOutput, mode)
	}

	for _, st := range rep.Stages {
		for _, cr := range st.CaseRuns {
			if !IsValidVisibility(cr.Visibility) {
				return fmt.Errorf("%w: invalid case_run visibility %q", ErrInvalidOutput, cr.Visibility)
			}
		}
	}
	for _, a := range rep.Artifacts {
		if !IsValidVisibility(a.Visibility) {
			return fmt.Errorf("%w: invalid artifact visibility %q", ErrInvalidOutput, a.Visibility)
		}
	}
	return nil
}

// ValidateEvaluationStatusVerdict validates the orthogonal Evaluation (status, verdict) invariant:
// - Non-terminal statuses (Pending, Running, AwaitingReview) MUST have verdict == nil.
// - Failed MUST have verdict == "SystemError".
// - Completed MUST have non-nil legal evaluation verdict (never Skipped).
func ValidateEvaluationStatusVerdict(status string, verdict *string) error {
	switch status {
	case StatusPending, StatusRunning, StatusAwaitingReview:
		if verdict != nil {
			return fmt.Errorf("%w: non-terminal status %q must have verdict = null", ErrInvalidOutput, status)
		}
		return nil
	case StatusFailed:
		if verdict == nil || *verdict != VerdictSystemError {
			return fmt.Errorf("%w: Failed evaluation must have verdict = SystemError", ErrInvalidOutput)
		}
		return nil
	case StatusCompleted:
		if verdict == nil || !IsValidEvaluationTopLevelVerdict(*verdict) {
			return fmt.Errorf("%w: Completed evaluation must have a valid non-Skipped verdict", ErrInvalidOutput)
		}
		return nil
	case StatusCanceled:
		return nil
	default:
		return fmt.Errorf("%w: unknown evaluation status %q", ErrInvalidOutput, status)
	}
}

// RedactForFreePracticeStudent returns a deep-filtered copy of rep permitting ONLY "public"
// Case Runs, Score Items, and ArtifactRefs (NEVER "hidden" or "after_close"), and stripping
// internal_full_report_ref.
func RedactForFreePracticeStudent(rep *GradeReport) *GradeReport {
	if rep == nil {
		return nil
	}
	out := &GradeReport{
		Summary: rep.Summary,
	}
	if rep.Verdict != nil {
		v := *rep.Verdict
		out.Verdict = &v
	}
	if rep.NormalizedScore != nil {
		s := *rep.NormalizedScore
		out.NormalizedScore = &s
	}
	if rep.RawScore != nil {
		r := *rep.RawScore
		out.RawScore = &r
	}
	if rep.RawMaxScore != nil {
		m := *rep.RawMaxScore
		out.RawMaxScore = &m
	}
	if rep.ScoreOverriddenBy != nil {
		o := *rep.ScoreOverriddenBy
		out.ScoreOverriddenBy = &o
	}
	if len(rep.Metrics) > 0 {
		out.Metrics = make(map[string]any, len(rep.Metrics))
		for k, v := range rep.Metrics {
			out.Metrics[k] = v
		}
	}

	if len(rep.Stages) > 0 {
		stages := make([]StageReport, 0, len(rep.Stages))
		for _, st := range rep.Stages {
			filteredCases := make([]CaseRunReport, 0, len(st.CaseRuns))
			for _, cr := range st.CaseRuns {
				if NormalizeVisibility(cr.Visibility) == VisibilityPublic {
					filteredCases = append(filteredCases, cr)
				}
			}
			stages = append(stages, StageReport{
				StageID:      st.StageID,
				Kind:         st.Kind,
				Verdict:      st.Verdict,
				MaxAttemptNo: st.MaxAttemptNo,
				CaseRuns:     filteredCases,
			})
		}
		out.Stages = stages
	}

	if len(rep.ScoreItems) > 0 {
		items := make([]ScoreItemReport, 0, len(rep.ScoreItems))
		for _, si := range rep.ScoreItems {
			if NormalizeVisibility(si.Visibility) == VisibilityPublic {
				items = append(items, si)
			}
		}
		out.ScoreItems = items
	}

	if len(rep.Artifacts) > 0 {
		arts := make([]ArtifactRefReport, 0, len(rep.Artifacts))
		for _, a := range rep.Artifacts {
			if NormalizeVisibility(a.Visibility) == VisibilityPublic {
				arts = append(arts, a)
			}
		}
		out.Artifacts = arts
	}

	// internal_full_report_ref is strictly internal to Panel and NEVER exposed to students.
	out.InternalFullReportRef = nil
	return out
}
