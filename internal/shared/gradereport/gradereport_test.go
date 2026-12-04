package gradereport_test

import (
	"math"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/gradereport"
)

func TestValidateAutoOutput_Invariants(t *testing.T) {
	tests := []struct {
		name       string
		mode       simulsysv1.CompletionMode
		reportJSON string
		wantErr    bool
	}{
		{
			name:       "valid COMPLETED Accepted score=1",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Accepted","normalized_score":1.0,"raw_score":10,"raw_max_score":10,"summary":"all correct"}`,
			wantErr:    false,
		},
		{
			name:       "valid COMPLETED Partial score=0.5",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Partial","normalized_score":0.5,"raw_score":5,"raw_max_score":10}`,
			wantErr:    false,
		},
		{
			name:       "valid COMPLETED WrongAnswer score=0",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"WrongAnswer","normalized_score":0}`,
			wantErr:    false,
		},
		{
			name:       "valid AWAITING_REVIEW null verdict and null score",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW,
			reportJSON: `{"verdict":null,"normalized_score":null,"summary":"precheck passed"}`,
			wantErr:    false,
		},
		{
			name:       "reject UNSPECIFIED completion_mode",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_UNSPECIFIED,
			reportJSON: `{"verdict":"Accepted","normalized_score":1.0}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with Skipped top-level verdict",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Skipped","normalized_score":0}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with Graded top-level verdict",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Graded","normalized_score":1}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with null verdict",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":null,"normalized_score":1}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with unknown verdict",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Banana","normalized_score":1}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with null normalized_score",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Accepted","normalized_score":null}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with normalized_score < 0",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"WrongAnswer","normalized_score":-0.01}`,
			wantErr:    true,
		},
		{
			name:       "reject COMPLETED with normalized_score > 1",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{"verdict":"Accepted","normalized_score":1.0001}`,
			wantErr:    true,
		},
		{
			name:       "reject AWAITING_REVIEW with non-null verdict",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW,
			reportJSON: `{"verdict":"Accepted","normalized_score":null}`,
			wantErr:    true,
		},
		{
			name:       "reject AWAITING_REVIEW with non-null normalized_score",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW,
			reportJSON: `{"verdict":null,"normalized_score":0.5}`,
			wantErr:    true,
		},
		{
			name:       "reject malformed JSON",
			mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			reportJSON: `{not-json`,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := gradereport.ValidateAutoOutput(tc.mode, []byte(tc.reportJSON))
			if tc.wantErr && err == nil {
				t.Fatalf("expected validation error, got nil (report=%+v)", rep)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestValidateReportStruct_NaNAndInfRejected(t *testing.T) {
	v := gradereport.VerdictAccepted
	nanScore := math.NaN()
	if err := gradereport.ValidateReportInvariants(simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED, &gradereport.GradeReport{
		Verdict:         &v,
		NormalizedScore: &nanScore,
	}); err == nil {
		t.Fatal("expected NaN normalized_score to be rejected")
	}

	infScore := math.Inf(1)
	if err := gradereport.ValidateReportInvariants(simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED, &gradereport.GradeReport{
		Verdict:         &v,
		NormalizedScore: &infScore,
	}); err == nil {
		t.Fatal("expected +Inf normalized_score to be rejected")
	}
}

func TestValidateEvaluationStatusVerdict(t *testing.T) {
	acc := gradereport.VerdictAccepted
	sysErr := gradereport.VerdictSystemError
	graded := gradereport.VerdictGraded
	skipped := gradereport.VerdictSkipped

	cases := []struct {
		status  string
		verdict *string
		wantErr bool
	}{
		{gradereport.StatusPending, nil, false},
		{gradereport.StatusPending, &acc, true},
		{gradereport.StatusRunning, nil, false},
		{gradereport.StatusRunning, &acc, true},
		{gradereport.StatusAwaitingReview, nil, false},
		{gradereport.StatusAwaitingReview, &graded, true},
		{gradereport.StatusFailed, &sysErr, false},
		{gradereport.StatusFailed, &acc, true},
		{gradereport.StatusFailed, nil, true},
		{gradereport.StatusCompleted, &acc, false},
		{gradereport.StatusCompleted, &graded, false},
		{gradereport.StatusCompleted, &skipped, true},
		{gradereport.StatusCompleted, nil, true},
		{gradereport.StatusCanceled, nil, false},
	}

	for _, tc := range cases {
		err := gradereport.ValidateEvaluationStatusVerdict(tc.status, tc.verdict)
		if tc.wantErr && err == nil {
			t.Errorf("status=%s verdict=%v: expected error, got nil", tc.status, tc.verdict)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("status=%s verdict=%v: unexpected error: %v", tc.status, tc.verdict, err)
		}
	}
}

func TestRedactForFreePracticeStudent_AllowsOnlyPublic(t *testing.T) {
	v := gradereport.VerdictPartial
	score := 0.5
	rep := &gradereport.GradeReport{
		Verdict:         &v,
		NormalizedScore: &score,
		RawScore:        ptrFloat(10),
		RawMaxScore:     ptrFloat(20),
		Summary:         "partial",
		Stages: []gradereport.StageReport{
			{
				StageID: "single_shot",
				Kind:    "run",
				Verdict: gradereport.VerdictPartial,
				CaseRuns: []gradereport.CaseRunReport{
					{CaseID: "q1", Verdict: gradereport.VerdictAccepted, Visibility: gradereport.VisibilityPublic, DispatchAttempt: 1, Note: "visible"},
					{CaseID: "q2", Verdict: gradereport.VerdictWrongAnswer, Visibility: gradereport.VisibilityHidden, DispatchAttempt: 1, Note: "secret hidden"},
					{CaseID: "q3", Verdict: gradereport.VerdictWrongAnswer, Visibility: gradereport.VisibilityAfterClose, DispatchAttempt: 1, Note: "after close secret"},
				},
			},
		},
		ScoreItems: []gradereport.ScoreItemReport{
			{ID: "q1", Label: "Q1", Score: ptrFloat(10), MaxScore: 10, Verdict: ptrStr(gradereport.VerdictAccepted), Visibility: gradereport.VisibilityPublic},
			{ID: "q2", Label: "Q2", Score: ptrFloat(0), MaxScore: 5, Verdict: ptrStr(gradereport.VerdictWrongAnswer), Visibility: gradereport.VisibilityHidden},
			{ID: "q3", Label: "Q3", Score: ptrFloat(0), MaxScore: 5, Verdict: ptrStr(gradereport.VerdictWrongAnswer), Visibility: gradereport.VisibilityAfterClose},
		},
		Artifacts: []gradereport.ArtifactRefReport{
			{ArtifactID: "a1", Name: "pub.txt", SHA256: "aaa", Visibility: gradereport.VisibilityPublic},
			{ArtifactID: "a2", Name: "hid.txt", SHA256: "bbb", Visibility: gradereport.VisibilityHidden},
			{ArtifactID: "a3", Name: "acl.txt", SHA256: "ccc", Visibility: gradereport.VisibilityAfterClose},
		},
		InternalFullReportRef: &gradereport.ArtifactRefReport{
			ArtifactID: "internal",
			Name:       "full.json",
			SHA256:     "ddd",
			Visibility: gradereport.VisibilityHidden,
		},
	}

	redacted := gradereport.RedactForFreePracticeStudent(rep)
	if redacted.InternalFullReportRef != nil {
		t.Fatalf("expected internal_full_report_ref to be stripped")
	}
	if len(redacted.Stages) != 1 || len(redacted.Stages[0].CaseRuns) != 1 || redacted.Stages[0].CaseRuns[0].CaseID != "q1" {
		t.Fatalf("expected only public case run q1, got %+v", redacted.Stages)
	}
	if len(redacted.ScoreItems) != 1 || redacted.ScoreItems[0].ID != "q1" {
		t.Fatalf("expected only public score item q1, got %+v", redacted.ScoreItems)
	}
	if len(redacted.Artifacts) != 1 || redacted.Artifacts[0].ArtifactID != "a1" {
		t.Fatalf("expected only public artifact a1, got %+v", redacted.Artifacts)
	}
	// Original report must remain unmutated.
	if len(rep.Stages[0].CaseRuns) != 3 || len(rep.Artifacts) != 3 || rep.InternalFullReportRef == nil {
		t.Fatalf("redaction must not mutate source report")
	}
}

func ptrFloat(v float64) *float64 { return &v }
func ptrStr(v string) *string     { return &v }
