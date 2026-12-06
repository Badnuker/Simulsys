package rbac_test

import (
	"testing"
	"time"

	"simulsys/internal/panel/rbac"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

func TestAllowsScope_ImplicationMatrix(t *testing.T) {
	cases := []struct {
		name     string
		scopes   []string
		required string
		want     bool
	}{
		{name: "exact read match", scopes: []string{rbac.ScopeProblemsRead}, required: rbac.ScopeProblemsRead, want: true},
		{name: "read does not imply write", scopes: []string{rbac.ScopeProblemsRead}, required: rbac.ScopeProblemsWrite, want: false},
		{name: "problems write implies read", scopes: []string{rbac.ScopeProblemsWrite}, required: rbac.ScopeProblemsRead, want: true},
		{name: "assessments write implies read", scopes: []string{rbac.ScopeAssessmentsWrite}, required: rbac.ScopeAssessmentsRead, want: true},
		{name: "submissions write implies read", scopes: []string{rbac.ScopeSubmissionsWrite}, required: rbac.ScopeSubmissionsRead, want: true},
		{name: "submissions write does NOT imply reviews write", scopes: []string{rbac.ScopeSubmissionsWrite}, required: rbac.ScopeReviewsWrite, want: false},
		{name: "reviews write matches reviews write", scopes: []string{rbac.ScopeReviewsWrite}, required: rbac.ScopeReviewsWrite, want: true},
		{name: "reviews write does NOT imply submissions write", scopes: []string{rbac.ScopeReviewsWrite}, required: rbac.ScopeSubmissionsWrite, want: false},
		{name: "admin satisfies problems read", scopes: []string{rbac.ScopeAdmin}, required: rbac.ScopeProblemsRead, want: true},
		{name: "admin satisfies reviews write", scopes: []string{rbac.ScopeAdmin}, required: rbac.ScopeReviewsWrite, want: true},
		{name: "admin satisfies admin", scopes: []string{rbac.ScopeAdmin}, required: rbac.ScopeAdmin, want: true},
		{name: "unknown required scope rejected even for admin", scopes: []string{rbac.ScopeAdmin}, required: "bogus:scope", want: false},
		{name: "empty scopes denied", scopes: nil, required: rbac.ScopeSubmissionsRead, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rbac.AllowsScope(tc.scopes, tc.required); got != tc.want {
				t.Fatalf("AllowsScope(%v, %q) = %v, want %v", tc.scopes, tc.required, got, tc.want)
			}
		})
	}

	if !rbac.AllowsAnyScope([]string{rbac.ScopeReviewsWrite}, rbac.ScopeSubmissionsRead, rbac.ScopeReviewsWrite) {
		t.Fatal("expected reviews:write PAT to pass AllowsAnyScope(submissions:read, reviews:write)")
	}
	if rbac.AllowsAnyScope([]string{rbac.ScopeProblemsRead}, rbac.ScopeSubmissionsRead, rbac.ScopeReviewsWrite) {
		t.Fatal("expected problems:read PAT to fail AllowsAnyScope(submissions:read, reviews:write)")
	}
}

func TestResolveSubmissionRole_AndActionMatrix(t *testing.T) {
	cases := []struct {
		name string
		in   rbac.SubmissionRoleInput
		want rbac.SubmissionRole
	}{
		{
			name: "admin always wins",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleAdmin, InAssessment: true},
			want: rbac.SubmissionRoleAdmin,
		},
		{
			name: "assessment manager",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleInstructor, InAssessment: true, AssessmentStaffRole: "manager"},
			want: rbac.SubmissionRoleAssessmentManager,
		},
		{
			name: "assessment grader",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleStudent, InAssessment: true, AssessmentStaffRole: "grader"},
			want: rbac.SubmissionRoleAssessmentGrader,
		},
		{
			name: "problem maintainer gets NO authority inside assessment (ADR-0007)",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleInstructor, InAssessment: true, IsProblemMaintainer: true},
			want: rbac.SubmissionRoleNone,
		},
		{
			name: "problem maintainer has full access in free practice",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleInstructor, InAssessment: false, IsProblemMaintainer: true},
			want: rbac.SubmissionRoleProblemMaintainer,
		},
		{
			name: "owner student in assessment",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleStudent, InAssessment: true, IsOwner: true},
			want: rbac.SubmissionRoleOwnerStudent,
		},
		{
			name: "unrelated student denied",
			in:   rbac.SubmissionRoleInput{GlobalRole: rbac.RoleStudent, InAssessment: false, IsOwner: false},
			want: rbac.SubmissionRoleNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rbac.ResolveSubmissionRole(tc.in); got != tc.want {
				t.Fatalf("ResolveSubmissionRole(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Action permissions per ADR-0007.
	if !rbac.SubmissionRoleAdmin.CanManageEvaluation() ||
		!rbac.SubmissionRoleProblemMaintainer.CanManageEvaluation() ||
		!rbac.SubmissionRoleAssessmentManager.CanManageEvaluation() {
		t.Fatal("expected Admin / ProblemMaintainer / AssessmentManager to manage evaluations")
	}
	if rbac.SubmissionRoleAssessmentGrader.CanManageEvaluation() || rbac.SubmissionRoleOwnerStudent.CanManageEvaluation() {
		t.Fatal("Assessment Grader and Owner Student must NOT cancel or rejudge")
	}

	// Assessment Grader cannot review or list reviews on their own Submission, nor waive late penalty.
	if rbac.SubmissionRoleAssessmentGrader.CanListReviews(true) || rbac.SubmissionRoleAssessmentGrader.CanCreateReview(true, false) {
		t.Fatal("Assessment Grader must NOT list or create reviews on their own Submission")
	}
	if !rbac.SubmissionRoleAssessmentGrader.CanCreateReview(false, false) {
		t.Fatal("Assessment Grader must be allowed to create review on another student's Submission")
	}
	if rbac.SubmissionRoleAssessmentGrader.CanCreateReview(false, true) {
		t.Fatal("Assessment Grader must NOT waive late penalty")
	}
	if rbac.SubmissionRoleProblemMaintainer.CanCreateReview(false, true) {
		t.Fatal("Problem Maintainer must NOT waive Assessment late penalty")
	}
	if !rbac.SubmissionRoleAssessmentManager.CanCreateReview(false, true) || !rbac.SubmissionRoleAdmin.CanCreateReview(false, true) {
		t.Fatal("Admin and Assessment Manager must be allowed to waive late penalty")
	}
}

func TestVisibilityPolicy_RedactGradeReport_LiveProgress_AndFields(t *testing.T) {
	floatPtr := func(v float64) *float64 { return &v }
	strPtr := func(v string) *string { return &v }

	sampleReport := func() *gradereport.GradeReport {
		v := gradereport.VerdictPartial
		return &gradereport.GradeReport{
			Verdict:               &v,
			NormalizedScore:       floatPtr(0.5),
			RawScore:              floatPtr(50),
			RawMaxScore:           floatPtr(100),
			Summary:               "secret summary",
			Metrics:               map[string]any{"cpu_ms": 12},
			InternalFullReportRef: &gradereport.ArtifactRefReport{SHA256: "internal-overflow"},
			Stages: []gradereport.StageReport{
				{
					StageID:      "run",
					Verdict:      gradereport.VerdictWrongAnswer,
					MaxAttemptNo: 2,
					CaseRuns: []gradereport.CaseRunReport{
						{CaseID: "pub", Verdict: gradereport.VerdictAccepted, Visibility: gradereport.VisibilityPublic, Note: "ok", Metrics: map[string]any{"ms": 1}, DispatchAttempt: 1},
						{CaseID: "after", Verdict: gradereport.VerdictWrongAnswer, Visibility: gradereport.VisibilityAfterClose, Note: "diff"},
						{CaseID: "hidden", Verdict: gradereport.VerdictWrongAnswer, Visibility: gradereport.VisibilityHidden, Note: "secret"},
					},
				},
			},
			ScoreItems: []gradereport.ScoreItemReport{
				{ID: "s1", Visibility: gradereport.VisibilityPublic, Comment: "good"},
				{ID: "s2", Visibility: gradereport.VisibilityAfterClose, Comment: "after-close"},
				{ID: "s3", Visibility: gradereport.VisibilityHidden, Comment: "hidden"},
			},
			Artifacts: []gradereport.ArtifactRefReport{
				{Name: "a_pub", Visibility: gradereport.VisibilityPublic},
				{Name: "a_after", Visibility: gradereport.VisibilityAfterClose},
				{Name: "a_hidden", Visibility: gradereport.VisibilityHidden},
			},
		}
	}

	// Staff always receives full report with InternalFullReportRef stripped.
	staffPol := rbac.ResolveVisibility(rbac.SubmissionRoleAssessmentGrader, true, rbac.VisibilityNone, rbac.VisibilityNone, false)
	staffRep := staffPol.RedactGradeReport(rbac.SubmissionRoleAssessmentGrader, sampleReport())
	if staffRep.InternalFullReportRef != nil {
		t.Fatal("InternalFullReportRef must always be stripped")
	}
	if len(staffRep.Stages[0].CaseRuns) != 3 || len(staffRep.Artifacts) != 3 {
		t.Fatalf("expected unredacted report for staff, got cases=%d artifacts=%d", len(staffRep.Stages[0].CaseRuns), len(staffRep.Artifacts))
	}

	// Student: VisibilityNone hides report, fields, artifacts, and live progress.
	nonePol := rbac.ResolveVisibility(rbac.SubmissionRoleOwnerStudent, true, rbac.VisibilityNone, rbac.VisibilityFullFeedback, false)
	if nonePol.AllowsReportLoad() || nonePol.AllowsSubmissionArtifactDownload(rbac.SubmissionRoleOwnerStudent) {
		t.Fatal("VisibilityNone must disallow report load and artifact download for student")
	}
	if nonePol.RedactGradeReport(rbac.SubmissionRoleOwnerStudent, sampleReport()) != nil {
		t.Fatal("expected nil report under VisibilityNone")
	}
	fields := nonePol.RedactEvaluationFields(rbac.EvaluationSummaryFields{
		Summary: "s", Verdict: strPtr("Accepted"), AutoNormalizedScore: floatPtr(1), EffectiveNormalizedScore: floatPtr(1), DiagnosticSummary: "d",
	}, true)
	if fields.Summary != "" || fields.Verdict != nil || fields.AutoNormalizedScore != nil || fields.EffectiveNormalizedScore != nil || fields.DiagnosticSummary != nil {
		t.Fatalf("expected all sensitive evaluation fields cleared under VisibilityNone, got %+v", fields)
	}

	// Student: VisibilityScoreAndVerdictOnly strips details and hides AutoNormalizedScore when reviewed.
	scorePol := rbac.ResolveVisibility(rbac.SubmissionRoleOwnerStudent, true, rbac.VisibilityScoreAndVerdictOnly, rbac.VisibilityFullFeedback, false)
	scoreRep := scorePol.RedactGradeReport(rbac.SubmissionRoleOwnerStudent, sampleReport())
	if scoreRep == nil || scoreRep.NormalizedScore == nil || len(scoreRep.Stages) != 0 || len(scoreRep.ScoreItems) != 0 {
		t.Fatalf("unexpected score_and_verdict_only report: %+v", scoreRep)
	}
	reviewedFields := scorePol.RedactEvaluationFields(rbac.EvaluationSummaryFields{
		Summary: "s", Verdict: strPtr("Partial"), AutoNormalizedScore: floatPtr(0.5), EffectiveNormalizedScore: floatPtr(0.8),
	}, true)
	if reviewedFields.AutoNormalizedScore != nil || reviewedFields.EffectiveNormalizedScore == nil || reviewedFields.Summary != "" {
		t.Fatalf("expected reviewed score_and_verdict_only to hide auto score & summary, got %+v", reviewedFields)
	}

	// Student: VisibilityCaseSummary during assessment shows only public cases without notes/metrics/artifacts.
	casePol := rbac.ResolveVisibility(rbac.SubmissionRoleOwnerStudent, true, rbac.VisibilityCaseSummary, rbac.VisibilityFullFeedback, false)
	caseRep := casePol.RedactGradeReport(rbac.SubmissionRoleOwnerStudent, sampleReport())
	if len(caseRep.Stages) != 1 || len(caseRep.Stages[0].CaseRuns) != 1 || caseRep.Stages[0].CaseRuns[0].CaseID != "pub" {
		t.Fatalf("expected only public case under during-assessment case_summary, got %+v", caseRep.Stages)
	}
	if caseRep.Stages[0].CaseRuns[0].Note != "" || caseRep.Stages[0].Verdict != "" || len(caseRep.Artifacts) != 0 || caseRep.Summary != "" {
		t.Fatalf("expected case_summary details stripped, got %+v", caseRep)
	}
	if casePol.AllowsSubmissionArtifactDownload(rbac.SubmissionRoleOwnerStudent) {
		t.Fatal("case_summary must deny student artifact download")
	}

	// Student: VisibilityFullFeedback after close exposes public + after_close (still excludes hidden).
	afterPol := rbac.ResolveVisibility(rbac.SubmissionRoleOwnerStudent, true, rbac.VisibilityNone, rbac.VisibilityFullFeedback, true)
	afterRep := afterPol.RedactGradeReport(rbac.SubmissionRoleOwnerStudent, sampleReport())
	if len(afterRep.Stages[0].CaseRuns) != 2 || len(afterRep.ScoreItems) != 2 || len(afterRep.Artifacts) != 2 {
		t.Fatalf("expected public+after_close items after close, got cases=%d items=%d artifacts=%d",
			len(afterRep.Stages[0].CaseRuns), len(afterRep.ScoreItems), len(afterRep.Artifacts))
	}
	if !afterPol.AllowsSubmissionArtifactDownload(rbac.SubmissionRoleOwnerStudent) {
		t.Fatal("full_feedback must permit student artifact download gate")
	}

	// LiveProgress redaction: staff sees log_tail; student full_feedback drops log_tail; case_summary drops units; score/none returns nil.
	snap := &stageddag.LiveProgressSnapshot{
		CompletedCases: 2,
		TotalCases:     5,
		UpdatedAt:      time.Now().UTC(),
		Stages: []stageddag.LiveStageProgress{{
			StageID:        "run",
			CompletedCases: 2,
			TotalCases:     5,
			Units:          []stageddag.LiveUnitProgress{{UnitID: "u1", CompletedCases: 2, TotalCases: 5, LogTail: "secret stdout"}},
		}},
	}
	if got := nonePol.RedactLiveProgress(rbac.SubmissionRoleAssessmentGrader, snap); got != snap {
		t.Fatal("staff must receive full unredacted live progress")
	}
	if got := scorePol.RedactLiveProgress(rbac.SubmissionRoleOwnerStudent, snap); got != nil {
		t.Fatalf("score_and_verdict_only must hide live progress from student, got %+v", got)
	}
	if got := casePol.RedactLiveProgress(rbac.SubmissionRoleOwnerStudent, snap); got == nil || len(got.Stages[0].Units) != 0 {
		t.Fatalf("case_summary must strip units from student live progress, got %+v", got)
	}
	if got := afterPol.RedactLiveProgress(rbac.SubmissionRoleOwnerStudent, snap); got == nil || len(got.Stages[0].Units) != 1 || got.Stages[0].Units[0].LogTail != "" {
		t.Fatalf("full_feedback must strip log_tail from student live progress, got %+v", got)
	}
}

func TestRedactDiagnosticSummary_ThreeTier(t *testing.T) {
	infraDiag := map[string]any{
		"evaluation_id":  "eval-1",
		"error_category": "PLUGIN_CRASH",
		"message":        "segfault at 0xdeadbeef",
		"details":        map[string]any{"stack": "secret"},
	}
	configDiag := map[string]any{
		"evaluation_id":  "eval-1",
		"error_category": "PROBLEM_CONFIG_INVALID",
		"message":        "missing test case 3",
		"details":        map[string]any{"field": "cases[2]"},
	}

	// Tier 1 (Admin): full diagnostic payload.
	adminGot := rbac.RedactDiagnosticSummary(rbac.SubmissionRoleAdmin, "eval-1", infraDiag, "generic")
	if adminGot["message"] != "segfault at 0xdeadbeef" {
		t.Fatalf("Admin must see full diagnostic, got %+v", adminGot)
	}

	// Tier 2 (Problem Maintainer / Assessment Manager): hides infra details, exposes PROBLEM_CONFIG_INVALID details.
	mgrInfra := rbac.RedactDiagnosticSummary(rbac.SubmissionRoleAssessmentManager, "eval-1", infraDiag, "generic")
	if mgrInfra["error_category"] != "PLUGIN_CRASH" || mgrInfra["message"] != nil || mgrInfra["details"] != nil {
		t.Fatalf("Tier 2 must sanitize infra diagnostics, got %+v", mgrInfra)
	}
	mgrCfg := rbac.RedactDiagnosticSummary(rbac.SubmissionRoleProblemMaintainer, "eval-1", configDiag, "generic")
	if mgrCfg["error_category"] != "PROBLEM_CONFIG_INVALID" || mgrCfg["message"] != "missing test case 3" || mgrCfg["details"] == nil {
		t.Fatalf("Tier 2 must expose PROBLEM_CONFIG_INVALID details, got %+v", mgrCfg)
	}

	// Tier 3 (Assessment Grader / Owner Student): safe generic fallback only.
	for _, role := range []rbac.SubmissionRole{rbac.SubmissionRoleAssessmentGrader, rbac.SubmissionRoleOwnerStudent} {
		got := rbac.RedactDiagnosticSummary(role, "eval-1", configDiag, "generic")
		if got["verdict"] != gradereport.VerdictSystemError || got["message"] != "generic" || got["error_category"] != nil {
			t.Fatalf("Tier 3 role %q must receive safe generic envelope, got %+v", role, got)
		}
	}
}
